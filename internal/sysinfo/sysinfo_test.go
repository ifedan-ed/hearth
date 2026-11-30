package sysinfo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"hearth/internal/auth/session"
	"hearth/internal/digest"
	"hearth/internal/jobs"
	"hearth/internal/testenv"
)

// machine is a made-up /proc and cgroup that a test moves on by hand.
type machine struct {
	t           *testing.T
	proc, group string
}

func newMachine(t *testing.T) *machine {
	m := &machine{t: t, proc: t.TempDir(), group: t.TempDir()}
	m.put(0, 0, 0, 0, 0)
	return m
}

func (m *machine) file(dir, name, body string) {
	p := filepath.Join(dir, name)
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		m.t.Fatal(err)
	}
}

// put writes the counters: the container's processor time (µs), the
// machine's busy and idle ticks, and the bytes received and sent.
func (m *machine) put(cpuMicros, busy, idle, rx, tx uint64) {
	m.file(m.proc, "meminfo", "MemTotal: 8000000 kB\nMemAvailable: 6000000 kB\nSwapTotal: 1000 kB\nSwapFree: 400 kB\n")
	m.file(m.proc, "stat", fmt.Sprintf("cpu  %d 0 0 %d 0 0 0 0 0 0\n", busy, idle))
	m.file(m.proc, "loadavg", "1.50 1.25 1.00 3/400 999\n")
	m.file(m.proc, "net/dev", fmt.Sprintf("h|\nh|\n  lo: 5 0 0 0 0 0 0 0 5 0 0 0 0 0 0 0\neth0: %d 0 0 0 0 0 0 0 %d 0 0 0 0 0 0 0\n", rx, tx))
	m.file(m.group, "memory.max", "4294967296\n")
	m.file(m.group, "memory.current", "1500000000\n")
	m.file(m.group, "memory.stat", "inactive_file 500000000\n")
	m.file(m.group, "cpu.max", "200000 100000\n")
	m.file(m.group, "cpu.stat", "usage_usec "+strconv.FormatUint(cpuMicros, 10)+"\n")
}

// clock is a time a test moves on.
type clock struct{ now time.Time }

func (c *clock) Now() time.Time       { return c.now }
func (c *clock) add(d time.Duration) { c.now = c.now.Add(d) }

// Two processes (web and jobs) sample themselves into Valkey; the page
// reads both back with their last hour, the machine from the freshest,
// the web process's requests summed, the jobs process's left out.
func TestSamplesAndOverview(t *testing.T) {
	pool, kv := testenv.Postgres(t), testenv.Valkey(t)
	ctx := context.Background()
	clk := &clock{now: time.Now().Truncate(time.Second)}
	webM, jobsM := newMachine(t), newMachine(t)
	var req, errs uint64
	runner := jobs.New(pool, slog.New(slog.DiscardHandler), 1)
	runner.AddLane(jobs.Lane{Name: "index", Width: 2})
	runner.Register(jobs.Kind{Name: "test.work", Lane: "index", Handler: func(context.Context, json.RawMessage) error { return nil }})
	if _, err := runner.Enqueue(ctx, "test.work", "a", nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	down := errors.New("dial tcp 127.0.0.1:1: connection refused")
	svc := []digest.Engine{
		{Name: "Office", Link: "/admin/office", Check: func(context.Context) error { return nil }},
		{Name: "LiveKit, Talk's calls", Check: func(context.Context) error { return down }},
		{Name: "Mail server", Check: func(context.Context) error { return digest.ErrNotInUse }},
	}
	storage := t.TempDir()
	web := New(Deps{Pool: pool, KV: kv, Jobs: runner, Role: "web", Release: "abc123", StorageDir: storage, Services: svc,
		Grafana: "https://grafana.example.org/d/hearth", Requests: func() (uint64, uint64) { return req, errs },
		Proc: webM.proc, Cgroup: webM.group, Now: clk.Now, Log: slog.New(slog.DiscardHandler)})
	web.host = "web1"
	jobsSvc := New(Deps{Pool: pool, KV: kv, Jobs: runner, Role: "jobs", Release: "abc123", Proc: jobsM.proc, Cgroup: jobsM.group, Now: clk.Now,
		Requests: func() (uint64, uint64) { t.Fatal("the jobs process counted requests"); return 0, 0 }, Log: slog.New(slog.DiscardHandler)})
	jobsSvc.host = "jobs1"
	ws, js := newSampler(web), newSampler(jobsSvc)
	tick := func() {
		t.Helper()
		if err := ws.tick(ctx); err != nil {
			t.Fatal(err)
		}
		if err := js.tick(ctx); err != nil {
			t.Fatal(err)
		}
	}

	// The first sample has no rates and makes no point.
	tick()
	// Ten seconds on: web used one processor of its two (half its quota),
	// the machine was busy a quarter of its ticks, 10 KB/s came in.
	clk.add(10 * time.Second)
	webM.put(10_000_000, 25, 75, 100_000, 20_000)
	req, errs = 600, 6
	tick()
	o, err := web.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Processes) != 2 || o.Processes[0].Sample.Role != "web" || o.Processes[1].Sample.Role != "jobs" {
		t.Fatalf("processes %+v", o.Processes)
	}
	w := o.Processes[0].Sample
	if w.CPU != 50 || w.Cores != 2 || w.NetIn != 10_000 || w.NetOut != 2_000 || w.Memory != 1_000_000_000 || w.MemoryLimit != 4<<30 ||
		w.Release != "abc123" || w.Goroutines == 0 || w.GoMemory == 0 || !w.Serves || w.Host != "web1" {
		t.Fatalf("web's sample %+v", w)
	}
	if o.Processes[1].Sample.Serves || o.Processes[1].Sample.CPU != 0 {
		t.Fatalf("jobs' sample %+v", o.Processes[1].Sample)
	}
	m := o.Machine
	if m == nil || m.CPU != 25 || m.Load != [3]float64{1.5, 1.25, 1} || m.MemoryTotal != 8_000_000<<10 || m.Memory != 2_000_000<<10 || m.Swap != 600<<10 {
		t.Fatalf("machine %+v", m)
	}
	if o.Disk == nil || o.Disk.Total == 0 || o.Disk.Used+o.Disk.Free != o.Disk.Total {
		t.Fatalf("disk %+v", o.Disk)
	}
	if len(o.Processes[0].History) != 0 || o.Requests != 0 {
		t.Fatalf("a point before a minute passed: %+v", o.Processes[0].History)
	}
	if o.Grafana != "https://grafana.example.org/d/hearth" {
		t.Fatalf("grafana %q", o.Grafana)
	}
	var lane *jobs.LaneState
	for i := range o.Lanes {
		if o.Lanes[i].Name == "index" {
			lane = &o.Lanes[i]
		}
	}
	if lane == nil || lane.Waiting != 1 {
		t.Fatalf("lanes %+v", o.Lanes)
	}
	want := []Check{{Name: "Office", Link: "/admin/office", State: "ok"}, {Name: "LiveKit, Talk's calls", State: "down", Error: down.Error()}, {Name: "Mail server", State: "off"}}
	if fmt.Sprint(o.Services) != fmt.Sprint(want) {
		t.Fatalf("services %+v", o.Services)
	}
	if o.Database.Size == 0 || o.Database.Connections == 0 || o.Database.MaxConnections == 0 {
		t.Fatalf("database %+v", o.Database)
	}

	// Within overviewEvery the page is the same read.
	if again, _ := web.Overview(ctx); again != o {
		t.Fatal("read again within the cache's time")
	}

	// A minute after the first sample: a point each, with the minute's
	// average and counts.
	clk.add(50 * time.Second)
	webM.put(30_000_000, 100, 200, 600_000, 60_000)
	req, errs = 1800, 9
	tick()
	o, err = web.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h := o.Processes[0].History
	if len(h) != 1 || h[0].Requests != 1800 || h[0].Errors != 9 || h[0].NetIn != 10_000 || h[0].Load != 1.5 || h[0].Memory != 1_000_000_000 {
		t.Fatalf("web's point %+v", h)
	}
	if h[0].CPU != 25 { // 30 s of processor time in a minute, of two processors
		t.Fatalf("the minute's processors %v", h[0].CPU)
	}
	if o.Requests != 1800 || o.Errors != 9 || len(o.Processes[1].History) != 1 {
		t.Fatalf("the hour: %d requests, %d errors, jobs %+v", o.Requests, o.Errors, o.Processes[1].History)
	}

	// The hour keeps sixty points; a process that stops sampling leaves
	// the page within sampleTTL.
	for i := 0; i < 70; i++ {
		clk.add(time.Minute)
		if err := ws.tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	clk.add(overviewEvery)
	o, err = web.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Processes) != 1 || len(o.Processes[0].History) != historyLen {
		t.Fatalf("%d processes, %d points", len(o.Processes), len(o.Processes[0].History))
	}
}

