// Package sysinfo is Administration, System: how the server and Hearth
// are doing now and over the last hour, on one page for admins (what
// Nextcloud's serverinfo app shows, done Hearth's way).
//
// Web and jobs run as separate processes (docs/decisions.md, "Web and
// jobs apart"), so neither can read the other's memory. Each process
// samples itself every 10 s (Sampler: its cgroup, /proc, its Go runtime
// and its own request counters: internal/procfs, observe.RequestTotals)
// and keeps the sample in Valkey for 30 s, with one point a minute for
// the last hour; the page reads them back from there (Overview). That
// costs each process a few small file reads and one Valkey round trip
// every 10 s, and nothing on any request's path. Everything else on the
// page (the database, Valkey, the lanes, the services, the people) is
// read when the page asks, and cached a few seconds, so a page left
// open by several admins costs the same as by one.
//
// No shell command is run and no outside monitoring is queried: the
// Grafana dashboard (GRAFANA_DASHBOARD_URL) is linked for anything
// longer than an hour.
package sysinfo

import (
	"context"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/digest"
	"hearth/internal/jobs"
	"hearth/internal/kv"
	"hearth/internal/procfs"
)

// Valkey keys (kv.Prefix first). procsKey is a sorted set of the
// processes ("<role>:<host>") by their last sample's time; each has its
// latest sample (EX 30 s) and its last hour of points.
const (
	procsKey   = kv.Prefix + "sys:procs"
	sampleKey  = kv.Prefix + "sys:proc:"
	historyKey = kv.Prefix + "sys:hist:"
)

// Timing.
const (
	// SampleEvery is how often each process samples itself; the page
	// refreshes at the same pace.
	SampleEvery = 10 * time.Second
	// sampleTTL is how long a sample is kept: a process that stopped
	// leaves the page within it.
	sampleTTL = 30 * time.Second
	// pointEvery is the history's step and historyLen its length: one
	// point a minute for an hour.
	pointEvery = time.Minute
	historyLen = 60
	// overviewEvery bounds how often the page's figures are read again;
	// totalsEvery the totals (accounts, files), whose count reads every
	// file's entry; probeEvery the services' reachability (each probe is
	// a connection to the service).
	overviewEvery = 5 * time.Second
	totalsEvery   = time.Minute
	probeEvery    = 30 * time.Second
	// probeTimeout bounds each service's probe.
	probeTimeout = 4 * time.Second
	// slowMillis is what counts as a slow statement: the mean time over
	// which Postgres logs one too (deploy/postgres/postgresql.conf,
	// log_min_duration_statement).
	slowMillis = 250
	// activeNow is the span of "active now".
	activeNow = 5 * time.Minute
)

// Deps is what the page is read from.
type Deps struct {
	Pool *pgxpool.Pool
	KV   valkey.Client
	// Jobs gives the lanes' counts (Postgres; any process can read them).
	Jobs *jobs.Runner
	// Role is this process's HEARTH_ROLE (web, jobs or all).
	Role string
	// Release is the commit this build came from (observe.Release).
	Release string
	// Requests is this process's requests answered and 5xx answers so
	// far (observe.RequestTotals; passed in, since observe reaches the
	// API and the API reaches this package).
	Requests func() (all, errors uint64)
	// StorageDir is the local file store, whose disk is shown; "" for S3.
	StorageDir string
	// Services are the services Hearth relies on, each probed for the
	// page (the weekly summary's engines, LiveKit and the mail server).
	Services []digest.Engine
	// Grafana is the dashboard's address (GRAFANA_DASHBOARD_URL; "": no
	// link).
	Grafana string
	Log     *slog.Logger
	// Proc and Cgroup are where /proc and this process's cgroup are
	// (tests point them at made-up files); Now is the clock.
	Proc, Cgroup string
	Now          func() time.Time
}

// Service samples this process and reads the page.
type Service struct {
	d       Deps
	host    string
	started time.Time

	// The page's caches (one each, shared by every admin's request; a
	// web process's memory, bounded by their times).
	mu       sync.Mutex
	overview *Overview
	readAt   time.Time
	totals   Totals
	totalsAt time.Time
	probes   []Check
	probedAt time.Time
}

// New makes the service; Run starts this process's sampling.
func New(d Deps) *Service {
	if d.Proc == "" {
		d.Proc = procfs.Proc
	}
	if d.Cgroup == "" {
		d.Cgroup = procfs.Cgroup
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	host, _ := os.Hostname()
	if host == "" {
		host = "hearth"
	}
	return &Service{d: d, host: host, started: d.Now()}
}

// Grafana is the dashboard's address, or "".
func (s *Service) Grafana() string { return s.d.Grafana }

// id names this process among the others: its role and its host (a
// container's host name is its id).
func (s *Service) id() string { return s.d.Role + ":" + s.host }

// Run samples this process every SampleEvery until ctx ends. A sample
// that cannot be written is logged once in a while and the next one
// tries again: the page then shows the process as gone, which is the
// truth as far as it can tell.
func (s *Service) Run(ctx context.Context) {
	sm := newSampler(s)
	t := time.NewTicker(SampleEvery)
	defer t.Stop()
	var lastWarn time.Time
	for {
		if err := sm.tick(ctx); err != nil && ctx.Err() == nil && time.Since(lastWarn) > 10*time.Minute {
			lastWarn = time.Now()
			s.d.Log.Warn("sysinfo: this process's sample was not kept", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
