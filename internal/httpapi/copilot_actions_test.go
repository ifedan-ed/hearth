package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/copilot"
	"hearth/internal/files"
)

// The Copilot's actions offered on demand (docs/copilot-v2.md, S6a):
// every one is a proposal that changes nothing until the person
// confirms it, runs as the person once confirmed, and is refused for
// what they may not do. Files here; mail in TestCopilotMailActions.

// decide answers a proposal and returns the turn that follows.
func (c *client) decide(chat int64, a *copilot.ActionView, yes bool) turn {
	c.e.t.Helper()
	tr := c.stream("/api/v1/copilot/chats/"+itoa(chat)+"/actions/"+itoa(a.ID), map[string]bool{"run": yes})
	if tr.status != 200 {
		c.e.t.Fatalf("decide %s: %d %s", a.Tool, tr.status, tr.raw)
	}
	return tr
}

// proposal is the one proposal a turn made (fatal otherwise).
func proposal(t *testing.T, tr turn) *copilot.ActionView {
	t.Helper()
	acts := tr.of("action")
	if len(acts) != 1 || acts[0].Action.State != "pending" {
		t.Fatalf("one proposal expected: %s", tr.raw)
	}
	return acts[0].Action
}

// field is a proposal's field by label.
func field(a *copilot.ActionView, label string) string {
	for _, f := range a.Fields {
		if f.Label == label {
			return f.Value
		}
	}
	return ""
}

// decided is the action's state after a decision.
func decided(t *testing.T, tr turn) *copilot.ActionView {
	t.Helper()
	acts := tr.of("action")
	if len(acts) == 0 {
		t.Fatalf("no decision: %s", tr.raw)
	}
	return acts[len(acts)-1].Action
}

