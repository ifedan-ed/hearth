package copilot

import (
	"context"
	"log/slog"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// How answers go, for Prometheus and the log (docs/decisions.md,
// 2026-11-28, "Logging and metrics"): runs by how they ended, the time to
// the first word (what a person waits for: from the question to the
// first text or reasoning in the tab, as RunInfo.FirstMs) and the whole
// run. Neither the question nor the answer is ever on the line.
var (
	runsTotal = promauto.NewCounterVec(prometheus.CounterOpts{Name: "hearth_copilot_runs_total",
		Help: "Copilot runs by how they ended (done, waiting, stopped, failed)."}, []string{"state"})
	firstWord = promauto.NewHistogram(prometheus.HistogramOpts{Name: "hearth_copilot_first_word_seconds",
		Help:    "From the question to the answer's first word.",
		Buckets: []float64{.25, .5, .75, 1, 1.5, 2, 3, 5, 8, 13, 20, 30}})
	runSeconds = promauto.NewHistogram(prometheus.HistogramOpts{Name: "hearth_copilot_run_seconds",
		Help:    "A run from the question to its end.",
		Buckets: []float64{.5, 1, 2, 5, 10, 20, 30, 60, 120, 300}})
)

// observeRun counts and logs a run that ended (finish).
func (s *Service) observeRun(ctx context.Context, ri RunInfo) {
	runsTotal.WithLabelValues(ri.State).Inc()
	runSeconds.Observe(float64(ri.TookMs) / 1000)
	if ri.FirstMs > 0 {
		firstWord.Observe(float64(ri.FirstMs) / 1000)
	}
	s.log.LogAttrs(ctx, slog.LevelInfo, "copilot: run", slog.Int64("run", ri.ID), slog.String("state", ri.State),
		slog.Int("ms", ri.TookMs), slog.Int("first_ms", ri.FirstMs), slog.Int("steps", ri.Steps),
		slog.Int("tokens_in", ri.TokensIn), slog.Int("tokens_out", ri.TokensOut))
}
