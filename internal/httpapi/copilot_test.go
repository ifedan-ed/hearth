package httpapi_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/copilot"
	"hearth/internal/e2ee"
	"hearth/internal/files"
	"hearth/internal/llm/llmtest"
	"hearth/internal/pim"
)

// copilotEnv is Hearth with the stand-in model (internal/llm/llmtest)
// behind LiteLLM's address, and the Copilot on with its model.
type copilotEnv struct {
	*env
	llm *llmtest.Server
}

func newCopilotEnv(t *testing.T, tweak ...func(*config.Config)) *copilotEnv {
	t.Helper()
	stand := llmtest.New()
	srv := httptest.NewServer(stand)
	t.Cleanup(srv.Close)
	e := newEnv(t, append([]func(*config.Config){func(c *config.Config) { c.LiteLLM = config.LiteLLM{URL: srv.URL, Key: llmtest.Key} }}, tweak...)...)
	if _, err := e.app.Copilot.SetAdmin(context.Background(), copilot.CopilotAdmin{Enabled: true, Model: "standin"}); err != nil {
		t.Fatal(err)
	}
	// People may choose the stand-in's other chat model (Settings,
	// Copilot; the admins' list).
	if _, err := e.app.Copilot.SetPeopleModels(context.Background(), []string{"standin-large"}, nil); err != nil {
		t.Fatal(err)
	}
	return &copilotEnv{env: e, llm: stand}
}

// person signs a new member in.
func (e *copilotEnv) person(name string) (*client, int64) {
	e.t.Helper()
	u := e.user(name, false, "user")
	c := e.client()
	must(e.t, c.signin(name, pw), 200)
	return c, u.ID
}

// turn is one streamed turn: its events, and the answer's text.
type turn struct {
	status int
	events []copilot.TurnEvent
	raw    string
}

func (t turn) text() string {
	var b strings.Builder
	for _, e := range t.events {
		if e.Type == "text" {
			b.WriteString(e.Text)
		}
	}
	return b.String()
}

func (t turn) chat() int64 {
	for _, e := range t.events {
		if e.Type == "chat" {
			return e.Chat.ID
		}
	}
	return 0
}

func (t turn) of(kind string) []copilot.TurnEvent {
	var out []copilot.TurnEvent
	for _, e := range t.events {
		if e.Type == kind {
			out = append(out, e)
		}
	}
	return out
}

// stream posts a request whose answer is a turn's event stream.
func (c *client) stream(path string, body any) turn {
	c.e.t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", c.e.base+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", c.origin)
	req.Header.Set("X-CSRF-Token", c.csrf)
	res, err := c.hc.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer res.Body.Close()
	out := turn{status: res.StatusCode}
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		out.raw = string(b)
		return out
	}
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		c.e.t.Fatalf("content type %q", ct)
	}
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 0, 1<<20), 8<<20)
	var all strings.Builder
	for sc.Scan() {
		line := sc.Text()
		all.WriteString(line + "\n")
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var ev copilot.TurnEvent
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			c.e.t.Fatalf("event %q: %v", data, err)
		}
		out.events = append(out.events, ev)
	}
	out.raw = all.String()
	return out
}

func (c *client) ask(chat int64, text string) turn {
	return c.stream("/api/v1/copilot/send", map[string]any{"chat": chat, "text": text})
}

// toolResults are the tool results stored in a chat (what the model read).
func (e *copilotEnv) toolResults(chat int64) string {
	rows, err := e.app.Pool.Query(context.Background(), `SELECT content FROM copilot_messages WHERE chat_id = $1 AND role = 'tool' ORDER BY id`, chat)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		b.WriteString(s + "\n")
	}
	return b.String()
}