// TestCopilotFileActions: edit (with the difference shown, a version
// kept, and never over a change made meanwhile), rename, move, copy,
// tag, share (a link and a person) and delete to the trash: each first a
// proposal that changes nothing, then done once confirmed; declined,
// nothing. The tools load on demand: by a word of the question, or by
// load_tools when none is there. Someone else gets only refusals, and a
// read-only share cannot be changed through the Copilot.
func TestCopilotFileActions(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	bo, boID := e.person("bob")
	alu := files.User{ID: alID, Username: "alice"}
	text := func(p string) string {
		t.Helper()
		rc, _, err := e.app.Files.Read(ctx, alu, p, 0, -1)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		defer rc.Close()
		b, _ := io.ReadAll(rc)
		return string(b)
	}
	exists := func(u files.User, p string) bool {
		_, err := e.app.Files.Stat(ctx, u, p)
		return err == nil
	}
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Docs"}), 201)
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Archive"}), 201)
	upload(t, al, "/Docs/plan.md", "# Plan\n\nHello world\nSecond line\n")
	upload(t, al, "/Docs/old.txt", "old notes")

	// A plain question offers none of the actions, only load_tools.
	tr := al.ask(0, "hello")
	chat := tr.chat()
	if tools := e.llm.LastTools(); strings.Contains(tools, "edit_file") || !strings.Contains(tools, "load_tools") {
		t.Fatalf("a plain question's tools: %s", tools)
	}

	// Edit: the difference on the card, nothing written before the yes.
	tr = al.ask(chat, "edit /Docs/plan.md 'Hello'")
	ed := proposal(t, tr)
	if ch := field(ed, "Changes"); !strings.Contains(ch, "-Hello world") || !strings.Contains(ch, "+Hello, edited by the stand-in world") ||
		field(ed, "Lines") != "1 removed, 1 added; the old text stays as a version" {
		t.Fatalf("edit proposal %+v", ed.Fields)
	}
	if strings.Contains(text("/Docs/plan.md"), "edited") {
		t.Fatal("edited before the yes")
	}
	if got := decided(t, al.decide(chat, ed, true)); got.State != "done" || got.Link != "/files/all/Docs/plan.md" {
		t.Fatalf("edit: %+v", got)
	}
	if got := text("/Docs/plan.md"); got != "# Plan\n\nHello, edited by the stand-in world\nSecond line\n" {
		t.Fatalf("edited text %q", got)
	}
	if vs, err := e.app.Files.Versions(ctx, alu, "/Docs/plan.md"); err != nil || len(vs) == 0 {
		t.Fatalf("no version kept: %v %v", vs, err)
	}

	// An edit confirmed after the file changed is refused, not written
	// over the change.
	ed = proposal(t, al.ask(chat, "edit /Docs/plan.md 'Second line'"))
	upload(t, al, "/Docs/plan.md", "# Plan\n\nSomeone else's words\nSecond line\n")
	if got := decided(t, al.decide(chat, ed, true)); got.State != "failed" || !strings.Contains(got.Result, "changed after this edit was proposed") {
		t.Fatalf("an edit over a change: %+v", got)
	}
	if got := text("/Docs/plan.md"); got != "# Plan\n\nSomeone else's words\nSecond line\n" {
		t.Fatalf("the change was overwritten: %q", got)
	}

	// Declined: nothing.
	rn := proposal(t, al.ask(chat, "rename /Docs/old.txt 'older.txt'"))
	if field(rn, "From") != "old.txt" || field(rn, "To") != "older.txt" {
		t.Fatalf("rename proposal %+v", rn.Fields)
	}
	al.decide(chat, rn, false)
	if !exists(alu, "/Docs/old.txt") || exists(alu, "/Docs/older.txt") {
		t.Fatal("a declined rename happened")
	}

	// Without a word that loads them, the model loads the tools first.
	tr = al.ask(0, `/tool rename_file {"path":"/Docs/old.txt","name":"older.txt"}`)
	chat2 := tr.chat()
	if st := tr.of("step"); len(st) < 2 || st[0].Step.Tool != "load_tools" || st[len(st)-1].Step.Note != "8 tools" {
		t.Fatalf("load_tools first: %s", tr.raw)
	}
	rn = proposal(t, tr)
	if !exists(alu, "/Docs/old.txt") {
		t.Fatal("renamed before the yes")
	}
	al.decide(chat2, rn, true)
	if exists(alu, "/Docs/old.txt") || !exists(alu, "/Docs/older.txt") {
		t.Fatal("not renamed")
	}
	// The chat keeps the tools it loaded: the next turn declares them
	// without loading again.
	al.ask(chat2, "hello")
	if !strings.Contains(e.llm.LastTools(), "rename_file") {
		t.Fatal("the loaded tools were dropped")
	}

	// Move, copy, tag.
	mv := proposal(t, al.ask(chat, "move /Docs/older.txt /Archive"))
	if field(mv, "To the folder") != "/Archive" || field(mv, "1 item") != "/Docs/older.txt" {
		t.Fatalf("move proposal %+v", mv.Fields)
	}
	if !exists(alu, "/Docs/older.txt") {
		t.Fatal("moved before the yes")
	}
	al.decide(chat, mv, true)
	if exists(alu, "/Docs/older.txt") || !exists(alu, "/Archive/older.txt") {
		t.Fatal("not moved")
	}
	cp := proposal(t, al.ask(chat, "copy /Docs/plan.md /Archive"))
	al.decide(chat, cp, true)
	if !exists(alu, "/Docs/plan.md") || !exists(alu, "/Archive/plan.md") {
		t.Fatal("not copied")
	}
	if tr := al.ask(chat, "copy /Docs/plan.md /Archive"); len(tr.of("action")) != 0 || !strings.Contains(e.toolResults(chat), "has a plan.md already") {
		t.Fatalf("a copy over an item was proposed: %s", tr.raw)
	}
	tg := proposal(t, al.ask(chat, "tag /Docs/plan.md 'urgent'"))
	if n, _ := e.app.Files.Stat(ctx, alu, "/Docs/plan.md"); func() bool { x, _ := e.app.Files.ExtrasOf(ctx, alu, []int64{n.ID}); return len(x.Tags[n.ID]) > 0 }() {
		t.Fatal("tagged before the yes")
	}
	al.decide(chat, tg, true)
	n, _ := e.app.Files.Stat(ctx, alu, "/Docs/plan.md")
	if x, _ := e.app.Files.ExtrasOf(ctx, alu, []int64{n.ID}); len(x.Tags[n.ID]) != 1 {
		t.Fatalf("not tagged: %+v", x)
	}

	// Share: a link with its options, then a person with edit rights.
	sh := proposal(t, al.ask(chat, `/tool share_file {"path":"/Docs/plan.md","link":true,"expires":"`+time.Now().AddDate(0, 0, 7).Format("2006-01-02")+`","password":"open sesame"}`))
	if field(sh, "Public link") != "anyone with the link" || field(sh, "Link password") != "open sesame" || field(sh, "Expires") == "" {
		t.Fatalf("share proposal %+v", sh.Fields)
	}
	if list, _ := e.app.Shares.ForPath(ctx, alu, "/Docs/plan.md"); len(list) != 0 {
		t.Fatal("shared before the yes")
	}
	if got := decided(t, al.decide(chat, sh, true)); got.State != "done" || !strings.Contains(got.Link, "/s/") {
		t.Fatalf("link share: %+v", got)
	}
	sh = proposal(t, al.ask(chat, `/tool share_file {"path":"/Docs","people":["bob"],"permission":"edit"}`))
	if field(sh, "With") != "bob (bob)" || field(sh, "They may") != "view and edit" {
		t.Fatalf("person share %+v", sh.Fields)
	}
	al.decide(chat, sh, true)
	list, _ := e.app.Shares.ForPath(ctx, alu, "/Docs")
	if len(list) != 1 || list[0].WithID != boID || !list[0].Permissions.Has(files.PermUpdate) {
		t.Fatalf("shares %+v", list)
	}

	// Delete: to the trash, after the yes.
	dl := proposal(t, al.ask(chat, "delete /Archive/older.txt"))
	if !exists(alu, "/Archive/older.txt") {
		t.Fatal("deleted before the yes")
	}
	if got := decided(t, al.decide(chat, dl, true)); got.State != "done" {
		t.Fatalf("delete: %+v", got)
	}
	trash, _ := e.app.Files.Trash(ctx, alu)
	if exists(alu, "/Archive/older.txt") || len(trash) != 1 || trash[0].Name != "older.txt" {
		t.Fatalf("not in the trash: %+v", trash)
	}

	// Bob: nothing of alice's by its paths, and nothing he may only view.
	tr = bo.ask(0, `/tool load_tools {"groups":["file_actions"]}`)
	bchat := tr.chat()
	for _, call := range []string{
		`/tool edit_file {"path":"/Archive/plan.md","content":"bob"}`,
		`/tool rename_file {"path":"/Archive/plan.md","name":"x.md"}`,
		`/tool delete_files {"paths":["/Archive"]}`,
		`/tool share_file {"path":"/Archive","link":true}`,
		`/tool move_files {"paths":["/Archive/plan.md"],"to":"/"}`,
	} {
		if tr := bo.ask(bchat, call); len(tr.of("action")) != 0 {
			t.Fatalf("bob was offered %s: %s", call, tr.raw)
		}
	}
	// A file alice shares with him to view only.
	upload(t, al, "/Viewonly.md", "look, do not touch")
	shareTo(t, al, map[string]any{"path": "/Viewonly.md", "type": "user", "withId": boID, "permissions": 1})
	bou := files.User{ID: boID, Username: "bob"}
	if !exists(bou, "/Viewonly.md") {
		t.Fatal("the share did not reach bob")
	}
	for _, call := range []string{
		`/tool edit_file {"path":"/Viewonly.md","content":"bob was here"}`,
		`/tool share_file {"path":"/Viewonly.md","link":true}`,
	} {
		if tr := bo.ask(bchat, call); len(tr.of("action")) != 0 {
			t.Fatalf("bob may only view but was offered %s: %s", call, tr.raw)
		}
	}
	got := e.toolResults(bchat)
	for _, want := range []string{"there is no /Archive/plan.md", "you may not change Viewonly.md", "you may not share Viewonly.md"} {
		if !strings.Contains(got, want) {
			t.Fatalf("bob's refusals lack %q:\n%s", want, got)
		}
	}
	for _, leak := range []string{"Someone else", "Hello", "Plan"} {
		if strings.Contains(got, leak) {
			t.Fatalf("bob's Copilot read %q:\n%s", leak, got)
		}
	}
}

