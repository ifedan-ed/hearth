package jobs_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/jobs"
	"hearth/internal/testenv"
)

// fakeLoad is a machine whose business a test sets.
type fakeLoad struct{ busy atomic.Bool }

func (f *fakeLoad) Busy() (bool, string) {
	if f.busy.Load() {
		return true, "memory 91 %"
	}
	return false, ""
}

// gauge counts how many handlers run at once, and the most ever.
type gauge struct {
	now, most atomic.Int32
}

func (g *gauge) enter() {
	n := g.now.Add(1)
	for {
		m := g.most.Load()
		if n <= m || g.most.CompareAndSwap(m, n) {
			return
		}
	}
}
func (g *gauge) leave() { g.now.Add(-1) }

func waitFor(t *testing.T, what string, d time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A lane's width holds across instances: three runners, width 2, never
// more than two at once.
func TestLaneWidthAcrossInstances(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var g gauge
	var done atomic.Int32
	var runners []*jobs.Runner
	for i := 0; i < 3; i++ {
		r := jobs.New(pool, slog.Default(), 4)
		r.AddLane(jobs.Lane{Name: "imaging", Width: 2})
		r.Register(jobs.Kind{Name: "test.decode", Lane: "imaging", Forget: true, Handler: func(context.Context, json.RawMessage) error {
			g.enter()
			defer g.leave()
			time.Sleep(40 * time.Millisecond)
			done.Add(1)
			return nil
		}})
		runners = append(runners, r)
		go r.Run(ctx)
	}
	items := make([]jobs.Batch, 30)
	for i := range items {
		items[i] = jobs.Batch{Key: strconv.Itoa(i)}
	}
	if err := runners[0].EnqueueMany(ctx, "test.decode", jobs.PriorityNormal, items); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "30 jobs", 20*time.Second, func() bool { return done.Load() == 30 })
	if m := g.most.Load(); m > 2 {
		t.Fatalf("%d ran at once in a lane of width 2", m)
	}
	// Forget: nothing left behind.
	var left int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM jobs WHERE kind = 'test.decode'").Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("%d finished rows kept", left)
	}
}

// Inside a lane the highest priority runs first; the same key enqueued
// again keeps the higher priority.
func TestLanePriority(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var order []string
	r := jobs.New(pool, slog.Default(), 2)
	r.AddLane(jobs.Lane{Name: "meta", Width: 1})
	r.Register(jobs.Kind{Name: "test.meta", Lane: "meta", Handler: func(_ context.Context, p json.RawMessage) error {
		var v struct{ K string }
		_ = json.Unmarshal(p, &v)
		mu.Lock()
		order = append(order, v.K)
		mu.Unlock()
		return nil
	}})
	for i, pr := range []int{jobs.PriorityBulk, jobs.PriorityNormal, jobs.PriorityInteractive, jobs.PriorityBulk} {
		k := strconv.Itoa(i)
		if _, err := r.EnqueueAt(ctx, "test.meta", k, map[string]string{"K": k}, time.Now(), pr); err != nil {
			t.Fatal(err)
		}
	}
	// "3" raised to interactive by a second enqueue; "2" stays.
	if _, err := r.EnqueueAt(ctx, "test.meta", "3", map[string]string{"K": "3"}, time.Now(), jobs.PriorityInteractive); err != nil {
		t.Fatal(err)
	}
	if _, err := r.EnqueueAt(ctx, "test.meta", "2", map[string]string{"K": "2"}, time.Now(), jobs.PriorityBulk); err != nil {
		t.Fatal(err)
	}
	go r.Run(ctx)
	waitFor(t, "four jobs", 10*time.Second, func() bool { mu.Lock(); defer mu.Unlock(); return len(order) == 4 })
	want := []string{"2", "3", "1", "0"}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("ran in order %v, want %v", order, want)
		}
	}
}

