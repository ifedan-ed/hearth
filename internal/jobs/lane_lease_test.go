package jobs_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/testenv"
)

type laneCheckCount struct{ calls atomic.Int32 }

func (c *laneCheckCount) Busy() (bool, string) {
	c.calls.Add(1)
	return true, "test hold"
}

// The old worker owns the lane's only slot. Its peer must neither keep
// reading the backlog nor miss an interactive job when that slot opens.
func TestLanePeerWaitsForRoom(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO jobs(kind,lane,priority,run_at)
		VALUES ('test.running','previews',0,now())`); err != nil {
		t.Fatal(err)
	}
	lane := jobs.Lane{Name: "previews", Width: 1}
	started, finish := make(chan struct{}), make(chan struct{}, 1)
	defer close(finish)
	old := jobs.New(pool, slog.Default(), 1)
	old.AddLane(lane)
	old.Register(jobs.Kind{Name: "test.running", Lane: lane.Name, Handler: func(context.Context, json.RawMessage) error {
		close(started)
		<-finish
		return nil
	}})
	oldCtx, stopOld := context.WithCancel(ctx)
	defer stopOld()
	oldDone := make(chan error, 1)
	go func() { oldDone <- old.Run(oldCtx) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first worker did not acquire the slot")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO jobs(kind,lane,priority,run_at)
		SELECT 'test.bulk','previews',0,now() FROM generate_series(1,1000)
		UNION ALL SELECT 'test.view','previews',100,now()`); err != nil {
		t.Fatal(err)
	}
	checks := &laneCheckCount{}
	peer := jobs.New(pool, slog.Default(), 1)
	peer.AddLane(lane)
	peer.SetLoad(checks)
	var views atomic.Int32
	peer.Register(jobs.Kind{Name: "test.view", Lane: lane.Name, Handler: func(context.Context, json.RawMessage) error {
		views.Add(1)
		return nil
	}})
	peerCtx, stopPeer := context.WithCancel(ctx)
	defer stopPeer()
	peerDone := make(chan error, 1)
	go func() { peerDone <- peer.Run(peerCtx) }()
	waitFor(t, "peer to check the lane", 5*time.Second, func() bool { return checks.calls.Load() > 0 })
	time.Sleep(180 * time.Millisecond)
	if n := checks.calls.Load(); n > 2 || views.Load() != 0 {
		t.Fatalf("peer made %d claim attempts and ran %d jobs while full", n, views.Load())
	}

	// Observe the handover signal directly, independent of how fast
	// this machine can schedule the peer after the slot opens.
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Hijack().Close(context.Background()) }()
	if _, err := conn.Exec(ctx, "LISTEN hearth_jobs"); err != nil {
		t.Fatal(err)
	}
	stopOld()
	finish <- struct{}{}
	wake, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := conn.Conn().WaitForNotification(wake); err != nil {
		t.Fatal("successful completion during shutdown did not wake the peer", err)
	}
	if err := <-oldDone; err != nil {
		t.Fatal(err)
	}
	waitFor(t, "interactive work after handover", 5*time.Second, func() bool { return views.Load() > 0 })
	stopPeer()
	if err := <-peerDone; err != nil || views.Load() != 1 {
		t.Fatal("expected one interactive job", err)
	}
	var waiting int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM jobs WHERE kind='test.bulk' AND state='pending'").Scan(&waiting); err != nil || waiting != 1000 {
		t.Fatalf("expected the backlog to remain held, %d waiting: %v", waiting, err)
	}
}

// A lane can be inside its claim transaction while no handler is
// running. Stop the runner at that point and hold the transaction open.
func TestLaneShutdownWaitsForClaim(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err := pool.Exec(ctx, `INSERT INTO jobs(kind,lane,priority,run_at)
		VALUES ('test.stop','backfill',0,now())`); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}, 1), make(chan struct{})
	r := jobs.New(pool, slog.Default(), 1)
	r.AddLane(jobs.Lane{Name: "backfill", Width: 1, Rate: func(time.Time) int {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return 1
	}})
	stopped := make(chan error, 1)
	go func() { stopped <- r.Run(ctx) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		cancel()
		close(release)
		t.Fatal("lane never reached the claim")
	}
	cancel()
	select {
	case err := <-stopped:
		close(release)
		t.Fatalf("runner returned during a claim: %v", err)
	case <-time.After(100 * time.Millisecond):
		close(release)
	}
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runner failed to stop after the claim exited")
	}
	var waiting bool
	if err := pool.QueryRow(t.Context(), `SELECT state='pending' AND attempts=0
		FROM jobs WHERE kind='test.stop'`).Scan(&waiting); err != nil || !waiting {
		t.Fatal("stopped lane did not leave the job waiting", err)
	}
}

