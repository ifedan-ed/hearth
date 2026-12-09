package copilot

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/llm/llmtest"
)

// Titles that follow the conversation (retitle.go): a chat moving to a
// new subject is named again in the background, KEEP keeps the title, a
// chat the person renamed is never checked, checks wait for new
// questions and a quiet gap, the answer and the next question never wait
// for a check, and a failing title model changes nothing.

// titledEnv is alwaysEnv with a title model and a clock the test moves.
type titledEnv struct {
	*alwaysEnv
	mu    sync.Mutex
	clock time.Time
	// check answers the title checks (the digest the model read); first
	// is a new chat's title.
	check func(digest string) llmtest.Reply
	first string
}

func newTitledEnv(t *testing.T) *titledEnv {
	t.Helper()
	e := &titledEnv{alwaysEnv: newAlwaysEnv(t), clock: time.Now(), first: "Stock levels"}
	e.check = func(string) llmtest.Reply { return llmtest.Reply{Text: "KEEP"} }
	e.s.now = func() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.clock }
	e.stand.Script = func(r llmtest.Request) llmtest.Reply {
		switch sys := r.Messages[0].Text(); {
		case strings.HasPrefix(sys, retitleSystem):
			e.mu.Lock()
			check := e.check
			e.mu.Unlock()
			return check(r.Messages[len(r.Messages)-1].Text())
		case strings.HasPrefix(sys, titleSystem):
			return llmtest.Reply{Text: e.first}
		}
		return llmtest.Reply{Text: "Here is what I found about that, in a few lines."}
	}
	if _, err := e.s.SetTitleModel(context.Background(), "standin"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.s.Wait)
	return e
}

// later moves the clock on.
func (e *titledEnv) later(d time.Duration) {
	e.mu.Lock()
	e.clock = e.clock.Add(d)
	e.mu.Unlock()
}

// ask sends a question to chat (0: a new chat), waits for the title check
// it may have started, and returns the chat.
func (e *titledEnv) ask(t *testing.T, chat int64, text string) int64 {
	t.Helper()
	var got told
	if err := e.s.Send(context.Background(), e.p, SendRequest{Chat: chat, Text: text}, collect(&got)); err != nil {
		t.Fatal(err)
	}
	e.s.Wait()
	return got.chat
}

func (e *titledEnv) title(t *testing.T, chat int64) string {
	t.Helper()
	c, err := e.s.chatOf(context.Background(), e.p.ID, chat)
	if err != nil {
		t.Fatal(err)
	}
	return c.Title
}

// checks is how many title checks the model was asked for.
func (e *titledEnv) checks() int {
	n := 0
	for _, r := range e.stand.Requests() {
		if strings.HasPrefix(r.Messages[0].Text(), retitleSystem) {
			n++
		}
	}
	return n
}

func TestRetitleFollowsTheConversation(t *testing.T) {
	e := newTitledEnv(t)
	var digest string
	e.check = func(d string) llmtest.Reply {
		digest = d
		if strings.Contains(d, "holiday") {
			return llmtest.Reply{Text: "\"Holiday in Spain.\""}
		}
		return llmtest.Reply{Text: "KEEP"}
	}
	chat := e.ask(t, 0, "what changed in the stock levels")
	if got := e.title(t, chat); got != "Stock levels" {
		t.Fatalf("first title %q", got)
	}
	// One new question is not enough for a check, however long after.
	e.later(time.Hour)
	e.ask(t, chat, "plan my holiday in Spain")
	if e.checks() != 0 || e.title(t, chat) != "Stock levels" {
		t.Fatalf("checked after one question: %d checks, %q", e.checks(), e.title(t, chat))
	}
	// Two new questions and the gap passed: checked, and named again.
	e.ask(t, chat, "which holiday flights leave from Lagos")
	if e.checks() != 1 || e.title(t, chat) != "Holiday in Spain" {
		t.Fatalf("after the change of subject: %d checks, %q", e.checks(), e.title(t, chat))
	}
	// The model read the title, the latest questions oldest first and the
	// answer's opening.
	for _, want := range []string{"Title now: Stock levels", "- what changed in the stock levels\n- plan my holiday in Spain\n- which holiday flights leave from Lagos\n",
		"The latest answer begins:\nHere is what I found"} {
		if !strings.Contains(digest, want) {
			t.Fatalf("the digest has no %q:\n%s", want, digest)
		}
	}
	// Questions inside the gap are not checked; once it has passed, the
	// next answer is, and KEEP keeps the title.
	e.check = func(string) llmtest.Reply { return llmtest.Reply{Text: "KEEP"} }
	e.later(time.Minute)
	e.ask(t, chat, "one more")
	e.ask(t, chat, "and another")
	if e.checks() != 1 {
		t.Fatalf("checked inside the gap: %d checks", e.checks())
	}
	e.later(retitleGap)
	e.ask(t, chat, "and the last")
	if e.checks() != 2 || e.title(t, chat) != "Holiday in Spain" {
		t.Fatalf("KEEP: %d checks, %q", e.checks(), e.title(t, chat))
	}
}

