package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/copilot"
	"hearth/internal/files"
	"hearth/internal/llm/llmtest"
)

// The chat as a tree, through the API (docs/copilot-v2.md, S3a): edit
// and regenerate keep the old answer beside the new one, a branch can be
// shown and kept, a long chat opens a window at a time, sends are safe to
// retry, a stop from another tab ends the answer and keeps its words,
// folders, pins, archive and history search, attachments of every kind
// and every refusal, and nobody reaches another person's chats.

// chat reads a chat (with a query, e.g. "?turns=2").
func (c *client) chat(id int64, query string) copilot.Chat {
	c.e.t.Helper()
	r := must(c.e.t, c.do("GET", "/api/v1/copilot/chats/"+itoa(id)+query, nil), 200)
	var out copilot.Chat
	if err := json.Unmarshal(r.raw, &out); err != nil {
		c.e.t.Fatal(err)
	}
	return out
}

// question posts a question with any of the send's fields.
func (c *client) question(body map[string]any) turn {
	return c.stream("/api/v1/copilot/send", body)
}

// done is a turn's last done event.
func (t turn) done() copilot.TurnEvent {
	d := t.of("done")
	if len(d) == 0 {
		return copilot.TurnEvent{}
	}
	return d[len(d)-1]
}

// texts are the user and answer texts of a chat as drawn, in order.
func texts(c copilot.Chat) []string {
	var out []string
	for _, it := range c.Items {
		if it.Kind == "user" || it.Kind == "answer" {
			out = append(out, it.Kind+":"+it.Text)
		}
	}
	return out
}

// echo is a stand-in script answering "re: <the last question>", so the
// branch an answer came from shows in its text.
func echo(r llmtest.Request) llmtest.Reply {
	for i := len(r.Messages) - 1; i >= 0; i-- {
		if r.Messages[i].Role == "user" {
			return llmtest.Reply{Text: "re: " + r.Messages[i].Text()}
		}
	}
	return llmtest.Reply{Text: "?"}
}