// TestCopilotTurn: a question is answered from the person's files with a
// cited source, streamed as it happens, and kept as a chat that reads
// back the same.
func TestCopilotTurn(t *testing.T) {
	e := newCopilotEnv(t)
	al, _ := e.person("alice")
	upload(t, al, "/Quarterly report.txt", "Revenue rose by 12 percent in the third quarter.")

	tr := al.ask(0, "Find my 'report'")
	if tr.status != 200 {
		t.Fatalf("send: %d %s", tr.status, tr.raw)
	}
	chat := tr.chat()
	steps := tr.of("step")
	if chat == 0 || len(steps) != 2 || steps[0].Step.State != "running" || steps[1].Step.State != "done" || steps[1].Step.Label != "Searching files for report" {
		t.Fatalf("events: %s", tr.raw)
	}
	src := tr.of("source")
	if len(src) != 1 || src[0].Source.N != 1 || src[0].Source.Title != "Quarterly report.txt" || src[0].Source.Link != "/files/all/Quarterly%20report.txt" {
		t.Fatalf("sources: %s", tr.raw)
	}
	if !strings.Contains(tr.text(), "Quarterly report.txt [1]") {
		t.Fatalf("answer %q", tr.text())
	}
	if len(tr.of("reasoning")) == 0 || tr.of("done")[0].FirstMs <= 0 {
		t.Fatalf("no reasoning or first-word time: %s", tr.raw)
	}
	// The model was told who, when, the tools and the rules.
	reqs := e.llm.Requests()
	sys := reqs[0].Messages[0].Text()
	if !strings.Contains(sys, "alice") || !strings.Contains(sys, "[2]") || !reqs[0].HasTool("read_file") || !reqs[0].HasTool("create_event") {
		t.Fatalf("system prompt or tools: %.300s", sys)
	}

	// Reading it back gives the same conversation, the reasoning before
	// the search included.
	r := must(t, al.do("GET", "/api/v1/copilot/chats/"+itoa(chat), nil), 200)
	var c copilot.Chat
	_ = json.Unmarshal(r.raw, &c)
	kinds := []string{}
	for _, it := range c.Items {
		kinds = append(kinds, it.Kind)
	}
	if strings.Join(kinds, ",") != "user,answer,step,answer" || c.Items[1].Reasoning == "" || c.Title != "Find my 'report'" || len(c.Sources) != 1 || c.Items[3].Model != "standin" {
		t.Fatalf("chat: %s", r.raw)
	}
	// The step says what it did, for the activity's line, live and read
	// back; read back, also when it ended after the run began.
	if st := steps[1].Step; st.Did != "searched files" || st.Dids != "" {
		t.Fatalf("live step's phrase: %+v", st)
	}
	if st := c.Items[2].Step; st.Did != "searched files" || st.At <= 0 {
		t.Fatalf("stored step's phrase or time: %+v", st)
	}

	// A second question in the same chat: the earlier source keeps its
	// number, a new one gets the next.
	upload(t, al, "/report-notes.md", "# Notes")
	tr = al.ask(chat, "Find 'report' again")
	if !strings.Contains(tr.text(), "[1]") || !strings.Contains(tr.text(), "report-notes.md [2]") {
		t.Fatalf("second answer %q", tr.text())
	}
	// The model got the whole conversation.
	last := e.llm.Requests()[len(e.llm.Requests())-1]
	if len(last.Messages) < 7 {
		t.Fatalf("history of %d messages", len(last.Messages))
	}

	// The history list, rename, delete.
	r = must(t, al.do("GET", "/api/v1/copilot/chats", nil), 200)
	if !strings.Contains(string(r.raw), `"title":"Find my 'report'"`) {
		t.Fatalf("list: %s", r.raw)
	}
	must(t, al.do("PATCH", "/api/v1/copilot/chats/"+itoa(chat), map[string]string{"title": "Reports"}), 200)
	if r := must(t, al.do("GET", "/api/v1/copilot/chats?q=repo", nil), 200); !strings.Contains(string(r.raw), `"title":"Reports"`) {
		t.Fatalf("search: %s", r.raw)
	}
	must(t, al.do("DELETE", "/api/v1/copilot/chats/"+itoa(chat), nil), 204)
	must(t, al.do("GET", "/api/v1/copilot/chats/"+itoa(chat), nil), 404)
}

