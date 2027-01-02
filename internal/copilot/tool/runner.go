package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// The runner calls tools for the Copilot's loop: a step's reads side by
// side (Maintainer's speed rule: a step takes as long as its slowest call,
// not the sum), each under its own time limit, with a bounded number at
// once so one chat cannot occupy the server; a confirmation's proposal
// and a confirmed action the same way. One slow, failing or panicking
// tool never holds up or breaks the answer: it becomes a "Could not"
// result the model reads, and the others go on.
//
// Every call is counted and timed per tool (Prometheus) and logged as
// one line with the tool's name, the time and the result: never its
// arguments or its text, which are the person's data.

// Slots is how many calls of one step run at once (C7's budget: 8).
const Slots = 8

// Results of a call, as counted.
const (
	resultDone      = "done"
	resultRefused   = "refused"   // a reason the model is told (fault)
	resultLimited   = "limited"   // over the deployment's limit
	resultTimeout   = "timeout"   // over the tool's Timeout
	resultError     = "error"     // the server failed (logged)
	resultCancelled = "cancelled" // the person stopped the turn
)

var (
	calls = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "hearth_copilot_tool_calls_total", Help: "Copilot tool calls by tool and result (done, refused, limited, timeout, error, cancelled).",
	}, []string{"tool", "result"})
	took = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name: "hearth_copilot_tool_seconds", Help: "Time of one Copilot tool call, by tool.",
		Buckets: []float64{.01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60, 180},
	}, []string{"tool"})
)

// Limiter applies a deployment's limits (Administration, Copilot): Allow
// counts one call of a tool for the person and refuses, with a
// *fault.Error the model is told, when the day's limit is reached. Off
// by default: a deployment without limits passes no Limiter.
type Limiter interface {
	Allow(ctx context.Context, p Person, tool string) error
}

// Outcome is what came of one call, ready to store and to show.
type Outcome struct {
	// State is "done" or "failed" (the step line's look).
	State string
	// Text is what the model reads, Note the step's outcome for the
	// person, Link where an action's result opens.
	Text, Note, Link string
	// View is the tool's view data as JSON (nil: none).
	View json.RawMessage
	// Pictures are the files the result shows the model (Result.Pictures).
	Pictures []int64
	// PagePictures are the pictures on PDF pages it shows the model
	// (Result.PagePictures).
	PagePictures []PagePicture
}

// Pending is one call to run: the tool and its call.
type Pending struct {
	Tool *Tool
	Call *Call
}

// Runner calls tools. It holds no per-turn state, so one serves every
// chat.
type Runner struct {
	slots int
	log   *slog.Logger
}

// NewRunner is a runner running up to slots calls of a step at once.
func NewRunner(slots int, log *slog.Logger) *Runner {
	return &Runner{slots: max(slots, 1), log: log}
}

// Read runs a step's read calls: those that may run beside others
// together (up to the runner's slots at a time), then any that must run
// alone, one after another. done is told of each outcome as it comes
// (from several goroutines: the caller serialises what it does). The
// outcomes come back in the calls' order; when ctx ends (the person
// stopped, or the connection went away) Read returns at once with its
// error and the outcomes of the calls that had finished (State "done",
// or failed on their own), so the turn keeps what they found; a call cut
// short or never started has no State.
func (r *Runner) Read(ctx context.Context, step []Pending, lim Limiter, done func(i int, o Outcome)) ([]Outcome, error) {
	out := make([]Outcome, len(step))
	finish := func(i int) {
		o := r.read(ctx, step[i], lim)
		if ctx.Err() != nil && o.Note == noteStopped {
			return // cut short: no outcome
		}
		out[i] = o
		if done != nil && ctx.Err() == nil {
			done(i, o)
		}
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, r.slots)
	var alone []int
	for i, p := range step {
		if !p.Tool.Parallel {
			alone = append(alone, i)
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-slots }()
			finish(i)
		}()
	}
	wg.Wait()
	for _, i := range alone {
		if ctx.Err() != nil {
			break
		}
		finish(i)
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	return out, nil
}

// read is one read call's outcome; every failure is told to the model.
func (r *Runner) read(ctx context.Context, p Pending, lim Limiter) Outcome {
	t, c := p.Tool, p.Call
	if o, ok := r.limit(ctx, t, c, lim); !ok {
		return o
	}
	start := time.Now()
	res, err := invoke(ctx, t, c, t.Run)
	if err != nil {
		o, result := r.failure(ctx, t, kept(c, err))
		r.record(ctx, t, result, start, err)
		return o
	}
	r.record(ctx, t, resultDone, start, nil)
	return r.done(ctx, t, res)
}

