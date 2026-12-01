package sysinfo

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"hearth/internal/auth/session"
	"hearth/internal/db/store"
	"hearth/internal/digest"
	"hearth/internal/jobs"
	"hearth/internal/procfs"

	"github.com/valkey-io/valkey-go"
)

// Overview is the whole page.
type Overview struct {
	At time.Time `json:"at"`
	// Machine is the server as the freshest process saw it; nil when no
	// process has sampled yet (a page opened in a start's first seconds).
	Machine   *Machine      `json:"machine,omitempty"`
	Processes []ProcessView `json:"processes"`
	// Disk is the file store's disk; nil on S3.
	Disk     *Disk            `json:"disk,omitempty"`
	Database Database         `json:"database"`
	Valkey   Valkey           `json:"valkey"`
	Lanes    []jobs.LaneState `json:"lanes"`
	Services []Check          `json:"services"`
	People   People           `json:"people"`
	Totals   Totals           `json:"totals"`
	// Requests and Errors are the last hour's, summed over the processes
	// that answer people.
	Requests uint64 `json:"requests"`
	Errors   uint64 `json:"errors"`
	// Grafana is the dashboard's address, "" without one.
	Grafana string `json:"grafana"`
}

// ProcessView is one process: its latest sample and its last hour.
type ProcessView struct {
	Sample  Process `json:"sample"`
	History []Point `json:"history"`
}

// Disk is a disk's size and use, in bytes.
type Disk struct {
	Total uint64 `json:"total"`
	Used  uint64 `json:"used"`
	Free  uint64 `json:"free"`
}

// Database is Postgres as Hearth uses it.
type Database struct {
	Size           int64 `json:"size"`
	Connections    int64 `json:"connections"`
	MaxConnections int64 `json:"maxConnections"`
	// Slow is how many statements take over 250 ms on average
	// (pg_stat_statements); -1 when the extension is not there.
	Slow int64 `json:"slow"`
	// IndexBytes and IndexDocs are the content index's tables.
	IndexBytes int64 `json:"indexBytes"`
	IndexDocs  int64 `json:"indexDocs"`
}

// Valkey is its memory in use and its limit (0: none).
type Valkey struct {
	Used uint64 `json:"used"`
	Max  uint64 `json:"max"`
}

// People is how many accounts used Hearth lately: in the last five
// minutes, day and week (by their sessions' last use).
type People struct {
	Now  int64 `json:"now"`
	Day  int64 `json:"day"`
	Week int64 `json:"week"`
}

// Totals is what Hearth holds (store.SysTotals).
type Totals struct {
	Accounts     int64 `json:"accounts"`
	Files        int64 `json:"files"`
	StorageBytes int64 `json:"storageBytes"`
	Shares       int64 `json:"shares"`
	Links        int64 `json:"links"`
}

// Check is one service's reachability.
type Check struct {
	Name string `json:"name"`
	// Link is the admin page where it is set up, or "".
	Link string `json:"link,omitempty"`
	// State: ok (it answered), down (it did not: Error says how), off
	// (not set up here).
	State string `json:"state" enum:"ok,down,off"`
	Error string `json:"error,omitempty"`
}

// Overview reads the page, at most every overviewEvery; requests within
// that get the same figures.
func (s *Service) Overview(ctx context.Context) (*Overview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.d.Now()
	if s.overview != nil && now.Sub(s.readAt) < overviewEvery {
		return s.overview, nil
	}
	// The services' probes run beside the rest: each is a connection
	// that may take up to probeTimeout.
	var wg sync.WaitGroup
	if s.probes == nil || now.Sub(s.probedAt) >= probeEvery {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Not the request's own end: an admin who leaves mid-read
			// must not leave "down" for everyone for probeEvery.
			s.probes, s.probedAt = probe(context.WithoutCancel(ctx), s.d.Services), now
		}()
	}
	o := &Overview{At: now, Grafana: s.d.Grafana}
	err := s.read(ctx, o, now)
	wg.Wait()
	if err != nil {
		return nil, err
	}
	o.Services = s.probes
	s.overview, s.readAt = o, now
	return o, nil
}

// read fills everything but the services.
func (s *Service) read(ctx context.Context, o *Overview, now time.Time) error {
	if err := s.readProcesses(ctx, o, now); err != nil {
		return err
	}
	if dir := s.d.StorageDir; dir != "" {
		if total, free, err := procfs.ReadDisk(dir); err == nil {
			o.Disk = &Disk{Total: total, Free: free, Used: total - min(free, total)}
		}
	}
	var err error
	if o.Database, err = s.database(ctx); err != nil {
		return err
	}
	o.Valkey = s.valkey(ctx)
	if o.Lanes, err = s.d.Jobs.Lanes(ctx); err != nil {
		return err
	}
	if o.Lanes == nil {
		o.Lanes = []jobs.LaneState{} // a list, never null, for the page
	}
	if o.People, err = s.people(ctx, now); err != nil {
		return err
	}
	if s.totalsAt.IsZero() || now.Sub(s.totalsAt) >= totalsEvery {
		t, err := store.New(s.d.Pool).SysTotals(ctx)
		if err != nil {
			return err
		}
		s.totals, s.totalsAt = Totals(t), now
	}
	o.Totals = s.totals
	return nil
}