// TestCopilotSeesOnlyWhatThePersonMay: the Copilot reads with the asking
// person's rights and nothing more, in every source, and chats are their
// owner's alone.
func TestCopilotSeesOnlyWhatThePersonMay(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	bo, _ := e.person("bob")
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Private"}), 201)
	upload(t, al, "/Private/budget-secret.txt", "The secret budget is 4.2 million.")
	upload(t, bo, "/budget-bob.txt", "Bob's own budget.")
	apu, _ := e.app.PIM.UserByID(ctx, alID)
	cal, err := e.app.PIM.DefaultCalendar(ctx, apu)
	if err != nil {
		t.Fatal(err)
	}
	tomorrow := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	if _, err := e.app.PIM.CreateEvent(ctx, apu, cal, pim.Event{Title: "Alice secret meeting", Start: tomorrow + "T10:00:00", End: tomorrow + "T11:00:00", TimeZone: "UTC"}); err != nil {
		t.Fatal(err)
	}
	title := "Alice secret task"
	if _, err := e.app.PIM.CreateTask(ctx, apu, cal, pim.TaskEdit{Summary: &title}); err != nil {
		t.Fatal(err)
	}

	// Files: bob finds his own budget, never alice's, and cannot read it
	// by naming its path.
	tr := bo.ask(0, "Find 'budget'")
	chat := tr.chat()
	if !strings.Contains(tr.text(), "budget-bob.txt") || strings.Contains(tr.raw, "secret") {
		t.Fatalf("bob's search: %s", tr.raw)
	}
	// (What the model read and the answer: the raw stream also carries
	// timestamps, where "4.2" can appear by chance.)
	tr = bo.ask(chat, "read /Private/budget-secret.txt")
	if strings.Contains(tr.text(), "4.2") || strings.Contains(e.toolResults(chat), "4.2 million") {
		t.Fatalf("bob read alice's file: %s", tr.raw)
	}
	// Calendar and tasks: nothing of alice's.
	bo.ask(chat, "What is on my calendar?")
	bo.ask(chat, "Show my tasks")
	if got := e.toolResults(chat); strings.Contains(got, "secret") || strings.Contains(got, "4.2") {
		t.Fatalf("bob's Copilot read alice's data:\n%s", got)
	}
	// Alice's own Copilot sees hers.
	tr = al.ask(0, "What is on my calendar?")
	if !strings.Contains(tr.text(), "Alice secret meeting") {
		t.Fatalf("alice's calendar: %s", tr.raw)
	}
	aliceChat := tr.chat()

	// Once alice shares the folder (read only), bob's Copilot finds it.
	shareTo(t, al, map[string]any{"path": "/Private", "type": "user", "withId": userID(e, "bob"), "permissions": 1})
	tr = bo.ask(chat, "Find 'budget'")
	if !strings.Contains(tr.text(), "budget-secret.txt") {
		t.Fatalf("shared file not found: %s", tr.raw)
	}
	// ...and cannot write into it.
	tr = bo.ask(chat, "save a file /Private/note.md")
	if len(tr.of("action")) != 0 || !strings.Contains(e.toolResults(chat), "may not add files") {
		t.Fatalf("an action into a read-only share was proposed: %s", tr.raw)
	}

	// Chats are their owner's: bob can neither read nor continue nor
	// decide in alice's.
	must(t, bo.do("GET", "/api/v1/copilot/chats/"+itoa(aliceChat), nil), 404)
	if tr := bo.ask(aliceChat, "hello"); tr.status != 404 {
		t.Fatalf("bob wrote in alice's chat: %d", tr.status)
	}
	tr = al.ask(aliceChat, "add a task 'Call Sam'")
	act := tr.of("action")[0].Action
	if tr := bo.stream("/api/v1/copilot/chats/"+itoa(aliceChat)+"/actions/"+itoa(act.ID), map[string]bool{"run": true}); tr.status != 404 {
		t.Fatalf("bob decided alice's action: %d %s", tr.status, tr.raw)
	}
	if r := must(t, bo.do("GET", "/api/v1/copilot/chats", nil), 200); strings.Contains(string(r.raw), "calendar") {
		t.Fatalf("bob's list shows alice's chat: %s", r.raw)
	}

	// Guests have no Copilot.
	e.user("gus", false, "guest")
	g := e.client()
	must(t, g.signin("gus", pw), 200)
	if tr := g.ask(0, "Find 'budget'"); tr.status != 403 {
		t.Fatalf("a guest used the Copilot: %d", tr.status)
	}
	if r := must(t, g.do("GET", "/api/v1/auth/me", nil), 200); r.body["copilot"] != false || hasApp(r, "copilot") {
		t.Fatalf("the Copilot is offered to a guest: %s", r.raw)
	}
}