// Propose runs an action's Propose under its time limit. A refusal (the
// arguments do not work for this person, or it took too long) comes back
// as a failed outcome to store and tell the model; an error is the server
// failing.
func (r *Runner) Propose(ctx context.Context, p Pending) (Proposal, *Outcome, error) {
	start := time.Now()
	prop, err := invoke(ctx, p.Tool, p.Call, p.Tool.Propose)
	if err == nil {
		for i := range prop.Fields {
			prop.Fields[i].Value = storable(prop.Fields[i].Value)
		}
		return prop, nil, nil
	}
	o, result := r.failure(ctx, p.Tool, kept(p.Call, err))
	if result == resultError || result == resultCancelled {
		r.record(ctx, p.Tool, result, start, err)
		return Proposal{}, nil, err
	}
	r.record(ctx, p.Tool, result, start, nil)
	return Proposal{}, &o, nil
}

// Act runs a confirmed action as the person: its proposal is made again
// first (their rights or the calendar may have changed since they saw
// it), then the deployment's limit is counted and the action runs. A
// refusal at any point is a failed outcome, and so is an action that
// ran out of time or met a server failure while it ran: what it had done
// by then stays done, so the model and the person are told to look before
// it is done again. An error is the server failing before anything ran.
//
// A read the person confirmed (Tool.Hold) runs the same way without the
// second proposal: its card showed its arguments, which are what runs,
// and its own Run makes every check a read makes.
func (r *Runner) Act(ctx context.Context, p Pending, lim Limiter) (Outcome, error) {
	if p.Tool.Kind == Action {
		p.Call.Confirmed = true
		if _, refused, err := r.Propose(ctx, p); err != nil || refused != nil {
			if refused != nil {
				return *refused, nil
			}
			return Outcome{}, err
		}
	}
	if o, ok := r.limit(ctx, p.Tool, p.Call, lim); !ok {
		if o.State == "" {
			return Outcome{}, errors.New("copilot: the limit could not be checked")
		}
		return o, nil
	}
	start := time.Now()
	res, err := invoke(ctx, p.Tool, p.Call, p.Tool.Run)
	if err != nil {
		o, result := r.failure(ctx, p.Tool, kept(p.Call, err))
		r.record(ctx, p.Tool, result, start, err)
		switch {
		case result == resultCancelled:
			return Outcome{}, err
		case p.Tool.Kind == Action && (result == resultTimeout || result == resultError):
			return halfDone(result), nil
		}
		// A refusal, or a read that failed and changed nothing: the model
		// is told, as for any read.
		return o, nil
	}
	r.record(ctx, p.Tool, resultDone, start, nil)
	return r.done(ctx, p.Tool, res), nil
}

// halfDone is the outcome of a confirmed action that ended without
// saying what it did: never "not done", which would have it done twice.
func halfDone(result string) Outcome {
	why := "the server failed while doing this"
	if result == resultTimeout {
		why = "this took too long"
	}
	return Outcome{State: "failed", Text: "This may be done, in whole or in part: " + why + ", and how far it got is not known. " +
		"Look at what is there now before proposing it again, and tell the person so.", Note: why + "; it may be done in whole or in part"}
}

// limit asks the deployment's limiter. ok false: the call is not made,
// and o says why (for a read, a server failure of the limiter is also a
// failed outcome; for an action Act turns an empty one into an error).
func (r *Runner) limit(ctx context.Context, t *Tool, c *Call, lim Limiter) (o Outcome, ok bool) {
	if lim == nil {
		return Outcome{}, true
	}
	err := lim.Allow(ctx, c.Person, t.Name)
	if err == nil {
		return Outcome{}, true
	}
	if msg, refused := Refusal(err); refused {
		calls.WithLabelValues(t.Name, resultLimited).Inc()
		return Outcome{State: "failed", Text: msg, Note: OneLine(strings.TrimPrefix(msg, "Could not: "), 120)}, false
	}
	r.log.ErrorContext(ctx, "copilot: tool limit not checked", "tool", t.Name, "err", err)
	if t.Kind == Action {
		return Outcome{}, false
	}
	return Outcome{State: "failed", Text: "Could not: something went wrong reading this.", Note: "something went wrong reading this."}, false
}

// done is a successful call's outcome: the text cut to the tool's cap,
// the view's data within MaxView.
func (r *Runner) done(ctx context.Context, t *Tool, res Result) Outcome {
	o := Outcome{State: "done", Text: storable(Clip(res.Text, t.MaxResult)), Note: storable(res.Note), Link: res.Link, Pictures: res.Pictures, PagePictures: res.PagePictures}
	if res.View != nil {
		raw, err := json.Marshal(res.View)
		switch {
		case err != nil:
			r.log.ErrorContext(ctx, "copilot: tool view not encoded", "tool", t.Name, "err", err)
		case len(raw) > MaxView:
			r.log.WarnContext(ctx, "copilot: tool view too large, left out", "tool", t.Name, "bytes", len(raw))
		default:
			o.View = raw
		}
	}
	return o
}

// storable is text as Postgres takes it: a file, a mail or a page may
// hold broken UTF-8 or NUL characters, and one of them in a result would
// fail the whole step when it is kept.
func storable(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
}

