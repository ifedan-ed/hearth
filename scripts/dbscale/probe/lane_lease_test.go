//go:build dbprobe

package probe

import (
	"testing"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/testenv"
)

// TestProbeLaneLeaseRecovery compares the two wake-up queries on a
// queue with 70,000 finished jobs and a separate 30,000-job backlog.
// Both pending and running checks must stay on their partial indexes.
func TestProbeLaneLeaseRecovery(t *testing.T) {
	ctx := t.Context()
	pool, _ := testenv.FreshDatabase(t)
	latest, err := db.LatestMigration()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateTo(ctx, pool, latest); err != nil {
		t.Fatal(err)
	}
	fillJobs(t, pool, 70_000)
	exec(t, pool, `INSERT INTO jobs(kind,lane,priority,run_at)
		SELECT 'test.bulk','deep',0,now()-g*interval '1 second' FROM generate_series(1,30000) g`)
	var expiry time.Time
	if err := pool.QueryRow(ctx, `WITH claims AS (
		INSERT INTO jobs(kind,lane,priority,run_at,state,locked_by,locked_until)
		VALUES ('test.last','last',0,now(),'running','old',now()-interval '1 minute'),
		       ('test.rework','held',-10,now(),'running','old',now()-interval '1 minute'),
		       ('test.urgent','held',50,now(),'running','old',now()+interval '7 minutes')
		RETURNING priority,locked_until)
		SELECT locked_until FROM claims WHERE priority=50`).Scan(&expiry); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, "VACUUM (ANALYZE) jobs")
	r := &probeRead{Pool: pool}
	q := store.New(r)
	for _, lane := range []string{"idle", "last", "held", "deep"} {
		r.sql = `SELECT coalesce((SELECT priority FROM jobs WHERE lane=$1::text AND lane <> '' AND state='pending'
			AND run_at<=now() ORDER BY priority, run_at DESC, id DESC LIMIT 1)<$2::int,false)::bool`
		r.args = []any{lane, jobs.PriorityNormal}
		r.measure(t, lane+" before LaneBacklogDue")
		due, err := q.LaneBacklogDue(ctx, store.LaneBacklogDueParams{Lane: lane, Below: jobs.PriorityNormal})
		if err != nil || due != (lane != "idle") {
			t.Fatalf("%s backlog due=%v: %v", lane, due, err)
		}
		r.measure(t, lane+" LaneBacklogDue", "jobs")
		r.sql = newLaneNextDue // pending-only query from the earlier index probe
		r.args = []any{lane}
		r.measure(t, lane+" before LaneNextDue")
		want := store.LaneNextDueParams{Lane: lane, MinPriority: jobs.PriorityRework}
		if lane == "held" {
			want.MinPriority = jobs.PriorityNormal
		}
		next, err := q.LaneNextDue(ctx, want)
		if err != nil || lane == "held" && !next.Equal(expiry) {
			t.Fatalf("%s next wake %v: %v", lane, next, err)
		}
		r.measure(t, lane+" LaneNextDue", "jobs")
	}
}
