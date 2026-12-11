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

// Titles (titles.go, retitle.go): a new chat is named after its first
// answer, and a chat moving to a new subject named again, both in the
// background and by the model that answered (no title model of their
// own), with reasoning off and a few tokens; KEEP keeps the title, a
// chat the person renamed is never checked, checks wait for new
// questions and a quiet gap, the answer and the next question never wait
// for a title, and a failing model changes nothing.

// titledEnv is alwaysEnv with the stand-in's title calls scripted and
// recorded, and a clock the test moves.
type titledEnv struct {
	*alwaysEnv
	mu    sync.Mutex
	clock time.Time
	// check answers the title checks (the digest the model read); first
	// is a new chat's title.
	check func(digest string) llmtest.Reply
	first string
	// asked are the title calls made: checks and first titles.
	asked []llmtest.Request
}

func newTitledEnv(t *testing.T) *titledEnv {
	t.Helper()
	e := &titledEnv{alwaysEnv: newAlwaysEnv(t), clock: time.Now(), first: "Stock levels"}
	e.check = func(string) llmtest.Reply { return llmtest.Reply{Text: "KEEP"} }
	e.s.now = func() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.clock }
	e.stand.Titles = func(r llmtest.Request) (llmtest.Reply, bool) {
		sys := r.Messages[0].Text()
		if !strings.HasPrefix(sys, retitleSystem) && !strings.HasPrefix(sys, titleSystem) {
			return llmtest.Reply{}, false
		}
		e.mu.Lock()
		e.asked = append(e.asked, r)
		check, first := e.check, e.first
		e.mu.Unlock()
		if strings.HasPrefix(sys, titleSystem) {
			return llmtest.Reply{Text: first}, true
		}
		return check(r.Messages[len(r.Messages)-1].Text()), true
	}
	e.stand.Script = func(llmtest.Request) llmtest.Reply {
		return llmtest.Reply{Text: "Here is what I found about that, in a few lines."}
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

// send sends a question to chat (0: a new chat) with the model asked for
// ("": the person's) and returns the chat; the title work it started is
// left running.
func (e *titledEnv) send(t *testing.T, chat int64, text, model string) int64 {
	t.Helper()
	var got told
	if err := e.s.Send(context.Background(), e.p, SendRequest{Chat: chat, Text: text, Model: model}, collect(&got)); err != nil {
		t.Fatal(err)
	}
	return got.chat
}

// ask sends a question with the person's model and waits for the title
// work it started.
func (e *titledEnv) ask(t *testing.T, chat int64, text string) int64 {
	t.Helper()
	id := e.send(t, chat, text, "")
	e.s.Wait()
	return id
}

func (e *titledEnv) title(t *testing.T, chat int64) string {
	t.Helper()
	c, err := e.s.chatOf(context.Background(), e.p.ID, chat)
	if err != nil {
		t.Fatal(err)
	}
	return c.Title
}

// calls are the title calls made whose instruction starts with system.
func (e *titledEnv) calls(system string) []llmtest.Request {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []llmtest.Request
	for _, r := range e.asked {
		if strings.HasPrefix(r.Messages[0].Text(), system) {
			out = append(out, r)
		}
	}
	return out
}

// checks is how many title checks were asked for.
func (e *titledEnv) checks() int { return len(e.calls(retitleSystem)) }

// The first title and every check are asked of the model that answered,
// with reasoning off and a few tokens; there is no setting to choose.
func TestTitlesUseTheChatsModel(t *testing.T) {
	e := newTitledEnv(t)
	if _, err := e.s.SetPeopleModels(context.Background(), []string{"standin-large"}, nil); err != nil {
		t.Fatal(err)
	}
	e.check = func(string) llmtest.Reply { return llmtest.Reply{Text: "Bigger subject"} }
	chat := e.send(t, 0, "what changed in the stock levels", "standin-large")
	e.s.Wait()
	e.later(time.Hour)
	e.ask(t, chat, "two")
	e.send(t, chat, "three", "standin-large")
	e.s.Wait()
	first, checks := e.calls(titleSystem), e.calls(retitleSystem)
	if len(first) != 1 || len(checks) != 1 || e.title(t, chat) != "Bigger subject" {
		t.Fatalf("%d first titles, %d checks, title %q", len(first), len(checks), e.title(t, chat))
	}
	for _, r := range append(first, checks...) {
		if r.Model != "standin-large" || r.Effort != "none" || r.MaxTokens != 40 {
			t.Fatalf("a title call: model %q, effort %q, %d tokens", r.Model, r.Effort, r.MaxTokens)
		}
	}
	// The person's own model names the chats it answers.
	other := e.ask(t, 0, "plan a garden")
	if got := e.calls(titleSystem); len(got) != 2 || got[1].Model != "standin" || e.title(t, other) != "Stock levels" {
		t.Fatalf("the person's model: %+v, %q", got, e.title(t, other))
	}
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
	// A model that takes two seconds to answer a title check.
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

// Both title instructions say which language the title is in, and say it
// so that nothing but the person's own sentences decides (2026-12-10: a
// chat asked in English got a French title). The scripted model cannot
// judge a language, so the cases pin what it is sent: for a question in
// English that names a French work, quotes French words or is about
// French, the first title's call and the check's call both carry the
// rule whole, and the person's message as they wrote it, nothing added
// that could pass for their words.
func TestTitlePromptsSayWhichLanguage(t *testing.T) {
	for _, must := range []string{
		"the language the person writes their own sentences in",
		"Names, titles of works, quoted words and words of another language inside their messages do not change that language",
		"neither does the subject, the language of an answer or the language of these instructions",
		"a message written in English gets an English title",
	} {
		if !strings.Contains(titleLanguage, must) {
			t.Errorf("the language rule lost %q", must)
		}
	}
	// The old wording, which a name or a quotation could satisfy.
	for _, vague := range []string{"in the message's language", "in the language the person writes in,"} {
		if strings.Contains(titleSystem, vague) || strings.Contains(retitleSystem, vague) {
			t.Errorf("a title instruction still says %q", vague)
		}
	}
	for _, c := range []struct{ why, first, later string }{
		{"a French work named", "Summarise Les Misérables by Victor Hugo for me", "And who is Jean Valjean in Les Misérables?"},
		{"French words quoted", "What does \"je ne sais quoi\" mean?", "How would I use \"déjà vu\" in a sentence?"},
		{"French is the subject", "Teach me to order coffee in French", "Now how do I ask for the bill in Paris?"},
		{"a French name and place", "Write a note to Mme Dupont at the Lycée Henri-IV about Friday", "Add that Père Lachaise is closed on Monday"},
	} {
		e := newTitledEnv(t)
		// A check that answers in French is what the fault looked like;
		// the test is of what the model was told, not of this answer.
		e.check = func(string) llmtest.Reply { return llmtest.Reply{Text: "Les Misérables résumé"} }
		chat := e.ask(t, 0, c.first)
		e.later(time.Hour)
		e.ask(t, chat, "and one more thing about that")
		e.ask(t, chat, c.later)
		first, checks := e.calls(titleSystem), e.calls(retitleSystem)
		if len(first) != 1 || len(checks) != 1 {
			t.Fatalf("%s: %d first titles, %d checks", c.why, len(first), len(checks))
		}
		for _, r := range append(first, checks...) {
			if len(r.Messages) != 2 || r.Messages[0].Role != "system" || r.Messages[1].Role != "user" {
				t.Fatalf("%s: a title call is not one instruction and one message: %+v", c.why, r.Messages)
			}
			if sys := r.Messages[0].Text(); !strings.Contains(sys, titleLanguage) {
				t.Errorf("%s: the instruction does not carry the language rule: %s", c.why, sys)
			}
		}
		if got := first[0].Messages[1].Text(); got != c.first {
			t.Errorf("%s: the first title read %q, not the person's message", c.why, got)
		}
		digest := checks[0].Messages[1].Text()
		for _, said := range []string{"- " + c.first + "\n", "- " + c.later + "\n"} {
			if !strings.Contains(digest, said) {
				t.Errorf("%s: the check's digest lacks %q:\n%s", c.why, said, digest)
			}
		}
		// The answer's opening is marked as the answer, so its language
		// is not taken for the person's.
		if !strings.Contains(digest, "The person's latest messages:\n") || !strings.Contains(digest, "\nThe latest answer begins:\n") {
			t.Errorf("%s: the digest does not mark whose words are whose:\n%s", c.why, digest)
		}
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
