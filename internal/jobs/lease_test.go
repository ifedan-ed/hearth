package jobs_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/jobs"
	"hearth/internal/testenv"
)

// A long job whose instance is killed mid-run is taken over within one
// lease (here 1 s), not after its kind's timeout (here an hour), and never
// runs on two instances at once.
func TestKilledInstanceJobTakenOver(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var log []string
	var active, most atomic.Int32
	stopA := make(chan struct{})
	mk := func(name string, stop <-chan struct{}) *jobs.Runner {
		r := jobs.New(pool, slog.Default(), 2)
		r.SetLeaseForTest(time.Second, 100*time.Millisecond)
		r.Register(jobs.Kind{Name: "test.long", Timeout: time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
			n := active.Add(1)
			defer active.Add(-1)
			for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
			}
			mu.Lock()
			log = append(log, name)
			mu.Unlock()
			select {
			case <-stop:
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(300 * time.Millisecond):
				if name == "a" {
					<-stop // A hangs until it "dies"
				}
			}
			return nil
		}})
		return r
	}
	a := mk("a", stopA)
	go a.Run(ctx)
	if _, err := a.Enqueue(ctx, "test.long", "x", nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a to start", 5*time.Second, func() bool { mu.Lock(); defer mu.Unlock(); return len(log) == 1 })
	b := mk("b", nil)
	go b.Run(ctx)
	time.Sleep(1500 * time.Millisecond) // a is alive and renewing: b must not take it
	mu.Lock()
	if len(log) != 1 {
		t.Fatalf("taken over while its instance lived: %v", log)
	}
	mu.Unlock()
	killed := time.Now()
	a.KillForTest()
	close(stopA)
	waitFor(t, "b to take over", 10*time.Second, func() bool { mu.Lock(); defer mu.Unlock(); return len(log) == 2 })
	took := time.Since(killed)
	if took > 3*time.Second {
		t.Fatalf("taken over %v after the kill", took)
	}
	if most.Load() > 1 {
		t.Fatalf("ran on %d instances at once", most.Load())
	}
	t.Logf("a killed instance's job was taken over %v after the kill", took.Round(10*time.Millisecond))
}

