package copilot

import (
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/copilot/tool"
	"hearth/internal/db/store"
	"hearth/internal/llm"
	"hearth/internal/llm/llmtest"
	"hearth/internal/testenv"
)

// The Copilot always answers (wrapup.go; docs/plans/copilot-always-answers.md):
// the wrap-up at the step limit, the time limit and the context budget,
// with what was found and where it looked; Continue after each way a run
// can end early (a limit, the person's stop or the connection's, a tool
// cut short), from the stored messages and without searching again; and
// the current turn's results shortened once they pass their budget.

// alwaysEnv is a Service on the test database and the stand-in model,
// with two tools of its own: find (a short result citing one source, as
// a search gives) and read_big (a long result, as a read gives).
type alwaysEnv struct {
	s      *Service
	stand  *llmtest.Server
	p      Person
	mu     sync.Mutex
	onFind func() // called as find runs (the time test moves the clock)
	// big is how long read_big's result is.
	big int
}

func newAlwaysEnv(t *testing.T) *alwaysEnv {
	t.Helper()
	pool := testenv.Postgres(t)
	ctx := context.Background()
	e := &alwaysEnv{stand: llmtest.New(), big: 10_000}
	srv := httptest.NewServer(e.stand)
	t.Cleanup(srv.Close)
	e.s = New(Deps{Pool: pool, LLM: llm.New(srv.URL, llmtest.Key), Log: slog.New(slog.DiscardHandler)})
	if _, err := e.s.SetAdmin(ctx, CopilotAdmin{Enabled: true, Model: "standin"}); err != nil {
		t.Fatal(err)
	}
	find := testTool("find", func(ctx context.Context, c *tool.Call) (tool.Result, error) {
		e.mu.Lock()
		on := e.onFind
		e.mu.Unlock()
		if on != nil {
			on()
		}
		q := c.Args.Str("query")
		n, err := c.Sources.Number(ctx, "file", q, "mail "+q, "/files/all/"+q, "")
		return tool.Result{Text: "[" + strconv.Itoa(n) + "] mail " + q + " (a recruiter)", Note: "1 found"}, err
	})
	readBig := testTool("read_big", func(_ context.Context, c *tool.Call) (tool.Result, error) {
		head := "Part " + strconv.Itoa(int(c.Args.Num("part"))) + ": "
		return tool.Result{Text: head + strings.Repeat("x", e.big-len(head))}, nil
	})
	readBig.MaxResult = tool.MaxResultCap
	wait := testTool("wait", func(ctx context.Context, _ *tool.Call) (tool.Result, error) {
		<-ctx.Done()
		return tool.Result{}, ctx.Err()
	})
	wait.Timeout = 30 * time.Second
	reg, err := tool.NewRegistry(tool.Module{Name: "test", Tools: []*tool.Tool{find, readBig, wait}})
	if err != nil {
		t.Fatal(err)
	}
	e.s.tools = reg
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('tess', 'x', decode(repeat('cd', 32), 'hex')) RETURNING id`).Scan(&e.p.ID); err != nil {
		t.Fatal(err)
	}
	e.p.Username = "tess"
	return e
}

// told is a turn as streamed: its text, its chat and its done event.
type told struct {
	text string
	chat int64
	done TurnEvent
}

func collect(into *told) Emit {
	var mu sync.Mutex
	return func(e TurnEvent) {
		mu.Lock()
		defer mu.Unlock()
		switch e.Type {
		case "text":
			into.text += e.Text
		case "chat":
			into.chat = e.Chat.ID
		case "done":
			into.done = e
		}
	}
}

func (e *alwaysEnv) send(t *testing.T, text string) told {
	t.Helper()
	var got told
	if err := e.s.Send(context.Background(), e.p, SendRequest{Text: text}, collect(&got)); err != nil {
		t.Fatal(err)
	}
	return got
}

func (e *alwaysEnv) cont(t *testing.T, chat, run int64) (told, error) {
	t.Helper()
	var got told
	err := e.s.Continue(context.Background(), e.p, chat, run, collect(&got))
	return got, err
}

// searching is a script that searches again at every step and, at the
// wrap-up, answers from the results with what it did not find.
func searching(r llmtest.Request) llmtest.Reply {
	if r.ToolChoice == "none" {
		return llmtest.Reply{Text: "Found the recruiter's mail [1]. The appointment itself is not in your mail; I searched it 15 times."}
	}
	n := 0
	for _, m := range r.Messages {
		n += len(m.ToolCalls)
	}
	return llmtest.Reply{Calls: []llmtest.Call{{Name: "find", Args: map[string]any{"query": "q" + strconv.Itoa(n)}}}}
}

func TestWrapUpAtTheStepLimit(t *testing.T) {
	e := newAlwaysEnv(t)
	e.stand.Script = searching
	got := e.send(t, "Find the job appointment in my mail")
	reqs := e.stand.Requests()
	if len(reqs) != maxSteps {
		t.Fatalf("%d model calls, want the limit %d", len(reqs), maxSteps)
	}
	for i, r := range reqs[:maxSteps-1] {
		if r.ToolChoice != "" {
			t.Fatalf("call %d had tool choice %q", i+1, r.ToolChoice)
		}
	}
	// The wrap-up: the same tools declared, none to be called, and the
	// instruction last.
	last := reqs[maxSteps-1]
	if last.ToolChoice != "none" || len(last.Tools) != len(reqs[0].Tools) || last.Messages[len(last.Messages)-1].Text() != wrapUpText(unfinishedSteps) {
		t.Fatalf("wrap-up request: choice %q, %d tools, last %q", last.ToolChoice, len(last.Tools), last.Messages[len(last.Messages)-1].Text())
	}
	if !strings.HasPrefix(got.text, "Found the recruiter's mail [1].") || strings.Contains(got.text, "Ask again") {
		t.Fatalf("answer %q", got.text)
	}
	if d := got.done.Run; d == nil || d.State != "done" || d.Unfinished != unfinishedSteps || d.Steps != maxSteps {
		t.Fatalf("done %+v", got.done.Run)
	}
	c, err := e.s.Chat(context.Background(), e.p.ID, got.chat, View{})
	if err != nil {
		t.Fatal(err)
	}
	if r := c.Turns[0].Runs[0]; r.Unfinished != unfinishedSteps || r.State != "done" {
		t.Fatalf("run as listed %+v", r)
	}
	if a := c.Items[len(c.Items)-1]; a.Kind != "answer" || a.Text != got.text {
		t.Fatalf("stored answer %+v", a)
	}

	// Continue: one more model call (nothing searched again), which
	// reads the wrap-up and then the instruction to go on.
	e.stand.Script = func(r llmtest.Request) llmtest.Reply {
		m := r.Messages
		if m[len(m)-1].Text() == goOnLooking && m[len(m)-2].Role == "assistant" && r.ToolChoice == "" {
			return llmtest.Reply{Text: "It is on Tuesday at 10:00 [1]."}
		}
		return llmtest.Reply{Text: "wrong conversation"}
	}
	more, err := e.cont(t, got.chat, got.done.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if more.text != "It is on Tuesday at 10:00 [1]." || len(e.stand.Requests()) != maxSteps+1 {
		t.Fatalf("continued: %q after %d calls", more.text, len(e.stand.Requests()))
	}
	if d := more.done.Run; d == nil || d.State != "done" || d.Unfinished != "" {
		t.Fatalf("continued run %+v", more.done.Run)
	}
	c, _ = e.s.Chat(context.Background(), e.p.ID, got.chat, View{})
	var answers []string
	for _, it := range c.Items {
		if it.Kind == "answer" && it.Text != "" {
			answers = append(answers, it.Text)
		}
	}
	if len(answers) != 2 || answers[0] != got.text || answers[1] != more.text || c.Turns[0].Runs[0].Unfinished != "" || c.Busy {
		t.Fatalf("after continuing: %q %+v", answers, c.Turns[0].Runs[0])
	}
	// A finished run cannot be continued, nor one a question follows.
	if _, err := e.cont(t, got.chat, got.done.Run.ID); !errors.Is(err, errNoContinue) {
		t.Fatalf("continuing a finished run: %v", err)
	}
}

func TestWrapUpWithNothingWritten(t *testing.T) {
	e := newAlwaysEnv(t)
	// A model that only ever calls tools, the wrap-up's tool choice
	// notwithstanding: its calls are dropped and Hearth says where it
	// looked.
	e.stand.Script = func(r llmtest.Request) llmtest.Reply {
		return llmtest.Reply{Calls: []llmtest.Call{{Name: "find", Args: map[string]any{"query": "appointment"}}}}
	}
	got := e.send(t, "Find the appointment")
	// (The test's own tool has no place to name.)
	if got.text != "I could not find an answer to this." || got.done.Run.Unfinished != unfinishedSteps {
		t.Fatalf("answer %q, run %+v", got.text, got.done.Run)
	}
}

func TestWrapUpAtTheTimeLimit(t *testing.T) {
	e := newAlwaysEnv(t)
	e.stand.Script = searching
	// Each search takes a minute of the turn's clock.
	var mu sync.Mutex
	clock := time.Now()
	e.s.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	e.onFind = func() { mu.Lock(); clock = clock.Add(time.Minute); mu.Unlock() }
	got := e.send(t, "Find the appointment")
	reqs := e.stand.Requests()
	// Two rounds of searching take the turn's two minutes: the third
	// call wraps up.
	if len(reqs) != 3 || reqs[2].ToolChoice != "none" || reqs[2].Messages[len(reqs[2].Messages)-1].Text() != wrapUpText(unfinishedTime) {
		t.Fatalf("%d calls, the last %+v", len(reqs), reqs[len(reqs)-1].ToolChoice)
	}
	if got.done.Run.Unfinished != unfinishedTime || !strings.HasPrefix(got.text, "Found") {
		t.Fatalf("answer %q, run %+v", got.text, got.done.Run)
	}
}

func TestLongTurnsAreShortened(t *testing.T) {
	e := newAlwaysEnv(t)
	// Reads 10 000 characters a round until the wrap-up.
	e.stand.Script = func(r llmtest.Request) llmtest.Reply {
		if r.ToolChoice == "none" {
			return llmtest.Reply{Text: "Read it all."}
		}
		n := 0
		for _, m := range r.Messages {
			n += len(m.ToolCalls)
		}
		return llmtest.Reply{Calls: []llmtest.Call{{Name: "read_big", Args: map[string]any{"part": n + 1}}}}
	}
	got := e.send(t, "Read the long thread")
	reqs := e.stand.Requests()
	if len(reqs) != maxSteps || got.done.Run.Unfinished != unfinishedSteps {
		t.Fatalf("%d calls, run %+v", len(reqs), got.done.Run)
	}
	sent, whole := 0, 0
	prev := []string(nil)
	for i, r := range reqs {
		var results []string
		size := 0
		for _, m := range r.Messages {
			if m.Role == "tool" {
				results = append(results, m.Text())
				size += len(m.Text())
			}
		}
		sent += size
		whole += i * e.big
		// The newest round's result is whole; the total stays near the
		// budget (the newest whole, the rest within it).
		if len(results) > 0 && len(results[len(results)-1]) != e.big {
			t.Fatalf("call %d: the newest result was shortened", i+1)
		}
		if size > freshBudget+e.big {
			t.Fatalf("call %d sent %d characters of results", i+1, size)
		}
		// Once shortened, a result stays as it was sent: the requests'
		// beginning changes only where a result was shortened.
		for j, p := range prev {
			if strings.Contains(p, "(Shortened:") && results[j] != p {
				t.Fatalf("call %d: result %d changed after it was shortened", i+1, j+1)
			}
		}
		prev = results
	}
	last := reqs[maxSteps-1]
	var first string
	for _, m := range last.Messages {
		if m.Role == "tool" {
			first = m.Text()
			break
		}
	}
	if !strings.HasPrefix(first, "Part 1: ") || !strings.Contains(first, `call read_big again with {"part":1}`) || len(first) > shortResult+200 {
		t.Fatalf("the first result as sent last: %q", first[:min(len(first), 300)])
	}
	t.Logf("tool results sent over %d calls: %d characters, %d without shortening (%.0f%% less)", len(reqs), sent, whole, 100*(1-float64(sent)/float64(whole)))
}

func TestWrapUpOverTheContextBudget(t *testing.T) {
	e := newAlwaysEnv(t)
	e.big = 90_000
	// One round reads two very long results at once.
	e.stand.Script = func(r llmtest.Request) llmtest.Reply {
		if r.ToolChoice == "none" {
			return llmtest.Reply{Text: "Too much to read; here is the start."}
		}
		return llmtest.Reply{Calls: []llmtest.Call{{Name: "read_big", Args: map[string]any{"part": 1}}, {Name: "read_big", Args: map[string]any{"part": 2}}}}
	}
	got := e.send(t, "Read both")
	if n := len(e.stand.Requests()); n != 2 || got.done.Run.Unfinished != unfinishedContext {
		t.Fatalf("%d calls, run %+v", n, got.done.Run)
	}
}

// TestContinueAfterAStop: an answer cut off part way (the person's stop,
// or the connection going away: the request's context ends either way)
// is kept and marked; Continue carries it on as the model's own words.
// A tool call the stop cut short reads as such, to be called again.
func TestContinueAfterAStop(t *testing.T) {
	e := newAlwaysEnv(t)
	e.stand.Script = func(r llmtest.Request) llmtest.Reply {
		return llmtest.Reply{Text: strings.Repeat("word ", 300)}
	}
	e.stand.SetDelay(5 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	var got told
	var once sync.Once
	emit := collect(&got)
	err := e.s.Send(ctx, e.p, SendRequest{Text: "Write a lot"}, func(ev TurnEvent) {
		emit(ev)
		if ev.Type == "text" {
			once.Do(func() { go func() { time.Sleep(50 * time.Millisecond); cancel() }() })
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.done.Run == nil || got.done.Run.State != "stopped" {
		t.Fatalf("done %+v", got.done.Run)
	}
	// (The stand-in's pace stays as it is: the stopped answer's handler
	// may still be reading it, a data race under -race.)
	e.stand.Script = func(r llmtest.Request) llmtest.Reply {
		m := r.Messages
		if m[len(m)-1].Text() == goOnCut && m[len(m)-2].Role == "assistant" && strings.HasPrefix(m[len(m)-2].Text(), "word ") {
			return llmtest.Reply{Text: "and the end."}
		}
		return llmtest.Reply{Text: "wrong conversation"}
	}
	more, err := e.cont(t, got.chat, got.done.Run.ID)
	if err != nil || more.text != "and the end." || more.done.Run.State != "done" {
		t.Fatalf("continued %q %v %+v", more.text, err, more.done.Run)
	}
	// Read back, the answer cut off and its rest are one answer.
	c, _ := e.s.Chat(context.Background(), e.p.ID, got.chat, View{})
	if a := c.Items[len(c.Items)-1]; a.Kind != "answer" || !strings.HasPrefix(a.Text, "word ") || !strings.HasSuffix(a.Text, " and the end.") || c.Items[len(c.Items)-2].Kind != "user" {
		t.Fatalf("read back: %+v", c.Items)
	}

	// A tool cut short: on going on, it reads as cut short.
	ctx, cancel = context.WithCancel(context.Background())
	e.stand.Script = func(r llmtest.Request) llmtest.Reply {
		if last := r.Messages[len(r.Messages)-1]; last.Role == "user" && last.Text() == "Wait for it" {
			return llmtest.Reply{Calls: []llmtest.Call{{Name: "wait"}}}
		}
		for _, m := range r.Messages {
			if m.Role == "tool" && m.Text() == interrupted {
				return llmtest.Reply{Text: "Asked again."}
			}
		}
		return llmtest.Reply{Text: "wrong conversation"}
	}
	got = told{}
	emit = collect(&got)
	err = e.s.Send(ctx, e.p, SendRequest{Chat: got.chat, Text: "Wait for it"}, func(ev TurnEvent) {
		emit(ev)
		if ev.Type == "step" && ev.Step.State == "running" {
			go func() { time.Sleep(50 * time.Millisecond); cancel() }()
		}
	})
	if err != nil || got.done.Run == nil || got.done.Run.State != "stopped" {
		t.Fatalf("stopped in a tool: %v %+v", err, got.done.Run)
	}
	more, err = e.cont(t, got.chat, got.done.Run.ID)
	if err != nil || more.text != "Asked again." {
		r := e.stand.Requests()
		t.Fatalf("continued after a tool cut short: %q %v; sent %+v", more.text, err, r[len(r)-1].Messages)
	}
}

// TestContinuePassesOverAProposal: an answer stopped with an action on
// its card goes on without it: the card cannot be confirmed any more, so
// the model proposing it again makes no second one. The answer goes on
// with a model the admins still offer.
func TestContinuePassesOverAProposal(t *testing.T) {
	e := newAlwaysEnv(t)
	posted := 0
	post := testTool("post", func(context.Context, *tool.Call) (tool.Result, error) {
		posted++
		return tool.Result{Text: "Posted."}, nil
	})
	post.Kind, post.Parallel = tool.Action, false
	post.Propose = func(context.Context, *tool.Call) (tool.Proposal, error) {
		return tool.Proposal{Summary: "Post", Fields: []tool.ActionField{}}, nil
	}
	wait := testTool("wait", func(ctx context.Context, _ *tool.Call) (tool.Result, error) {
		<-ctx.Done()
		return tool.Result{}, ctx.Err()
	})
	reg, err := tool.NewRegistry(tool.Module{Name: "test", Tools: []*tool.Tool{post, wait}})
	if err != nil {
		t.Fatal(err)
	}
	e.s.tools = reg
	e.stand.Script = func(r llmtest.Request) llmtest.Reply {
		for _, m := range r.Messages {
			if m.Role == "tool" && strings.Contains(m.Text(), "did not confirm this") {
				return llmtest.Reply{Text: "Left it, as " + r.Model + "."}
			}
		}
		return llmtest.Reply{Calls: []llmtest.Call{{Name: "post"}, {Name: "wait"}}}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var got told
	var action int64
	emit := collect(&got)
	err = e.s.Send(ctx, e.p, SendRequest{Text: "Post it and look"}, func(ev TurnEvent) {
		emit(ev)
		if ev.Type == "action" {
			action = ev.Action.ID
		}
		if ev.Type == "step" && ev.Step.State == "running" {
			go func() { time.Sleep(50 * time.Millisecond); cancel() }()
		}
	})
	if err != nil || action == 0 || got.done.Run == nil || got.done.Run.State != "stopped" {
		t.Fatalf("stopped with a proposal: %v, action %d, %+v", err, action, got.done.Run)
	}
	if _, err := e.s.SetAdmin(context.Background(), CopilotAdmin{Enabled: true, Model: "standin-large"}); err != nil {
		t.Fatal(err)
	}
	more, err := e.cont(t, got.chat, got.done.Run.ID)
	if err != nil || more.text != "Left it, as standin-large." {
		t.Fatalf("continued: %q %v", more.text, err)
	}
	if err := e.s.Decide(context.Background(), e.p, got.chat, action, true, func(TurnEvent) {}); !errors.Is(err, ErrNoAction) || posted != 0 {
		t.Fatalf("the card confirmed after that: %v, posted %d", err, posted)
	}
	// The hold for a decision is given only while the action waits, so of
	// two tabs that both saw it waiting one runs it.
	if _, err := e.s.q.ResumeCopilotRun(context.Background(), store.ResumeCopilotRunParams{BusyUntil: new(time.Now().Add(time.Minute)),
		Run: got.done.Run.ID, ID: got.chat, UserID: e.p.ID, Action: action}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("held for an action already decided: %v", err)
	}
}

// TestSettingsKeepAMemorySavedMeanwhile: a setting changed while the
// Copilot saves a memory changes that setting alone.
func TestSettingsKeepAMemorySavedMeanwhile(t *testing.T) {
	e := newAlwaysEnv(t)
	ctx := context.Background()
	on, off := true, false
	if _, err := e.s.SetPersonal(ctx, e.p.ID, CopilotChange{WebSearch: &on}); err != nil {
		t.Fatal(err)
	}
	tx, err := e.s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := store.New(tx).SetCopilotMemory(ctx, store.SetCopilotMemoryParams{UserID: e.p.ID, Memory: "Likes tea."}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.s.SetPersonal(ctx, e.p.ID, CopilotChange{WebSearch: &off})
		done <- err
	}()
	time.Sleep(200 * time.Millisecond) // it has read, or waits to
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if u, err := e.s.For(ctx, e.p.ID); err != nil || u.Memory != "Likes tea." || u.WebSearch {
		t.Fatalf("after both: %+v %v", u, err)
	}
}

func TestWrapReason(t *testing.T) {
	for _, c := range []struct {
		call    int
		took    time.Duration
		results int
		want    string
	}{
		{0, 0, 0, ""},
		{maxSteps - 2, turnTime - time.Second, contextBudget, ""},
		{maxSteps - 1, 0, 0, unfinishedSteps},
		{3, turnTime, 0, unfinishedTime},
		{3, 0, contextBudget + 1, unfinishedContext},
	} {
		if got := wrapReason(c.call, c.took, c.results); got != c.want {
			t.Errorf("wrapReason(%d, %v, %d) = %q, want %q", c.call, c.took, c.results, got, c.want)
		}
	}
}

// TestSilentEndIsAskedForTheAnswer: a model that ends after its tools
// without a word is asked once to answer from the results; the run is
// done, not unfinished, and the empty end is not stored.
func TestSilentEndIsAskedForTheAnswer(t *testing.T) {
	e := newAlwaysEnv(t)
	e.stand.Script = func(r llmtest.Request) llmtest.Reply {
		switch {
		case r.ToolChoice == "none":
			return llmtest.Reply{Text: "The mail is from a recruiter [1]."}
		case r.Messages[len(r.Messages)-1].Role == "tool":
			return llmtest.Reply{}
		}
		return llmtest.Reply{Calls: []llmtest.Call{{Name: "find", Args: map[string]any{"query": "x"}}}}
	}
	got := e.send(t, "Who wrote?")
	reqs := e.stand.Requests()
	if len(reqs) != 3 || reqs[2].Messages[len(reqs[2].Messages)-1].Text() != wrapUpText(wrapEmpty) || got.text != "The mail is from a recruiter [1]." {
		t.Fatalf("%d calls, answer %q", len(reqs), got.text)
	}
	if d := got.done.Run; d.State != "done" || d.Unfinished != "" {
		t.Fatalf("run %+v", d)
	}
	c, _ := e.s.Chat(context.Background(), e.p.ID, got.chat, View{})
	n := 0
	for _, it := range c.Items {
		if it.Kind == "answer" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d answers stored", n)
	}
}

// TestWrapUpRealModels: the wrap-up with real models through LiteLLM
// (it costs a little): COPILOT_LITELLM_URL, COPILOT_LITELLM_KEY_FILE and
// COPILOT_MODELS (a comma list; every chat model the admins allow). Each
// is asked for an appointment its mail does not hold; the first search
// takes the turn's whole time, so the next call is the wrap-up, with the
// tools declared and tool choice "none". Each must answer in words, with
// no failed call, citing what it found.
func TestWrapUpRealModels(t *testing.T) {
	url, keyFile, models := os.Getenv("COPILOT_LITELLM_URL"), os.Getenv("COPILOT_LITELLM_KEY_FILE"), os.Getenv("COPILOT_MODELS")
	if url == "" || keyFile == "" || models == "" {
		t.Skip("COPILOT_LITELLM_URL, COPILOT_LITELLM_KEY_FILE and COPILOT_MODELS not set")
	}
	key, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	e := newAlwaysEnv(t)
	e.s.llm = llm.New(url, strings.TrimSpace(string(key)))
	var mu sync.Mutex
	clock := time.Now()
	e.s.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	e.onFind = func() { mu.Lock(); clock = clock.Add(turnTime); mu.Unlock() }
	for _, model := range strings.Split(models, ",") {
		t.Run(model, func(t *testing.T) {
			if _, err := e.s.SetAdmin(context.Background(), CopilotAdmin{Enabled: true, Model: model}); err != nil {
				t.Fatal(err)
			}
			var got told
			err := e.s.Send(context.Background(), e.p, SendRequest{Text: "Use the find tool to look for the confirmation of my job interview with Halcyon Recruiting in my mail. When is it?"}, collect(&got))
			if err != nil {
				t.Fatal(err)
			}
			d := got.done.Run
			t.Logf("%s: %s, %d calls, unfinished %q: %s", model, d.State, d.Steps, d.Unfinished, strings.ReplaceAll(got.text, "\n", " "))
			if d.State != "done" || strings.TrimSpace(got.text) == "" {
				t.Errorf("%s: run %+v, answer %q", model, d, got.text)
			}
		})
	}
}

// TestLookedInPlainWords: Hearth's own wrap-up names places, never tools.
func TestLookedInPlainWords(t *testing.T) {
	for _, c := range []struct {
		calls [][2]string // tool name, area
		want  string
	}{
		{nil, "I could not find an answer to this."},
		{[][2]string{{"search_mail", "mail"}}, "I could not find an answer to this. I looked in your mail."},
		{[][2]string{{"search_mail", "mail"}, {"read_mail", "mail"}, {"search_files", "files"}, {"list_events", "pim"}},
			"I could not find an answer to this. I looked in your mail, files and calendar."},
		{[][2]string{{"search_contacts", "pim"}, {"list_tasks", "pim"}, {"web_search", "web"}, {"pubmed_search", "literature"}},
			"I could not find an answer to this. I looked in your contacts and tasks, on the web and in PubMed."},
		{[][2]string{{"draw_figure", "figures"}}, "I could not find an answer to this."},
	} {
		var own, outside []string
		for _, call := range c.calls {
			own, outside = addPlace(own, outside, call[0], call[1])
		}
		if got := lookedInText(own, outside); got != c.want {
			t.Errorf("%v: %q, want %q", c.calls, got, c.want)
		}
	}
}