// TestCopilotNothingWithoutConfirm: every action offered on demand,
// called by the model with arguments it would run with, only proposes:
// the database's files, shares and trash are the same before the yes,
// and a passed-over proposal never runs. Mail is checked against the
// mail server in TestCopilotMailActions.
func TestCopilotNothingWithoutConfirm(t *testing.T) {
	e := newCopilotEnv(t)
	al, alID := e.person("alice")
	e.person("bob")
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/A"}), 201)
	upload(t, al, "/A/a.md", "alpha\n")
	snapshot := func() string {
		var b strings.Builder
		for _, q := range []string{
			`SELECT count(*), coalesce(sum(size),0), coalesce(string_agg(name || ':' || etag, ',' ORDER BY id),'') FROM fs_entries`,
			`SELECT count(*) FROM shares`,
			`SELECT count(*) FROM file_tags`,
			`SELECT count(*) FROM favourites`,
		} {
			var a, c any
			var s string
			row := e.app.Pool.QueryRow(context.Background(), q)
			var err error
			if strings.Contains(q, "string_agg") {
				err = row.Scan(&a, &c, &s)
			} else {
				err = row.Scan(&a)
			}
			if err != nil {
				t.Fatalf("%s: %v", q, err)
			}
			fmt.Fprintf(&b, "%v %v %s\n", a, c, s)
		}
		return b.String()
	}
	tr := al.ask(0, `/tool load_tools {"groups":["file_actions"]}`)
	chat := tr.chat()
	// Opened as a person opens the Copilot: their Copilot folder is there.
	must(t, al.do("GET", "/api/v1/copilot/chats", nil), 200)
	before := snapshot()
	calls := map[string]any{
		"edit_file":    map[string]any{"path": "/A/a.md", "content": "omega\n"},
		"rename_file":  map[string]any{"path": "/A/a.md", "name": "b.md"},
		"move_files":   map[string]any{"paths": []string{"/A/a.md"}, "to": "/"},
		"copy_files":   map[string]any{"paths": []string{"/A/a.md"}, "to": "/"},
		"tag_files":    map[string]any{"paths": []string{"/A/a.md"}, "add": []string{"x"}, "favourite": true},
		"share_file":   map[string]any{"path": "/A", "people": []string{"bob"}, "link": true},
		"delete_files": map[string]any{"paths": []string{"/A"}},
	}
	var pending []*copilot.ActionView
	for name, args := range calls {
		raw, _ := json.Marshal(args)
		tr := al.ask(chat, "/tool "+name+" "+string(raw))
		pending = append(pending, proposal(t, tr))
	}
	if got := snapshot(); got != before {
		t.Fatalf("something changed before any yes:\n%s\n%s", before, got)
	}
	// Every proposal but the last was passed over by the next question,
	// so it can never run; and the last is declined.
	for _, a := range pending[:len(pending)-1] {
		if tr := al.stream("/api/v1/copilot/chats/"+itoa(chat)+"/actions/"+itoa(a.ID), map[string]bool{"run": true}); tr.status != 404 {
			t.Fatalf("a passed-over %s could run: %d", a.Tool, tr.status)
		}
	}
	al.decide(chat, pending[len(pending)-1], false)
	if got := snapshot(); got != before {
		t.Fatalf("something changed after a no:\n%s\n%s", before, got)
	}
	_ = alID
}