func TestCopilotBranches(t *testing.T) {
	e := newCopilotEnv(t)
	e.llm.Script = echo
	al, _ := e.person("alice")
	first := al.question(map[string]any{"chat": 0, "text": "one"})
	chat := first.chat()
	al.question(map[string]any{"chat": chat, "text": "two"})
	c := al.chat(chat, "")
	if got := strings.Join(texts(c), "|"); got != "user:one|answer:re: one|user:two|answer:re: two" {
		t.Fatalf("chat %s", got)
	}
	if len(c.Turns) != 2 || c.Turns[1].Run != c.Leaf || c.Turns[0].Runs[0].Model != "standin" || c.Turns[0].Runs[0].State != "done" {
		t.Fatalf("turns %+v leaf %d", c.Turns, c.Leaf)
	}
	two := c.Turns[1].Message

	// Edit "two" and send it again: a second version after the same
	// answer; the old one is kept and can be shown again.
	tr := al.question(map[string]any{"chat": chat, "text": "two, better", "edit": two})
	if tr.status != 200 || tr.text() != "re: two, better" {
		t.Fatalf("edit: %d %s", tr.status, tr.raw)
	}
	// The model saw the branch, not both versions.
	last := e.llm.Requests()[len(e.llm.Requests())-1]
	var asked []string
	for _, m := range last.Messages {
		if m.Role == "user" {
			asked = append(asked, m.Text())
		}
	}
	if strings.Join(asked, "|") != "one|two, better" {
		t.Fatalf("the model read %q", asked)
	}
	c = al.chat(chat, "")
	if len(c.Turns[1].Versions) != 2 || c.Turns[1].Versions[0] != two || strings.Join(texts(c), "|") != "user:one|answer:re: one|user:two, better|answer:re: two, better" {
		t.Fatalf("after the edit %v %+v", texts(c), c.Turns[1])
	}

	// Regenerate the first answer with the other model: a second run on
	// "one", shown, and the branch below the old one left alone.
	tr = al.stream("/api/v1/copilot/chats/"+itoa(chat)+"/regenerate", map[string]any{"message": c.Turns[0].Message, "model": "standin-large"})
	if tr.status != 200 || tr.done().Run == nil || tr.done().Run.Model != "standin-large" || last.Model == "standin-large" {
		t.Fatalf("regenerate: %d %s", tr.status, tr.raw)
	}
	if got := e.llm.Requests()[len(e.llm.Requests())-1].Model; got != "standin-large" {
		t.Fatalf("regenerated with %q", got)
	}
	c = al.chat(chat, "")
	if len(c.Turns) != 1 || len(c.Turns[0].Runs) != 2 || c.Turns[0].Run != c.Turns[0].Runs[1].ID {
		t.Fatalf("after regenerate %+v", c.Turns)
	}
	// Back to the first answer: the newest branch under it comes back.
	oldRun := c.Turns[0].Runs[0].ID
	var oldAnswer int64
	full := al.chat(chat, "?at="+itoa(two))
	for _, it := range full.Items {
		if it.Kind == "answer" && it.Run == oldRun {
			oldAnswer = atoi(it.ID)
		}
	}
	r := must(t, al.do("POST", "/api/v1/copilot/chats/"+itoa(chat)+"/branch", map[string]any{"message": oldAnswer}), 200)
	var b copilot.Chat
	_ = json.Unmarshal(r.raw, &b)
	if strings.Join(texts(b), "|") != "user:one|answer:re: one|user:two, better|answer:re: two, better" {
		t.Fatalf("branch shown %v", texts(b))
	}
	if al.chat(chat, "").Leaf != b.Leaf {
		t.Fatal("the branch shown was not kept")
	}
	// The answer's arrows name a run, not a message: the same branches.
	newRun := c.Turns[0].Runs[1].ID
	r = must(t, al.do("POST", "/api/v1/copilot/chats/"+itoa(chat)+"/branch", map[string]any{"run": newRun}), 200)
	_ = json.Unmarshal(r.raw, &b)
	if len(b.Turns) != 1 || b.Turns[0].Run != newRun {
		t.Fatalf("branch by run %+v", b.Turns)
	}
	r = must(t, al.do("POST", "/api/v1/copilot/chats/"+itoa(chat)+"/branch", map[string]any{"run": oldRun}), 200)
	_ = json.Unmarshal(r.raw, &b)
	if strings.Join(texts(b), "|") != "user:one|answer:re: one|user:two, better|answer:re: two, better" {
		t.Fatalf("branch by the old run %v", texts(b))
	}
	// Both or neither: refused.
	if r := al.do("POST", "/api/v1/copilot/chats/"+itoa(chat)+"/branch", map[string]any{"run": oldRun, "message": oldAnswer}); r.status != 422 {
		t.Fatalf("branch by both: %d", r.status)
	}
	if r := al.do("POST", "/api/v1/copilot/chats/"+itoa(chat)+"/branch", map[string]any{}); r.status != 422 {
		t.Fatalf("branch by neither: %d", r.status)
	}
	// A question after the old version of "two" (after: its run).
	tr = al.question(map[string]any{"chat": chat, "text": "three", "after": full.Turns[1].Run})
	if tr.status != 200 {
		t.Fatalf("after: %d %s", tr.status, tr.raw)
	}
	if got := strings.Join(texts(al.chat(chat, "")), "|"); got != "user:one|answer:re: one|user:two|answer:re: two|user:three|answer:re: three" {
		t.Fatalf("after %s", got)
	}
	// Refusals: both after and edit; a message of another chat.
	if tr := al.question(map[string]any{"chat": chat, "text": "x", "after": 1, "edit": 1}); tr.status != 422 {
		t.Fatalf("after and edit: %d", tr.status)
	}
	other := al.question(map[string]any{"chat": 0, "text": "elsewhere"}).chat()
	if tr := al.question(map[string]any{"chat": other, "text": "x", "edit": two}); tr.status != 404 {
		t.Fatalf("edit of another chat's question: %d %s", tr.status, tr.raw)
	}
}

func TestCopilotLongChatWindow(t *testing.T) {
	e := newCopilotEnv(t)
	e.llm.Script = echo
	al, _ := e.person("alice")
	chat := int64(0)
	for i := range 7 {
		chat = al.question(map[string]any{"chat": chat, "text": "q" + itoa(int64(i))}).chat()
	}
	w := al.chat(chat, "?turns=3")
	if !w.More || len(w.Turns) != 3 || strings.Join(texts(w), "|") != "user:q4|answer:re: q4|user:q5|answer:re: q5|user:q6|answer:re: q6" {
		t.Fatalf("newest window %v more %v", texts(w), w.More)
	}
	up := al.chat(chat, "?turns=3&before="+itoa(w.Turns[0].Message))
	if !up.More || strings.Join(texts(up), "|") != "user:q1|answer:re: q1|user:q2|answer:re: q2|user:q3|answer:re: q3" {
		t.Fatalf("scrolled up %v", texts(up))
	}
	top := al.chat(chat, "?turns=3&before="+itoa(up.Turns[0].Message))
	if top.More || len(top.Turns) != 1 {
		t.Fatalf("top %v more %v", texts(top), top.More)
	}
}

