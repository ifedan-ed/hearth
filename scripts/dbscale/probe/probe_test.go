//go:build dbprobe

package probe

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/testenv"
)

// before is the last migration of the schema the measurements start from
// (origin/main when this pass began); the migrations after it are the
// ones measured.
const before = 162

// The statements as they were, beside the ones in internal/db/queries now.
const (
	oldLaneCounts = `SELECT lane, state, count(*)::bigint AS n FROM jobs
		WHERE lane <> '' AND state IN ('pending', 'running', 'failed') GROUP BY lane, state`
	newLaneCounts = `SELECT lane, 'pending'::text AS state, count(*)::bigint AS n FROM jobs WHERE state = 'pending' AND lane <> '' GROUP BY lane
		UNION ALL SELECT lane, 'running'::text, count(*)::bigint FROM jobs WHERE state = 'running' AND lane <> '' GROUP BY lane
		UNION ALL SELECT lane, 'failed'::text, count(*)::bigint FROM jobs WHERE state = 'failed' AND lane <> '' GROUP BY lane`
	oldLaneBacklog = `SELECT lane, count(*)::bigint AS due, coalesce(extract(epoch FROM now() - min(run_at)), 0)::float8 AS oldest_seconds
		FROM jobs WHERE state = 'pending' AND run_at <= now() GROUP BY lane`
	newLaneBacklog = `SELECT ''::text AS lane, count(*)::bigint AS due, coalesce(extract(epoch FROM now() - min(run_at)), 0)::float8 AS oldest_seconds
		FROM jobs WHERE state = 'pending' AND lane = '' AND run_at <= now() HAVING count(*) > 0
		UNION ALL SELECT lane, count(*)::bigint, coalesce(extract(epoch FROM now() - min(run_at)), 0)::float8
		FROM jobs WHERE state = 'pending' AND lane <> '' AND run_at <= now() GROUP BY lane`
	oldLaneDue = `SELECT count(*) FILTER (WHERE priority >= $1::int)::bigint AS urgent, count(*)::bigint AS total
		FROM jobs WHERE lane = $2::text AND state = 'pending' AND run_at <= now()`
	newLaneDue = `SELECT count(*) FILTER (WHERE priority >= $1::int)::bigint AS urgent, count(*)::bigint AS total
		FROM jobs WHERE lane = $2::text AND lane <> '' AND state = 'pending' AND run_at <= now()`
	oldLaneNextDue = `SELECT coalesce(min(run_at), now() + interval '1 hour')::timestamptz FROM jobs WHERE lane = $1 AND state = 'pending'`
	newLaneNextDue = `SELECT coalesce(min(run_at), now() + interval '1 hour')::timestamptz FROM jobs WHERE lane = $1 AND lane <> '' AND state = 'pending'`
	claimHead      = `UPDATE jobs SET state = 'running', locked_by = $1::text, attempts = attempts + 1,
		locked_until = now() + make_interval(secs => $2::int) WHERE id IN (SELECT id FROM jobs WHERE lane = $3::text `
	claimTail = ` AND priority >= $4::int AND ((state = 'pending' AND run_at <= now()) OR (state = 'running' AND locked_until < now()))
		ORDER BY priority DESC, run_at, id LIMIT $5 FOR UPDATE SKIP LOCKED) RETURNING id`
	oldClaim = claimHead + claimTail
	newClaim = claimHead + `AND lane <> ''` + claimTail

	oldAddParts = `INSERT INTO index_parts (hash, n, heading, body, tsv)
		SELECT $1::bytea, i - 1, ($2::text[])[i], ($3::text[])[i],
		setweight(to_tsvector('english', ($2::text[])[i]), 'B') || setweight(to_tsvector('english', ($3::text[])[i]), 'D')
		FROM generate_series(1, cardinality($3::text[])) AS i ON CONFLICT (hash, n) DO NOTHING`
	newAddParts = `INSERT INTO index_parts (hash, n, heading, body)
		SELECT $1::bytea, i - 1, ($2::text[])[i], ($3::text[])[i]
		FROM generate_series(1, cardinality($3::text[])) AS i ON CONFLICT (hash, n) DO NOTHING`
)

