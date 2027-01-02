package tool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"hearth/internal/fault"
)

// fake is a complete read tool whose Run is given.
func fake(name string, run func(ctx context.Context, c *Call) (Result, error)) *Tool {
	return &Tool{
		Name: name, Title: "Fake " + name, Description: "A fake.", Params: `{"type":"object"}`,
		Access: Access{Area: "test", Check: "none: test data"}, Cites: []string{"file"}, Parallel: true,
		Timeout: time.Second, MaxResult: 100,
		Label: func(Args) string { return name },
		Run:   run,
	}
}

// counted is a counter's value.
func counted(c interface{ Write(*dto.Metric) error }) float64 {
	var m dto.Metric
	_ = c.Write(&m)
	return m.GetCounter().GetValue()
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// sources records what was numbered.
type sources struct {
	mu   sync.Mutex
	list []string
}

func (s *sources) Number(_ context.Context, kind, ref, _, _, _ string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list = append(s.list, kind+":"+ref)
	return len(s.list), nil
}

func pending(t *Tool, src Sources) Pending {
	return Pending{Tool: t, Call: &Call{Person: Person{ID: 1}, Args: Args{}, Sources: src}}
}

// TestValidate: every part of a declaration the registry relies on is
// required; a tool without its permission check never registers.
func TestValidate(t *testing.T) {
	ok := func() *Tool {
		return fake("search_things", func(context.Context, *Call) (Result, error) { return Result{}, nil })
	}
	if err := ok().Validate(); err != nil {
		t.Fatalf("a complete tool: %v", err)
	}
	cases := map[string]func(*Tool){
		"permission check": func(t *Tool) { t.Access = Access{} },
		"check words":      func(t *Tool) { t.Access.Check = " " },
		"title":            func(t *Tool) { t.Title = "" },
		"description":      func(t *Tool) { t.Description = "" },
		"schema":           func(t *Tool) { t.Params = `{"type":"string"}` },
		"schema json":      func(t *Tool) { t.Params = `{` },
		"name":             func(t *Tool) { t.Name = "Search-Things" },
		"long name":        func(t *Tool) { t.Name = strings.Repeat("a", 65) },
		"timeout":          func(t *Tool) { t.Timeout = 0 },
		"long timeout":     func(t *Tool) { t.Timeout = time.Hour },
		"cap":              func(t *Tool) { t.MaxResult = 0 },
		"label":            func(t *Tool) { t.Label = nil },
		"run":              func(t *Tool) { t.Run = nil },
		"read confirms": func(t *Tool) {
			t.Propose = func(context.Context, *Call) (Proposal, error) { return Proposal{}, nil }
		},
		"action without confirmation": func(t *Tool) { t.Kind = Action },
		"empty cite":                  func(t *Tool) { t.Cites = []string{""} },
	}
	for name, spoil := range cases {
		tl := ok()
		spoil(tl)
		if err := tl.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := NewRegistry(Module{Name: "test", Tools: []*Tool{tl}}); err == nil {
			t.Errorf("%s: registered", name)
		}
	}
}

// TestRegistry: names are unique across modules, the wire list keeps the
// registration order and says which tools only propose, and Needs keeps
// a tool out of the offer (and out of reach) while unmet.
func TestRegistry(t *testing.T) {
	noop := func(context.Context, *Call) (Result, error) { return Result{}, nil }
	a, b := fake("a_tool", noop), fake("b_tool", noop)
	if _, err := NewRegistry(Module{Name: "one", Tools: []*Tool{a}}, Module{Name: "two", Tools: []*Tool{fake("a_tool", noop)}}); err == nil ||
		!strings.Contains(err.Error(), "registered twice") {
		t.Fatalf("a repeated name: %v", err)
	}
	act := fake("c_act", noop)
	act.Kind, act.Propose = Action, func(context.Context, *Call) (Proposal, error) { return Proposal{}, nil }
	on := false
	b.Needs = func() bool { return on }
	r, err := NewRegistry(Module{Name: "one", Tools: []*Tool{a, b}}, Module{Name: "two", Tools: []*Tool{act}})
	if err != nil {
		t.Fatal(err)
	}
	o := r.Offer(nil, nil)
	if len(o.Tools) != 2 || o.Tools[0].Name != "a_tool" || o.Tools[1].Name != "c_act" || strings.Join(o.Actions, ",") != "c_act" ||
		!strings.HasSuffix(o.Tools[1].Description, "The person is asked to confirm before it runs.") {
		t.Fatalf("offer %+v", o)
	}
	if _, ok := r.Offered("b_tool", nil); ok {
		t.Fatal("an unmet tool is callable")
	}
	on = true
	if o := r.Offer(nil, nil); len(o.Tools) != 3 || o.Tools[1].Name != "b_tool" {
		t.Fatalf("met: %+v", o)
	}
	if r.Group("c_act") != "two" || len(r.All()) != 3 {
		t.Fatal("groups or the whole list")
	}
}

// TestOnDemand: a module offered on demand stays out of the tool list
// (which keeps the bytes of a list without it) until its group is
// wanted: by a hint word in the question, a load_tools call earlier in
// the chat, or one of its tools already called there. load_tools names
// the groups and refuses one that does not exist; a group without a
// summary does not register.
func TestOnDemand(t *testing.T) {
	noop := func(context.Context, *Call) (Result, error) { return Result{}, nil }
	send := fake("send_thing", noop)
	send.Kind, send.Propose = Action, func(context.Context, *Call) (Proposal, error) { return Proposal{}, nil }
	base := Module{Name: "base", Tools: []*Tool{fake("read_thing", noop)}}
	plain, err := NewRegistry(base)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewRegistry(base, Module{Name: "thing_actions", Tools: []*Tool{send}, OnDemand: &OnDemand{Summary: "send things", Hints: []string{"send"}}})
	if err != nil {
		t.Fatal(err)
	}
	o := r.Offer(nil, nil)
	if len(o.Tools) != 2 || o.Tools[0].Name != "read_thing" || o.Tools[1].Name != LoadTools || len(o.Actions) != 0 {
		t.Fatalf("nothing loaded: %+v", o)
	}
	if plain.Offer(nil, nil).Tools[0].Description != o.Tools[0].Description {
		t.Fatal("the tools always offered changed")
	}
	if d := o.Tools[1].Description; !strings.Contains(d, "thing_actions: send things") {
		t.Fatalf("load_tools: %s", d)
	}
	for q, want := range map[string]bool{"Send it to Ada": true, "the sender is Ada": false, "resend": false, "what is new": false} {
		if got := r.Wanted(q, nil, nil)["thing_actions"]; got != want {
			t.Errorf("%q: wanted %v", q, got)
		}
	}
	if !r.Wanted("hello", []string{"thing_actions", "no_such"}, nil)["thing_actions"] || !r.Wanted("hello", nil, []string{"send_thing"})["thing_actions"] {
		t.Fatal("loaded or used groups not wanted")
	}
	o = r.Offer(r.Wanted("send it", nil, nil), nil)
	if len(o.Tools) != 3 || o.Tools[1].Name != "send_thing" || strings.Join(o.Actions, ",") != "send_thing" {
		t.Fatalf("loaded: %+v", o)
	}
	lt, _ := r.Get(LoadTools)
	res, err := lt.Run(context.Background(), &Call{Args: Args{"groups": []any{"thing_actions"}}})
	if err != nil || res.Text != "Loaded: send_thing. Call them now." {
		t.Fatalf("load_tools: %+v %v", res, err)
	}
	if _, err := lt.Run(context.Background(), &Call{Args: Args{"groups": []any{"nope"}}}); err == nil {
		t.Fatal("an unknown group was loaded")
	}
	if _, err := NewRegistry(Module{Name: "x", Tools: []*Tool{fake("x_tool", noop)}, OnDemand: &OnDemand{}}); err == nil {
		t.Fatal("a group without a summary registered")
	}
}

// TestReadRunsSideBySide: eight slow reads take about as long as one;
// more than the slots never run at once; outcomes keep the calls' order.
func TestReadRunsSideBySide(t *testing.T) {
	var now, most atomic.Int32
	slow := func(ctx context.Context, c *Call) (Result, error) {
		n := now.Add(1)
		for {
			m := most.Load()
			if n <= m || most.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
		now.Add(-1)
		return Result{Text: c.Args.Str("n")}, nil
	}
	run := NewRunner(Slots, quiet())
	var step []Pending
	for i := range 16 {
		p := pending(fake(fmt.Sprintf("t%d", i), slow), nil)
		p.Call.Args["n"] = fmt.Sprint(i)
		step = append(step, p)
	}
	start := time.Now()
	out, err := run.Read(context.Background(), step[:8], nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("eight 150 ms reads took %v: not side by side", d)
	}
	for i, o := range out {
		if o.State != "done" || o.Text != fmt.Sprint(i) {
			t.Fatalf("outcome %d: %+v", i, o)
		}
	}
	most.Store(0)
	if _, err := run.Read(context.Background(), step, nil, nil); err != nil {
		t.Fatal(err)
	}
	if m := most.Load(); m != Slots {
		t.Fatalf("%d ran at once, want the %d slots", m, Slots)
	}
}

// TestReadAloneAfterTheOthers: a tool that may not run beside others
// runs after them, never overlapping.
func TestReadAloneAfterTheOthers(t *testing.T) {
	var mu sync.Mutex
	var log []string
	note := func(s string) {
		mu.Lock()
		defer mu.Unlock()
		log = append(log, s)
	}
	mk := func(name string, parallel bool) *Tool {
		tl := fake(name, func(context.Context, *Call) (Result, error) {
			note(name + "+")
			time.Sleep(30 * time.Millisecond)
			note(name + "-")
			return Result{}, nil
		})
		tl.Parallel = parallel
		return tl
	}
	_, err := NewRunner(Slots, quiet()).Read(context.Background(),
		[]Pending{pending(mk("alone", false), nil), pending(mk("p1", true), nil), pending(mk("p2", true), nil)}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if log[len(log)-2] != "alone+" || log[len(log)-1] != "alone-" {
		t.Fatalf("order %v", log)
	}
}

// TestOneSlowOrFailingToolNeverBlocks: a tool past its time limit (even
// one ignoring its context), a refusal, a server error and a panic each
// become a "Could not" outcome, and the good call beside them still
// answers, in time.
func TestOneSlowOrFailingToolNeverBlocks(t *testing.T) {
	src := &sources{}
	stuck := make(chan struct{})
	defer close(stuck)
	hang := fake("hang", func(ctx context.Context, c *Call) (Result, error) {
		<-stuck // ignores ctx on purpose
		_, err := c.Sources.Number(ctx, "file", "late", "", "", "")
		return Result{}, err
	})
	hang.Timeout = 100 * time.Millisecond
	refuse := fake("refuse", func(context.Context, *Call) (Result, error) { return Result{}, fault.NotFound })
	broken := fake("broken", func(context.Context, *Call) (Result, error) { return Result{}, errors.New("db down: secret path /x") })
	boom := fake("boom", func(context.Context, *Call) (Result, error) { panic("oops") })
	good := fake("good", func(ctx context.Context, c *Call) (Result, error) {
		n, err := c.Sources.Number(ctx, "file", "1", "a.txt", "/a", "")
		return Result{Text: fmt.Sprintf("[%d] a.txt", n), Note: "1 found"}, err
	})
	counters := []interface{ Write(*dto.Metric) error }{calls.WithLabelValues("hang", resultTimeout), calls.WithLabelValues("boom", resultError),
		calls.WithLabelValues("good", resultDone), calls.WithLabelValues("refuse", resultRefused)}
	var before []float64
	for _, c := range counters {
		before = append(before, counted(c))
	}
	start := time.Now()
	var told atomic.Int32
	out, err := NewRunner(Slots, quiet()).Read(context.Background(),
		[]Pending{pending(hang, src), pending(refuse, src), pending(broken, src), pending(boom, src), pending(good, src)}, nil,
		func(int, Outcome) { told.Add(1) })
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("the step waited %v for its slow tool", d)
	}
	want := []Outcome{
		{State: "failed", Text: "Could not: this took longer than 100ms and was left out.", Note: "took too long"},
		{State: "failed", Text: "Could not: Not found", Note: "Not found"},
		{State: "failed", Text: "Could not: something went wrong reading this.", Note: "something went wrong reading this."},
		{State: "failed", Text: "Could not: something went wrong reading this.", Note: "something went wrong reading this."},
		{State: "done", Text: "[1] a.txt", Note: "1 found"},
	}
	for i := range want {
		if out[i].State != want[i].State || out[i].Text != want[i].Text || out[i].Note != want[i].Note {
			t.Errorf("call %d: %+v, want %+v", i, out[i], want[i])
		}
	}
	if told.Load() != 5 {
		t.Fatalf("told of %d outcomes", told.Load())
	}
	// A call given up on can number nothing afterwards.
	stuck <- struct{}{}
	time.Sleep(20 * time.Millisecond)
	if strings.Join(src.list, ",") != "file:1" {
		t.Fatalf("sources %v", src.list)
	}
	for i, c := range counters {
		if counted(c) != before[i]+1 {
			t.Fatalf("calls not counted by tool and result (%d)", i)
		}
	}
}

// TestReadStops: when the person stops the turn, Read returns at once
// with the context's error, and nothing more is told.
func TestReadStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{}, 1)
	wait := fake("wait", func(ctx context.Context, c *Call) (Result, error) {
		started <- struct{}{}
		<-ctx.Done()
		return Result{}, ctx.Err()
	})
	go func() { <-started; cancel() }()
	start := time.Now()
	var told atomic.Int32
	_, err := NewRunner(Slots, quiet()).Read(ctx, []Pending{pending(wait, nil), pending(wait, nil)}, nil, func(int, Outcome) { told.Add(1) })
	if !errors.Is(err, context.Canceled) || time.Since(start) > 500*time.Millisecond || told.Load() != 0 {
		t.Fatalf("stopped: %v after %v, told %d", err, time.Since(start), told.Load())
	}
}

