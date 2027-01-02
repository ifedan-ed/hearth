package jobs

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Test seams: a short lease and grace, and an instance that dies without
// a word (no heartbeats, no release), as a killed process would.

func (r *Runner) SetLeaseForTest(lease, grace time.Duration) { r.lease, r.grace = lease, grace }

func (r *Runner) SetEnsureForTest(every time.Duration) { r.ensureEvery = every }

func (r *Runner) KillForTest() { r.abandoned.Store(true) }

// LaneCollectorForTest is the lanes' Prometheus collector for r.
func (r *Runner) LaneCollectorForTest() prometheus.Collector { return &laneCollector{r: r} }

// BackoffForTest is the wait before the next attempt (backoff).
func BackoffForTest(attempt int32) time.Duration { return backoff(attempt) }
