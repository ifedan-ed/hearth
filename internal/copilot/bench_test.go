package copilot

// The Copilot's speed budget on the server (docs/copilot-v2.md, C7):
// Hearth's own share of the time to the first token, from the person's
// words reaching Send to the request leaving for LiteLLM, must stay under
// 60 ms. The model's own time is taken out by the stand-in model
// (internal/llm/llmtest, no delay), which notes when each request
// arrives.
//
// A loaded CI box must not make this flaky, and a real regression must
// not slip through, so three things are checked:
//
//   - Time: the median of a series of turns (after warm-up turns), under
//     the 60 ms budget. Only if the first series is over is a second run
//     and the better median kept: a burst of load on a shared box slows
//     one series, a slower code path slows both. Today's figure is a few
//     ms, so the budget has a wide margin for a busy machine.
//   - Queries: the database statements a turn runs before its model call,
//     counted by a tracer on the pool. This does not depend on load at
//     all; it catches the usual way first-token time creeps up (one more
//     lookup in front of the model call) on any machine.
//   - Allocations per turn (the in-process stand-in's own included; it is
//     fixed code): also independent of load; a ceiling with headroom.
//
// The race detector (go test -race, as the whole suite runs) slows a
// turn several times over, so with it only the statements are held; CI
// runs this test once more without it for the time and allocations.
//
// Raising a ceiling is a decision, not a fix: the new figure and its
// reason go in docs/performance.md (C7: a step that makes a row worse
// without Maintainer's word is not merged).
//
// BenchmarkTurnOverhead gives the same figures for `go test -bench`.

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/llm"
	"hearth/internal/llm/llmtest"
	"hearth/internal/testenv"
	"hearth/internal/testenv/budget"
)

const (
	// overheadBudget is C7's "Hearth's own share" of the first token.
	overheadBudget = 60 * time.Millisecond
	// queriesBefore is how many statements a new chat's first turn runs
	// before its model call, as measured on 2026-11-24 (the settings row,
	// the person's model, the new chat, holding it, the actions to pass
	// over, the message, the chat's sources, the history). One more is a
	// decision for docs/performance.md, not a silent change.
	queriesBefore = 8
	// allocCeiling bounds the allocations of one whole turn (Send to
	// done, the stand-in's included): about 1.5 times the 2026-11-24
	// figure (662), so ordinary library updates pass and a turn that
	// starts copying its history twice does not.
	allocCeiling = 1000
	// warmup turns fill the connection pool, the prepared-statement cache
	// and the model list's cache before anything is timed.
	warmup = 5
	// series is how many timed turns one median is taken over.
	series = 25
)

// bench is a Copilot on the test database, its pool counted, with the
// stand-in model behind a recorder of when each chat request arrives.
type bench struct {
	svc    *Service
	person Person
	trace  *budget.QueryCounter
	// arrived receives the queries counted and the time when the
	// stand-in gets a chat request.
	mu      sync.Mutex
	arrived func(time.Time)
}

