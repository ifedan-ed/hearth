package jobs_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/testenv"
)

// A claim reads only what it claims, however long the backlog: with tens
// of thousands of jobs waiting (an index backlog after a big upload), the
// claims and the backlog check never scan the jobs table. They once did
// on every claim ("pending OR running" fitted no index), so each claim's
// time grew with the backlog and a deep one drained ever slower
// (docs/performance.md, "Many people at once"). The claims still take the
// right jobs: highest priority, then oldest, and a dead instance's.
func TestClaimsDoNotReadTheBacklog(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	// The shape of the load test's backlog: 30,000 waiting in a lane,
	// nearly all of the table (most urgent: people's own uploads), a few
	// hundred waiting without one and a few hundred finished, and in each
	// a job whose instance died (its lease ran out an hour ago).
	exec(`INSERT INTO jobs (kind, lane, priority, run_at)
		SELECT 'test.doc', 'idx', CASE WHEN i % 10 = 0 THEN 0 ELSE 50 END, now() - make_interval(secs => i)
		FROM generate_series(1, 30000) AS i`)
	exec(`INSERT INTO jobs (kind, run_at) SELECT 'test.plain', now() - make_interval(secs => i) FROM generate_series(1, 300) AS i`)
	exec(`INSERT INTO jobs (kind, run_at, state, finished_at) SELECT 'test.old', now() - interval '2 days', 'done', now() - interval '1 day'
		FROM generate_series(1, 300)`)
	var deadLane, deadPlain int64
	if err := pool.QueryRow(ctx, `INSERT INTO jobs (kind, lane, priority, run_at, state, locked_by, locked_until)
		VALUES ('test.doc', 'idx', 50, now() - interval '1 day', 'running', 'gone', now() - interval '1 hour') RETURNING id`).Scan(&deadLane); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO jobs (kind, run_at, state, locked_by, locked_until)
		VALUES ('test.plain', now() - interval '1 day', 'running', 'gone', now() - interval '1 hour') RETURNING id`).Scan(&deadPlain); err != nil {
		t.Fatal(err)
	}
	exec(`ANALYZE jobs`)

	// The scans are Postgres's own count, inside one transaction (as
	// internal/db's TestLaneReadsSkipFinishedJobs): nothing earlier on the
	// connection is mixed in.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	seqScans := func() int64 {
		t.Helper()
		var n int64
		if err := tx.QueryRow(ctx, `SELECT seq_scan FROM pg_stat_xact_user_tables WHERE relname = 'jobs'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	last := seqScans()
	// scanned names a statement that read the whole table.
	var scanned []string
	read := func(name string) {
		if n := seqScans(); n != last {
			scanned = append(scanned, name)
			last = n
		}
	}
	q := store.New(tx)

	// The urgent first: the dead instance's (oldest), then the oldest
	// waiting urgent ones.
	urgent, err := q.ClaimLaneJobs(ctx, store.ClaimLaneJobsParams{Worker: "w", LeaseSeconds: 60, Lane: "idx", MinPriority: jobs.PriorityNormal, Lim: 4})
	if err != nil {
		t.Fatal(err)
	}
	read("ClaimLaneJobs (urgent)")
	if len(urgent) != 4 || !slices.ContainsFunc(urgent, func(j store.Job) bool { return j.ID == deadLane }) {
		t.Fatalf("urgent claim: %d jobs, the dead instance's among them: %v", len(urgent), ids(urgent))
	}
	for _, j := range urgent {
		if j.Priority != jobs.PriorityNormal || j.State != "running" || j.LockedBy != "w" {
			t.Fatalf("urgent claim took %+v", j)
		}
	}
	// Then the backlog: still urgent ones first, whatever their age.
	backlog, err := q.LaneBacklogDue(ctx, store.LaneBacklogDueParams{Lane: "idx", Below: jobs.PriorityNormal})
	if err != nil || !backlog {
		t.Fatalf("backlog due: %v %v", backlog, err)
	}
	read("LaneBacklogDue")
	more, err := q.ClaimLaneJobs(ctx, store.ClaimLaneJobsParams{Worker: "w", LeaseSeconds: 60, Lane: "idx", MinPriority: -1 << 30, Lim: 3})
	if err != nil || len(more) != 3 {
		t.Fatalf("backlog claim: %d %v", len(more), err)
	}
	read("ClaimLaneJobs (backlog)")
	for _, j := range more {
		if j.Priority != jobs.PriorityNormal {
			t.Fatalf("a backlog job (%d) before the waiting urgent ones", j.Priority)
		}
	}
	// No lane: the dead instance's, then the oldest due.
	plain, err := q.ClaimJobs(ctx, store.ClaimJobsParams{Worker: "w", LeaseSeconds: 60, Lim: 3})
	if err != nil || len(plain) != 3 || !slices.ContainsFunc(plain, func(j store.Job) bool { return j.ID == deadPlain }) {
		t.Fatalf("plain claim: %v %v", ids(plain), err)
	}
	read("ClaimJobs")
	for _, j := range plain {
		if j.Lane != "" {
			t.Fatalf("plain claim took a lane's job %+v", j)
		}
	}
	if len(scanned) > 0 {
		t.Fatalf("read the whole jobs table: %s", strings.Join(scanned, ", "))
	}
	// Each claim took the oldest of what it may take.
	var oldest time.Time
	if err := tx.QueryRow(ctx, `SELECT min(run_at) FROM jobs WHERE lane = 'idx' AND priority >= 50 AND state = 'pending'`).Scan(&oldest); err != nil {
		t.Fatal(err)
	}
	for _, j := range append(urgent, more...) {
		if j.ID != deadLane && j.RunAt.After(oldest) {
			t.Fatalf("claimed %d (%s) while an older urgent job waits (%s)", j.ID, j.RunAt, oldest)
		}
	}
}

func ids(js []store.Job) []int64 {
	var out []int64
	for _, j := range js {
		out = append(out, j.ID)
	}
	return out
}