// endToEndFolder makes a folder of the person's encrypted end to end
// (with a device identity of made-up keys: the server never needs more).
func (e *copilotEnv) endToEndFolder(fu files.User, p string) {
	e.t.Helper()
	ctx := context.Background()
	folder, err := e.app.Files.Mkdir(ctx, fu, p)
	if err != nil {
		e.t.Fatal(err)
	}
	edPub, edPriv, _ := ed25519.GenerateKey(rand.Reader)
	pub := append([]byte("HRTP\x01"), make([]byte, 1216)...)
	_, _ = rand.Read(pub[5:])
	pub = append(pub, edPub...)
	if _, err := e2ee.NewIdentities(e.app.Pool).Put(ctx, fu.ID, e2ee.Identity{Public: pub, SealedPrivate: []byte{1}, PassWrap: []byte{2}, RecoveryWrap: []byte{3}}, false); err != nil {
		e.t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"folder": strconv.FormatInt(folder.ID, 10), "counter": 1, "gen": 1, "members": []any{}, "nonce": "", "data": ""})
	fp := sha256.Sum256(pub)
	sig := ed25519.Sign(edPriv, append([]byte("hearth folder metadata v1\x00"), body...))
	env, _ := json.Marshal(map[string]any{"v": 1, "body": body, "signer": hex.EncodeToString(fp[:]), "sig": sig})
	if _, err := e.app.Files.SetEncryption(ctx, fu, p, files.CryptE2EE, env); err != nil {
		e.t.Fatal(err)
	}
}