// TestProbe measures, at live's sizes and at the scale test's: the job
// queue's counts and polls, removing an account, and the content index's
// parts with their words stored or generated.
func TestProbe(t *testing.T) {
	ctx := context.Background()
	pool, _ := testenv.FreshDatabase(t)
	if err := db.MigrateTo(ctx, pool, before); err != nil {
		t.Fatal(err)
	}

	// ---- before -------------------------------------------------------
	fillJobs(t, pool, 70_000)
	t.Log("== jobs, 70,000 finished rows (live's size), before")
	jobsReads(t, pool, oldLaneCounts, oldLaneBacklog)
	jobsPolls(t, pool, "before", oldLaneDue, oldLaneNextDue, oldClaim)
	fillJobs(t, pool, 630_000)
	t.Log("== jobs, 700,000 finished rows, before")
	jobsReads(t, pool, oldLaneCounts, oldLaneBacklog)
	jobsPolls(t, pool, "before", oldLaneDue, oldLaneNextDue, oldClaim)

	fillAccounts(t, pool)
	t.Log("== removing an account (200 accounts, 100,000 files and versions, 300,000 activity rows), before")
	deleteUser(t, pool)

	fillParts(t, pool, 10_340, true)
	t.Log("== index parts, live's size, before")
	partsFigures(t, pool, "hash, n, heading, body, tsv")
	addParts(t, pool, oldAddParts)
	wordSearch(t, pool)

	// ---- the migrations, timed ---------------------------------------
	migrateTimed(t, pool)

	// ---- after --------------------------------------------------------
	t.Log("== jobs, 700,000 finished rows, after")
	jobsReads(t, pool, newLaneCounts, newLaneBacklog)
	jobsPolls(t, pool, "after", newLaneDue, newLaneNextDue, newClaim)
	t.Log("== removing an account, after")
	deleteUser(t, pool)
	t.Log("== index parts, live's size, after")
	partsFigures(t, pool, "hash, n, heading, body")
	addParts(t, pool, newAddParts)
	wordSearch(t, pool)
}

// TestProbeTenfold is the content index at ten times live's size (what a
// moved-in file collection may bring): how long the migrations hold their
// locks there, and what a dump copies before and after.
func TestProbeTenfold(t *testing.T) {
	ctx := context.Background()
	pool, _ := testenv.FreshDatabase(t)
	if err := db.MigrateTo(ctx, pool, before); err != nil {
		t.Fatal(err)
	}
	fillParts(t, pool, 103_400, true)
	t.Log("== index parts, ten times live's size, before")
	partsFigures(t, pool, "hash, n, heading, body, tsv")
	migrateTimed(t, pool)
	t.Log("== index parts, ten times live's size, after")
	partsFigures(t, pool, "hash, n, heading, body")
}

// exec runs statements that must not fail.
func exec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
}

// migrateTimed applies each migration after `before` by itself and logs
// how long it took: on these table sizes, the time its locks are held.
func migrateTimed(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	latest, err := db.LatestMigration()
	if err != nil {
		t.Fatal(err)
	}
	t.Log("== migrations")
	for v := int64(before + 1); v <= latest; v++ {
		start := time.Now()
		if err := db.MigrateTo(ctx, pool, v); err != nil {
			t.Fatal(err)
		}
		// A number with no file migrates nothing and takes no time worth a line.
		if d := time.Since(start); d > 20*time.Millisecond {
			t.Logf("migration up to %05d: %s", v, d.Round(time.Millisecond))
		}
	}
}

