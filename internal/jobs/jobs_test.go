package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/testenv"
)

// Three runners on one database stand for three instances.
func TestOnTimeOnceAcrossInstances(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	ranAt := map[int]time.Time{}
	count := map[int]int{}
	handler := func(_ context.Context, p json.RawMessage) error {
		var n struct{ N int }
		_ = json.Unmarshal(p, &n)
		mu.Lock()
		ranAt[n.N] = time.Now()
		count[n.N]++
		mu.Unlock()
		return nil
	}
	var runners []*jobs.Runner
	for i := 0; i < 3; i++ {
		r := jobs.New(pool, slog.Default(), 4)
		r.Register(jobs.Kind{Name: "test.tick", Handler: handler})
		runners = append(runners, r)
		go r.Run(ctx)
	}
	time.Sleep(300 * time.Millisecond) // the runners are listening
	due := map[int]time.Time{}
	start := time.Now()
	for i := 0; i < 30; i++ {
		at := start.Add(time.Duration(500+i*50) * time.Millisecond)
		due[i] = at
		if _, err := runners[i%3].Enqueue(ctx, "test.tick", "", map[string]int{"N": i}, at); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		mu.Lock()
		n := len(ranAt)
		mu.Unlock()
		if n == 30 || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ranAt) != 30 {
		t.Fatalf("%d of 30 jobs ran", len(ranAt))
	}
	var worst time.Duration
	for i, at := range ranAt {
		if count[i] != 1 {
			t.Errorf("job %d ran %d times", i, count[i])
		}
		late := at.Sub(due[i])
		if late < 0 {
			t.Errorf("job %d ran %v early", i, -late)
		}
		worst = max(worst, late)
	}
	if worst > 1500*time.Millisecond {
		t.Errorf("a job ran %v late", worst)
	}
	t.Logf("30 jobs on 3 instances, each once, latest %v after its time", worst)
}