// TestCopilotNeverReadsEndToEndFolders: a folder encrypted end to end is
// refused by name and left out of searches and listings.
func TestCopilotNeverReadsEndToEndFolders(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	fu := files.User{ID: alID, Username: "alice"}
	e.endToEndFolder(fu, "/Vault")
	// Bytes the device would have sealed; here plain after the header, to prove the
	// Copilot never reads them.
	name := strings.Repeat("ab", 16)
	if _, _, err := e.app.Files.Write(ctx, fu, "/Vault/"+name, strings.NewReader(sealedHead+"vault words"), int64(len(sealedHead)+11), files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	tr := al.ask(0, "read /Vault/"+name)
	chat := tr.chat()
	al.ask(chat, "what is in the folder /Vault")
	al.ask(chat, "Find 'abab'")
	tr = al.ask(chat, "summarise the folder /Vault")
	got := e.toolResults(chat)
	if strings.Contains(got, "vault words") || strings.Contains(tr.raw, "vault words") || len(tr.of("action")) != 0 {
		t.Fatalf("the Copilot read an end-to-end folder:\n%s\n%s", got, tr.raw)
	}
	if strings.Count(got, "encrypted end to end") < 3 || !strings.Contains(got, "No files or folders") {
		t.Fatalf("refusals not said:\n%s", got)
	}
}

// TestCopilotActions: actions wait for the person's yes; yes runs them as
// the person, no leaves everything as it was; a new message passes over
// a waiting one.
func TestCopilotActions(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	apu, _ := e.app.PIM.UserByID(ctx, alID)

	tr := al.ask(0, "add a task 'Call Sam'")
	chat := tr.chat()
	acts := tr.of("action")
	done := tr.of("done")
	if len(acts) != 1 || acts[0].Action.State != "pending" || acts[0].Action.Summary != `Add the task "Call Sam"` || !done[0].Waiting {
		t.Fatalf("proposal: %s", tr.raw)
	}
	lists, _ := e.app.PIM.TaskLists(ctx, apu)
	if tasks, _ := e.app.PIM.Tasks(ctx, apu, lists); len(tasks) != 0 {
		t.Fatal("the task was made before the yes")
	}
	// Busy while... (not here: the turn ended). Decide yes.
	tr = al.stream("/api/v1/copilot/chats/"+itoa(chat)+"/actions/"+itoa(acts[0].Action.ID), map[string]bool{"run": true})
	if tr.status != 200 || tr.of("action")[0].Action.State != "done" || !strings.HasPrefix(tr.of("action")[0].Action.Link, "/tasks/t/") || !strings.Contains(tr.text(), "Done.") {
		t.Fatalf("yes: %s", tr.raw)
	}
	if tasks, _ := e.app.PIM.Tasks(ctx, apu, lists); len(tasks) != 1 || tasks[0].Summary != "Call Sam" || tasks[0].Due == "" {
		t.Fatalf("tasks %+v", tasks)
	}
	// Deciding twice is refused.
	if tr := al.stream("/api/v1/copilot/chats/"+itoa(chat)+"/actions/"+itoa(acts[0].Action.ID), map[string]bool{"run": true}); tr.status != 404 {
		t.Fatalf("decided twice: %d", tr.status)
	}

	// No: nothing happens.
	tr = al.ask(chat, "schedule an event 'Planning'")
	ev := tr.of("action")[0].Action
	if ev.Fields[0].Value != "Planning" || ev.Fields[2].Value != "Personal" {
		t.Fatalf("event proposal %+v", ev)
	}
	tr = al.stream("/api/v1/copilot/chats/"+itoa(chat)+"/actions/"+itoa(ev.ID), map[string]bool{"run": false})
	if !strings.Contains(tr.text(), "left it") {
		t.Fatalf("no: %s", tr.raw)
	}
	cal, _ := e.app.PIM.DefaultCalendar(ctx, apu)
	views, _ := e.app.PIM.Views(ctx, apu, []pim.Collection{cal}, time.Now(), time.Now().AddDate(0, 0, 3))
	if len(views) != 0 {
		t.Fatal("a declined event was made")
	}
	// Yes to the next one: the event is there, at 10:00 tomorrow.
	tr = al.ask(chat, "schedule an event 'Planning'")
	ev = tr.of("action")[0].Action
	al.stream("/api/v1/copilot/chats/"+itoa(chat)+"/actions/"+itoa(ev.ID), map[string]bool{"run": true})
	views, _ = e.app.PIM.Views(ctx, apu, []pim.Collection{cal}, time.Now(), time.Now().AddDate(0, 0, 3))
	if len(views) != 1 || views[0].Title != "Planning" || views[0].Start.UTC().Hour() != 10 {
		t.Fatalf("events %+v", views)
	}

	// A file; never over an existing one.
	tr = al.ask(chat, "save a file /Plan.md")
	f := tr.of("action")[0].Action
	al.stream("/api/v1/copilot/chats/"+itoa(chat)+"/actions/"+itoa(f.ID), map[string]bool{"run": true})
	// No folder was named: it is in the Copilot folder (deliver.go).
	if n, err := e.app.Files.Stat(ctx, files.User{ID: alID, Username: "alice"}, "/Copilot/Plan.md"); err != nil || n.Size == 0 {
		t.Fatalf("file: %v", err)
	}
	// The same again takes the next free name there; asked for by its
	// whole path, where the file is, it is refused.
	tr = al.ask(chat, "save a file /Plan.md")
	if acts := tr.of("action"); len(acts) != 1 || field(acts[0].Action, "Name") != "Plan (2).md" {
		t.Fatalf("a second file of the name: %s", tr.raw)
	}
	tr = al.ask(chat, "save a file /Copilot/Plan.md")
	if len(tr.of("action")) != 0 {
		t.Fatal("proposed to overwrite a file")
	}

	// A folder's summary reads its files only after the yes.
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Trip"}), 201)
	upload(t, al, "/Trip/day1.txt", "We walked to the lake.")
	upload(t, al, "/Trip/day2.md", "Rain all day.")
	tr = al.ask(chat, "summarise the folder /Trip")
	sum := tr.of("action")[0].Action
	if sum.Fields[1].Value != "2 of 2" {
		t.Fatalf("summary proposal %+v", sum)
	}
	tr = al.stream("/api/v1/copilot/chats/"+itoa(chat)+"/actions/"+itoa(sum.ID), map[string]bool{"run": true})
	if !strings.Contains(e.toolResults(chat), "We walked to the lake.") || !strings.Contains(tr.text(), "day1.txt") {
		t.Fatalf("summary: %s", tr.raw)
	}

	// A new message passes over a waiting action.
	tr = al.ask(chat, "add a task 'Never'")
	never := tr.of("action")[0].Action
	al.ask(chat, "hello")
	r := must(t, al.do("GET", "/api/v1/copilot/chats/"+itoa(chat), nil), 200)
	if !strings.Contains(string(r.raw), `"state":"declined","result":"passed over"`) {
		t.Fatalf("not passed over: %s", r.raw)
	}
	if tr := al.stream("/api/v1/copilot/chats/"+itoa(chat)+"/actions/"+itoa(never.ID), map[string]bool{"run": true}); tr.status != 404 {
		t.Fatal("a passed-over action ran")
	}
}

// TestCopilotSettingsAndSharing: the admins' switch and model (shared
// with Office), a person's own model, busy chats, and a chat shared by
// link.
func TestCopilotSettingsAndSharing(t *testing.T) {
	e := newCopilotEnv(t)
	e.user("root", true, "user")
	ad := e.client()
	must(t, ad.signin("root", pw), 200)
	al, alID := e.person("alice")
	bo, _ := e.person("bob")

	r := must(t, ad.do("GET", "/api/v1/admin/copilot", nil), 200)
	if r.body["model"] != "standin" || !strings.Contains(string(r.raw), `"models":["standin","standin-large"]`) || r.body["possible"] != true {
		t.Fatalf("admin view: %s", r.raw)
	}
	if r := ad.do("PUT", "/api/v1/admin/copilot", map[string]any{"enabled": true, "office": false, "model": "no-such"}); r.status != 422 {
		t.Fatalf("a model LiteLLM does not offer: %d", r.status)
	}
	must(t, al.do("GET", "/api/v1/admin/copilot", nil), 403)

	// A person's own model is used for their turns.
	must(t, al.do("PUT", "/api/v1/me/copilot", map[string]string{"model": "standin-large"}), 200)
	al.ask(0, "hello")
	reqs := e.llm.Requests()
	if reqs[len(reqs)-1].Model != "standin-large" {
		t.Fatalf("model %s", reqs[len(reqs)-1].Model)
	}
	if r := al.do("PUT", "/api/v1/me/copilot", map[string]string{"model": "no-such"}); r.status != 422 {
		t.Fatal("an unknown personal model was accepted")
	}

	// The page is told the Copilot is there while it is on: the header's
	// panel button and its app in the launcher, both or neither; it
	// refuses when off.
	if r := must(t, al.do("GET", "/api/v1/auth/me", nil), 200); r.body["copilot"] != true || !hasApp(r, "copilot") {
		t.Fatalf("the Copilot is on: copilot %v, apps %v", r.body["copilot"], appIDs(r))
	}
	if _, err := e.app.Copilot.SetAdmin(context.Background(), copilot.CopilotAdmin{Enabled: false, Model: "standin"}); err != nil {
		t.Fatal(err)
	}
	if tr := al.ask(0, "hello"); tr.status != 403 {
		t.Fatalf("switched off, still answered: %d", tr.status)
	}
	if r := must(t, al.do("GET", "/api/v1/auth/me", nil), 200); r.body["copilot"] != false || hasApp(r, "copilot") {
		t.Fatal("switched off, still offered")
	}
	if _, err := e.app.Copilot.SetAdmin(context.Background(), copilot.CopilotAdmin{Enabled: true, Model: "standin"}); err != nil {
		t.Fatal(err)
	}

	// One turn at a time per chat.
	tr := al.ask(0, "hello")
	chat := tr.chat()
	if _, err := e.app.Pool.Exec(context.Background(), `UPDATE copilot_chats SET busy_until = now() + interval '1 minute' WHERE id = $1`, chat); err != nil {
		t.Fatal(err)
	}
	if tr := al.ask(chat, "again"); tr.status != 409 {
		t.Fatalf("a second turn at once: %d", tr.status)
	}
	if _, err := e.app.Pool.Exec(context.Background(), `UPDATE copilot_chats SET busy_until = NULL WHERE id = $1`, chat); err != nil {
		t.Fatal(err)
	}

	// Sharing: a link any member may read, never write; off again ends it.
	r = must(t, al.do("PUT", "/api/v1/copilot/chats/"+itoa(chat)+"/share", map[string]bool{"on": true}), 200)
	tok, _ := r.body["share"].(string)
	if tok == "" {
		t.Fatalf("share: %s", r.raw)
	}
	r = must(t, bo.do("GET", "/api/v1/copilot/shared/"+tok, nil), 200)
	if r.body["owner"] != "alice" || r.body["share"] != nil {
		t.Fatalf("shared view: %s", r.raw)
	}
	if tr := bo.ask(chat, "hi"); tr.status != 404 {
		t.Fatal("a reader of the link wrote in the chat")
	}
	must(t, al.do("PUT", "/api/v1/copilot/chats/"+itoa(chat)+"/share", map[string]bool{"on": false}), 200)
	must(t, bo.do("GET", "/api/v1/copilot/shared/"+tok, nil), 404)
	anon := e.client()
	if r := anon.do("GET", "/api/v1/copilot/shared/"+tok, nil); r.status != 401 {
		t.Fatalf("signed out: %d", r.status)
	}
	_ = alID
}

// TestCopilotModelFailure: a model that refuses says why in the stream,
// in plain words (never the provider's message), and the chat stays
// usable; a busy model is asked again and its answer arrives.
func TestCopilotModelFailure(t *testing.T) {
	e := newCopilotEnv(t)
	al, _ := e.person("alice")
	e.llm.Script = func(llmtest.Request) llmtest.Reply {
		return llmtest.Reply{Status: 402, ErrorMessage: `litellm.PaymentRequiredError: OpenAIException - {"message":"Insufficient credits"}` + "\n\nLiteLLM: model group x failed"}
	}
	tr := al.ask(0, "hello")
	errs := tr.of("error")
	if len(errs) != 1 || !strings.HasPrefix(errs[0].Error, "The model's account has run out of credit") || strings.Contains(tr.raw, "litellm") {
		t.Fatalf("failure: %s", tr.raw)
	}
	busy := 0
	e.llm.Script = func(r llmtest.Request) llmtest.Reply {
		if busy++; busy == 1 {
			return llmtest.Reply{Status: 429, ErrorMessage: "rate limited"}
		}
		return llmtest.Copilot(r)
	}
	if tr := al.ask(tr.chat(), "hello"); !strings.Contains(tr.text(), "stand-in") || len(tr.of("error")) != 0 {
		t.Fatalf("a busy model not asked again: %s", tr.raw)
	}
	e.llm.Script = llmtest.Copilot
	if tr := al.ask(tr.chat(), "hello"); !strings.Contains(tr.text(), "stand-in") {
		t.Fatalf("after a failure: %s", tr.raw)
	}
}

// TestCopilotMail: the Copilot searches and reads the person's own mail,
// never another's, and saves a draft (never sent) once confirmed. Needs
// the throwaway mail server (scripts/test.sh starts it).
func TestCopilotMail(t *testing.T) {
	base, users := mailTestEnv(t)
	e := newCopilotEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20}
	})
	run := fmt.Sprintf("r%d", time.Now().UnixNano()%1e9)
	connect := func(c *client, u mailUser) int {
		r := must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": u.login, "secret": u.password, "auth": "password"}), 201)
		return int(r.body["account"].(map[string]any)["id"].(float64))
	}
	ada, _ := e.person("ada")
	e.setProfile("ada", "", users[0].login)
	bob, _ := e.person("bob")
	sender, _ := e.person("sam")
	a1 := connect(ada, users[0])
	connect(bob, users[1])
	s3 := connect(sender, users[2])
	jacct := func(c *client, acct int) string {
		r := must(t, c.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", acct), nil), 200)
		return r.body["primaryAccounts"].(map[string]any)["urn:ietf:params:jmap:mail"].(string)
	}
	sender.send(s3, jacct(sender, s3), users[2].login, users[0].login, "Invoice "+run, "Please pay 240 EUR by Friday.")
	ja := jacct(ada, a1)
	eventually(t, "the mail to arrive", 20*time.Second, func() bool { return len(ada.query(a1, ja, ada.boxes(a1, ja)["inbox"], run)) > 0 })
	id := ada.query(a1, ja, ada.boxes(a1, ja)["inbox"], run)[0]

	// Ada's Copilot finds it and reads it.
	tr := ada.ask(0, "Search my mail for '"+run+"'")
	chat := tr.chat()
	if !strings.Contains(tr.text(), "Invoice "+run) {
		t.Fatalf("search: %s", tr.raw)
	}
	src := tr.of("source")
	if len(src) == 0 || src[0].Source.Kind != "mail" || !strings.HasPrefix(src[0].Source.Link, fmt.Sprintf("/mail?open=%d:", a1)) {
		t.Fatalf("mail source: %s", tr.raw)
	}
	ada.ask(chat, fmt.Sprintf(`/tool read_mail {"account":%d,"id":%q}`, a1, id))
	if got := e.toolResults(chat); !strings.Contains(got, "Please pay 240 EUR by Friday.") {
		t.Fatalf("read: %s", got)
	}
	// Bob's finds nothing of it, and cannot read it by its numbers.
	tr = bob.ask(0, "Search my mail for '"+run+"'")
	bchat := tr.chat()
	bob.ask(bchat, fmt.Sprintf(`/tool read_mail {"account":%d,"id":%q}`, a1, id))
	if got := e.toolResults(bchat); strings.Contains(got, "240 EUR") || strings.Contains(got, "Invoice") {
		t.Fatalf("bob's Copilot read ada's mail: %s", got)
	}

	// A draft, after the yes, in Ada's Drafts; nothing sent.
	tr = ada.ask(chat, "draft a mail to "+users[2].login+" 'Re: Invoice "+run+"'")
	act := tr.of("action")
	if len(act) != 1 || act[0].Action.Fields[0].Value != users[0].login {
		t.Fatalf("draft proposal: %s", tr.raw)
	}
	if n := len(ada.query(a1, ja, ada.boxes(a1, ja)["drafts"], "Re: Invoice "+run)); n != 0 {
		t.Fatal("a draft before the yes")
	}
	tr = ada.stream("/api/v1/copilot/chats/"+itoa(chat)+"/actions/"+itoa(act[0].Action.ID), map[string]bool{"run": true})
	if a := tr.of("action"); len(a) != 1 || a[0].Action.State != "done" || !strings.HasPrefix(a[0].Action.Link, fmt.Sprintf("/mail?open=%d:", a1)) {
		t.Fatalf("draft: %s", tr.raw)
	}
	// The server's search index may follow a moment later.
	eventually(t, "the draft in Drafts", 20*time.Second, func() bool { return len(ada.query(a1, ja, ada.boxes(a1, ja)["drafts"], run)) == 1 })
	if n := len(ada.query(a1, ja, ada.boxes(a1, ja)["sent"], run)); n != 0 {
		t.Fatal("the draft was sent")
	}
}