// A graceful stop (a deploy's SIGTERM) releases a running job at once
// after the grace: another instance runs it straight away, with its
// attempt not counted.
func TestGracefulStopReleases(t *testing.T) {
	pool := testenv.Postgres(t)
	bctx, bcancel := context.WithCancel(context.Background())
	defer bcancel()
	actx, acancel := context.WithCancel(context.Background())
	var ran atomic.Int32
	var bRan atomic.Int32
	mk := func(who *atomic.Int32) *jobs.Runner {
		r := jobs.New(pool, slog.Default(), 2)
		r.SetLeaseForTest(time.Minute, 200*time.Millisecond)
		r.Register(jobs.Kind{Name: "test.convert", Timeout: 6 * time.Hour, MaxAttempts: 1, Handler: func(ctx context.Context, _ json.RawMessage) error {
			ran.Add(1)
			who.Add(1)
			if who == &bRan {
				return nil
			}
			<-ctx.Done()
			return ctx.Err()
		}})
		return r
	}
	var aRan atomic.Int32
	a := mk(&aRan)
	done := make(chan struct{})
	go func() { _ = a.Run(actx); close(done) }()
	if _, err := a.Enqueue(actx, "test.convert", "", nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a to start", 5*time.Second, func() bool { return aRan.Load() == 1 })
	b := mk(&bRan)
	go b.Run(bctx)
	time.Sleep(200 * time.Millisecond)
	stopped := time.Now()
	acancel()
	<-done
	waitFor(t, "b to run it", 5*time.Second, func() bool { return bRan.Load() == 1 })
	if d := time.Since(stopped); d > 2*time.Second {
		t.Fatalf("picked up %v after the stop", d)
	}
	// b's handler has returned, but the runner records the job as done
	// only after that: wait for the row to leave "running" (read at once,
	// it was still running in 1 of 5 runs at load 65).
	var state string
	var attempts int
	waitFor(t, "the job to finish", 5*time.Second, func() bool {
		if err := pool.QueryRow(context.Background(), "SELECT state, attempts FROM jobs WHERE kind = 'test.convert'").Scan(&state, &attempts); err != nil {
			t.Fatal(err)
		}
		return state != "running"
	})
	// MaxAttempts 1: had the stop counted, b's run would have been its
	// second attempt and failed for good.
	if state != "done" || attempts != 1 {
		t.Fatalf("state %s, attempts %d", state, attempts)
	}
}

// A deploy of a split Hearth (HEARTH_ROLE=jobs) replaces the jobs
// process while a backlog runs: the new one starts while the old one is
// still finishing (the worst case; compose stops the old first), then
// the old one is stopped. Every job finishes exactly once, none is lost,
// and the lane's width holds across both processes the whole time.
func TestRollingRestartLosesAndRepeatsNothing(t *testing.T) {
	pool := testenv.Postgres(t)
	const n, width = 200, 3
	var mu sync.Mutex
	finished := map[string]int{}
	var active, most atomic.Int32
	mk := func() *jobs.Runner {
		r := jobs.New(pool, slog.Default(), 2)
		r.SetLeaseForTest(2*time.Second, 300*time.Millisecond)
		r.AddLane(jobs.Lane{Name: "backfill", Width: width})
		r.Register(jobs.Kind{Name: "test.embed", Lane: "backfill", Handler: func(ctx context.Context, raw json.RawMessage) error {
			n := active.Add(1)
			defer active.Add(-1)
			for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
			}
			var p struct{ Key string }
			_ = json.Unmarshal(raw, &p)
			select {
			case <-time.After(15 * time.Millisecond):
			case <-ctx.Done():
				return ctx.Err() // stopped by the deploy: released, not finished
			}
			mu.Lock()
			finished[p.Key]++
			mu.Unlock()
			return nil
		}})
		return r
	}
	oldCtx, stopOld := context.WithCancel(context.Background())
	newCtx, stopNew := context.WithCancel(context.Background())
	defer stopNew()
	old := mk()
	oldDone := make(chan struct{})
	go func() { _ = old.Run(oldCtx); close(oldDone) }()
	items := make([]jobs.Batch, n)
	for i := range items {
		k := "k" + strconv.Itoa(i)
		items[i] = jobs.Batch{Key: k, Payload: map[string]string{"Key": k}}
	}
	if err := old.EnqueueMany(oldCtx, "test.embed", jobs.PriorityBulk, items); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(finished)
	}
	waitFor(t, "the backlog to start", 10*time.Second, func() bool { return count() >= n/4 })
	go func() { _ = mk().Run(newCtx) }()
	time.Sleep(300 * time.Millisecond)
	stopOld()
	<-oldDone
	waitFor(t, "every job", 30*time.Second, func() bool { return count() == n })
	time.Sleep(300 * time.Millisecond) // anything run twice would show now
	mu.Lock()
	for k, c := range finished {
		if c != 1 {
			t.Errorf("%s finished %d times", k, c)
		}
	}
	mu.Unlock()
	if m := most.Load(); m > width {
		t.Errorf("%d ran at once in a lane %d wide", m, width)
	}
	var left int
	if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM jobs WHERE kind = 'test.embed' AND state <> 'done'").Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Errorf("%d jobs not done", left)
	}
}

// A job asked for again for a later time while it runs keeps that time
// when a deploy stops it: it does not run at once instead.
func TestStoppedJobKeepsItsNewTime(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	r := jobs.New(pool, slog.Default(), 1)
	r.SetLeaseForTest(time.Minute, 50*time.Millisecond)
	started := make(chan struct{})
	r.Register(jobs.Kind{Name: "test.remind", Handler: func(ctx context.Context, _ json.RawMessage) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}})
	if _, err := r.Enqueue(ctx, "test.remind", "one", nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = r.Run(ctx); close(done) }()
	<-started
	at := time.Now().Add(time.Hour).Truncate(time.Second)
	if _, err := r.Enqueue(ctx, "test.remind", "one", nil, at); err != nil {
		t.Fatal(err)
	}
	cancel()
	<-done
	var state string
	var runAt time.Time
	if err := pool.QueryRow(context.Background(), "SELECT state, run_at FROM jobs WHERE kind = 'test.remind'").Scan(&state, &runAt); err != nil {
		t.Fatal(err)
	}
	if state != "pending" || !runAt.Equal(at) {
		t.Errorf("%s at %v, want waiting for %v", state, runAt, at)
	}
}