// An error worth one try fails its job at that try, whatever the kind
// allows, and is the error its OnFail hears.
func TestAtMost(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boom := errors.New("the page cannot be read")
	heard := make(chan error, 1)
	var tries atomic.Int32
	r := jobs.New(pool, slog.Default(), 1)
	r.Register(jobs.Kind{Name: "test.once", MaxAttempts: jobs.MailAttempts,
		Handler: func(context.Context, json.RawMessage) error { tries.Add(1); return jobs.AtMost(1, boom) },
		OnFail:  func(_ context.Context, _ json.RawMessage, err error) { heard <- err }})
	go r.Run(ctx)
	if _, err := r.Enqueue(ctx, "test.once", "", nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-heard:
		if !errors.Is(err, boom) || err.Error() != boom.Error() || tries.Load() != 1 {
			t.Errorf("%v after %d tries", err, tries.Load())
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("not failed after %d tries", tries.Load())
	}
}

func TestRetriesThenFails(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var tries atomic.Int32
	r := jobs.New(pool, slog.Default(), 2)
	r.Register(jobs.Kind{Name: "test.flaky", MaxAttempts: 2, Handler: func(context.Context, json.RawMessage) error {
		tries.Add(1)
		return errors.New("boom")
	}})
	r.Register(jobs.Kind{Name: "test.panics", Handler: func(context.Context, json.RawMessage) error { panic("no") }})
	r.Register(jobs.Kind{Name: "test.permanent", Handler: func(context.Context, json.RawMessage) error {
		return jobs.Permanent(errors.New("cannot ever work"))
	}})
	go r.Run(ctx)
	for _, k := range []string{"test.flaky", "test.panics", "test.permanent"} {
		if _, err := r.Enqueue(ctx, k, "", nil, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	// flaky: first try now, the retry after the 5-7 s backoff, then failed.
	deadline := time.Now().Add(15 * time.Second)
	for {
		all, err := r.List(ctx, "", "", 0, 50)
		if err != nil {
			t.Fatal(err)
		}
		counts := all.Counts
		if counts["failed"] == 2 && tries.Load() == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("counts %v, tries %d", counts, tries.Load())
		}
		time.Sleep(200 * time.Millisecond)
	}
	failed, _ := r.List(ctx, "failed", "", 0, 10)
	list, counts := failed.Jobs, failed.Counts
	if counts["failed"] != 2 && counts["failed"] != 3 {
		t.Fatalf("counts %v", counts)
	}
	for _, j := range list {
		if j.LastError == "" {
			t.Errorf("job %s failed without saying why", j.Kind)
		}
	}
	// Found by a word of the kind or the error, a page at a time.
	if l, err := r.List(ctx, "", "EVER work", 0, 10); err != nil || l.Total != 1 || len(l.Jobs) != 1 || l.Jobs[0].Kind != "test.permanent" {
		t.Fatalf("by its error: %+v %v", l, err)
	}
	if l, err := r.List(ctx, "", "test.", 2, 2); err != nil || l.Total != 3 || len(l.Jobs) != 1 {
		t.Fatalf("second page: %+v %v", l, err)
	}
	if _, err := r.Enqueue(ctx, "test.unknown", "", nil, time.Now()); err == nil {
		t.Fatal("unknown kind accepted")
	}
}

func TestKeyedAndRecurring(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var ran atomic.Int32
	r := jobs.New(pool, slog.Default(), 2)
	r.Register(jobs.Kind{Name: "test.snooze", Handler: func(context.Context, json.RawMessage) error { ran.Add(1); return nil }})
	r.Register(jobs.Kind{Name: "test.every", Every: time.Second, Handler: func(context.Context, json.RawMessage) error { ran.Add(100); return nil }})
	// Snoozing the same mail again moves its job rather than adding one.
	for i := 0; i < 3; i++ {
		if _, err := r.Enqueue(ctx, "test.snooze", "mail-7", nil, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if l, _ := r.List(ctx, "pending", "", 0, 10); l.Counts["pending"] != 1 {
		t.Fatalf("keyed job duplicated: %v", l.Counts)
	}
	_, _ = r.Enqueue(ctx, "test.snooze", "mail-7", nil, time.Now())
	go r.Run(ctx)
	time.Sleep(3500 * time.Millisecond)
	got := ran.Load()
	if got%100 != 1 || got/100 < 2 {
		t.Fatalf("snooze ran %d times, recurring %d times", got%100, got/100)
	}
}

// A worker can finish only the message it claimed. Coalesce changes on
// each side of the claim, even while the worker still has the first one.
func TestEnqueueReplaceWaitingOnly(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := t.Context()
	q := store.New(pool)
	r := jobs.New(pool, slog.Default(), 1)
	const kind, key = "test.cancel", "meeting-7"
	r.Register(jobs.Kind{Name: kind, ReplaceWaitingOnly: true})
	enqueue := func(message string, at time.Time) int64 {
		t.Helper()
		id, err := r.Enqueue(ctx, kind, key, message, at)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	claim := func(id int64, payload string) {
		t.Helper()
		rows, err := q.ClaimJobs(ctx, store.ClaimJobsParams{Worker: "worker", LeaseSeconds: 60, Lim: 2})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || rows[0].ID != id || string(rows[0].Payload) != payload ||
			rows[0].Key == nil || *rows[0].Key != key {
			t.Fatalf("want one job %d with key %q and payload %s, claimed %+v", id, key, payload, rows)
		}
	}
	later, due := time.Now().Add(time.Hour), time.Now().Add(-time.Minute)
	first := enqueue("A", later)
	if id := enqueue("B", due); id != first {
		t.Fatalf("replacing waiting job %d created job %d", first, id)
	}
	claim(first, `"B"`)
	next := enqueue("C", later)
	if next == first {
		t.Fatalf("replaced running job %d", first)
	}
	if id := enqueue("D", due); id != next {
		t.Fatalf("replacing the waiting successor %d created job %d", next, id)
	}
	var payload string
	if err := pool.QueryRow(ctx, `SELECT payload::text FROM jobs WHERE id = $1 AND state = 'running'`, first).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if payload != `"B"` {
		t.Fatalf("running job now carries %s", payload)
	}
	if n, err := q.FinishJob(ctx, store.FinishJobParams{ID: first, LockedBy: "worker", RunAt: due}); err != nil || n != 1 {
		t.Fatalf("finishing the first: %d rows, %v", n, err)
	}
	claim(next, `"D"`)
}

// A waiting keyed job is taken back by its exact key with what it
// carried, once; a key that only starts the same takes nothing.
func TestTakeWaiting(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	r := jobs.New(pool, slog.Default(), 2)
	r.Register(jobs.Kind{Name: "test.later", Handler: func(context.Context, json.RawMessage) error { return nil }})
	if _, err := r.Enqueue(ctx, "test.later", "decline:7:uid-1", map[string]string{"data": "copy"}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := r.TakeWaiting(ctx, "test.later", "decline:7:uid"); err != nil || ok {
		t.Fatalf("a key's prefix took the job: %v %v", ok, err)
	}
	p, ok, err := r.TakeWaiting(ctx, "test.later", "decline:7:uid-1")
	if err != nil || !ok || string(p) != `{"data": "copy"}` && string(p) != `{"data":"copy"}` {
		t.Fatalf("taken: %s %v %v", p, ok, err)
	}
	if _, ok, err := r.TakeWaiting(ctx, "test.later", "decline:7:uid-1"); err != nil || ok {
		t.Fatalf("taken twice: %v %v", ok, err)
	}
	if l, _ := r.List(ctx, "pending", "", 0, 10); l.Counts["pending"] != 0 {
		t.Fatalf("left waiting: %v", l.Counts)
	}
}

// A job asked for again while it runs (a series' next reminder, planned by
// the reminder itself; a change that arrives while the last one is worked
// on) runs again at the time asked, once: never forgotten with the run that
// was under way, and never beside it.
func TestEnqueuedWhileRunning(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, k := range []struct {
		name   string
		forget bool
		fails  bool
	}{{"test.again", false, false}, {"test.again_forget", true, false}, {"test.again_fails", false, true}} {
		var ran, beside atomic.Int32
		var second atomic.Int64
		r := jobs.New(pool, slog.Default(), 4)
		at := time.Now().Add(1500 * time.Millisecond)
		r.Register(jobs.Kind{Name: k.name, Forget: k.forget, Handler: func(ctx context.Context, raw json.RawMessage) error {
			if beside.Add(1) > 1 {
				t.Errorf("%s: two at once", k.name)
			}
			defer beside.Add(-1)
			if ran.Add(1) > 1 {
				second.Store(time.Now().UnixNano())
				if string(raw) != `"next"` {
					t.Errorf("%s: the second run carries %s", k.name, raw)
				}
				return nil
			}
			if _, err := r.Enqueue(ctx, k.name, "one", "next", at); err != nil {
				t.Error(err)
			}
			if k.fails {
				return jobs.Permanent(errors.New("boom"))
			}
			return nil
		}})
		if _, err := r.Enqueue(ctx, k.name, "one", "first", time.Now()); err != nil {
			t.Fatal(err)
		}
		runCtx, stop := context.WithCancel(ctx)
		go r.Run(runCtx)
		time.Sleep(3500 * time.Millisecond)
		stop()
		if n := ran.Load(); n != 2 {
			t.Errorf("%s: ran %d times, want 2", k.name, n)
		} else if late := time.Unix(0, second.Load()).Sub(at); late < -10*time.Millisecond {
			t.Errorf("%s: ran again %v before its time", k.name, -late)
		}
	}
}

// A job's error is recorded whatever it holds: a server's answer in
// another encoding, a NUL, a letter cut in two at the longest kept. Postgres
// refuses such a text, and the job then ran again every minute for ever.
func TestErrorTextPostgresRefuses(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := jobs.New(pool, slog.Default(), 2)
	for kind, text := range map[string]string{
		"test.latin": "550 Bo\xeete inconnue", "test.nul": "no\x00thing", "test.cut": "x" + strings.Repeat("é", 1500),
	} {
		r.Register(jobs.Kind{Name: kind, Handler: func(context.Context, json.RawMessage) error { return jobs.Permanent(errors.New(text)) }})
		if _, err := r.Enqueue(ctx, kind, "", nil, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	go r.Run(ctx)
	waitFor(t, "all three to be recorded as failed", 10*time.Second, func() bool {
		l, err := r.List(ctx, "failed", "", 0, 10)
		return err == nil && l.Total == 3
	})
	if l, err := r.List(ctx, "failed", "550 Bote inconnue", 0, 10); err != nil || l.Total != 1 {
		t.Errorf("the words that could be kept: %+v %v", l, err)
	}
}

// Retry of a recurring job that failed runs its waiting next run now: both
// have one key, so the failed row cannot wait beside it.
func TestRetryOfARecurringJob(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	r := jobs.New(pool, slog.Default(), 1)
	var failed int64
	if err := pool.QueryRow(ctx, `INSERT INTO jobs (kind, key, run_at, max_attempts, state, finished_at)
		VALUES ('test.daily', $1, now() - interval '1 hour', 1, 'failed', now()) RETURNING id`, jobs.RecurringKey).Scan(&failed); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO jobs (kind, key, run_at, max_attempts) VALUES ('test.daily', $1, now() + interval '1 day', 1)`, jobs.RecurringKey); err != nil {
		t.Fatal(err)
	}
	if ok, err := r.Retry(ctx, failed); err != nil || !ok {
		t.Fatalf("retry: %v %v", ok, err)
	}
	var due bool
	if err := pool.QueryRow(ctx, "SELECT run_at <= now() FROM jobs WHERE kind = 'test.daily' AND state = 'pending'").Scan(&due); err != nil || !due {
		t.Fatalf("the next run does not run now: %v", err)
	}
}

// A recurring job whose waiting run is gone (removed in Administration, or
// never written) is given one again without a restart.
func TestRecurringComesBack(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := jobs.New(pool, slog.Default(), 1)
	r.SetEnsureForTest(0)
	r.Register(jobs.Kind{Name: "test.daily", Every: 24 * time.Hour, Handler: func(context.Context, json.RawMessage) error { return nil }})
	r.Register(jobs.Kind{Name: "test.other", Handler: func(context.Context, json.RawMessage) error { return nil }})
	go r.Run(ctx)
	waiting := func() bool {
		l, err := r.List(ctx, "pending", "test.daily", 0, 10)
		return err == nil && l.Total == 1
	}
	waitFor(t, "the first run to wait", 5*time.Second, waiting)
	if _, err := pool.Exec(ctx, "DELETE FROM jobs WHERE kind = 'test.daily'"); err != nil {
		t.Fatal(err)
	}
	// Any wake-up looks (at the latest the one each minute).
	if _, err := r.Enqueue(ctx, "test.other", "", nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a run to wait again", 5*time.Second, waiting)
}

// TestJobThatEndsTheServer: a job taken over from one dead server after
// another fails in the end instead of ending the next one too.
func TestJobThatEndsTheServer(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for kind, attempts := range map[string]int{"test.deadly": 5, "test.unlucky": 4} {
		if _, err := pool.Exec(ctx, `INSERT INTO jobs (kind, run_at, state, locked_by, locked_until, attempts, max_attempts)
			VALUES ($1, now(), 'running', 'dead', now() - interval '1 minute', $2, 1)`, kind, attempts); err != nil {
			t.Fatal(err)
		}
	}
	var deadly, unlucky atomic.Int32
	r := jobs.New(pool, slog.Default(), 1)
	r.Register(jobs.Kind{Name: "test.deadly", MaxAttempts: 1, Handler: func(context.Context, json.RawMessage) error { deadly.Add(1); return nil }})
	r.Register(jobs.Kind{Name: "test.unlucky", MaxAttempts: 1, Handler: func(context.Context, json.RawMessage) error { unlucky.Add(1); return nil }})
	go r.Run(ctx)
	var states string
	for end := time.Now().Add(10 * time.Second); states != "test.deadly failed, test.unlucky done"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("states: %s", states)
		}
		if err := pool.QueryRow(ctx, `SELECT string_agg(kind || ' ' || state, ', ' ORDER BY kind) FROM jobs`).Scan(&states); err != nil {
			t.Fatal(err)
		}
	}
	if deadly.Load() != 0 || unlucky.Load() != 1 {
		t.Errorf("ran %d and %d times", deadly.Load(), unlucky.Load())
	}
}