// TestCopilotMailActions: send, reply, forward and sort mail, each only
// after the yes, through the throwaway mail server (never an outside
// address): before it nothing arrives or moves; after it the message
// arrives, threaded, or the messages are flagged or moved. Bob's
// Copilot cannot use Ada's mailbox by its numbers.
func TestCopilotMailActions(t *testing.T) {
	base, users := mailTestEnv(t)
	e := newCopilotEnv(t, func(c *config.Config) {
		// 1 MB: small enough for the test to go over it with one file.
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 1 << 20}
	})
	run := fmt.Sprintf("r%d", time.Now().UnixNano()%1e9)
	connect := func(c *client, u mailUser) int {
		r := must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": u.login, "secret": u.password, "auth": "password"}), 201)
		return int(r.body["account"].(map[string]any)["id"].(float64))
	}
	jacct := func(c *client, acct int) string {
		r := must(t, c.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", acct), nil), 200)
		return r.body["primaryAccounts"].(map[string]any)["urn:ietf:params:jmap:mail"].(string)
	}
	ada, _ := e.person("ada")
	e.setProfile("ada", "", users[0].login)
	bob, _ := e.person("bob")
	sam, _ := e.person("sam")
	a1, b1, s1 := connect(ada, users[0]), connect(bob, users[1]), connect(sam, users[2])
	ja, jb, js := jacct(ada, a1), jacct(bob, b1), jacct(sam, s1)
	// in are a folder's messages with exactly this subject (the test
	// server's subject search splits "Re: x" into words, so the run's
	// mark finds the candidates and the subject is compared here).
	in := func(c *client, acct int, j, box, subject string) []string {
		ids := c.query(acct, j, c.boxes(acct, j)[box], run)
		if len(ids) == 0 {
			return nil
		}
		r := c.jm(acct, []any{"Email/get", map[string]any{"accountId": j, "ids": ids, "properties": []string{"id", "subject"}}, "g"})
		var out []string
		for _, m := range r["g"]["list"].([]any) {
			if m := m.(map[string]any); m["subject"] == subject {
				out = append(out, m["id"].(string))
			}
		}
		return out
	}
	inbox := func(c *client, acct int, j, subject string) []string { return in(c, acct, j, "inbox", subject) }
	// noDraft: nothing of this run waits in Ada's Drafts. A send through
	// any of the tools leaves the message in Sent only.
	noDraft := func(after string) {
		t.Helper()
		if ids := ada.query(a1, ja, ada.boxes(a1, ja)["drafts"], run); len(ids) != 0 {
			t.Fatalf("after %s: %d left in Drafts", after, len(ids))
		}
	}
	// received is one message as its recipient got it: how it is
	// threaded and what it carries.
	received := func(c *client, acct int, j, id string) map[string]any {
		return c.jm(acct, []any{"Email/get", map[string]any{"accountId": j, "ids": []string{id},
			"properties": []string{"messageId", "inReplyTo", "references", "preview", "attachments"}}, "g"})["g"]["list"].([]any)[0].(map[string]any)
	}
	attached := func(m map[string]any) []string {
		var out []string
		list, _ := m["attachments"].([]any)
		for _, a := range list {
			out = append(out, fmt.Sprint(a.(map[string]any)["name"]))
		}
		return out
	}
	upload(t, ada, "/report.txt", "the quarterly report")
	upload(t, ada, "/cv.txt", "curriculum vitae")
	// Over the 1 MB this server's mail carries.
	upload(t, ada, "/big.bin", strings.Repeat("x", 1<<20+1))

	// Send, with an attachment from Files: the card shows it all; nothing
	// goes before the yes.
	tr := ada.ask(0, "send a mail to "+users[2].login+" 'Hello "+run+"'")
	chat := tr.chat()
	sd := proposal(t, tr)
	if field(sd, "To") != users[2].login || field(sd, "Not in your contacts") != users[2].login || !strings.Contains(field(sd, "Message"), "from the stand-in") {
		t.Fatalf("send proposal %+v", sd.Fields)
	}
	ada.decide(chat, sd, false)
	sd = proposal(t, ada.ask(chat, fmt.Sprintf(`/tool send_mail {"to":[%q],"subject":"Report %s","body":"Here it is.","attachments":["/report.txt"]}`, users[2].login, run)))
	if field(sd, "Attachments") != "report.txt" {
		t.Fatalf("attachment %+v", sd.Fields)
	}
	time.Sleep(2 * time.Second)
	if n := len(inbox(sam, s1, js, run)); n != 0 {
		t.Fatalf("%d sent before the yes (or a declined one went)", n)
	}
	if got := decided(t, ada.decide(chat, sd, true)); got.State != "done" || !strings.HasPrefix(got.Link, fmt.Sprintf("/mail?open=%d:", a1)) {
		t.Fatalf("send: %+v", got)
	}
	eventually(t, "the mail to arrive", 20*time.Second, func() bool { return len(inbox(sam, s1, js, "Report "+run)) == 1 })
	if len(inbox(sam, s1, js, "Hello "+run)) != 0 {
		t.Fatal("the declined message went")
	}
	if len(in(ada, a1, ja, "sent", "Report "+run)) != 1 {
		t.Fatal("not in Sent")
	}
	noDraft("a send")

	// Reply: to the sender, threaded, with the original quoted.
	sam.send(s1, js, users[2].login, users[0].login, "Invoice "+run, "Please pay 240 EUR by Friday.")
	eventually(t, "the invoice to arrive", 20*time.Second, func() bool { return len(inbox(ada, a1, ja, "Invoice "+run)) == 1 })
	inv := inbox(ada, a1, ja, "Invoice "+run)[0]
	rp := proposal(t, ada.ask(chat, fmt.Sprintf(`/tool reply_mail {"account":%d,"id":%q,"body":"Paid today."}`, a1, inv)))
	if field(rp, "To") != users[2].login || field(rp, "Subject") != "Re: Invoice "+run || field(rp, "Message") != "Paid today." {
		t.Fatalf("reply proposal %+v", rp.Fields)
	}
	if got := decided(t, ada.decide(chat, rp, true)); got.State != "done" {
		t.Fatalf("reply: %+v", got)
	}
	eventually(t, "the reply to arrive", 20*time.Second, func() bool { return len(inbox(sam, s1, js, "Re: Invoice "+run)) == 1 })
	got := received(sam, s1, js, inbox(sam, s1, js, "Re: Invoice "+run)[0])
	if got["inReplyTo"] == nil || !strings.Contains(fmt.Sprint(got["preview"]), "Paid today.") || len(attached(got)) != 0 {
		t.Fatalf("the reply: %v", got)
	}
	noDraft("a reply")

	// Reply with files from Files: the same argument and card line as a
	// send's, and still a reply (In-Reply-To and References name the
	// message answered, the original is quoted), never a new message.
	sam.send(s1, js, users[2].login, users[0].login, "Vacancy "+run, "Please send your CV.")
	eventually(t, "the vacancy to arrive", 20*time.Second, func() bool { return len(inbox(ada, a1, ja, "Vacancy "+run)) == 1 })
	vac := inbox(ada, a1, ja, "Vacancy "+run)[0]
	asked := received(ada, a1, ja, vac)["messageId"].([]any)[0].(string)
	rp = proposal(t, ada.ask(chat, fmt.Sprintf(`/tool reply_mail {"account":%d,"id":%q,"body":"My CV is attached.","attachments":["cv.txt","/report.txt"]}`, a1, vac)))
	if field(rp, "To") != users[2].login || field(rp, "Subject") != "Re: Vacancy "+run || field(rp, "Attachments") != "cv.txt, report.txt" {
		t.Fatalf("reply with files, proposal %+v", rp.Fields)
	}
	time.Sleep(2 * time.Second)
	if n := len(inbox(sam, s1, js, "Re: Vacancy "+run)); n != 0 {
		t.Fatalf("%d replies sent before the yes", n)
	}
	if got := decided(t, ada.decide(chat, rp, true)); got.State != "done" {
		t.Fatalf("reply with files: %+v", got)
	}
	eventually(t, "the reply with files to arrive", 20*time.Second, func() bool { return len(inbox(sam, s1, js, "Re: Vacancy "+run)) == 1 })
	got = received(sam, s1, js, inbox(sam, s1, js, "Re: Vacancy "+run)[0])
	if fmt.Sprint(got["inReplyTo"]) != fmt.Sprint([]any{asked}) || !strings.Contains(fmt.Sprint(got["references"]), asked) {
		t.Fatalf("the reply with files is not threaded to %s: %v", asked, got)
	}
	if fmt.Sprint(attached(got)) != "[cv.txt report.txt]" || !strings.Contains(fmt.Sprint(got["preview"]), "My CV is attached.") {
		t.Fatalf("the reply with files: %v", got)
	}
	if len(in(ada, a1, ja, "sent", "Re: Vacancy "+run)) != 1 {
		t.Fatal("the reply with files is not in Sent")
	}
	noDraft("a reply with files")

	// The limit is the send's, on all three: files over what mail carries
	// here go as share links, said on the card (never a refusal); what
	// fits stays attached. A file that is not there is still refused.
	for _, c := range []struct{ call, attach string }{
		{fmt.Sprintf(`/tool send_mail {"to":[%q],"subject":"Big %s","body":"x","attachments":["/big.bin"]}`, users[2].login, run), ""},
		{fmt.Sprintf(`/tool reply_mail {"account":%d,"id":%q,"body":"x","attachments":["/cv.txt","/big.bin"]}`, a1, vac), "cv.txt"},
		{fmt.Sprintf(`/tool forward_mail {"account":%d,"id":%q,"to":[%q],"attachments":["/big.bin"]}`, a1, vac, users[1].login), ""},
	} {
		big := proposal(t, ada.ask(chat, c.call))
		if !strings.HasPrefix(field(big, "Links"), "big.bin") || field(big, "Attachments") != c.attach {
			t.Fatalf("%s: %+v", c.call, big.Fields)
		}
		ada.decide(chat, big, false)
	}
	if tr := ada.ask(chat, fmt.Sprintf(`/tool reply_mail {"account":%d,"id":%q,"body":"x","attachments":["/nowhere.txt"]}`, a1, vac)); len(tr.of("action")) != 0 {
		t.Fatalf("proposed a missing file: %s", tr.raw)
	}
	if got := e.toolResults(chat); !strings.Contains(got, "no file /nowhere.txt in your files") {
		t.Fatalf("the refusal: %s", got)
	}
	// Sent: the big file arrives as a read-only share link in the text,
	// not as an attachment.
	big := proposal(t, ada.ask(chat, fmt.Sprintf(`/tool send_mail {"to":[%q],"subject":"Big %s","body":"The data.","attachments":["/big.bin"]}`, users[2].login, run)))
	if got := decided(t, ada.decide(chat, big, true)); got.State != "done" {
		t.Fatalf("send with a link: %+v", got)
	}
	eventually(t, "the mail with a link to arrive", 20*time.Second, func() bool { return len(inbox(sam, s1, js, "Big "+run)) == 1 })
	got = received(sam, s1, js, inbox(sam, s1, js, "Big "+run)[0])
	if len(attached(got)) != 0 || !strings.Contains(fmt.Sprint(got["preview"]), "big.bin (1.0 MB): ") || !strings.Contains(fmt.Sprint(got["preview"]), "/s/") {
		t.Fatalf("the mail with a link: %v", got)
	}

	// Forward: to Bob, with the original under Ada's words.
	fw := proposal(t, ada.ask(chat, fmt.Sprintf(`/tool forward_mail {"account":%d,"id":%q,"to":[%q],"body":"FYI"}`, a1, inv, users[1].login)))
	if field(fw, "Subject") != "Fwd: Invoice "+run || !strings.Contains(field(fw, "Forwarded"), "Invoice "+run) {
		t.Fatalf("forward proposal %+v", fw.Fields)
	}
	ada.decide(chat, fw, true)
	eventually(t, "the forward to arrive", 20*time.Second, func() bool { return len(inbox(bob, b1, jb, "Fwd: Invoice "+run)) == 1 })
	noDraft("a forward")

	// A long message is forwarded to its last line.
	last := "the last line of " + run
	sam.send(s1, js, users[2].login, users[0].login, "Long "+run, strings.Repeat("A line of a long report.\n", 12000)+last)
	eventually(t, "the long message to arrive", 20*time.Second, func() bool { return len(inbox(ada, a1, ja, "Long "+run)) == 1 })
	fw = proposal(t, ada.ask(chat, fmt.Sprintf(`/tool forward_mail {"account":%d,"id":%q,"to":[%q]}`, a1, inbox(ada, a1, ja, "Long "+run)[0], users[1].login)))
	if got := decided(t, ada.decide(chat, fw, true)); got.State != "done" {
		t.Fatalf("forward of a long message: %+v", got)
	}
	eventually(t, "the long forward to arrive", 20*time.Second, func() bool { return len(inbox(bob, b1, jb, "Fwd: Long "+run)) == 1 })
	whole := bob.jm(b1, []any{"Email/get", map[string]any{"accountId": jb, "ids": inbox(bob, b1, jb, "Fwd: Long "+run),
		"properties": []string{"bodyValues", "textBody"}, "fetchTextBodyValues": true}, "g"})
	if !strings.Contains(fmt.Sprint(whole["g"]["list"]), last) {
		t.Fatal("the forward of a long message lost its end")
	}

	// Forward with a file added from Files: the card lists what the
	// message carries already, then the file; both arrive.
	sent := in(ada, a1, ja, "sent", "Report "+run)[0]
	fw = proposal(t, ada.ask(chat, fmt.Sprintf(`/tool forward_mail {"account":%d,"id":%q,"to":[%q],"attachments":["/cv.txt"]}`, a1, sent, users[1].login)))
	if field(fw, "Attachments") != "report.txt, cv.txt" {
		t.Fatalf("forward with a file, proposal %+v", fw.Fields)
	}
	if got := decided(t, ada.decide(chat, fw, true)); got.State != "done" {
		t.Fatalf("forward with a file: %+v", got)
	}
	eventually(t, "the forward with a file to arrive", 20*time.Second, func() bool { return len(inbox(bob, b1, jb, "Fwd: Report "+run)) == 1 })
	if got := received(bob, b1, jb, inbox(bob, b1, jb, "Fwd: Report "+run)[0]); fmt.Sprint(attached(got)) != "[report.txt cv.txt]" {
		t.Fatalf("the forward with a file: %v", got)
	}
	noDraft("a forward with a file")

	// Sort: flag it, then move it to the trash, both after the yes.
	fl := proposal(t, ada.ask(chat, fmt.Sprintf(`/tool organise_mail {"account":%d,"ids":[%q],"op":"flag"}`, a1, inv)))
	if !strings.Contains(field(fl, "1 message"), "Invoice "+run) {
		t.Fatalf("flag proposal %+v", fl.Fields)
	}
	flagged := func() bool {
		r := ada.jm(a1, []any{"Email/get", map[string]any{"accountId": ja, "ids": []string{inv}, "properties": []string{"keywords"}}, "g"})
		kw, _ := r["g"]["list"].([]any)[0].(map[string]any)["keywords"].(map[string]any)
		return kw["$flagged"] == true
	}
	if flagged() {
		t.Fatal("flagged before the yes")
	}
	ada.decide(chat, fl, true)
	if !flagged() {
		t.Fatal("not flagged")
	}
	mv := proposal(t, ada.ask(chat, fmt.Sprintf(`/tool organise_mail {"account":%d,"ids":[%q],"op":"move","folder":"trash"}`, a1, inv)))
	ada.decide(chat, mv, true)
	if len(inbox(ada, a1, ja, "Invoice "+run)) != 0 || len(in(ada, a1, ja, "trash", "Invoice "+run)) != 1 {
		t.Fatal("not moved to the trash")
	}

	// Bob cannot use Ada's mailbox by its numbers.
	tr = bob.ask(0, `/tool load_tools {"groups":["mail_actions"]}`)
	bchat := tr.chat()
	for _, call := range []string{
		fmt.Sprintf(`/tool reply_mail {"account":%d,"id":%q,"body":"x"}`, a1, inv),
		fmt.Sprintf(`/tool forward_mail {"account":%d,"id":%q,"to":[%q]}`, a1, inv, users[1].login),
		fmt.Sprintf(`/tool organise_mail {"account":%d,"ids":[%q],"op":"trash"}`, a1, inv),
		fmt.Sprintf(`/tool send_mail {"account":%d,"to":[%q],"subject":"x","body":"x"}`, a1, users[1].login),
	} {
		if tr := bob.ask(bchat, call); len(tr.of("action")) != 0 {
			t.Fatalf("bob was offered %s: %s", call, tr.raw)
		}
	}
	if got := e.toolResults(bchat); strings.Contains(got, "240 EUR") || strings.Contains(got, "Invoice") {
		t.Fatalf("bob's Copilot read ada's mail: %s", got)
	}
}