// kept words a refusal for what the person keeps the Copilot out of. A
// call's reads of Files run as a person who cannot reach an area that
// is switched off (files.User.Hiding), so a tool asking for something
// there is told it is not found and refuses in its own words ("there is
// no /Notebooks/Plan.md in your files"), which is not so. When the call
// was refused and Files says it kept something from this call
// (files.User.Kept: the area's name), the refusal names the switch
// instead and nothing else. It is done here, once, so no tool has to
// tell the two apart; a server failure stays what it is.
func kept(c *Call, err error) error {
	if _, refused := Refusal(err); !refused {
		return err
	}
	if area := c.Person.Files.Kept(); area != "" {
		return SwitchedOff(area)
	}
	return err
}

// failure is a failed call's outcome and how it is counted.
func (r *Runner) failure(ctx context.Context, t *Tool, err error) (Outcome, string) {
	switch {
	case errors.Is(err, errCancelled):
		return Outcome{State: "failed", Text: "Could not: the person stopped this.", Note: noteStopped}, resultCancelled
	case errors.Is(err, errTimedOut):
		return Outcome{State: "failed", Text: fmt.Sprintf("Could not: this took longer than %v and was left out.", t.Timeout), Note: "took too long"}, resultTimeout
	}
	if msg, ok := Refusal(err); ok {
		return Outcome{State: "failed", Text: msg, Note: OneLine(strings.TrimPrefix(msg, "Could not: "), 120)}, resultRefused
	}
	return Outcome{State: "failed", Text: "Could not: something went wrong reading this.", Note: "something went wrong reading this."}, resultError
}

// record counts, times and logs one call. Only a server failure's error
// is logged (with the tool's name, never its arguments or text).
func (r *Runner) record(ctx context.Context, t *Tool, result string, start time.Time, err error) {
	d := time.Since(start)
	calls.WithLabelValues(t.Name, result).Inc()
	took.WithLabelValues(t.Name).Observe(d.Seconds())
	switch result {
	case resultError:
		r.log.ErrorContext(ctx, "copilot: tool failed", "tool", t.Name, "ms", d.Milliseconds(), "err", err)
	case resultTimeout:
		r.log.WarnContext(ctx, "copilot: tool took too long", "tool", t.Name, "ms", d.Milliseconds())
	default:
		r.log.DebugContext(ctx, "copilot: tool", "tool", t.Name, "ms", d.Milliseconds(), "result", result)
	}
}

// noteStopped is the note of a call the stop cut short.
const noteStopped = "stopped"

var (
	errTimedOut  = errors.New("copilot: tool timed out")
	errCancelled = errors.New("copilot: tool cancelled")
	errGaveUp    = errors.New("copilot: the call was given up (its time ran out)")
)

// invoke runs fn (a tool's Propose or Run) under the tool's time limit,
// in its own goroutine so that a tool which does not watch its context
// still cannot hold the step past its limit: when the time is up the
// runner moves on, and the call's sources are closed so a late result
// numbers nothing. A panic becomes an error (with its stack, for the
// log) instead of taking the server down.
func invoke[T any](parent context.Context, t *Tool, c *Call, fn func(context.Context, *Call) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(parent, t.Timeout)
	defer cancel()
	g := &guarded{next: c.Sources, tool: t.Name, kinds: t.Cites}
	call := *c
	call.Sources = g
	type answer struct {
		v   T
		err error
	}
	ch := make(chan answer, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				ch <- answer{err: fmt.Errorf("tool %s panicked: %v\n%s", t.Name, p, debug.Stack())}
			}
		}()
		v, err := fn(ctx, &call)
		ch <- answer{v, err}
	}()
	var zero T
	select {
	case a := <-ch:
		if a.err != nil && ctx.Err() != nil {
			// The tool gave up because its context ended.
			return zero, ended(parent)
		}
		return a.v, a.err
	case <-ctx.Done():
		g.closed.Store(true)
		return zero, ended(parent)
	}
}

// ended says why a call's context ended: the person stopped the turn, or
// the tool's own time ran out.
func ended(parent context.Context) error {
	if parent.Err() != nil {
		return errCancelled
	}
	return errTimedOut
}

// guarded is the Sources a tool is handed: it refuses a source kind the
// tool did not declare (a mistake in the tool, caught by its tests), and
// anything from a call the runner already gave up on.
type guarded struct {
	next   Sources
	tool   string
	kinds  []string
	closed atomic.Bool
}

func (g *guarded) Number(ctx context.Context, kind, ref, title, link, detail string) (int, error) {
	if g.closed.Load() {
		return 0, errGaveUp
	}
	if !slices.Contains(g.kinds, kind) {
		return 0, fmt.Errorf("tool %s cites a %q it does not declare in Cites", g.tool, kind)
	}
	if g.next == nil {
		return 0, fmt.Errorf("tool %s: no sources for this call", g.tool)
	}
	return g.next.Number(ctx, kind, ref, title, link, detail)
}
