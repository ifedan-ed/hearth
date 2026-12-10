package jobs

import (
	"context"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"hearth/internal/db/store"
)

// The lanes as Prometheus sees them (docs/decisions.md, 2026-11-28,
// "Logging and metrics"): how much each lane has, how much is due now and
// how long the oldest due job has waited, and whether the lane is held
// back. Lag that grows while "due" stays is a stuck lane; a lane held for
// load is not stuck.
//
// The figures are read from Postgres when Prometheus scrapes, at most once
// per readEvery (two grouped counts over the jobs' partial indexes, a few
// ms with a backlog of thousands), never on the request path. Only the
// process that runs the jobs registers the collector (Run), so a web
// process does not answer the same counts again.
var (
	laneJobsDesc = prometheus.NewDesc("hearth_job_lane_jobs",
		"Jobs of a lane by state (pending counts those not yet due too).", []string{"lane", "state"}, nil)
	laneDueDesc = prometheus.NewDesc("hearth_job_lane_due",
		"Jobs due now and waiting for a place in their lane; lane \"timed\" is the timed jobs.", []string{"lane"}, nil)
	laneLagDesc = prometheus.NewDesc("hearth_job_lane_oldest_due_seconds",
		"How long the oldest due job of a lane has waited past its time.", []string{"lane"}, nil)
	laneHeldDesc = prometheus.NewDesc("hearth_job_lane_held",
		"1 while this process holds a lane's backlog back (the server is busy, or the lane's rate is used).", []string{"lane"}, nil)
	jobSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "hearth_job_seconds",
		Help:    "How long a job ran, by kind and result (done, retry, failed, yielded).",
		Buckets: []float64{.01, .05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60, 300, 1800}}, []string{"kind", "result"})
)

func init() { prometheus.MustRegister(jobSeconds) }

// readEvery bounds how often a scrape reads the counts.
const readEvery = 10 * time.Second

// laneCollector reads the lanes' figures for Prometheus.
type laneCollector struct {
	r    *Runner
	mu   sync.Mutex
	at   time.Time
	last []prometheus.Metric
}

func (c *laneCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- laneJobsDesc
	ch <- laneDueDesc
	ch <- laneLagDesc
	ch <- laneHeldDesc
}

func (c *laneCollector) Collect(ch chan<- prometheus.Metric) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.at) >= readEvery {
		if m, err := c.read(); err == nil {
			c.last, c.at = m, time.Now()
		} else {
			c.r.log.Warn("jobs: lane figures not read for metrics", "err", err)
		}
	}
	for _, m := range c.last {
		ch <- m
	}
}

func (c *laneCollector) read() ([]prometheus.Metric, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	lanes, err := c.r.Lanes(ctx)
	if err != nil {
		return nil, err
	}
	backlog, err := store.New(c.r.pool).LaneBacklog(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]prometheus.Metric, 0, 6*len(lanes)+2)
	g := func(d *prometheus.Desc, v float64, labels ...string) {
		out = append(out, prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v, labels...))
	}
	due := map[string]store.LaneBacklogRow{}
	for _, b := range backlog {
		due[b.Lane] = b
	}
	for _, l := range lanes {
		g(laneJobsDesc, float64(l.Waiting), l.Name, "pending")
		g(laneJobsDesc, float64(l.Running), l.Name, "running")
		g(laneJobsDesc, float64(l.Failed), l.Name, "failed")
		b := due[l.Name]
		g(laneDueDesc, float64(b.Due), l.Name)
		g(laneLagDesc, b.OldestSeconds, l.Name)
		held := 0.0
		if l.Held != "" {
			held = 1
		}
		g(laneHeldDesc, held, l.Name)
	}
	t := due[""]
	g(laneDueDesc, float64(t.Due), "timed")
	g(laneLagDesc, t.OldestSeconds, "timed")
	return out, nil
}

// registerLaneMetrics adds the lanes' collector once per process (a test
// that runs several runners keeps the first).
func (r *Runner) registerLaneMetrics() {
	if err := prometheus.Register(&laneCollector{r: r}); err != nil {
		if _, dup := err.(prometheus.AlreadyRegisteredError); !dup {
			r.log.Warn("jobs: lane metrics not registered", "err", err)
		}
	}
}