// fillJobs adds n finished jobs of live's kinds and, the first time, the
// few that are not finished, as live has them: 68 timed jobs waiting, 30
// waiting in six lanes (half of them due), 5 running, 23 failed in one lane.
func fillJobs(t *testing.T, pool *pgxpool.Pool, n int) {
	t.Helper()
	var have int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM jobs`).Scan(&have); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `INSERT INTO jobs (kind, key, payload, run_at, state, finished_at, lane, priority, created_at)
		SELECT (ARRAY['files.virus_sweep', 'files.recover', 'pim.subscriptions', 'sso.check', 'talk.release_due', 'index.embed-due'])[1 + g % 6],
		       'k' || g, '{}', now() - g * interval '10 seconds', 'done', now() - g * interval '10 seconds', '', 0, now() - g * interval '10 seconds'
		FROM generate_series($1::int + 1, $1::int + $2::int) g`, have, n)
	if have == 0 {
		exec(t, pool, `INSERT INTO jobs (kind, key, payload, run_at, state, lane, priority)
			SELECT 'timed.kind' || g, 't' || g, '{}', now() + g * interval '1 minute', 'pending', '', 0 FROM generate_series(1, 68) g`)
		exec(t, pool, `INSERT INTO jobs (kind, key, payload, run_at, state, lane, priority)
			SELECT 'lane.kind', 'l' || g, '{}', now() + (g % 2) * interval '1 hour' - interval '1 minute', 'pending',
			       (ARRAY['photos-thumb', 'photos-meta', 'index', 'ocr', 'links', 'slides'])[1 + g % 6], g % 3 FROM generate_series(1, 30) g`)
		exec(t, pool, `INSERT INTO jobs (kind, key, payload, run_at, state, lane, priority, locked_by, locked_until)
			SELECT 'lane.kind', 'r' || g, '{}', now(), 'running', 'index', 0, 'w', now() + interval '1 hour' FROM generate_series(1, 5) g`)
		exec(t, pool, `INSERT INTO jobs (kind, key, payload, run_at, state, finished_at, lane, priority)
			SELECT 'lane.kind', 'f' || g, '{}', now(), 'failed', now(), 'ocr', 0 FROM generate_series(1, 23) g`)
	}
	exec(t, pool, `VACUUM (ANALYZE) jobs`)
}

// explained is what one EXPLAIN (ANALYZE, BUFFERS) says.
type explained struct {
	ms      float64
	buffers int64
	scans   []string
}

// explain runs a statement under EXPLAIN (ANALYZE, BUFFERS) fifteen times
// and gives the median execution time, the buffers one run read and how it
// reached its tables. In a transaction rolled back, so a DELETE can be
// measured twice.
func explain(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) (explained, map[string]float64) {
	t.Helper()
	ctx := context.Background()
	var times []float64
	var out explained
	triggers := map[string]float64{}
	runs := 15
	if strings.HasPrefix(strings.TrimSpace(sql), "DELETE") {
		runs = 5
	}
	for i := 0; i < runs; i++ {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var raw []byte
		if err := tx.QueryRow(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+sql, args...).Scan(&raw); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
		_ = tx.Rollback(ctx)
		var plans []struct {
			Plan     map[string]any `json:"Plan"`
			Exec     float64        `json:"Execution Time"`
			Triggers []struct {
				Name string  `json:"Constraint Name"`
				Time float64 `json:"Time"`
			} `json:"Triggers"`
		}
		if err := json.Unmarshal(raw, &plans); err != nil {
			t.Fatal(err)
		}
		times = append(times, plans[0].Exec)
		out.buffers, out.scans = 0, nil
		walk(plans[0].Plan, &out)
		for _, tr := range plans[0].Triggers {
			triggers[tr.Name] = tr.Time
		}
	}
	sort.Float64s(times)
	out.ms = times[len(times)/2]
	return out, triggers
}

// walk collects a plan's scans and the top node's buffers.
func walk(n map[string]any, out *explained) {
	if out.buffers == 0 {
		h, _ := n["Shared Hit Blocks"].(float64)
		r, _ := n["Shared Read Blocks"].(float64)
		out.buffers = int64(h + r)
	}
	if typ, _ := n["Node Type"].(string); strings.Contains(typ, "Scan") {
		on, _ := n["Index Name"].(string)
		if on == "" {
			on, _ = n["Relation Name"].(string)
		}
		out.scans = append(out.scans, typ+" "+on)
	}
	kids, _ := n["Plans"].([]any)
	for _, k := range kids {
		if m, ok := k.(map[string]any); ok {
			walk(m, out)
		}
	}
}

// jobsReads measures the two reads behind Admin, Jobs and the metrics.
func jobsReads(t *testing.T, pool *pgxpool.Pool, counts, backlog string) {
	t.Helper()
	for _, q := range []struct{ name, sql string }{{"LaneCounts", counts}, {"LaneBacklog", backlog}} {
		e, _ := explain(t, pool, q.sql)
		t.Logf("%-12s %7.3f ms  %6d buffers  %s", q.name, e.ms, e.buffers, strings.Join(e.scans, "; "))
	}
}

// jobsPolls times what an idle lane's worker sends between claims, as the
// server sends it (pgx's prepared statements on one connection), 5,000
// calls each: the mean per call in microseconds, planning included, which
// EXPLAIN's execution time and pg_stat_statements leave out.
func jobsPolls(t *testing.T, pool *pgxpool.Pool, when, due, nextDue, claim string) {
	t.Helper()
	ctx := context.Background()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	const calls = 5000
	loop := func(name, sql string, args ...any) {
		start := time.Now()
		for i := 0; i < calls; i++ {
			rows, err := conn.Query(ctx, sql, args...)
			if err != nil {
				t.Fatal(err)
			}
			rows.Close()
			if rows.Err() != nil {
				t.Fatal(rows.Err())
			}
		}
		per := time.Since(start) / calls
		// The plan the sixth and later calls ran with: a generic one is
		// planned once, a custom one at every call.
		var mode string
		_ = conn.QueryRow(ctx, `SELECT CASE WHEN generic_plans > 0 THEN 'kept plan' ELSE 'planned every call' END
			FROM pg_prepared_statements WHERE statement = $1`, sql).Scan(&mode)
		t.Logf("%-12s %s: %4d us a call (%s)", name, when, per.Microseconds(), mode)
	}
	// A lane with nothing due: the idle poll.
	loop("LaneDue", due, 0, "slides")
	loop("LaneNextDue", nextDue, "slides")
	loop("ClaimLane", claim, "w", 30, "archives", 0, 4)
}

// fillAccounts makes the scale test's people and what points at them:
// 200 accounts, 100,000 files with a version each, 300,000 activity rows
// (scripts/dbscale/fill.sql's shapes, without what no account's removal
// reads).
func fillAccounts(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	exec(t, pool, `INSERT INTO users (username, display_name, password_hash, webauthn_handle)
		SELECT 'user' || g, 'User ' || g, 'x', sha256(('handle' || g)::bytea) FROM generate_series(1, 200) g`)
	exec(t, pool, `INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, mtime, etag)
		SELECT 'home:' || id, '', NULL, '', true, now(), md5(id::text) FROM users`)
	exec(t, pool, `INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, size, mtime, etag, mime)
		SELECT r.storage_key, 'f' || g || '.txt', r.id, 'f' || g || '.txt', false, 1000, now(), md5(g::text), 'text/plain'
		FROM generate_series(1, 100000) g JOIN fs_entries r ON r.path = '' AND r.storage_key = 'home:' || (SELECT min(id) + g % 200 FROM users)`)
	exec(t, pool, `INSERT INTO file_versions (file_id, version_id, size, mtime, author_id)
		SELECT f.id, 1, f.size, f.mtime, substr(f.storage_key, 6)::bigint FROM fs_entries f WHERE NOT f.is_dir`)
	exec(t, pool, `INSERT INTO activities (at, actor_id, action, file_id, name, path, user_ids)
		SELECT now() - (g::float / 300000) * interval '365 days', u.id, 'changed', NULL, 'a.pdf', 'Documents/a.pdf', ARRAY[u.id]
		FROM generate_series(1, 300000) g JOIN users u ON u.id = (SELECT min(id) + g % 199 FROM users)`)
	exec(t, pool, `VACUUM (ANALYZE)`)
}

// deleteUser measures removing two accounts (each rolled back): the last
// one, which has its files' versions but no activity (what the statement
// costs in looking through activities alone), and one with its share of
// both.
func deleteUser(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	var idle, busy int64
	if err := pool.QueryRow(ctx, `SELECT max(id), min(id) + 7 FROM users`).Scan(&idle, &busy); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		id   int64
	}{{"an account with 500 versions and no activity", idle}, {"an account with 1,500 activity rows and 500 versions", busy}} {
		e, triggers := explain(t, pool, `DELETE FROM users WHERE id = $1`, c.id)
		type kv struct {
			k string
			v float64
		}
		var top []kv
		var sum float64
		for k, v := range triggers {
			top = append(top, kv{k, v})
			sum += v
		}
		sort.Slice(top, func(i, j int) bool { return top[i].v > top[j].v })
		if len(top) > 4 {
			top = top[:4]
		}
		var parts []string
		for _, p := range top {
			parts = append(parts, fmt.Sprintf("%s %.1f", p.k, p.v))
		}
		t.Logf("%s: %.1f ms (%d foreign keys' checks %.1f ms; slowest: %s)", c.name, e.ms, len(triggers), sum, strings.Join(parts, ", "))
	}
}

// fillParts writes texts of five parts each, shaped like live's (a body of
// about 1,300 characters, a short heading), from a vocabulary of 60,000
// made-up words drawn unevenly, as words are: word k is the first letters
// of md5(k), so no word list is looked up. stored: the schema still has
// tsv as a column the writer fills.
func fillParts(t *testing.T, pool *pgxpool.Pool, texts int, stored bool) {
	t.Helper()
	start := time.Now()
	exec(t, pool, `CREATE OR REPLACE FUNCTION probe_word(k int) RETURNS text LANGUAGE sql IMMUTABLE
		RETURN substr(md5(k::text), 1, 3 + k % 8)`)
	exec(t, pool, `INSERT INTO index_texts (hash, state, chars)
		SELECT sha256(convert_to('text' || g, 'UTF8')), 'ready', 6500 FROM generate_series(1, $1::int) g`, texts)
	cols, vals := "hash, n, heading, body", "x.hash, x.n, x.heading, x.body"
	if stored {
		cols += ", tsv"
		vals += ", setweight(to_tsvector('english', x.heading), 'B') || setweight(to_tsvector('english', x.body), 'D')"
	}
	// In slices, so no one statement holds the whole text in memory.
	for from := 1; from <= texts; from += 5000 {
		to := min(from+4999, texts)
		exec(t, pool, `INSERT INTO index_parts (`+cols+`) SELECT `+vals+` FROM (
			SELECT sha256(convert_to('text' || g, 'UTF8')) AS hash, k AS n, 'Section ' || k || ' ' || probe_word((g * 7 + k) % 60000) AS heading,
			       -- j * 0: the aggregate must name a column of its own query, or
			       -- Postgres takes it for an aggregate of the outer one.
			       (SELECT string_agg(probe_word(j * 0 + floor(power(random(), 3) * 60000)::int), ' ')
			        FROM generate_series(1, 185 + (g + k) % 30) j) AS body
			FROM generate_series($1::int, $2::int) g CROSS JOIN generate_series(0, 4) k) x`, from, to)
	}
	exec(t, pool, `VACUUM (ANALYZE) index_parts`)
	t.Logf("filled %d parts in %s", texts*5, time.Since(start).Round(time.Second))
}

// partsFigures logs the table's size and what a dump of it costs: COPY of
// the given columns to nowhere, as pg_dump sends it (text) and as
// Hearth's backup does (binary), time and bytes.
func partsFigures(t *testing.T, pool *pgxpool.Pool, cols string) {
	t.Helper()
	ctx := context.Background()
	var rows int64
	var heap, toast, gin string
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM index_parts), pg_size_pretty(pg_relation_size('index_parts')),
		pg_size_pretty(pg_relation_size((SELECT reltoastrelid FROM pg_class WHERE oid = 'index_parts'::regclass))),
		pg_size_pretty(pg_relation_size('index_parts_tsv'))`).Scan(&rows, &heap, &toast, &gin); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d parts: table %s, out-of-line %s, word index %s", rows, heap, toast, gin)
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	for _, f := range []struct{ name, with string }{{"pg_dump's copy (text)", ""}, {"the backup's copy (binary)", " (FORMAT binary)"}} {
		var best time.Duration
		var n countWriter
		for i := 0; i < 3; i++ {
			n = 0
			start := time.Now()
			if _, err := conn.Conn().PgConn().CopyTo(ctx, &n, `COPY public.index_parts (`+cols+`) TO STDOUT`+f.with); err != nil {
				t.Fatal(err)
			}
			if d := time.Since(start); best == 0 || d < best {
				best = d
			}
		}
		t.Logf("%-27s %6.2f s  %5d MB", f.name, best.Seconds(), int64(n)>>20)
	}
}