// readProcesses reads every process sampled in the last sampleTTL, with
// its history, in two round trips.
func (s *Service) readProcesses(ctx context.Context, o *Overview, now time.Time) error {
	c := s.d.KV
	ids, err := c.Do(ctx, c.B().Zrangebyscore().Key(procsKey).
		Min(strconv.FormatInt(now.Add(-sampleTTL).Unix(), 10)).Max("+inf").Build()).AsStrSlice()
	if err != nil {
		return err
	}
	o.Processes = []ProcessView{}
	if len(ids) == 0 {
		return nil
	}
	cmds := make(valkey.Commands, 0, 2*len(ids))
	for _, id := range ids {
		cmds = append(cmds, c.B().Get().Key(sampleKey+id).Build(), c.B().Lrange().Key(historyKey+id).Start(0).Stop(-1).Build())
	}
	res := c.DoMulti(ctx, cmds...)
	for i := range ids {
		raw, err := res[2*i].ToString()
		if err != nil {
			continue // expired between the two reads: gone
		}
		var v ProcessView
		if json.Unmarshal([]byte(raw), &v.Sample) != nil {
			continue
		}
		pts, _ := res[2*i+1].AsStrSlice()
		v.History = make([]Point, 0, len(pts))
		for _, p := range pts {
			var pt Point
			if json.Unmarshal([]byte(p), &pt) == nil && now.Unix()-pt.T <= int64(historyLen*pointEvery/time.Second) {
				v.History = append(v.History, pt)
			}
		}
		if v.Sample.Serves {
			for _, pt := range v.History {
				o.Requests += pt.Requests
				o.Errors += pt.Errors
			}
		}
		o.Processes = append(o.Processes, v)
	}
	// Web before jobs, then by host: a stable order across refreshes.
	sort.Slice(o.Processes, func(i, j int) bool {
		a, b := o.Processes[i].Sample, o.Processes[j].Sample
		if a.Role != b.Role {
			return roleOrder(a.Role) < roleOrder(b.Role)
		}
		return a.Host < b.Host
	})
	var fresh *Process
	for i := range o.Processes {
		if p := &o.Processes[i].Sample; fresh == nil || p.At.After(fresh.At) {
			fresh = p
		}
	}
	if fresh != nil {
		m := fresh.Machine
		o.Machine = &m
	}
	return nil
}

func roleOrder(r string) int {
	switch r {
	case "all":
		return 0
	case "web":
		return 1
	}
	return 2
}

// database reads Postgres's own figures. They come from its catalogue
// views, which sqlc does not know (internal/db/queries/sysinfo.sql), so
// the statements are here.
func (s *Service) database(ctx context.Context) (Database, error) {
	var d Database
	err := s.d.Pool.QueryRow(ctx, `SELECT pg_database_size(current_database()),
		(SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()),
		current_setting('max_connections')::bigint,
		pg_total_relation_size('index_parts') + pg_total_relation_size('index_docs'),
		(SELECT count(*) FROM index_docs)`).Scan(&d.Size, &d.Connections, &d.MaxConnections, &d.IndexBytes, &d.IndexDocs)
	if err != nil {
		return d, err
	}
	// pg_stat_statements is loaded by the deployment's postgresql.conf;
	// a database without it (a test's) has no such figure, which is not
	// an error of the page's.
	if err := s.d.Pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_statements
		WHERE dbid = (SELECT oid FROM pg_database WHERE datname = current_database()) AND mean_exec_time > $1`, slowMillis).Scan(&d.Slow); err != nil {
		d.Slow = -1
	}
	return d, nil
}

// valkey reads INFO memory's used_memory and maxmemory; zeros when it
// cannot (the page still shows the rest).
func (s *Service) valkey(ctx context.Context) Valkey {
	c := s.d.KV
	info, err := c.Do(ctx, c.B().Info().Section("memory").Build()).ToString()
	if err != nil {
		return Valkey{}
	}
	var v Valkey
	for _, line := range strings.Split(info, "\n") {
		k, val, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		n, _ := strconv.ParseUint(val, 10, 64)
		switch k {
		case "used_memory":
			v.Used = n
		case "maxmemory":
			v.Max = n
		}
	}
	return v
}

// people counts the accounts in session.ActiveKey by their last use, and
// drops those not seen for a week (the set holds one entry per account,
// so it never grows past the accounts).
func (s *Service) people(ctx context.Context, now time.Time) (People, error) {
	c := s.d.KV
	since := func(d time.Duration) string { return strconv.FormatInt(now.Add(-d).Unix(), 10) }
	week := 7 * 24 * time.Hour
	res := c.DoMulti(ctx,
		c.B().Zremrangebyscore().Key(session.ActiveKey).Min("-inf").Max("("+since(week)).Build(),
		c.B().Zcount().Key(session.ActiveKey).Min(since(activeNow)).Max("+inf").Build(),
		c.B().Zcount().Key(session.ActiveKey).Min(since(24*time.Hour)).Max("+inf").Build(),
		c.B().Zcount().Key(session.ActiveKey).Min(since(week)).Max("+inf").Build())
	var p People
	var err error
	for i, dst := range []*int64{nil, &p.Now, &p.Day, &p.Week} {
		if dst == nil {
			err = res[i].Error()
		} else if n, e := res[i].AsInt64(); e == nil {
			*dst = n
		} else {
			err = e
		}
		if err != nil {
			return p, err
		}
	}
	return p, nil
}

// probe asks every service at once, each within probeTimeout.
func probe(ctx context.Context, services []digest.Engine) []Check {
	out := make([]Check, len(services))
	var wg sync.WaitGroup
	for i, e := range services {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, probeTimeout)
			defer cancel()
			c := Check{Name: e.Name, Link: e.Link, State: "ok"}
			if err := e.Check(pctx); errors.Is(err, digest.ErrNotInUse) {
				c.State = "off"
			} else if err != nil {
				c.State, c.Error = "down", firstLine(err.Error())
			}
			out[i] = c
		}()
	}
	wg.Wait()
	return out
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