// A job that gives its place back (Yield) goes behind the jobs waiting at
// its new priority, keeps its key and payload, and does not use up its
// one attempt; LaneWaiting counts what is due behind a running job.
func TestLaneYield(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var order []string
	var waiting []int64
	turns := 0
	r := jobs.New(pool, slog.Default(), 2)
	r.AddLane(jobs.Lane{Name: "long", Width: 1})
	r.Register(jobs.Kind{Name: "test.long", Lane: "long", MaxAttempts: 1, Forget: true, Handler: func(ctx context.Context, p json.RawMessage) error {
		var v struct{ K string }
		_ = json.Unmarshal(p, &v)
		mu.Lock()
		defer mu.Unlock()
		order = append(order, v.K)
		if v.K == "long" {
			turns++
			n, err := r.LaneWaiting(ctx, "long")
			if err != nil {
				return err
			}
			waiting = append(waiting, n)
			if turns < 3 {
				return jobs.Yield(jobs.PriorityBulk)
			}
		}
		return nil
	}})
	if _, err := r.EnqueueAt(ctx, "test.long", "long", map[string]string{"K": "long"}, time.Now(), jobs.PriorityNormal); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"a", "b"} {
		if _, err := r.EnqueueAt(ctx, "test.long", k, map[string]string{"K": k}, time.Now(), jobs.PriorityBulk); err != nil {
			t.Fatal(err)
		}
	}
	go r.Run(ctx)
	waitFor(t, "five turns", 10*time.Second, func() bool { mu.Lock(); defer mu.Unlock(); return len(order) == 5 })
	// It yields behind a and b (due earlier), then has nobody behind it.
	want := []string{"long", "a", "b", "long", "long"}
	if !slices.Equal(order, want) {
		t.Fatalf("ran in order %v, want %v", order, want)
	}
	if !slices.Equal(waiting, []int64{2, 0, 0}) {
		t.Fatalf("waiting behind the long job: %v, want [2 0 0]", waiting)
	}
	// Done and forgotten: no row left, none failed.
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = 'test.long'`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("rows left: %d %v", left, err)
	}
}

// Under load the backlog waits while what a person is waiting for runs;
// when the load lifts the backlog runs.
func TestLanePausesBacklogUnderLoad(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	load := &fakeLoad{}
	load.busy.Store(true)
	var bulk, urgent atomic.Int32
	r := jobs.New(pool, slog.Default(), 2)
	r.SetLoad(load)
	r.AddLane(jobs.Lane{Name: "imaging", Width: 2})
	r.Register(jobs.Kind{Name: "test.thumb", Lane: "imaging", Handler: func(_ context.Context, p json.RawMessage) error {
		var v struct{ Urgent bool }
		_ = json.Unmarshal(p, &v)
		if v.Urgent {
			urgent.Add(1)
		} else {
			bulk.Add(1)
		}
		return nil
	}})
	go r.Run(ctx)
	for i := 0; i < 5; i++ {
		if _, err := r.EnqueueAt(ctx, "test.thumb", "b"+strconv.Itoa(i), map[string]bool{"Urgent": false}, time.Now(), jobs.PriorityBulk); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.EnqueueAt(ctx, "test.thumb", "u", map[string]bool{"Urgent": true}, time.Now(), jobs.PriorityInteractive); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the urgent job", 5*time.Second, func() bool { return urgent.Load() == 1 })
	time.Sleep(500 * time.Millisecond)
	if n := bulk.Load(); n != 0 {
		t.Fatalf("%d backlog jobs ran under load", n)
	}
	lanes, err := r.Lanes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(lanes) != 1 || lanes[0].Held == "" || lanes[0].Waiting != 5 {
		t.Fatalf("admin sees %+v", lanes)
	}
	// A web process (HEARTH_ROLE=web) knows the lane but never runs it,
	// and Admin, Jobs there sees the same reason.
	web := jobs.New(pool, slog.Default(), 2)
	web.AddLane(jobs.Lane{Name: "imaging", Width: 2})
	if wl, err := web.Lanes(ctx); err != nil || len(wl) != 1 || wl[0].Held != lanes[0].Held {
		t.Fatalf("the web process sees %+v (%v), the lane's own %q", wl, err, lanes[0].Held)
	}
	load.busy.Store(false)
	// Any wake-up (here a new job) lets the lane look again at once.
	if _, err := r.EnqueueAt(ctx, "test.thumb", "b5", map[string]bool{"Urgent": false}, time.Now(), jobs.PriorityBulk); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the backlog", 5*time.Second, func() bool { return bulk.Load() == 6 })
	// Running again: the reason is gone everywhere.
	waitFor(t, "the reason cleared", 5*time.Second, func() bool {
		wl, err := web.Lanes(ctx)
		return err == nil && len(wl) == 1 && wl[0].Held == ""
	})
}

// The backlog's rate caps how many start in a minute, across instances.
func TestLaneRate(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var ran atomic.Int32
	for i := 0; i < 2; i++ {
		r := jobs.New(pool, slog.Default(), 2)
		r.AddLane(jobs.Lane{Name: "meta", Width: 4, Rate: func(time.Time) int { return 5 }})
		r.Register(jobs.Kind{Name: "test.rated", Lane: "meta", Forget: true, Handler: func(context.Context, json.RawMessage) error {
			ran.Add(1)
			return nil
		}})
		go r.Run(ctx)
		if i == 0 {
			items := make([]jobs.Batch, 20)
			for j := range items {
				items[j] = jobs.Batch{Key: strconv.Itoa(j)}
			}
			// Started just after a minute turns, so the test's 2 s stay in
			// one minute.
			if s := time.Now().Second(); s > 55 {
				time.Sleep(time.Duration(61-s) * time.Second)
			}
			if err := r.EnqueueMany(ctx, "test.rated", jobs.PriorityBulk, items); err != nil {
				t.Fatal(err)
			}
		}
	}
	time.Sleep(2 * time.Second)
	if n := ran.Load(); n != 5 {
		t.Fatalf("%d backlog jobs started in a minute capped at 5", n)
	}
}

// Mail snooze must still fire to the second while a lane works through a
// large backlog on every instance.
func TestTimedJobsOnTimeBesideABusyLane(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	late := map[int]time.Duration{}
	var runners []*jobs.Runner
	for i := 0; i < 3; i++ {
		r := jobs.New(pool, slog.Default(), 4)
		r.AddLane(jobs.Lane{Name: "imaging", Width: 2})
		r.Register(jobs.Kind{Name: "test.slow", Lane: "imaging", Forget: true, Handler: func(context.Context, json.RawMessage) error {
			time.Sleep(50 * time.Millisecond)
			return nil
		}})
		r.Register(jobs.Kind{Name: "test.snooze", Handler: func(_ context.Context, p json.RawMessage) error {
			var v struct {
				N  int
				At time.Time
			}
			_ = json.Unmarshal(p, &v)
			mu.Lock()
			late[v.N] = time.Since(v.At)
			mu.Unlock()
			return nil
		}})
		runners = append(runners, r)
		go r.Run(ctx)
	}
	items := make([]jobs.Batch, 5000)
	for i := range items {
		items[i] = jobs.Batch{Key: strconv.Itoa(i)}
	}
	if err := runners[0].EnqueueMany(ctx, "test.slow", jobs.PriorityBulk, items); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	start := time.Now()
	for i := 0; i < 20; i++ {
		at := start.Add(time.Duration(400+i*100) * time.Millisecond)
		if _, err := runners[i%3].Enqueue(ctx, "test.snooze", "mail-"+strconv.Itoa(i), map[string]any{"N": i, "At": at}, at); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "20 snoozes", 10*time.Second, func() bool { mu.Lock(); defer mu.Unlock(); return len(late) == 20 })
	var worst time.Duration
	for n, d := range late {
		if d < 0 {
			t.Errorf("snooze %d ran %v early", n, -d)
		}
		worst = max(worst, d)
	}
	if worst > time.Second {
		t.Fatalf("a snooze ran %v late beside a busy lane", worst)
	}
	t.Logf("20 snoozes beside a 5000-job lane on 3 instances: latest %v after its time", worst)
}

func TestHoursAndDayNight(t *testing.T) {
	lagos, _ := time.LoadLocation("Africa/Lagos")
	h, err := jobs.ParseHours("22:30-06:00", lagos)
	if err != nil {
		t.Fatal(err)
	}
	at := func(s string) time.Time {
		v, _ := time.ParseInLocation("15:04", s, lagos)
		return v
	}
	for s, want := range map[string]bool{"22:29": false, "22:30": true, "23:59": true, "00:00": true, "05:59": true, "06:00": false, "12:00": false} {
		if got := h.Contains(at(s)); got != want {
			t.Errorf("%s in 22:30-06:00: %v", s, got)
		}
	}
	d := jobs.DayNight{Day: 10, Night: 100, Window: h}
	if d.At(at("23:00")) != 100 || d.At(at("13:00")) != 10 {
		t.Fatal("day and night rates")
	}
	for _, bad := range []string{"1-2", "25:00-01:00", "01:00-01:00", "01:00", "1:5-02:00"} {
		if _, err := jobs.ParseHours(bad, nil); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, none := range []string{"", "off"} {
		if h, err := jobs.ParseHours(none, nil); err != nil || h.Contains(time.Now()) {
			t.Fatalf("%q: no window contains a time (%v)", none, err)
		}
	}
}

func TestProcLoad(t *testing.T) {
	dir := t.TempDir()
	write := func(meminfo, stat string) {
		_ = os.WriteFile(filepath.Join(dir, "meminfo"), []byte(meminfo), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o600)
	}
	p := &jobs.ProcLoad{MemoryPercent: 80, CPUPercent: 90, Root: dir, Cgroup: t.TempDir()}
	write("MemTotal: 1000 kB\nMemFree: 100 kB\nMemAvailable: 300 kB\n", "cpu  100 0 100 800 0 0 0 0 0 0\ncpu0 1 1 1 1\n")
	p.Sample()
	if busy, _ := p.Busy(); busy {
		t.Fatal("70 % memory is not busy")
	}
	// 95 of the next 100 ticks busy: 95 % processors.
	write("MemTotal: 1000 kB\nMemAvailable: 300 kB\n", "cpu  150 0 145 805 0 0 0 0 0 0\n")
	p.Sample()
	if busy, why := p.Busy(); !busy || why != "processors 95 %" {
		t.Fatalf("busy %v %q", busy, why)
	}
	write("MemTotal: 1000 kB\nMemAvailable: 150 kB\n", "cpu  150 0 145 905 0 0 0 0 0 0\n")
	p.Sample()
	if busy, why := p.Busy(); !busy || why != "memory 85 %" {
		t.Fatalf("busy %v %q", busy, why)
	}
}

// A container's own memory limit holds the backlog too (a jobs container
// capped below the server's memory), its file cache not counted; with
// no limit ("max") only the server's figure counts.
func TestProcLoadCgroupLimit(t *testing.T) {
	proc, cg := t.TempDir(), t.TempDir()
	_ = os.WriteFile(filepath.Join(proc, "meminfo"), []byte("MemTotal: 1000 kB\nMemAvailable: 900 kB\n"), 0o600)
	_ = os.WriteFile(filepath.Join(proc, "stat"), []byte("cpu  1 0 1 98 0 0 0 0 0 0\n"), 0o600)
	cgroup := func(max, current string, inactive int) {
		_ = os.WriteFile(filepath.Join(cg, "memory.max"), []byte(max+"\n"), 0o600)
		_ = os.WriteFile(filepath.Join(cg, "memory.current"), []byte(current+"\n"), 0o600)
		_ = os.WriteFile(filepath.Join(cg, "memory.stat"), []byte("anon 1\ninactive_file "+strconv.Itoa(inactive)+"\nactive_file 2\n"), 0o600)
	}
	p := &jobs.ProcLoad{MemoryPercent: 80, CPUPercent: 90, Root: proc, Cgroup: cg}
	cgroup("1000", "950", 0)
	p.Sample()
	if busy, why := p.Busy(); !busy || !strings.Contains(why, "container memory 95 %") {
		t.Fatalf("95 %% of the container's limit: %v %q", busy, why)
	}
	cgroup("1000", "950", 400) // mostly cache the kernel can drop
	p.Sample()
	if busy, why := p.Busy(); busy {
		t.Fatalf("55 %% without the cache is busy: %q", why)
	}
	cgroup("max", "950", 0)
	p.Sample()
	if busy, why := p.Busy(); busy {
		t.Fatalf("no limit is busy: %q", why)
	}
}

// Pressure is the container's own: its memory against its limit, its
// processor time against its quota; without either, the server's figure.
func TestProcLoadPressure(t *testing.T) {
	proc, cg := t.TempDir(), t.TempDir()
	_ = os.WriteFile(filepath.Join(proc, "meminfo"), []byte("MemTotal: 1000 kB\nMemAvailable: 300 kB\n"), 0o600)
	_ = os.WriteFile(filepath.Join(proc, "stat"), []byte("cpu  10 0 10 80 0 0 0 0 0 0\n"), 0o600)
	p := &jobs.ProcLoad{MemoryPercent: 80, CPUPercent: 90, Root: proc, Cgroup: cg}
	p.Sample()
	if mem, cpu := p.Pressure(); mem != 70 || cpu != 0 {
		t.Fatalf("no container: %v %v", mem, cpu)
	}
	_ = os.WriteFile(filepath.Join(cg, "memory.max"), []byte("1000\n"), 0o600)
	_ = os.WriteFile(filepath.Join(cg, "memory.current"), []byte("200\n"), 0o600)
	_ = os.WriteFile(filepath.Join(cg, "cpu.max"), []byte("400000 100000\n"), 0o600) // four processors
	_ = os.WriteFile(filepath.Join(cg, "cpu.stat"), []byte("usage_usec 1000\n"), 0o600)
	p.Sample()
	start := time.Now()
	time.Sleep(100 * time.Millisecond)
	// Two processors' worth over the interval: half the quota.
	used := 2 * time.Since(start).Microseconds()
	_ = os.WriteFile(filepath.Join(cg, "cpu.stat"), []byte("usage_usec "+strconv.FormatInt(1000+used, 10)+"\n"), 0o600)
	p.Sample()
	mem, cpu := p.Pressure()
	if mem != 20 || cpu < 40 || cpu > 52 {
		t.Fatalf("the container's own: memory %v, processors %v", mem, cpu)
	}
}

// A job waiting to be tried again goes now when a person's change asks for
// it, and keeps its time when a sweep does.
func TestEnqueueManyHurriesARetry(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	r := jobs.New(pool, slog.Default(), 1)
	r.AddLane(jobs.Lane{Name: "meta", Width: 1})
	r.Register(jobs.Kind{Name: "test.meta", Lane: "meta", Handler: func(context.Context, json.RawMessage) error { return nil }})
	item := []jobs.Batch{{Key: "1"}}
	if err := r.EnqueueMany(ctx, "test.meta", jobs.PriorityNormal, item); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE jobs SET run_at = now() + interval '1 hour', attempts = 11`); err != nil {
		t.Fatal(err)
	}
	waits := func() (later bool) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT run_at > now() + interval '30 minutes' FROM jobs`).Scan(&later); err != nil {
			t.Fatal(err)
		}
		return later
	}
	if err := r.EnqueueMany(ctx, "test.meta", jobs.PriorityBulk, item); err != nil || !waits() {
		t.Errorf("a sweep: %v, or it was hurried", err)
	}
	if err := r.EnqueueMany(ctx, "test.meta", jobs.PriorityNormal, item); err != nil || waits() {
		t.Errorf("a person's change: %v, or it still waits", err)
	}
}