// Active people come from the sessions' set: now, a day, a week; older
// entries are dropped as the page reads.
func TestPeopleAndTotals(t *testing.T) {
	pool, kv := testenv.Postgres(t), testenv.Valkey(t)
	ctx := context.Background()
	now := time.Now()
	for uid, ago := range map[string]time.Duration{"1": time.Minute, "2": 3 * time.Hour, "3": 3 * 24 * time.Hour, "4": 9 * 24 * time.Hour} {
		if err := kv.Do(ctx, kv.B().Zadd().Key(session.ActiveKey).ScoreMember().ScoreMember(float64(now.Add(-ago).Unix()), uid).Build()).Error(); err != nil {
			t.Fatal(err)
		}
	}
	var uid int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle)
		VALUES ('ada', 'x', decode(md5(random()::text) || md5(random()::text), 'hex')) RETURNING id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	key := "home:" + strconv.FormatInt(uid, 10)
	if _, err := pool.Exec(ctx, `INSERT INTO fs_entries (storage_key, path, name, is_dir, size, mtime, etag) VALUES
		($1, '', '', true, 300, now(), 'r'), ($1, 'a.txt', 'a.txt', false, 100, now(), 'a'), ($1, 'b', 'b', true, 200, now(), 'b'),
		($1, 'b/c.txt', 'c.txt', false, 200, now(), 'c')`, key); err != nil {
		t.Fatal(err)
	}
	s := New(Deps{Pool: pool, KV: kv, Jobs: jobs.New(pool, slog.New(slog.DiscardHandler), 1), Role: "web", Log: slog.New(slog.DiscardHandler)})
	o, err := s.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if o.People != (People{Now: 1, Day: 2, Week: 3}) {
		t.Fatalf("people %+v", o.People)
	}
	if n, _ := kv.Do(ctx, kv.B().Zcard().Key(session.ActiveKey).Build()).AsInt64(); n != 3 {
		t.Fatalf("%d entries kept; the one of nine days ago is dropped", n)
	}
	if o.Totals != (Totals{Accounts: 1, Files: 2, StorageBytes: 300}) {
		t.Fatalf("totals %+v", o.Totals)
	}
	if len(o.Processes) != 0 || o.Machine != nil || o.Disk != nil {
		t.Fatalf("nothing sampled, no store: %+v", o)
	}
}