// TestCopilotRealModel runs a turn on the real LiteLLM with a real model
// (it costs a little): COPILOT_LITELLM_URL, COPILOT_LITELLM_KEY_FILE and
// COPILOT_MODEL (ds-deepseek-v4.1-flash). It checks the model calls a
// tool, cites the file and answers from it, then proposes a task; and
// logs the time to the first word.
func TestCopilotRealModel(t *testing.T) {
	url, keyFile, model := os.Getenv("COPILOT_LITELLM_URL"), os.Getenv("COPILOT_LITELLM_KEY_FILE"), os.Getenv("COPILOT_MODEL")
	if url == "" || keyFile == "" || model == "" {
		t.Skip("COPILOT_LITELLM_URL, COPILOT_LITELLM_KEY_FILE and COPILOT_MODEL not set")
	}
	key, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(c *config.Config) { c.LiteLLM = config.LiteLLM{URL: url, Key: strings.TrimSpace(string(key))} })
	if _, err := e.app.Copilot.SetAdmin(context.Background(), copilot.CopilotAdmin{Enabled: true, Model: model}); err != nil {
		t.Fatal(err)
	}
	e.user("alice", false, "user")
	al := e.client()
	must(t, al.signin("alice", pw), 200)
	upload(t, al, "/Budget 2027.txt", "Budget 2027\nTravel: 3,400 EUR\nEquipment: 12,750 EUR\nTotal: 16,150 EUR\n")

	start := time.Now()
	tr := al.ask(0, "How much is planned for equipment in my 2027 budget file?")
	t.Logf("first word after %d ms, whole turn %v", tr.of("done")[0].FirstMs, time.Since(start).Round(time.Millisecond))
	t.Logf("answer: %s", tr.text())
	if !strings.Contains(strings.ReplaceAll(tr.text(), " ", ""), "12,750") && !strings.Contains(tr.text(), "12750") {
		t.Errorf("the answer lacks the figure: %s", tr.raw)
	}
	if !strings.Contains(tr.text(), "[1]") {
		t.Errorf("the answer cites nothing: %q", tr.text())
	}
	start = time.Now()
	tr2 := al.ask(tr.chat(), "Add a task to review the equipment budget, due next Friday.")
	t.Logf("proposal after %v: %s", time.Since(start).Round(time.Millisecond), tr2.text())
	if acts := tr2.of("action"); len(acts) != 1 || acts[0].Action.Tool != "create_task" {
		t.Errorf("no task proposed: %s", tr2.raw)
	} else {
		tr3 := al.stream("/api/v1/copilot/chats/"+itoa(tr.chat())+"/actions/"+itoa(acts[0].Action.ID), map[string]bool{"run": true})
		t.Logf("after yes: %s", tr3.text())
		if tr3.of("action")[0].Action.State != "done" {
			t.Errorf("the task did not run: %s", tr3.raw)
		}
	}
}

func userID(e *copilotEnv, name string) int64 {
	var id int64
	if err := e.app.Pool.QueryRow(context.Background(), `SELECT id FROM users WHERE username = $1`, name).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}
