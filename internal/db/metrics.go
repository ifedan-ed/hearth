package db

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
)

// poolCollector is the pool's own figures for Prometheus, read from
// pgxpool's Stat when scraped (a lock and a few counters; nothing on the
// request path): connections in use against the cap, and how often and
// how long a request waited for one. A pool that waits is the first sign
// DATABASE_MAX_CONNS is too low for the load.
type poolCollector struct{ pool *pgxpool.Pool }

var (
	poolConnsDesc = prometheus.NewDesc("hearth_db_pool_connections",
		"The pool's connections by state (acquired, idle, constructing) and its cap (max).", []string{"state"}, nil)
	poolAcquiresDesc = prometheus.NewDesc("hearth_db_pool_acquires_total",
		"Connections taken from the pool.", nil, nil)
	poolWaitsDesc = prometheus.NewDesc("hearth_db_pool_waits_total",
		"Takes that had to wait for a connection (none was idle).", nil, nil)
	poolWaitSecondsDesc = prometheus.NewDesc("hearth_db_pool_wait_seconds_total",
		"Time spent taking connections, in all (the waits are most of it).", nil, nil)
)

func (c poolCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- poolConnsDesc
	ch <- poolAcquiresDesc
	ch <- poolWaitsDesc
	ch <- poolWaitSecondsDesc
}

func (c poolCollector) Collect(ch chan<- prometheus.Metric) {
	s := c.pool.Stat()
	g := func(state string, v int32) {
		ch <- prometheus.MustNewConstMetric(poolConnsDesc, prometheus.GaugeValue, float64(v), state)
	}
	g("acquired", s.AcquiredConns())
	g("idle", s.IdleConns())
	g("constructing", s.ConstructingConns())
	g("max", s.MaxConns())
	ch <- prometheus.MustNewConstMetric(poolAcquiresDesc, prometheus.CounterValue, float64(s.AcquireCount()))
	ch <- prometheus.MustNewConstMetric(poolWaitsDesc, prometheus.CounterValue, float64(s.EmptyAcquireCount()))
	ch <- prometheus.MustNewConstMetric(poolWaitSecondsDesc, prometheus.CounterValue, s.AcquireDuration().Seconds())
}

// RegisterPoolMetrics exports pool's figures (once per process: a second
// pool, in a test, is not registered).
func RegisterPoolMetrics(pool *pgxpool.Pool) {
	_ = prometheus.Register(poolCollector{pool})
}