// countWriter counts what is written to it.
type countWriter int64

func (c *countWriter) Write(p []byte) (int, error) { *c += countWriter(len(p)); return len(p), nil }

var _ io.Writer = (*countWriter)(nil)

// addParts times writing 300 new texts of five parts, the indexing lane's
// statement, and removes them again.
func addParts(t *testing.T, pool *pgxpool.Pool, sql string) {
	t.Helper()
	ctx := context.Background()
	var headings, bodies []string
	if err := pool.QueryRow(ctx, `SELECT array_agg(heading), array_agg(body) FROM (SELECT heading, body FROM index_parts ORDER BY hash, n LIMIT 5) p`).
		Scan(&headings, &bodies); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `INSERT INTO index_texts (hash, state, chars) SELECT sha256(convert_to('new' || g, 'UTF8')), 'ready', 6500 FROM generate_series(1, 300) g`)
	var hashes [][]byte
	rows, _ := pool.Query(ctx, `SELECT sha256(convert_to('new' || g, 'UTF8')) FROM generate_series(1, 300) g`)
	hashes, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for _, h := range hashes {
		exec(t, pool, sql, h, headings, bodies)
	}
	t.Logf("writing a text's five parts: %.2f ms a text", float64(time.Since(start).Microseconds())/1000/float64(len(hashes)))
	exec(t, pool, `DELETE FROM index_texts WHERE hash IN (SELECT sha256(convert_to('new' || g, 'UTF8')) FROM generate_series(1, 300) g)`)
}

// wordSearch measures the word finder's inner read for a common and a rare
// word: the same index, so the same figures before and after.
func wordSearch(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	for _, w := range []struct {
		name string
		pick int
	}{{"a common word", 1}, {"a rare word", 59000}} {
		var word string
		if err := pool.QueryRow(ctx, `SELECT probe_word($1::int)`, w.pick).Scan(&word); err != nil {
			t.Fatal(err)
		}
		e, _ := explain(t, pool, `SELECT hash, n FROM index_parts WHERE tsv @@ to_tsquery('english', $1)`, word)
		t.Logf("word search, %s: %.2f ms, %d buffers, %s", w.name, e.ms, e.buffers, strings.Join(e.scans, "; "))
	}
}