// Model a worker that committed its last claim and stopped before
// launching the handler. There is no pending job or subsequent NOTIFY.
func TestLaneRecoversLastBulkLease(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	q := store.New(pool)
	var expiry time.Time
	if err := pool.QueryRow(ctx, `INSERT INTO jobs(kind,lane,priority,run_at,state,locked_by,locked_until,attempts)
		VALUES ('test.last','backfill',0,now(),'running','old',now()+interval '7 minutes',1)
		RETURNING locked_until`).Scan(&expiry); err != nil {
		t.Fatal(err)
	}
	next, err := q.LaneNextDue(ctx, store.LaneNextDueParams{Lane: "backfill", MinPriority: jobs.PriorityRework})
	if err != nil || !next.Equal(expiry) {
		t.Fatalf("wake-up %v, want the lease expiry %v: %v", next, expiry, err)
	}
	if due, err := q.LaneBacklogDue(ctx, store.LaneBacklogDueParams{Lane: "backfill", Below: jobs.PriorityNormal}); err != nil || due {
		t.Fatal("a live claim was treated as abandoned", err)
	}
	// Set a short remaining lease before starting the replacement.
	if err := pool.QueryRow(ctx, `UPDATE jobs SET locked_until=now()+interval '600 milliseconds'
		WHERE kind='test.last' RETURNING locked_until`).Scan(&expiry); err != nil {
		t.Fatal(err)
	}
	var ran atomic.Int32
	r := jobs.New(pool, slog.Default(), 1)
	r.AddLane(jobs.Lane{Name: "backfill", Width: 1})
	r.Register(jobs.Kind{Name: "test.last", Lane: "backfill", Handler: func(context.Context, json.RawMessage) error {
		ran.Add(1)
		return nil
	}})
	stopped := make(chan error, 1)
	go func() { stopped <- r.Run(ctx) }()
	waitFor(t, "the only lease, with no pending rows", 5*time.Second, func() bool {
		return ran.Load() != 0
	})
	cancel()
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := pool.QueryRow(t.Context(), `SELECT state='done' AND attempts=2 AND locked_by <> 'old'
		AND finished_at >= $1 FROM jobs WHERE kind='test.last'`, expiry).Scan(&ok); err != nil || !ok || ran.Load() != 1 {
		t.Fatalf("expected one takeover after expiry, got %d calls: %v", ran.Load(), err)
	}
}

func TestLaneLeaseRecoveryRespectsHold(t *testing.T) {
	for _, hold := range []string{"rate", "load"} {
		t.Run(hold, func(t *testing.T) {
			pool := testenv.Postgres(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			q := store.New(pool)
			var urgentAt time.Time
			if err := pool.QueryRow(ctx, `WITH claims AS (
				INSERT INTO jobs(kind,lane,priority,run_at,state,locked_by,locked_until)
				VALUES ('test.expired','work',-10,now(),'running','old',now()-interval '1 minute'),
				       ('test.urgent','work',50,now(),'running','old',now()+interval '7 minutes')
				RETURNING priority,locked_until)
				SELECT locked_until FROM claims WHERE priority=50`).Scan(&urgentAt); err != nil {
				t.Fatal(err)
			}
			due, err := q.LaneBacklogDue(ctx, store.LaneBacklogDueParams{Lane: "work", Below: jobs.PriorityNormal})
			if err != nil || !due {
				t.Fatal("expired rework missing from the backlog", err)
			}
			next, err := q.LaneNextDue(ctx, store.LaneNextDueParams{Lane: "work", MinPriority: jobs.PriorityNormal})
			if err != nil || !next.Equal(urgentAt) {
				t.Fatal("held work should sleep until the urgent lease expires", err)
			}
			if _, err := pool.Exec(ctx, "UPDATE jobs SET locked_until=now()+interval '600 milliseconds' WHERE kind='test.urgent'"); err != nil {
				t.Fatal(err)
			}
			load := &fakeLoad{}
			load.busy.Store(hold == "load")
			var rate, bulk, urgent atomic.Int32
			if hold == "load" {
				rate.Store(1)
			}
			r := jobs.New(pool, slog.Default(), 1)
			r.SetLoad(load)
			r.AddLane(jobs.Lane{Name: "work", Width: 2, Rate: func(time.Time) int { return int(rate.Load()) }})
			r.Register(jobs.Kind{Name: "test.expired", Lane: "work", Handler: func(context.Context, json.RawMessage) error {
				bulk.Add(1)
				return nil
			}})
			r.Register(jobs.Kind{Name: "test.urgent", Lane: "work", Handler: func(context.Context, json.RawMessage) error {
				urgent.Add(1)
				return nil
			}})
			stopped := make(chan error, 1)
			go func() { stopped <- r.Run(ctx) }()
			waitFor(t, "urgent takeover while the backlog is held", 5*time.Second, func() bool { return urgent.Load() != 0 })
			if bulk.Load() != 0 {
				t.Fatal("lease recovery bypassed the backlog hold")
			}
			rate.Store(1)
			load.busy.Store(false)
			if _, err := pool.Exec(ctx, "SELECT pg_notify('hearth_jobs', '')"); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "expired work after the hold lifts", 5*time.Second, func() bool { return bulk.Load() != 0 })
			cancel()
			if err := <-stopped; err != nil || bulk.Load() != 1 || urgent.Load() != 1 {
				t.Fatal("expected exactly one takeover of each job", err)
			}
		})
	}
}