func newBench(tb testing.TB) *bench {
	tb.Helper()
	// testenv migrates and empties the database; the Copilot gets a pool
	// of its own on it, with the tracer, sized as the server's default.
	testenv.Postgres(tb)
	cfg, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		tb.Fatal(err)
	}
	b := &bench{trace: &budget.QueryCounter{}}
	cfg.ConnConfig.Tracer = b.trace
	cfg.MaxConns = 10
	ctx := context.Background()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(pool.Close)

	stand := llmtest.New() // the Copilot script: a plain greeting, no tools
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			b.mu.Lock()
			if b.arrived != nil {
				b.arrived(time.Now())
			}
			b.mu.Unlock()
		}
		stand.ServeHTTP(w, r)
	}))
	tb.Cleanup(srv.Close)

	var id int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, display_name, password_hash, webauthn_handle)
		VALUES ('bench', 'Bea Bench', 'x', decode(repeat('ab', 32), 'hex')) RETURNING id`).Scan(&id); err != nil {
		tb.Fatal(err)
	}
	b.svc = New(Deps{Pool: pool, LLM: llm.New(srv.URL, llmtest.Key), Log: slog.New(slog.DiscardHandler)})
	if _, err := b.svc.SetAdmin(ctx, CopilotAdmin{Enabled: true, Model: "standin"}); err != nil {
		tb.Fatal(err)
	}
	b.person = Person{ID: id, Username: "bench", Name: "Bea Bench"}
	return b
}

// turn runs one new chat's first turn and says how long Hearth took
// before its model call, how many statements it ran meanwhile, and how
// long until the first word was emitted.
func (b *bench) turn(tb testing.TB) (overhead time.Duration, queries int64, first time.Duration) {
	var sent time.Time
	var at time.Time
	var before int64
	start := b.trace.N()
	b.mu.Lock()
	b.arrived = func(t time.Time) {
		if at.IsZero() {
			at, before = t, b.trace.N()-start
		}
	}
	b.mu.Unlock()
	var firstAt time.Time
	sent = time.Now()
	err := b.svc.Send(context.Background(), b.person, SendRequest{Text: "Hello there"}, func(e TurnEvent) {
		if e.Type == "text" && firstAt.IsZero() {
			firstAt = time.Now()
		}
	})
	if err != nil {
		tb.Fatal(err)
	}
	// The chat's title is asked for in the background after the answer:
	// it has ended before the next turn is timed.
	b.svc.Wait()
	b.mu.Lock()
	b.arrived = nil
	b.mu.Unlock()
	if at.IsZero() || firstAt.IsZero() {
		tb.Fatal("the turn never reached the model or never answered")
	}
	return at.Sub(sent), before, firstAt.Sub(sent)
}

// measure runs a timed series: the medians and p90 of overhead and first
// word, and the most statements any turn ran before its model call.
func (b *bench) measure(tb testing.TB) (over, overP90, first time.Duration, queries int64) {
	var overs, firsts []time.Duration
	for range series {
		o, q, f := b.turn(tb)
		overs, firsts = append(overs, o), append(firsts, f)
		queries = max(queries, q)
	}
	return budget.Median(overs), budget.P90(overs), budget.Median(firsts), queries
}

// TestTurnOverheadBudget fails the build when Hearth's own part of the
// first token goes over budget (see the top of this file for how).
func TestTurnOverheadBudget(t *testing.T) {
	b := newBench(t)
	for range warmup {
		b.turn(t)
	}
	over, overP90, first, queries := b.measure(t)
	if over > overheadBudget && !budget.RaceOn {
		t.Logf("first series' median %v is over %v; measuring again (a burst of load slows one series, slower code both)", over, overheadBudget)
		o2, p2, f2, q2 := b.measure(t)
		if o2 < over {
			over, overP90, first = o2, p2, f2
		}
		queries = max(queries, q2)
	}
	t.Logf("turn overhead (send to the request leaving for the model): median %v, p90 %v over %d turns; first word emitted: median %v; statements before the model call: %d",
		over.Round(10*time.Microsecond), overP90.Round(10*time.Microsecond), series, first.Round(10*time.Microsecond), queries)
	if budget.RaceOn {
		t.Log("built with the race detector: the time and allocation budgets are checked by the run without it")
	}
	if over > overheadBudget && !budget.RaceOn {
		t.Errorf("Hearth's share of the first token is %v (median), over the %v budget", over, overheadBudget)
	}
	if queries > queriesBefore {
		t.Errorf("a turn runs %d statements before its model call, more than the %d measured on 2026-11-24: each one is in front of the first token", queries, queriesBefore)
	}

	// Allocations of a whole turn, averaged.
	allocs := testing.AllocsPerRun(10, func() { b.turn(t) })
	t.Logf("allocations per turn (the in-process stand-in's included): %.0f", allocs)
	if allocs > allocCeiling && !budget.RaceOn {
		t.Errorf("a turn allocates %.0f times, over the ceiling of %d", allocs, allocCeiling)
	}
}

// BenchmarkTurnOverhead: one new chat's first turn with the stand-in
// model; reports Hearth's share before the model call and the time to
// the first word emitted, per turn.
//
//	scripts/test.sh -run '^$' -bench TurnOverhead -benchmem ./internal/copilot
func BenchmarkTurnOverhead(bm *testing.B) {
	b := newBench(bm)
	for range warmup {
		b.turn(bm)
	}
	var over, first time.Duration
	var queries int64
	bm.ReportAllocs()
	bm.ResetTimer()
	for bm.Loop() {
		o, q, f := b.turn(bm)
		over, first, queries = over+o, first+f, max(queries, q)
	}
	n := float64(bm.N)
	bm.ReportMetric(float64(over.Microseconds())/n/1000, "ms-overhead/op")
	bm.ReportMetric(float64(first.Microseconds())/n/1000, "ms-first-word/op")
	bm.ReportMetric(float64(queries), "queries-before-model")
}