func TestCopilotIdempotentSend(t *testing.T) {
	e := newCopilotEnv(t)
	al, _ := e.person("alice")
	key := "k-" + itoa(time.Now().UnixNano())
	first := al.question(map[string]any{"chat": 0, "text": "Hello there", "key": key})
	again := al.question(map[string]any{"chat": 0, "text": "Hello there", "key": key})
	if again.status != 200 || !again.done().Repeat || again.chat() != first.chat() || again.text() != "" {
		t.Fatalf("a retried send: %s", again.raw)
	}
	// At the same time, twice, into a chat: one question, one answer.
	chat := first.chat()
	key2 := key + "-2"
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { al.question(map[string]any{"chat": chat, "text": "And again", "key": key2}) })
	}
	wg.Wait()
	var questions, chats int
	_ = e.app.Pool.QueryRow(context.Background(), `SELECT count(*) FROM copilot_messages WHERE content = 'And again'`).Scan(&questions)
	_ = e.app.Pool.QueryRow(context.Background(), `SELECT count(*) FROM copilot_chats`).Scan(&chats)
	if questions != 1 || chats != 1 {
		t.Fatalf("%d questions, %d chats", questions, chats)
	}
}

func TestCopilotStopFromAnotherTab(t *testing.T) {
	e := newCopilotEnv(t)
	e.llm.Script = func(llmtest.Request) llmtest.Reply {
		return llmtest.Reply{Text: strings.Repeat("word ", 200)}
	}
	al, _ := e.person("alice")
	tab2 := e.client()
	must(t, tab2.signin("alice", pw), 200)
	chat := al.question(map[string]any{"chat": 0, "text": "short"}).chat()
	e.llm.Delay = 20 * time.Millisecond

	done := make(chan turn, 1)
	go func() { done <- al.question(map[string]any{"chat": chat, "text": "write a lot"}) }()
	// Once the answer has started, the other tab stops it.
	deadline := time.Now().Add(10 * time.Second)
	for {
		var n int
		_ = e.app.Pool.QueryRow(context.Background(), `SELECT count(*) FROM copilot_runs WHERE chat_id = $1 AND state = 'running'`, chat).Scan(&n)
		if n == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	must(t, tab2.do("POST", "/api/v1/copilot/chats/"+itoa(chat)+"/stop", nil), 204)
	var tr turn
	select {
	case tr = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the stop did not end the answer")
	}
	if d := tr.done(); d.Run == nil || d.Run.State != "stopped" {
		t.Fatalf("done %+v", d)
	}
	c := al.chat(chat, "")
	ans := c.Items[len(c.Items)-1]
	if ans.Kind != "answer" || !strings.HasPrefix(ans.Text, "word ") || len(ans.Text) >= 1000 || c.Turns[1].Runs[0].State != "stopped" || c.Busy {
		t.Fatalf("after the stop: %+v %+v busy %v", ans, c.Turns[1].Runs, c.Busy)
	}
	// The chat goes on. (The stand-in's pace is left as it is: the
	// stopped answer's handler may still be reading it, and changing it
	// here was a data race the race detector caught now and then.)
	if tr := al.question(map[string]any{"chat": chat, "text": "next"}); tr.status != 200 {
		t.Fatalf("after a stop: %d", tr.status)
	}
}

func TestCopilotRunFigures(t *testing.T) {
	e := newCopilotEnv(t)
	al, _ := e.person("alice")
	tr := al.question(map[string]any{"chat": 0, "text": "Hello there"})
	d := tr.done().Run
	// The stand-in counts 100 tokens in and 20 out at 1e-6 and 2e-6 a
	// token.
	if d == nil || d.TokensIn != 100 || d.TokensOut != 20 || d.Cost == nil || *d.Cost < 1.39e-4 || *d.Cost > 1.41e-4 || d.Steps != 1 {
		t.Fatalf("run %+v", d)
	}
	if runs := tr.of("run"); len(runs) != 1 || runs[0].Run.State != "running" {
		t.Fatalf("run event %+v", runs)
	}
	// A model the proxy names no price for: cost unknown, not 0.
	tr = al.question(map[string]any{"chat": tr.chat(), "text": "Hello there", "model": "standin-large"})
	if d := tr.done().Run; d == nil || d.Cost != nil || d.Model != "standin-large" {
		t.Fatalf("run %+v", d)
	}
	if tr := al.question(map[string]any{"chat": 0, "text": "x", "model": "no-such-model"}); tr.status != 422 {
		t.Fatalf("unknown model: %d", tr.status)
	}
	r := must(t, al.do("GET", "/api/v1/copilot/models", nil), 200)
	if !strings.Contains(string(r.raw), `{"name":"standin-large","vision":true,"context":200000}`) {
		t.Fatalf("models %s", r.raw)
	}
}

func TestCopilotTitleAndQuestionLimit(t *testing.T) {
	e := newCopilotEnv(t)
	e.llm.Script = func(r llmtest.Request) llmtest.Reply {
		if strings.Contains(r.Messages[0].Text(), "Name the conversation") {
			return llmtest.Reply{Text: "\"Stock levels this week.\""}
		}
		return llmtest.Reply{Text: "Fine."}
	}
	ctx := context.Background()
	if _, err := e.app.Copilot.SetTitleModel(ctx, "standin"); err != nil {
		t.Fatal(err)
	}
	al, _ := e.person("alice")
	tr := al.question(map[string]any{"chat": 0, "text": "what changed in the stock levels"})
	chats := tr.of("chat")
	if len(chats) != 2 || chats[0].Chat.Title != "what changed in the stock levels" || chats[1].Chat.Title != "Stock levels this week" {
		t.Fatalf("titles %+v", chats)
	}
	// A renamed chat keeps its name.
	r := must(t, al.do("GET", "/api/v1/copilot/chats", nil), 200)
	if !strings.Contains(string(r.raw), "Stock levels this week") {
		t.Fatalf("list %s", r.raw)
	}
	// The deployment's daily limit on questions.
	if _, err := e.app.Copilot.SetLimits(ctx, map[string]int{copilot.LimitQuestions: 2}); err != nil {
		t.Fatal(err)
	}
	if tr := al.question(map[string]any{"chat": tr.chat(), "text": "two"}); tr.status != 200 {
		t.Fatalf("second question: %d", tr.status)
	}
	if tr := al.question(map[string]any{"chat": tr.chat(), "text": "three"}); tr.status != 200 {
		t.Fatalf("third question (the limit started counting at two): %d", tr.status)
	}
	if tr := al.question(map[string]any{"chat": 0, "text": "four"}); tr.status != 429 || !strings.Contains(tr.raw, "questions a day") {
		t.Fatalf("over the limit: %d %s", tr.status, tr.raw)
	}
}

func TestCopilotHistory(t *testing.T) {
	e := newCopilotEnv(t)
	e.llm.Script = echo
	al, _ := e.person("alice")
	bo, _ := e.person("bob")
	a := al.question(map[string]any{"chat": 0, "text": "Amoxicillin dose for otitis"}).chat()
	b := al.question(map[string]any{"chat": 0, "text": "Holiday plans"}).chat()
	cc := al.question(map[string]any{"chat": 0, "text": "Invoice 4471 from March"}).chat()
	bo.question(map[string]any{"chat": 0, "text": "Amoxicillin for bob"})

	// Folders: nested, renamed, no loops, no two of a name in one place.
	r := must(t, al.do("POST", "/api/v1/copilot/folders", map[string]any{"name": "Clinic"}), 201)
	clinic := int64(r.body["id"].(float64))
	r = must(t, al.do("POST", "/api/v1/copilot/folders", map[string]any{"name": "Drugs", "parent": clinic}), 201)
	drugs := int64(r.body["id"].(float64))
	must(t, al.do("POST", "/api/v1/copilot/folders", map[string]any{"name": "Drugs", "parent": clinic}), 409)
	must(t, al.do("PATCH", "/api/v1/copilot/folders/"+itoa(clinic), map[string]any{"parent": drugs}), 422)
	must(t, al.do("PATCH", "/api/v1/copilot/folders/"+itoa(drugs), map[string]any{"name": "Medicines"}), 200)

	must(t, al.do("PATCH", "/api/v1/copilot/chats/"+itoa(a), map[string]any{"folder": drugs, "pinned": true}), 200)
	must(t, al.do("PATCH", "/api/v1/copilot/chats/"+itoa(b), map[string]any{"archived": true}), 200)
	list := func(q string) copilot.ChatList {
		t.Helper()
		r := must(t, al.do("GET", "/api/v1/copilot/chats"+q, nil), 200)
		var l copilot.ChatList
		_ = json.Unmarshal(r.raw, &l)
		return l
	}
	ids := func(l copilot.ChatList) []int64 {
		var out []int64
		for _, c := range l.Chats {
			out = append(out, c.ID)
		}
		return out
	}
	eq := func(got []int64, want ...int64) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range got {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}
	if l := list(""); !eq(ids(l), cc, a) {
		t.Fatalf("list %v", ids(l))
	}
	if l := list("?archived=true"); !eq(ids(l), b) {
		t.Fatalf("archived %v", ids(l))
	}
	if l := list("?folder=" + itoa(drugs)); !eq(ids(l), a) || l.Chats[0].Folder != drugs || !l.Chats[0].Pinned {
		t.Fatalf("in the folder %+v", l)
	}
	if l := list("?folder=none"); !eq(ids(l), cc) {
		t.Fatalf("in no folder %v", ids(l))
	}
	if l := list("?pinned=true"); !eq(ids(l), a) {
		t.Fatalf("pinned %v", ids(l))
	}
	// Pages.
	p1 := list("?limit=1")
	p2 := list("?limit=1&before=" + p1.Next)
	if !eq(ids(p1), cc) || !eq(ids(p2), a) || p2.Next != "" {
		t.Fatalf("pages %v %v %q", ids(p1), ids(p2), p2.Next)
	}
	// Search: words in questions and answers, as typed so far; never
	// another person's.
	s := list("?q=amoxi")
	if !eq(ids(s), a) || s.Chats[0].Match == nil || !strings.Contains(s.Chats[0].Match.Snippet, "<<Amoxicillin>>") {
		t.Fatalf("search %+v", s)
	}
	if s := list("?q=invoice+4471"); !eq(ids(s), cc) {
		t.Fatalf("two words %v", ids(s))
	}
	if s := list("?q=re%3A+otitis"); !eq(ids(s), a) {
		t.Fatalf("in an answer %v", ids(s))
	}
	if s := list("?q=bob"); len(s.Chats) != 0 {
		t.Fatalf("found bob's chat: %v", ids(s))
	}
	if s := list("?q=%26%7C%21%3A*"); len(s.Chats) != 0 {
		t.Fatalf("query syntax taken as words: %v", ids(s))
	}
	// Deleting a folder keeps its chats, out of any folder.
	must(t, al.do("DELETE", "/api/v1/copilot/folders/"+itoa(clinic), nil), 204)
	if c := al.chat(a, ""); c.Folder != 0 {
		t.Fatalf("still in folder %d", c.Folder)
	}
	r = must(t, al.do("GET", "/api/v1/copilot/folders", nil), 200)
	if !strings.Contains(string(r.raw), `"folders":[]`) {
		t.Fatalf("folders %s", r.raw)
	}
}

// TestCopilotAccessMatrix: every Copilot operation that names a chat, a
// folder or an attachment, called by someone else, finds nothing.
func TestCopilotAccessMatrix(t *testing.T) {
	e := newCopilotEnv(t)
	al, alID := e.person("alice")
	bo, _ := e.person("bob")
	chat := al.question(map[string]any{"chat": 0, "text": "mine"}).chat()
	c := al.chat(chat, "")
	r := must(t, al.do("POST", "/api/v1/copilot/folders", map[string]any{"name": "Mine"}), 201)
	folderID := int64(r.body["id"].(float64))
	folder := itoa(folderID)
	ctx := context.Background()
	n, _, err := e.app.Files.Write(ctx, files.User{ID: alID, Username: "alice"}, "/notes.txt", strings.NewReader("my notes"), 8, files.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r = must(t, al.do("POST", "/api/v1/copilot/attachments", map[string]any{"file": n.ID}), 201)
	attID := int64(r.body["id"].(float64))
	att := itoa(attID)
	id := itoa(chat)
	for _, op := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/copilot/chats/" + id, nil},
		{"PATCH", "/copilot/chats/" + id, map[string]any{"title": "x"}},
		{"POST", "/copilot/chats/" + id + "/branch", map[string]any{"message": c.Turns[0].Message}},
		{"POST", "/copilot/chats/" + id + "/stop", nil},
		{"PUT", "/copilot/chats/" + id + "/share", map[string]any{"on": true}},
		{"DELETE", "/copilot/chats/" + id, nil},
		{"POST", "/copilot/chats/" + id + "/regenerate", map[string]any{"message": c.Turns[0].Message}},
		{"POST", "/copilot/chats/" + id + "/actions/1", map[string]any{"run": true}},
		{"POST", "/copilot/chats/" + id + "/runs/" + itoa(c.Turns[0].Run) + "/continue", nil},
		{"POST", "/copilot/chats/" + id + "/runs/" + itoa(c.Turns[0].Run) + "/save", map[string]any{"format": "md"}},
		{"PATCH", "/copilot/folders/" + folder, map[string]any{"name": "x"}},
		{"PUT", "/copilot/folders/" + folder + "/project", map[string]any{"instructions": "x", "files": []int64{}}},
		{"DELETE", "/copilot/folders/" + folder, nil},
		{"GET", "/copilot/attachments/" + att, nil},
		{"GET", "/copilot/attachments/" + att + "/preview", nil},
		{"POST", "/copilot/chats/" + id + "/branch", map[string]any{"run": c.Turns[0].Run}},
		{"DELETE", "/copilot/attachments/" + att, nil},
	} {
		if r := bo.do(op.method, "/api/v1"+op.path, op.body); r.status != 404 {
			t.Errorf("%s %s by someone else: %d %s", op.method, op.path, r.status, r.raw)
		}
	}
	// Through the body: continuing, editing, attaching, sending with
	// another's attachment, a new chat in another's folder.
	for _, body := range []map[string]any{
		{"chat": chat, "text": "x"},
		{"chat": chat, "text": "x", "edit": c.Turns[0].Message},
		{"chat": 0, "text": "x", "attachments": []int64{attID}},
		{"chat": 0, "text": "x", "folder": folderID},
	} {
		if tr := bo.question(body); tr.status != 404 {
			t.Errorf("send %v by someone else: %d %s", body, tr.status, tr.raw)
		}
	}
	if r := bo.do("POST", "/api/v1/copilot/attachments", map[string]any{"file": n.ID}); r.status != 404 {
		t.Errorf("attaching another's file: %d", r.status)
	}
	// And all is still there for its owner.
	if c := al.chat(chat, ""); c.Title != "mine" || len(c.Items) < 2 {
		t.Fatalf("after: %+v", c.ChatInfo)
	}
}

// pngOf is a small generated picture.
func pngOf(t *testing.T) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 40, 30))
	for x := range 40 {
		for y := range 30 {
			img.Set(x, y, color.RGBA{uint8(x * 6), uint8(y * 8), 120, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestCopilotAttachments(t *testing.T) {
	e := newCopilotEnv(t)
	e.llm.Script = echo
	al, alID := e.person("alice")
	fu := files.User{ID: alID, Username: "alice"}
	ctx := context.Background()
	put := func(p string, data []byte) int64 {
		t.Helper()
		n, _, err := e.app.Files.Write(ctx, fu, p, bytes.NewReader(data), int64(len(data)), files.WriteOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return n.ID
	}
	attach := func(file int64) resp {
		return al.do("POST", "/api/v1/copilot/attachments", map[string]any{"file": file})
	}
	idOf := func(r resp) int64 { return int64(r.body["id"].(float64)) }

	// A document from Files: its text goes with the question, headed by
	// its source number, and the chat cites it and records it.
	doc := must(t, attach(put("/Report.md", []byte("# Findings\n\nBins A03 and C11 need a recount."))), 201)
	if doc.body["kind"] != "document" || doc.body["chars"].(float64) < 30 {
		t.Fatalf("document %s", doc.raw)
	}
	tr := al.question(map[string]any{"chat": 0, "text": "What does it say?", "attachments": []int64{idOf(doc)}})
	if tr.status != 200 {
		t.Fatalf("send: %d %s", tr.status, tr.raw)
	}
	req := e.llm.Requests()[len(e.llm.Requests())-1]
	q := req.Messages[len(req.Messages)-1].Text()
	if !strings.Contains(q, "[1] Attached document Report.md:") || !strings.Contains(q, "C11 need a recount") ||
		!strings.Contains(req.Messages[0].Text(), "Files the person attached") {
		t.Fatalf("the model read %q", q)
	}
	chat := tr.chat()
	c := al.chat(chat, "")
	if len(c.Turns[0].Attachments) != 1 || c.Turns[0].Attachments[0].Source != 1 || len(c.Sources) != 1 || c.Sources[0].Link != "/files/all/Report.md" {
		t.Fatalf("recorded %+v sources %+v", c.Turns[0].Attachments, c.Sources)
	}
	// Sent once: the draft is gone, it cannot go again.
	if tr := al.question(map[string]any{"chat": chat, "text": "again", "attachments": []int64{idOf(doc)}}); tr.status != 404 {
		t.Fatalf("a sent attachment sent again: %d", tr.status)
	}
	// Earlier turns' documents go along later too.
	al.question(map[string]any{"chat": chat, "text": "And the bins?"})
	req = e.llm.Requests()[len(e.llm.Requests())-1]
	if !strings.Contains(req.Messages[1].Text(), "C11 need a recount") {
		t.Fatal("the document left the history")
	}

	// Refusals, each with its reason.
	folder, err := e.app.Files.Mkdir(ctx, fu, "/Folder")
	if err != nil {
		t.Fatal(err)
	}
	if r := attach(folder.ID); r.status != 422 || r.code() != "is_folder" {
		t.Errorf("a folder: %d %s", r.status, r.raw)
	}
	if r := attach(put("/blob.bin", []byte{0, 1, 2, 3, 0xff})); r.status != 422 || r.code() != "not_attachable" {
		t.Errorf("a file without text: %d %s", r.status, r.raw)
	}
	if r := attach(put("/empty.txt", []byte("   \n"))); r.status != 422 || r.code() != "no_text" {
		t.Errorf("an empty document: %d %s", r.status, r.raw)
	}
	if r := attach(999999); r.status != 404 {
		t.Errorf("no such file: %d", r.status)
	}
	e.endToEndFolder(fu, "/Vault")
	if r := attach(put("/Vault/"+strings.Repeat("cd", 16), []byte("sealed"))); r.status != 403 || r.code() != "encrypted" {
		t.Errorf("an end-to-end file: %d %s", r.status, r.raw)
	}
	// Too long for the model's context (64 000 tokens: half of it, about
	// 128 000 characters), but fine for the larger model.
	long := must(t, attach(put("/long.txt", []byte(strings.Repeat("word ", 30_000)))), 201)
	if tr := al.question(map[string]any{"chat": chat, "text": "Summarise", "attachments": []int64{idOf(long)}}); tr.status != 422 || !strings.Contains(tr.raw, "too long for standin") {
		t.Errorf("too long: %d %s", tr.status, tr.raw)
	}
	if tr := al.question(map[string]any{"chat": chat, "text": "Summarise", "model": "standin-large", "attachments": []int64{idOf(long)}}); tr.status != 200 {
		t.Errorf("long, larger model: %d %s", tr.status, tr.raw)
	}
	// More than allowed at once.
	var many []int64
	for range 11 {
		many = append(many, 1)
	}
	if tr := al.question(map[string]any{"chat": chat, "text": "x", "attachments": many}); tr.status != 422 {
		t.Errorf("eleven attachments: %d", tr.status)
	}
	// A draft can be dropped; its file stays.
	note := must(t, attach(put("/note.txt", []byte("a note"))), 201)
	must(t, al.do("DELETE", "/api/v1/copilot/attachments/"+itoa(idOf(note)), nil), 204)
	if _, err := e.app.Files.Stat(ctx, fu, "/note.txt"); err != nil {
		t.Fatal("dropping the attachment removed the file")
	}
	// Uploads over the limit are refused before they are stored.
	big := al.do("POST", "/api/v1/copilot/attachments/upload?name=big.txt", bytes.Repeat([]byte("x"), int(copilot.MaxUpload)+10))
	if big.status != http.StatusRequestEntityTooLarge {
		t.Errorf("too large an upload: %d", big.status)
	}
}

func atoi(s string) int64 {
	var n int64
	_ = json.Unmarshal([]byte(s), &n)
	return n
}

// TestCopilotAttachedPictures: a picture uploaded from the device is kept
// in Copilot uploads, sent as a picture to a model that sees them,
// refused for one that does not, and named in words later to such a
// model. Pictures are previewed by the picture engine (TEST_IMAGE_ENGINE).
func TestCopilotAttachedPictures(t *testing.T) {
	if os.Getenv("TEST_IMAGE_ENGINE") == "" {
		t.Skip("TEST_IMAGE_ENGINE not set (scripts/build-image-engine.sh)")
	}
	e := newCopilotEnv(t)
	e.llm.Script = echo
	al, alID := e.person("alice")
	fu := files.User{ID: alID, Username: "alice"}
	ctx := context.Background()
	idOf := func(r resp) int64 { return int64(r.body["id"].(float64)) }
	chat := al.question(map[string]any{"chat": 0, "text": "Hello"}).chat()
	var req llmtest.Request
	r := al.do("POST", "/api/v1/copilot/attachments/upload?name=photo.png", pngOf(t))
	pic := must(t, r, 201)
	if pic.body["kind"] != "picture" {
		t.Fatalf("picture %s", pic.raw)
	}
	if _, err := e.app.Files.Stat(ctx, fu, copilot.UploadFolder+"/photo.png"); err != nil {
		t.Fatalf("the upload is not in the uploads folder: %v", err)
	}
	if tr := al.question(map[string]any{"chat": chat, "text": "What is in it?", "attachments": []int64{idOf(pic)}}); tr.status != 422 || !strings.Contains(tr.raw, "does not see pictures") {
		t.Fatalf("a picture to a model without sight: %d %s", tr.status, tr.raw)
	}
	tr := al.question(map[string]any{"chat": chat, "text": "What is in it?", "model": "standin-large", "attachments": []int64{idOf(pic)}})
	if tr.status != 200 {
		t.Fatalf("picture send: %d %s", tr.status, tr.raw)
	}
	// The chat's thumbnail of it, once sent.
	if r := al.do("GET", "/api/v1/copilot/attachments/"+itoa(idOf(pic))+"/preview?w=128", nil); r.status != 200 || len(r.raw) < 100 {
		t.Fatalf("attachment preview: %d (%d bytes)", r.status, len(r.raw))
	}
	req = e.llm.Requests()[len(e.llm.Requests())-1]
	pics := req.Messages[len(req.Messages)-1].Pictures()
	if len(pics) != 1 || !strings.HasPrefix(pics[0], "data:image/") {
		t.Fatalf("pictures sent %d", len(pics))
	}
	// Asked later with a model that does not see pictures: named in words.
	al.question(map[string]any{"chat": chat, "text": "Thanks"})
	req = e.llm.Requests()[len(e.llm.Requests())-1]
	var named bool
	for _, m := range req.Messages {
		named = named || strings.Contains(m.Text(), "A picture was attached here (photo.png)")
		if len(m.Pictures()) > 0 {
			t.Fatal("a picture went to a model that does not see them")
		}
	}
	if !named {
		t.Fatal("the earlier picture was not named")
	}

}

// TestCopilotLongChatOpen: a chat of 500 messages opens on the server
// within its share of C7's 200 ms (the newest screenful: 20 turns), and
// the whole branch is still served for a screen that wants it. Medians of
// ten, after a warm-up; figures in docs/performance.md.
func TestCopilotLongChatOpen(t *testing.T) {
	e := newCopilotEnv(t)
	e.llm.Script = echo
	al, _ := e.person("alice")
	chat := int64(0)
	for i := range 250 {
		chat = al.ask(chat, "Question "+itoa(int64(i))+": what changed in the stock levels this week, and which bins need a recount?").chat()
	}
	median := func(query string) time.Duration {
		var d []time.Duration
		for i := range 13 {
			start := time.Now()
			must(t, al.do("GET", "/api/v1/copilot/chats/"+itoa(chat)+query, nil), 200)
			if i >= 3 {
				d = append(d, time.Since(start))
			}
		}
		slices.Sort(d)
		return d[len(d)/2]
	}
	whole, window := median(""), median("?turns=20")
	t.Logf("a chat of 500 messages: whole branch %v, newest 20 turns %v (median of 10)", whole.Round(10*time.Microsecond), window.Round(10*time.Microsecond))
	// The server's share of the 200 ms to the newest screenful.
	if window > 50*time.Millisecond {
		t.Errorf("the newest 20 turns of a 500-message chat took %v, over 50 ms", window)
	}
}
