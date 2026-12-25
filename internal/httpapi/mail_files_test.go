package httpapi_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
)

// Mail and Files beyond one attachment (internal/mailapp saveall.go,
// saverules.go, linkshare.go), against the throwaway mail server:
// Save all into a folder, twice without copies; a rule saving a sender's
// attachments as they arrive, never another sender's or mail without
// files, and stopping once removed; the share prompt's question and its
// shares for links to Hearth files.

// sendFiles mails a message with blobs of the sending account attached
// (made from Files with attach-file) through Hearth's proxy.
func (c *client) sendFiles(acct int, jacct, from, to, subject string, paths ...string) {
	c.e.t.Helper()
	var parts []map[string]any
	for _, p := range paths {
		b := must(c.e.t, c.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/attach-file", acct), map[string]string{"path": p}), 200).body
		parts = append(parts, map[string]any{"blobId": b["blobId"], "type": "text/plain", "name": b["name"], "disposition": "attachment"})
	}
	b := c.boxes(acct, jacct)
	ids := c.jm(acct, []any{"Identity/get", map[string]any{"accountId": jacct}, "i"})["i"]["list"].([]any)
	r := c.jm(acct,
		[]any{"Email/set", map[string]any{"accountId": jacct, "create": map[string]any{"d": map[string]any{
			"mailboxIds": map[string]bool{b["drafts"]: true}, "keywords": map[string]bool{"$draft": true, "$seen": true},
			"from": []map[string]string{{"email": from}}, "to": []map[string]string{{"email": to}}, "subject": subject,
			"bodyValues": map[string]any{"t": map[string]string{"value": "The papers."}}, "textBody": []map[string]string{{"partId": "t", "type": "text/plain"}},
			"attachments": parts}}}, "e"},
		[]any{"EmailSubmission/set", map[string]any{"accountId": jacct, "create": map[string]any{"s": map[string]any{"identityId": ids[0].(map[string]any)["id"], "emailId": "#d"}},
			"onSuccessUpdateEmail": map[string]any{"#s": map[string]any{"mailboxIds/" + b["drafts"]: nil, "mailboxIds/" + b["sent"]: true, "keywords/$draft": nil}}}, "s"})
	if r["s"]["created"] == nil {
		c.e.t.Fatalf("not sent: %v", r)
	}
}

func TestMailSaveAllAndRules(t *testing.T) {
	base, users := mailTestEnv(t)
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.runJobs()
	go e.app.Mail.Run(ctx)
	run := fmt.Sprintf("r%d", time.Now().UnixNano()%1e9)

	e.user("ada", false, "user")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	connect := func(u mailUser) int {
		r := must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": u.login, "secret": u.password, "auth": "password"}), 201)
		return int(r.body["account"].(map[string]any)["id"].(float64))
	}
	jacct := func(acct int) string {
		r := must(t, c.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", acct), nil), 200)
		return r.body["primaryAccounts"].(map[string]any)["urn:ietf:params:jmap:mail"].(string)
	}
	// Ada reads users[0]; users[1] and users[2] are the senders (connected
	// to her too, to send from: the test server's mailboxes are three).
	a1, a2, a3 := connect(users[0]), connect(users[1]), connect(users[2])
	j1, j2, j3 := jacct(a1), jacct(a2), jacct(a3)
	upload(t, c, "/invoice-"+run+".txt", "Invoice 42: 240 EUR")
	upload(t, c, "/receipt-"+run+".txt", "Receipt for invoice 41")
	upload(t, c, "/statement-"+run+".txt", "Statement for March")
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Invoices"}), 201)
	stat := func(p string) int { return c.do("GET", "/api/v1/files/stat?path="+q(p), nil).status }
	arrived := func(subject string) string {
		var id string
		eventually(t, subject+" to arrive", 30*time.Second, func() bool {
			ids := c.query(a1, j1, c.boxes(a1, j1)["inbox"], subject)
			if len(ids) == 1 {
				id = ids[0]
			}
			return id != ""
		})
		return id
	}
	time.Sleep(1500 * time.Millisecond) // the watcher's first look at the mailboxes

	// Save all: both files in the folder, in the message's order.
	c.sendFiles(a2, j2, users[1].login, users[0].login, "Papers "+run, "/invoice-"+run+".txt", "/receipt-"+run+".txt")
	papers := arrived("Papers " + run)
	saveAll := func(folder string) resp {
		return c.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/save-all", a1), map[string]string{"emailId": papers, "folder": folder})
	}
	got := must(t, saveAll("/Invoices"), 200).body["paths"]
	if fmt.Sprint(got) != fmt.Sprintf("[/Invoices/invoice-%s.txt /Invoices/receipt-%s.txt]", run, run) {
		t.Fatalf("saved %v", got)
	}
	// Again: the same files, never copies beside them.
	if again := must(t, saveAll("/Invoices"), 200).body["paths"]; fmt.Sprint(again) != fmt.Sprint(got) || stat("/Invoices/invoice-"+run+" (2).txt") != 404 {
		t.Fatalf("saved again: %v", again)
	}
	// Another file of the same name and length is not this attachment: it
	// stays, and the attachment is saved beside it.
	must(t, c.do("DELETE", "/api/v1/files?path="+q("/Invoices/invoice-"+run+".txt"), nil), 204)
	upload(t, c, "/Invoices/invoice-"+run+".txt", "Invoice 43: 240 EUR")
	if beside := must(t, saveAll("/Invoices"), 200).body["paths"]; fmt.Sprint(beside) != fmt.Sprintf("[/Invoices/invoice-%s (2).txt /Invoices/receipt-%s.txt]", run, run) || stat("/Invoices/invoice-"+run+" (2).txt") != 200 {
		t.Fatalf("saved over another invoice: %v", beside)
	}
	// A file and a missing folder are refused; mail without files too.
	if r := saveAll("/invoice-" + run + ".txt"); r.status != 400 {
		t.Fatalf("into a file: %d %s", r.status, r.raw)
	}
	if r := saveAll("/Nowhere"); r.status != 404 {
		t.Fatalf("into no folder: %d %s", r.status, r.raw)
	}
	c.send(a2, j2, users[1].login, users[0].login, "Plain "+run, "No files here.")
	plain := arrived("Plain " + run)
	if r := c.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/save-all", a1), map[string]string{"emailId": plain, "folder": "/"}); r.status != 400 || r.code() != "no_attachments" {
		t.Fatalf("no files: %d %s", r.status, r.raw)
	}
	// Someone else cannot save Ada's mail.
	e.user("bob", false, "user")
	bob := e.client()
	must(t, bob.signin("bob", pw), 200)
	if r := bob.do("POST", fmt.Sprintf("/api/v1/mail/accounts/%d/save-all", a1), map[string]string{"emailId": papers, "folder": "/"}); r.status != 404 {
		t.Fatalf("bob saved ada's mail: %d", r.status)
	}

	// A rule: the sender's next mail with files is saved as it arrives.
	rule := must(t, c.do("PUT", "/api/v1/mail/save-rules", map[string]any{"account": a1, "sender": strings.ToUpper(users[1].login), "folder": "/Invoices"}), 200).body["rule"].(map[string]any)
	if rule["sender"] != strings.ToLower(users[1].login) || rule["folder"] != "/Invoices" {
		t.Fatalf("rule %v", rule)
	}
	if r := bob.do("PUT", "/api/v1/mail/save-rules", map[string]any{"account": a1, "sender": users[1].login, "folder": "/"}); r.status != 404 {
		t.Fatalf("bob made a rule on ada's mailbox: %d", r.status)
	}
	if r := c.do("PUT", "/api/v1/mail/save-rules", map[string]any{"account": a1, "sender": "not an address", "folder": "/Invoices"}); r.status != 422 || r.code() != "email_invalid" {
		t.Fatalf("a rule for no address: %d", r.status)
	}
	c.sendFiles(a2, j2, users[1].login, users[0].login, "Statement "+run, "/statement-"+run+".txt")
	eventually(t, "the rule to save the statement", 30*time.Second, func() bool { return stat("/Invoices/statement-"+run+".txt") == 200 })
	// Another sender's files are not saved by it.
	// (Subjects are no stopwords such as "other" or "after": the server's
	// full-text search drops those, and the query would then match every
	// message of this run.)
	c.sendFiles(a3, j3, users[2].login, users[0].login, "Elsewhere "+run, "/receipt-"+run+".txt")
	arrived("Elsewhere " + run)
	time.Sleep(3 * time.Second)
	if stat("/Invoices/receipt-"+run+" (2).txt") != 404 {
		t.Fatal("another sender's files were saved")
	}
	// Waiting work lists only what the person timed.
	timed := must(t, c.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/timed", a1), nil), 200)
	if strings.Contains(string(timed.raw), "saverule") {
		t.Fatalf("a rule's work listed as timed: %s", timed.raw)
	}

	// Listed, then removed: the next one is not saved.
	list := must(t, c.do("GET", "/api/v1/mail/save-rules", nil), 200).body["rules"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["folder"] != "/Invoices" {
		t.Fatalf("rules %v", list)
	}
	if n := len(must(t, bob.do("GET", "/api/v1/mail/save-rules", nil), 200).body["rules"].([]any)); n != 0 {
		t.Fatalf("bob sees %d rules", n)
	}
	id := int(rule["id"].(float64))
	must(t, bob.do("DELETE", fmt.Sprintf("/api/v1/mail/save-rules/%d", id), nil), 404)
	must(t, c.do("DELETE", fmt.Sprintf("/api/v1/mail/save-rules/%d", id), nil), 204)
	must(t, c.do("DELETE", "/api/v1/files?path="+q("/Invoices/statement-"+run+".txt"), nil), 204)
	c.sendFiles(a2, j2, users[1].login, users[0].login, "Unruled "+run, "/statement-"+run+".txt")
	arrived("Unruled " + run)
	time.Sleep(3 * time.Second)
	if stat("/Invoices/statement-"+run+".txt") != 404 {
		t.Fatal("saved after the rule was removed")
	}
}

func TestMailLinkSharePrompt(t *testing.T) {
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20}
	})
	e.user("ada", false, "user")
	bobUser := e.user("bob", false, "user")
	e.user("gus", false, "guest")
	e.setProfile("bob", "Bob Builder", "bob@example.org")
	e.setProfile("gus", "Gus Guest", "gus@example.org")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	plan := upload(t, c, "/plan.txt", "The plan")
	open := upload(t, c, "/open.txt", "Shared already")
	must(t, c.do("POST", "/api/v1/shares", map[string]any{"path": "/open.txt", "type": "user", "withId": bobUser.ID, "permissions": 1}), 201)
	ask := func(ids ...int64) []any {
		return must(t, c.do("POST", "/api/v1/mail/link-access", map[string]any{"ids": ids,
			"recipients": []string{"BOB@example.org", "gus@example.org", "stranger@example.org", "ada@example.org"}}), 200).body["files"].([]any)
	}
	// Bob cannot open the plan; he can open the other file. Guests and
	// people elsewhere are not asked about, nor Ada herself; a file she
	// cannot reach is left out.
	got := ask(plan, open, 999999)
	if len(got) != 1 {
		t.Fatalf("files %v", got)
	}
	f := got[0].(map[string]any)
	people := f["people"].([]any)
	if f["name"] != "plan.txt" || len(people) != 1 || people[0].(map[string]any)["name"] != "Bob Builder" || people[0].(map[string]any)["email"] != "bob@example.org" {
		t.Fatalf("file %v", f)
	}
	// Shared: a view share, in the file's panel; then nothing to ask.
	n := must(t, c.do("POST", "/api/v1/mail/link-share", map[string]any{"id": plan, "recipients": []string{"bob@example.org"}, "role": "view"}), 200).body["shared"]
	if n != float64(1) {
		t.Fatalf("shared %v", n)
	}
	if got := ask(plan); len(got) != 0 {
		t.Fatalf("still asked: %v", got)
	}
	if n := must(t, c.do("POST", "/api/v1/mail/link-share", map[string]any{"id": plan, "recipients": []string{"bob@example.org"}, "role": "view"}), 200).body["shared"]; n != float64(0) {
		t.Fatalf("shared again: %v", n)
	}
	shares := must(t, c.do("GET", "/api/v1/shares?path="+q("/plan.txt"), nil), 200).body["shares"].([]any)
	if len(shares) != 1 || shares[0].(map[string]any)["type"] != "user" {
		t.Fatalf("shares %v", shares)
	}
	bob := e.client()
	must(t, bob.signin("bob", pw), 200)
	// Bob cannot share Ada's file on: he only reads it.
	if r := bob.do("POST", "/api/v1/mail/link-share", map[string]any{"id": plan, "recipients": []string{"ada@example.org"}, "role": "view"}); r.status < 400 {
		t.Fatalf("bob shared ada's file on: %d", r.status)
	}
	// Bounds.
	many := make([]string, 101)
	for i := range many {
		many[i] = fmt.Sprintf("p%d@example.org", i)
	}
	if r := c.do("POST", "/api/v1/mail/link-access", map[string]any{"ids": []int64{plan}, "recipients": many}); r.status != 422 && r.status != 400 {
		t.Fatalf("101 recipients: %d", r.status)
	}
}
