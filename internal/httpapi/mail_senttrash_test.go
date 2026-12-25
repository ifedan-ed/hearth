package httpapi_test

import (
	"context"
	"crypto/tls"
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/mailapp"
	"hearth/internal/testenv"
)

// hearth mail sent-in-trash (internal/mailapp senttrash.go) on the real
// mail server: messages put where the old Mail screen put them are
// counted by kind, only --restore moves any, and only those whose being in
// Trash was not the person's doing.
func TestMailSentInTrash(t *testing.T) {
	base, users := mailTestEnv(t)
	listeners := testenv.Mail(t, "MAIL_TEST_IMAP", "MAIL_TEST_SMTP")
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20}
	})
	ctx := context.Background()
	e.app.Mail.TrustIMAPForTests(&tls.Config{InsecureSkipVerify: true})
	e.user("ada", false, "user")
	e.user("bob", false, "user")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	run := fmt.Sprintf("t%d", time.Now().UnixNano()%1e9)
	connect := func(c *client) int {
		return int(must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": users[0].login, "secret": users[0].password, "auth": "password"}), 201).body["account"].(map[string]any)["id"].(float64))
	}
	a := connect(c)
	// The same mailbox connected by somebody else is reported once.
	bob := e.client()
	must(t, bob.signin("bob", pw), 200)
	connect(bob)
	session := func(account int) string {
		return must(t, c.do("GET", fmt.Sprintf("/api/v1/mail/accounts/%d/session", account), nil), 200).body["primaryAccounts"].(map[string]any)["urn:ietf:params:jmap:mail"].(string)
	}
	j := session(a)
	b := c.boxes(a, j)
	if b["archive"] == "" {
		b["archive"] = c.folder(a, j, "Archive")
	}

	look := func(restore, others bool) map[string]mailapp.SentInTrash {
		t.Helper()
		out := map[string]mailapp.SentInTrash{}
		if err := e.app.Mail.SentInTrashAll(ctx, restore, others, func(r mailapp.SentInTrash) {
			if r.Err != nil {
				t.Fatalf("%s: %v", r.Address, r.Err)
			}
			if _, twice := out[r.Address]; twice {
				t.Fatalf("%s reported twice", r.Address)
			}
			out[r.Address] = r
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	me := users[0].login
	// The test server lives across runs: what earlier runs left is cleared
	// of the fault first, and the rest is counted from here.
	look(true, true)
	before := look(false, false)[me]

	put := func(name, from string, draft bool, in ...string) string {
		t.Helper()
		boxes, keywords := map[string]bool{}, map[string]bool{"$seen": true}
		for _, x := range in {
			boxes[b[x]] = true
		}
		if draft {
			keywords["$draft"] = true
		}
		r := c.jm(a, []any{"Email/set", map[string]any{"accountId": j, "create": map[string]any{"m": map[string]any{
			"mailboxIds": boxes, "keywords": keywords, "from": []map[string]string{{"email": from}}, "to": []map[string]string{{"email": "p@example.net"}},
			"subject": name + " " + run, "receivedAt": "2020-02-03T04:05:06Z",
			"bodyValues": map[string]any{"t": map[string]string{"value": name}}, "textBody": []map[string]string{{"partId": "t", "type": "text/plain"}}}}}, "e"})
		made, _ := r["e"]["created"].(map[string]any)
		if made == nil {
			t.Fatalf("%s not made: %v", name, r["e"])
		}
		return made["m"].(map[string]any)["id"].(string)
	}
	other := "someone@example.net"
	replied := put("Replied", strings.ToUpper(me), false, "sent", "trash")
	archived := put("Replied and archived", me, false, "sent", "archive", "trash")
	junked := put("Replied to junk", me, false, "sent", "junk")
	deleted := put("Deleted on purpose", me, false, "trash")
	arrived := put("Arrived", other, false, "inbox", "trash")
	draft := put("Unsent", me, true, "drafts", "trash")
	put("Theirs, deleted", other, false, "trash")
	put("Draft, deleted", me, true, "trash")
	put("Filed", me, false, "sent", "archive")
	put("Sent and left alone", me, false, "sent")

	folders := func(id string) string {
		t.Helper()
		g := c.jm(a, []any{"Email/get", map[string]any{"accountId": j, "ids": []string{id}, "properties": []string{"mailboxIds"}}, "g"})
		in := g["g"]["list"].([]any)[0].(map[string]any)["mailboxIds"].(map[string]any)
		var out []string
		for _, role := range []string{"inbox", "sent", "archive", "drafts", "trash", "junk"} {
			if in[b[role]] == true {
				out = append(out, role)
			}
		}
		return strings.Join(out, " ")
	}
	is := func(id, want string) {
		t.Helper()
		if got := folders(id); got != want {
			t.Errorf("a message is in %q, want %q", got, want)
		}
	}
	counts := func(r mailapp.SentInTrash) [6]int {
		return [6]int{r.Trash.Sent.Count, r.Junk.Sent.Count, r.Trash.Alone.Count - before.Trash.Alone.Count, r.Trash.Others.Count, r.Trash.Drafts.Count, r.Elsewhere - before.Elsewhere}
	}

	found := look(false, false)[me]
	if got, want := counts(found), [6]int{2, 1, 1, 1, 1, 2}; got != want {
		t.Fatalf("sent in Trash, in Junk, alone, received, drafts, elsewhere: %v, want %v", got, want)
	}
	if got := found.Trash.Sent.Oldest.UTC().Format(time.RFC3339); got != "2020-02-03T04:05:06Z" {
		t.Errorf("the oldest is from %s", got)
	}
	is(replied, "sent trash")

	if r := look(true, false)[me]; r.Trash.Sent.Restored != 2 || r.Junk.Sent.Restored != 1 || r.Trash.Others.Restored != 0 {
		t.Fatalf("restored: %+v", r)
	}
	is(replied, "sent")
	is(archived, "sent archive")
	is(junked, "sent")
	is(deleted, "trash")
	is(arrived, "inbox trash")
	is(draft, "drafts trash")

	look(true, true)
	is(arrived, "inbox")
	is(draft, "drafts")
	is(deleted, "trash")
	if got, want := counts(look(false, false)[me]), [6]int{0, 0, 1, 0, 0, 2}; got != want {
		t.Fatalf("after restoring: %v, want %v", got, want)
	}

	// An IMAP mailbox: the copy in Trash is told from a message that is
	// nowhere else, and neither is touched.
	port := func(addr string) (host string, n int) {
		h, p, _ := strings.Cut(addr, ":")
		fmt.Sscan(p, &n)
		return h, n
	}
	host, ip := port(listeners[0])
	_, sp := port(listeners[1])
	three := users[2].login
	a = int(must(t, c.do("POST", "/api/v1/mail/accounts/imap", map[string]any{"password": users[2].password, "imap": map[string]any{
		"host": host, "port": ip, "security": "starttls", "username": three,
		"smtpHost": host, "smtpPort": sp, "smtpSecurity": "starttls", "name": "Test Three", "email": three}}), 201).body["account"].(map[string]any)["id"].(float64))
	j = session(a)
	b = c.boxes(a, j)
	before = look(false, false)[three]
	copied := put("Replied over IMAP", three, false, "sent")
	c.jm(a, []any{"Email/set", map[string]any{"accountId": j, "update": map[string]any{copied: map[string]any{"mailboxIds/" + b["trash"]: true}}}, "u"})
	put("Deleted over IMAP", three, false, "trash")
	after := look(true, true)[three]
	if got, want := [3]int{after.Trash.SentCopies.Count - before.Trash.SentCopies.Count, after.Trash.Alone.Count - before.Trash.Alone.Count, after.Trash.Sent.Count}, [3]int{1, 1, 0}; got != want {
		t.Fatalf("IMAP: copies, alone, in both: %v, want %v", got, want)
	}
	if len(c.query(a, j, b["trash"], "Replied over IMAP "+run)) != 1 || len(c.query(a, j, b["sent"], "Replied over IMAP "+run)) != 1 {
		t.Error("an IMAP message was moved")
	}
}