// TestCapsAndCitations: a result longer than the tool's cap is cut and
// says so; a view over MaxView is left out; a source kind the tool did
// not declare is refused (a mistake in the tool, which its tests catch).
func TestCapsAndCitations(t *testing.T) {
	long := fake("long", func(context.Context, *Call) (Result, error) {
		return Result{Text: strings.Repeat("x", 500), View: map[string]string{"big": strings.Repeat("y", MaxView)}}, nil
	})
	small := fake("small", func(context.Context, *Call) (Result, error) { return Result{Text: "ok", View: []int{1, 2}}, nil })
	sneaky := fake("sneaky", func(ctx context.Context, c *Call) (Result, error) {
		_, err := c.Sources.Number(ctx, "mail", "1", "x", "/x", "")
		return Result{}, err
	})
	out, err := NewRunner(Slots, quiet()).Read(context.Background(), []Pending{pending(long, &sources{}), pending(small, &sources{}), pending(sneaky, &sources{})}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out[0].Text != strings.Repeat("x", 100)+"\n[... cut here]" || out[0].View != nil {
		t.Fatalf("cap: %q, view %d bytes", out[0].Text[:20], len(out[0].View))
	}
	if string(out[1].View) != "[1,2]" {
		t.Fatalf("view %s", out[1].View)
	}
	if out[2].State != "failed" {
		t.Fatalf("an undeclared source kind was numbered: %+v", out[2])
	}
}

// limiter allows n calls in all.
type limiter struct{ left atomic.Int32 }

func (l *limiter) Allow(context.Context, Person, string) error {
	if l.left.Add(-1) < 0 {
		return fault.New(429, "tool_limit", "the limit is reached")
	}
	return nil
}

// TestActions: a proposal and a confirmed run go through the same time
// limit and refusals; the proposal is made again before the run (and a
// refusal then stops it); the deployment's limit is counted on the run,
// not on the proposal; reads are limited too.
func TestActions(t *testing.T) {
	var proposed, ran atomic.Int32
	allow := true
	act := fake("make_thing", func(context.Context, *Call) (Result, error) {
		ran.Add(1)
		return Result{Text: "Done: made", Note: "made", Link: "/thing"}, nil
	})
	act.Kind = Action
	act.Propose = func(_ context.Context, c *Call) (Proposal, error) {
		proposed.Add(1)
		if !allow {
			return Proposal{}, Refuse("you may not")
		}
		c.Args["where"] = "default"
		return Proposal{Summary: "Make a thing", Fields: []ActionField{{Label: "Where", Value: "default"}}}, nil
	}
	run := NewRunner(Slots, quiet())
	p := pending(act, &sources{})
	prop, refused, err := run.Propose(context.Background(), p)
	if err != nil || refused != nil || prop.Summary != "Make a thing" || p.Call.Args.Str("where") != "default" {
		t.Fatalf("proposal %+v %+v %v", prop, refused, err)
	}
	lim := &limiter{}
	lim.left.Store(1)
	o, err := run.Act(context.Background(), p, lim)
	if err != nil || o.State != "done" || o.Link != "/thing" || ran.Load() != 1 || proposed.Load() != 2 {
		t.Fatalf("run %+v %v (ran %d, proposed %d)", o, err, ran.Load(), proposed.Load())
	}
	if o, _ := run.Act(context.Background(), p, lim); o.State != "failed" || !strings.Contains(o.Text, "limit") || ran.Load() != 1 {
		t.Fatalf("over the limit: %+v", o)
	}
	allow = false
	if o, _ := run.Act(context.Background(), p, nil); o.State != "failed" || o.Text != "Could not: you may not" || ran.Load() != 1 {
		t.Fatalf("refused on the second look: %+v", o)
	}
	if _, refused, _ := run.Propose(context.Background(), p); refused == nil || refused.Note != "you may not" {
		t.Fatalf("refused proposal %+v", refused)
	}
	// Reads are limited the same way.
	read := fake("count", func(context.Context, *Call) (Result, error) { return Result{Text: "ok"}, nil })
	lim.left.Store(1)
	out, _ := run.Read(context.Background(), []Pending{pending(read, nil), pending(read, nil)}, lim, nil)
	if out[0].State == out[1].State {
		t.Fatalf("one of two reads should pass the limit of one: %+v", out)
	}
}

// TestMarkFields: the fields a tool declares as Markdown or as drawings
// are marked by label, the others left as written; a tool no longer
// offered marks none.
func TestMarkFields(t *testing.T) {
	fs := []ActionField{{Label: "Name", Value: "a.pptx"}, {Label: "Text", Value: "# A"}, {Label: "Drawing", Value: "<svg/>"}}
	MarkFields(&Tool{MarkdownFields: []string{"Text"}, PictureFields: []string{"Drawing"}}, fs)
	if fs[0].Markdown || fs[0].Picture || !fs[1].Markdown || fs[1].Picture || fs[2].Markdown || !fs[2].Picture {
		t.Fatalf("%+v", fs)
	}
	gone := []ActionField{{Label: "Text", Value: "# A"}}
	MarkFields(nil, gone)
	if gone[0].Markdown {
		t.Fatal("marked without a tool")
	}
}

// TestAreas: a tool that is nothing without one of the person's areas
// (Whole) is not offered, loaded or run while that area is off, and a
// call to it is told which area it is kept out of; a tool only partly
// about the area (Part) or not at all (Never) stays. A module whose
// services reach an area refuses a tool that does not say how it stands
// to it, and Areas takes only the four areas and the three answers.
func TestAreas(t *testing.T) {
	run := func(context.Context, *Call) (Result, error) { return Result{Text: "ok"}, nil }
	whole, part, never := fake("whole", run), fake("part", run), fake("never", run)
	whole.Areas, part.Areas, never.Areas = Areas{AreaFiles: Whole}, Areas{AreaFiles: Part}, Areas{AreaFiles: Never}
	both := fake("both", run)
	both.Areas = Areas{AreaMail: Whole, AreaFiles: Whole}
	reg, err := NewRegistry(Module{Name: "m", Reach: []string{AreaFiles}, Tools: []*Tool{whole, part, never, both}})
	if err != nil {
		t.Fatal(err)
	}
	names := func(o Offer) string {
		var out []string
		for _, t := range o.Tools {
			out = append(out, t.Name)
		}
		return strings.Join(out, ",")
	}
	if got := names(reg.Offer(nil, nil)); got != "whole,part,never,both" {
		t.Fatalf("all on: %s", got)
	}
	off := map[string]string{PersonOff(AreaFiles): "off"}
	if got := names(reg.Offer(nil, off)); got != "part,never" {
		t.Fatalf("files off: %s", got)
	}
	if _, ok := reg.Offered("whole", off); ok {
		t.Fatal("a tool that is nothing without Files can be called with Files off")
	}
	if got := names(reg.Offer(nil, map[string]string{PersonOff(AreaMail): "off"})); got != "whole,part,never" {
		t.Fatalf("mail off: %s", got)
	}
	if got := reg.NotOffered("whole", off); got != "Could not: the Copilot is kept out of their files." {
		t.Fatalf("the refusal: %q", got)
	}
	// The first area off, in the settings' order.
	if got := reg.NotOffered("both", map[string]string{PersonOff(AreaFiles): "off", PersonOff(AreaMail): "off"}); got != "Could not: the Copilot is kept out of their mail." {
		t.Fatalf("the refusal with two off: %q", got)
	}
	if got := reg.NotOffered("nonesuch", off); got != "Could not: there is no tool nonesuch." {
		t.Fatalf("no such tool: %q", got)
	}
	if got := reg.NotOffered("part", off); got != "Could not: there is no tool part." {
		t.Fatalf("a tool that is offered: %q", got)
	}
	c := &Call{Settings: off}
	if !c.Off(AreaFiles) || c.Off(AreaMail) || (&Call{}).Off(AreaFiles) {
		t.Fatal("Call.Off")
	}
	if msg, _ := Refusal(SwitchedOff(AreaCalendar)); msg != "Could not: the Copilot is kept out of their calendar, contacts and tasks" {
		t.Fatalf("SwitchedOff: %q", msg)
	}

	silent := fake("silent", run)
	if _, err := NewRegistry(Module{Name: "m", Reach: []string{AreaFiles, AreaNotes}, Tools: []*Tool{silent}}); err == nil || !strings.Contains(err.Error(), "does not say how it stands") {
		t.Fatalf("a tool silent about its module's areas: %v", err)
	}
	wrong := fake("wrong", run)
	wrong.Areas = Areas{"deck": Whole}
	if _, err := NewRegistry(Module{Name: "m", Tools: []*Tool{wrong}}); err == nil || !strings.Contains(err.Error(), "not one of the person's areas") {
		t.Fatalf("an area that is none of the four: %v", err)
	}
	zero := fake("zero", run)
	zero.Areas = Areas{AreaFiles: 0}
	if _, err := NewRegistry(Module{Name: "m", Tools: []*Tool{zero}}); err == nil || !strings.Contains(err.Error(), "Never, Part or Whole") {
		t.Fatalf("no answer for an area: %v", err)
	}
}

// TestActionEndedHalfWay: a confirmed action that ran out of time or met
// a server failure is told as perhaps done, never as not done; one the
// server failed before running is an error, so its card can be confirmed
// again.
func TestActionEndedHalfWay(t *testing.T) {
	action := func(name string, run func(context.Context, *Call) (Result, error)) *Tool {
		a := fake(name, run)
		a.Kind, a.Timeout = Action, 50*time.Millisecond
		a.Propose = func(context.Context, *Call) (Proposal, error) { return Proposal{Summary: name}, nil }
		return a
	}
	run := NewRunner(Slots, quiet())
	slow := action("slow_send", func(ctx context.Context, _ *Call) (Result, error) { <-ctx.Done(); return Result{}, ctx.Err() })
	lost := action("lost_send", func(context.Context, *Call) (Result, error) { return Result{}, errors.New("connection reset") })
	for _, a := range []*Tool{slow, lost} {
		o, err := run.Act(context.Background(), pending(a, nil), nil)
		if err != nil || o.State != "failed" || strings.HasPrefix(o.Text, "Could not") || !strings.Contains(o.Text, "may be done, in whole or in part") ||
			!strings.Contains(o.Note, "may be done") {
			t.Errorf("%s: %+v %v", a.Name, o, err)
		}
	}
	lost.Propose = func(context.Context, *Call) (Proposal, error) { return Proposal{}, errors.New("db down") }
	if _, err := run.Act(context.Background(), pending(lost, nil), nil); err == nil {
		t.Error("a failure before the run was given as an outcome")
	}
}

// TestResultsCanBeStored: what a tool returns, and a card's fields, hold
// no broken UTF-8 and no NUL, which Postgres refuses.
func TestResultsCanBeStored(t *testing.T) {
	broken := "caf\xc3 and\x00 more"
	read := fake("read_broken", func(context.Context, *Call) (Result, error) { return Result{Text: broken, Note: broken}, nil })
	run := NewRunner(Slots, quiet())
	out, err := run.Read(context.Background(), []Pending{pending(read, nil)}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	const want = "caf\uFFFD and more"
	if out[0].Text != want || out[0].Note != want {
		t.Errorf("result %+v", out[0])
	}
	act := fake("write_broken", read.Run)
	act.Kind = Action
	act.Propose = func(context.Context, *Call) (Proposal, error) {
		return Proposal{Summary: "Write", Fields: []ActionField{{Label: "Text", Value: broken}}}, nil
	}
	prop, _, err := run.Propose(context.Background(), pending(act, nil))
	if err != nil || prop.Fields[0].Value != want {
		t.Errorf("card %+v %v", prop, err)
	}
}

// TestPartly: a refusal after something was done says what was done.
func TestPartly(t *testing.T) {
	msg, ok := Refusal(Partly("the form is made, but its questions are not saved", fault.Invalid("x", "Too many")))
	if !ok || msg != "Could not: the form is made, but its questions are not saved: Too many" {
		t.Errorf("%q %v", msg, ok)
	}
	down := errors.New("db down")
	if err := Partly("made", down); !errors.Is(err, down) {
		t.Error(err)
	} else if _, ok := Refusal(err); ok {
		t.Error("a server failure became a refusal")
	}
}

// TestDayEnd: a day ends at 23:59 by the clock, also where the clocks
// change in it.
func TestDayEnd(t *testing.T) {
	z, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	for _, day := range []string{"2027-03-14", "2027-07-01", "2027-11-07"} {
		d, ok := ParseDay(day, z)
		if got := DayEnd(d).Format("2006-01-02T15:04"); !ok || got != day+"T23:59" {
			t.Errorf("%s ends at %s", day, got)
		}
	}
}