func TestRetitleLeavesRenamedChats(t *testing.T) {
	e := newTitledEnv(t)
	e.check = func(string) llmtest.Reply { return llmtest.Reply{Text: "Something else"} }
	chat := e.ask(t, 0, "what changed in the stock levels")
	mine := "My stock notes"
	if _, err := e.s.Patch(context.Background(), e.p.ID, chat, ChatPatch{Title: &mine}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"two", "three", "four"} {
		e.later(time.Hour)
		e.ask(t, chat, q)
	}
	if e.checks() != 0 || e.title(t, chat) != mine {
		t.Fatalf("a renamed chat: %d checks, %q", e.checks(), e.title(t, chat))
	}
}

func TestRetitleNeverDelaysTheAnswer(t *testing.T) {
	e := newTitledEnv(t)
	// A title model that takes two seconds to answer.
	e.check = func(string) llmtest.Reply {
		time.Sleep(2 * time.Second)
		return llmtest.Reply{Text: "Slow title"}
	}
	chat := e.ask(t, 0, "one")
	e.later(time.Hour)
	e.ask(t, chat, "two")
	// This answer starts the check; it and the next question are back
	// long before the check is.
	var got told
	began := time.Now()
	if err := e.s.Send(context.Background(), e.p, SendRequest{Chat: chat, Text: "three"}, collect(&got)); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Send(context.Background(), e.p, SendRequest{Chat: chat, Text: "four"}, collect(&got)); err != nil {
		t.Fatal(err)
	}
	took := time.Since(began)
	t.Logf("two turns while the title check ran: %s", took)
	if took > time.Second {
		t.Fatalf("the turns waited for the title check: %s", took)
	}
	if e.title(t, chat) != "Stock levels" {
		t.Fatalf("named before the check answered: %q", e.title(t, chat))
	}
	e.s.Wait()
	if e.checks() != 1 || e.title(t, chat) != "Slow title" {
		t.Fatalf("after the check: %d checks, %q", e.checks(), e.title(t, chat))
	}
}

func TestRetitleFailureIsHarmless(t *testing.T) {
	e := newTitledEnv(t)
	e.check = func(string) llmtest.Reply { return llmtest.Reply{Status: 500, ErrorMessage: "down"} }
	chat := e.ask(t, 0, "one")
	e.later(time.Hour)
	e.ask(t, chat, "two")
	e.ask(t, chat, "three")
	if e.checks() != 1 || e.title(t, chat) != "Stock levels" {
		t.Fatalf("a failed check: %d checks, %q", e.checks(), e.title(t, chat))
	}
	// The failed check counts as one: the next waits for new questions
	// and the gap, then names the chat.
	e.check = func(string) llmtest.Reply { return llmtest.Reply{Text: "Better title"} }
	e.ask(t, chat, "four")
	e.later(time.Hour)
	e.ask(t, chat, "five")
	if e.checks() != 2 || e.title(t, chat) != "Better title" {
		t.Fatalf("after the failure: %d checks, %q", e.checks(), e.title(t, chat))
	}
}

// The stand-in answers both title prompts by how they begin.
func TestTitlePromptsMatchTheStandIn(t *testing.T) {
	if !strings.HasPrefix(titleSystem, llmtest.TitleSystem) || !strings.HasPrefix(retitleSystem, llmtest.RetitleSystem) {
		t.Fatal("llmtest's title prompts are not how the Copilot's begin")
	}
	text := func(s string) json.RawMessage { b, _ := json.Marshal(s); return b }
	ask := func(last string) string {
		r := llmtest.Request{Messages: []llmtest.Message{{Role: "system", Content: text(retitleSystem)},
			{Role: "user", Content: text(retitleDigest("Stock levels", nil) + "- earlier\n- " + last + "\n")}}}
		rep, ok := llmtest.Titles(r)
		if !ok {
			t.Fatal("not answered")
		}
		return rep.Text
	}
	if got := ask(llmtest.NewTopic + "Holiday plans"); got != "Holiday plans" {
		t.Fatalf("new topic: %q", got)
	}
	if got := ask("more stock"); got != "KEEP" {
		t.Fatalf("same topic: %q", got)
	}
}
