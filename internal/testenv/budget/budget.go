// Package budget is what the speed-budget tests share (the Copilot's,
// internal/copilot/bench_test.go, and Notes', internal/notes/bench_test.go):
// timing a series and holding its median to a budget without flaking on
// a busy machine, counting the statements a piece of work runs, and
// knowing whether the race detector is on.
//
// The rules, as decisions.md records them ("the Copilot's speed
// budgets"): a budget is held by the median of a series, never by one
// run; when the first series is over, one more series is run and the
// better median kept (a burst of load slows one series, a slower code
// path slows both); beside each time budget sits a check that does not
// depend on load at all (statements run, allocations, sizes), which
// catches the usual regressions on any machine. Under the race detector
// work is several times slower, so time budgets are only reported there
// and held by a run without it.
package budget

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// QueryCounter is a pgx tracer that counts the statements run on a pool:
// set it as ConnConfig.Tracer and read N before and after a piece of
// work.
type QueryCounter struct{ n atomic.Int64 }

// N is how many statements have started so far.
func (c *QueryCounter) N() int64 { return c.n.Load() }

// TraceQueryStart counts one statement.
func (c *QueryCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	c.n.Add(1)
	return ctx
}

// TraceQueryEnd is required by pgx.QueryTracer; nothing to do.
func (c *QueryCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Median is the middle of a series.
func Median(d []time.Duration) time.Duration {
	s := slices.Clone(d)
	slices.Sort(s)
	return s[len(s)/2]
}

// P90 is the 90th percentile of a series.
func P90(d []time.Duration) time.Duration {
	s := slices.Clone(d)
	slices.Sort(s)
	return s[len(s)*9/10]
}

// Series times fn n times, after warm untimed runs.
func Series(n, warm int, fn func()) []time.Duration {
	for range warm {
		fn()
	}
	out := make([]time.Duration, n)
	for i := range out {
		t0 := time.Now()
		fn()
		out[i] = time.Since(t0)
	}
	return out
}

// Result is one held budget's figures.
type Result struct {
	Median, P90 time.Duration
	// Met: the median is under the budget.
	Met bool
}

// Hold times fn in a series of n runs (after a warm-up of two) and holds
// its median to max: one more series when the first is over, the better
// median kept. With known empty, a median over max fails the test.
//
// known names a budget that is already missed today, and why: then the
// test does not fail on the budget; it reports "not met (known: ...)" and
// fails only above ceiling, today's figure with a margin, so the known
// miss cannot quietly get worse. Under the race detector nothing fails on
// time; the figures are reported.
func Hold(t testing.TB, name string, max time.Duration, n int, known string, ceiling time.Duration, fn func()) Result {
	t.Helper()
	s := Series(n, 2, fn)
	r := Result{Median: Median(s), P90: P90(s)}
	if r.Median > max && !RaceOn {
		s2 := Series(n, 0, fn)
		if m := Median(s2); m < r.Median {
			r.Median, r.P90 = m, P90(s2)
		}
	}
	r.Met = r.Median <= max
	verdict := "met"
	if !r.Met {
		verdict = "NOT met"
		if known != "" {
			verdict += " (known: " + known + ")"
		}
	}
	t.Logf("%s: median %v, p90 %v over %d; budget %v %s", name, r.Median.Round(10*time.Microsecond), r.P90.Round(10*time.Microsecond), n, max, verdict)
	switch {
	case RaceOn:
	case known == "" && !r.Met:
		t.Errorf("%s: median %v is over its budget of %v", name, r.Median, max)
	case known != "" && r.Median > ceiling:
		t.Errorf("%s: median %v is over today's ceiling of %v (its budget of %v is a known miss: %s)", name, r.Median, ceiling, max, known)
	}
	return r
}

// Statements runs fn once and says how many statements it ran on the
// counted pool.
func Statements(c *QueryCounter, fn func()) int64 {
	before := c.N()
	fn()
	return c.N() - before
}
