package db_test

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// Tests that hold the database's speed rules (AGENTS.md, "The database")
// to the schema and the statements themselves, so the next migration or
// query that breaks one fails here and not on live months later
// (docs/performance.md, "The database, second pass").

// Every foreign key has an index that starts with its column: a whole
// index, or a partial one over the rows where the column is filled (which
// is all a key's own lookup, `column = value`, ever asks for). Without
// one, each row deleted from the table the key points at reads the whole
// pointing table. Found on live: 58 keys of 323 without one, 38 of them
// read whole each time an account was removed.
func TestForeignKeysHaveIndexes(t *testing.T) {
	pool := testenv.Postgres(t)
	rows, err := pool.Query(context.Background(), `
		SELECT c.conrelid::regclass::text || '.' || a.attname || ' (to ' || c.confrelid::regclass::text || ')'
		FROM pg_constraint c
		JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
		WHERE c.contype = 'f' AND c.connamespace = 'public'::regnamespace
		  AND NOT EXISTS (
		      SELECT 1 FROM pg_index i
		      WHERE i.indrelid = c.conrelid AND i.indisvalid AND i.indkey[0] = c.conkey[1]
		        AND (i.indpred IS NULL OR pg_get_expr(i.indpred, i.indrelid) = '(' || a.attname || ' IS NOT NULL)'))
		ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	missing, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) > 0 {
		t.Fatalf("foreign keys without an index on their column (add `CREATE INDEX t_col ON t (col)`, "+
			"with `WHERE col IS NOT NULL` when the column may be empty, in the migration that adds the key):\n  %s",
			strings.Join(missing, "\n  "))
	}
}

// queueLikeLive fills jobs as a server that has run for a while has it:
// thousands of finished rows and a handful that are not (timed jobs
// waiting, jobs waiting, running and failed in lanes), with the planner's
// statistics fresh. The few open rows among many finished ones are what
// made the counts read the whole table.
func queueLikeLive(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	for _, sql := range []string{
		`INSERT INTO jobs (kind, key, payload, run_at, state, finished_at, lane)
		 SELECT 'test.done', 'd' || g, '{}', now(), 'done', now(), CASE WHEN g % 50 = 0 THEN 'index' ELSE '' END FROM generate_series(1, 20000) g`,
		// Timed jobs: 3 due, 4 later.
		`INSERT INTO jobs (kind, key, payload, run_at, state, lane)
		 SELECT 'test.timed', 't' || g, '{}', now() + (g - 4) * interval '1 hour' + interval '1 minute', 'pending', '' FROM generate_series(1, 7) g`,
		// Lane index: 5 due (2 of them urgent), 1 later; lane ocr: 2 due.
		`INSERT INTO jobs (kind, key, payload, run_at, state, lane, priority)
		 SELECT 'test.lane', 'i' || g, '{}', now() - g * interval '1 minute', 'pending', 'index', CASE WHEN g <= 2 THEN 1 ELSE 0 END FROM generate_series(1, 5) g`,
		`INSERT INTO jobs (kind, key, payload, run_at, state, lane) VALUES ('test.lane', 'later', '{}', now() + interval '1 day', 'pending', 'index')`,
		`INSERT INTO jobs (kind, key, payload, run_at, state, lane)
		 SELECT 'test.lane', 'o' || g, '{}', now() - interval '1 minute', 'pending', 'ocr' FROM generate_series(1, 2) g`,
		// Running: 3 in index and 1 timed. Failed: 4 in ocr and 1 timed.
		`INSERT INTO jobs (kind, key, payload, run_at, state, lane, locked_by, locked_until)
		 SELECT 'test.lane', 'r' || g, '{}', now(), 'running', CASE WHEN g = 4 THEN '' ELSE 'index' END, 'w', now() + interval '1 hour' FROM generate_series(1, 4) g`,
		`INSERT INTO jobs (kind, key, payload, run_at, state, finished_at, lane)
		 SELECT 'test.lane', 'f' || g, '{}', now(), 'failed', now(), CASE WHEN g = 5 THEN '' ELSE 'ocr' END FROM generate_series(1, 5) g`,
		`VACUUM (ANALYZE) jobs`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
}

// The lanes' counts and backlog (Admin, Jobs, and the metrics read every
// 15 s) give the right figures without one sequential scan of jobs. Seen
// on live before: both read the whole table, 70,000 finished rows for 90
// open ones, 39,000 times each in eight days. The scans are counted by
// Postgres itself, as the difference across the two reads in one
// transaction: pg_stat_xact_user_tables also holds what earlier
// transactions on the same pooled connection did and the backend has not
// yet sent to the statistics (it sends them when idle, at most once a
// second), such as the migrations' and earlier tests' reads of jobs.
// Inside one transaction nothing is sent, so the difference is exactly
// these two statements' scans.
func TestLaneReadsSkipFinishedJobs(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	queueLikeLive(t, pool)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := store.New(tx)
	seqScans := func() int64 {
		t.Helper()
		var n int64
		if err := tx.QueryRow(ctx, `SELECT seq_scan FROM pg_stat_xact_user_tables WHERE relname = 'jobs'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := seqScans()

	counts, err := q.LaneCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range counts {
		got = append(got, c.Lane+" "+c.State+" "+strconv.FormatInt(c.N, 10))
	}
	sort.Strings(got)
	if want := "index pending 6, index running 3, ocr failed 4, ocr pending 2"; strings.Join(got, ", ") != want {
		t.Errorf("LaneCounts = %s; want %s", strings.Join(got, ", "), want)
	}

	backlog, err := q.LaneBacklog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got = got[:0]
	for _, b := range backlog {
		// The oldest job's wait, to the minute: index's fifth job fell
		// due five minutes ago.
		got = append(got, "'"+b.Lane+"' "+strconv.FormatInt(b.Due, 10)+" due, oldest "+strconv.FormatInt(int64(b.OldestSeconds)/60, 10)+" min")
	}
	sort.Strings(got)
	if want := "'' 3 due, oldest 179 min; 'index' 5 due, oldest 5 min; 'ocr' 2 due, oldest 1 min"; strings.Join(got, "; ") != want {
		t.Errorf("LaneBacklog = %s; want %s", strings.Join(got, "; "), want)
	}

	if before > 0 {
		t.Logf("%d scans of jobs carried over from earlier work on this connection (not counted)", before)
	}
	if seq := seqScans() - before; seq != 0 {
		t.Errorf("LaneCounts and LaneBacklog read the whole jobs table %d times; each state has a partial index to go through", seq)
	}
}

// LaneBacklog with no timed job due gives no row for the timed jobs (the
// metrics then show zero), as the statement it replaces did.
func TestLaneBacklogNothingDue(t *testing.T) {
	pool := testenv.Postgres(t)
	backlog, err := store.New(pool).LaneBacklog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(backlog) != 0 {
		t.Errorf("an empty queue's backlog = %v; want no rows", backlog)
	}
}

// What an idle lane's worker asks between claims keeps its prepared plan.
// The lanes' index holds only rows with a lane; with the lane a parameter,
// Postgres can use it in a kept plan only when the statement itself says
// that the lane is not the empty one. Without that these statements
// were planned again at every call, 1.3 to 2.7 million times each in
// eight days on live, and the planning was up to two thirds of a call's
// time.
func TestLanePollsKeepTheirPlan(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	queueLikeLive(t, pool)
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	q := store.New(conn)
	// Postgres decides after five custom plans whether to keep a generic one.
	for range 8 {
		if _, err := q.LaneDue(ctx, store.LaneDueParams{MinPriority: 1, Lane: "ocr"}); err != nil {
			t.Fatal(err)
		}
		if _, err := q.LaneNextDue(ctx, store.LaneNextDueParams{Lane: "ocr", MinPriority: -1 << 30}); err != nil {
			t.Fatal(err)
		}
		if _, err := q.LaneBacklogDue(ctx, store.LaneBacklogDueParams{Lane: "ocr", Below: 50}); err != nil {
			t.Fatal(err)
		}
		// A lane with nothing waiting: the claim changes no row.
		if _, err := q.ClaimLaneJobs(ctx, store.ClaimLaneJobsParams{Worker: "w", LeaseSeconds: 30, Lane: "quiet", Lim: 4}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"LaneDue", "LaneNextDue", "LaneBacklogDue", "ClaimLaneJobs"} {
		var generic, custom int64
		if err := conn.QueryRow(ctx, `SELECT generic_plans, custom_plans FROM pg_prepared_statements WHERE statement LIKE '-- name: ' || $1 || ' :%'`, name).
			Scan(&generic, &custom); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if generic == 0 {
			t.Errorf("%s was planned at each of its %d calls and kept no plan: its WHERE must rule out the empty lane beside `lane = $n`", name, custom)
		}
	}
}
