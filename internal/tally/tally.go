// Package tally counts, in memory, this process's request times by route
// and its ERROR log lines by message, between two Takes: what
// internal/stats writes to Postgres every few minutes for the weekly
// summary. internal/observe feeds it from its request wrapper and its
// logger. It imports nothing of Hearth's, so the summary can read its
// buckets without depending on the HTTP layer.
package tally

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Buckets are the upper bounds, in milliseconds, of the request time
// buckets the tally counts in (the same as the Prometheus histogram's);
// a last, open-ended bucket follows them.
var Buckets = []float64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000}

// RouteKey names one route pattern and method.
type RouteKey struct {
	Route, Method string
}

// RouteTimes are one route's requests since the last Take.
type RouteTimes struct {
	N       int64
	TotalMS float64
	// Buckets has len(Buckets)+1 counts, not cumulative.
	Buckets []int64
}

// Taken is what the tally held at a Take.
type Taken struct {
	Routes map[RouteKey]*RouteTimes
	// Errors counts ERROR lines by message.
	Errors map[string]int64
}

// Empty reports whether nothing was counted.
func (t Taken) Empty() bool { return len(t.Routes) == 0 && len(t.Errors) == 0 }

// counts is this process's counts since the last Take. Prometheus keeps
// the same request times, but only from the process's start and only
// where Prometheus runs; the weekly summary needs a week that survives
// deploys, from every instance.
type counts struct {
	mu    sync.Mutex
	taken Taken
}

var current = &counts{taken: newTaken()}

func newTaken() Taken {
	return Taken{Routes: map[RouteKey]*RouteTimes{}, Errors: map[string]int64{}}
}

// Request counts one answered request.
func Request(route, method string, took time.Duration) {
	current.request(route, method, took)
}

func (t *counts) request(route, method string, took time.Duration) {
	ms := float64(took) / float64(time.Millisecond)
	i := len(Buckets)
	for j, b := range Buckets {
		if ms <= b {
			i = j
			break
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	k := RouteKey{route, method}
	r := t.taken.Routes[k]
	if r == nil {
		r = &RouteTimes{Buckets: make([]int64, len(Buckets)+1)}
		t.taken.Routes[k] = r
	}
	r.N++
	r.TotalMS += ms
	r.Buckets[i]++
}

// logError counts one ERROR line.
func (t *counts) logError(msg string) {
	t.mu.Lock()
	t.taken.Errors[msg]++
	t.mu.Unlock()
}

// Take returns the counts since the last Take and starts again from zero.
func Take() Taken {
	current.mu.Lock()
	defer current.mu.Unlock()
	out := current.taken
	current.taken = newTaken()
	return out
}

// PutBack adds counts that could not be written back into the tally, so
// the next Take carries them.
func PutBack(t Taken) {
	current.mu.Lock()
	defer current.mu.Unlock()
	for k, r := range t.Routes {
		have := current.taken.Routes[k]
		if have == nil {
			current.taken.Routes[k] = r
			continue
		}
		have.N += r.N
		have.TotalMS += r.TotalMS
		for i := range have.Buckets {
			have.Buckets[i] += r.Buckets[i]
		}
	}
	for m, n := range t.Errors {
		current.taken.Errors[m] += n
	}
}

// Handler wraps a log handler: it counts ERROR lines by message and passes
// every line on.
func Handler(next slog.Handler) slog.Handler { return countingHandler{next} }

type countingHandler struct{ next slog.Handler }

func (h countingHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.next.Enabled(ctx, l)
}

func (h countingHandler) Handle(ctx context.Context, rec slog.Record) error {
	if rec.Level >= slog.LevelError {
		current.logError(rec.Message)
	}
	return h.next.Handle(ctx, rec)
}

func (h countingHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return countingHandler{h.next.WithAttrs(a)}
}

func (h countingHandler) WithGroup(name string) slog.Handler {
	return countingHandler{h.next.WithGroup(name)}
}