// TestCopilotCreateFileSVG: an SVG written with create_file is shown on
// its card as the drawing (svgsafe's, marked as a picture), never as its
// text; any other file's content stays text. A card kept from before,
// holding the drawing's text cut short, is shown with the drawing too.
// Done, its Open leads to the file.
func TestCopilotCreateFileSVG(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	fu := files.User{ID: alID, Username: "alice"}
	picture := func(a *copilot.ActionView, label string) {
		t.Helper()
		for _, f := range a.Fields {
			if f.Label == label && !f.Picture {
				t.Fatalf("%s not marked as a picture: %+v", label, a.Fields)
			}
		}
	}
	tr := al.ask(0, call("create_file", map[string]any{"path": "/Oxygen.svg", "content": hostileSVG}))
	chat := tr.chat()
	w := proposal(t, tr)
	picture(w, "Drawing")
	d := field(w, "Drawing")
	for _, bad := range []string{"<script", "onload", "onclick", "foreignObject", "javascript:", "evil.example", "@import"} {
		if strings.Contains(d, bad) {
			t.Fatalf("%q survived on the card: %s", bad, d)
		}
	}
	if !strings.Contains(d, "<circle") || field(w, "Content") != "" {
		t.Fatalf("card %+v", w.Fields)
	}
	got := decided(t, al.decide(chat, w, true))
	// No folder was named: it is in the Copilot folder (deliver.go).
	if got.State != "done" || got.Link != "/files/all/Copilot/Oxygen.svg" {
		t.Fatalf("done: %+v", got)
	}
	if n, err := e.app.Files.Stat(ctx, fu, "/Copilot/Oxygen.svg"); err != nil || n.IsDir {
		t.Fatalf("written: %+v %v", n, err)
	}

	// A text file keeps its text on the card, not marked.
	tx := proposal(t, al.ask(chat, call("create_file", map[string]any{"path": "/plan.txt", "content": "step one"})))
	for _, f := range tx.Fields {
		if f.Picture {
			t.Fatalf("text marked as a picture: %+v", tx.Fields)
		}
	}
	if field(tx, "Content") != "step one" {
		t.Fatalf("text card %+v", tx.Fields)
	}

	// A card kept before SVGs were drawn: its text, cut, as "Content".
	old, _ := json.Marshal([]map[string]string{{"label": "Folder", "value": "/"}, {"label": "Name", "value": "Oxygen.svg"},
		{"label": "Content", "value": "<svg xmlns=\"http://www.w3.org/2000/svg\"><circle\n[... cut here]"}})
	if _, err := e.app.Pool.Exec(ctx, `UPDATE copilot_actions SET fields = $1 WHERE id = $2`, old, w.ID); err != nil {
		t.Fatal(err)
	}
	var kept *copilot.ActionView
	for _, it := range al.chat(chat, "").Items {
		if it.Action != nil && it.Action.ID == w.ID {
			kept = it.Action
		}
	}
	if kept == nil {
		t.Fatal("the kept card is not in the chat")
	}
	picture(kept, "Drawing")
	if k := field(kept, "Drawing"); !strings.Contains(k, "<circle") || strings.Contains(k, "cut here") || strings.Contains(k, "<script") || field(kept, "Content") != "" {
		t.Fatalf("kept card %+v", kept.Fields)
	}
	if field(kept, "Name") != "Oxygen.svg" {
		t.Fatalf("kept card lost its other fields: %+v", kept.Fields)
	}
}
