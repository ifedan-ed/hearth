package httpapi_test

import (
	"context"
	"fmt"
	"testing"

	"hearth/internal/config"
	"hearth/internal/mailapp"
)

// Several mailboxes for one person (docs/design.md, "Mail: mailboxes"):
// each gets its own colour, which its owner can change; the native
// mailbox (their own Hearth Mail address) is listed first, cannot be
// removed by them, and an admin's set and remove are safe to repeat.
// Against the throwaway JMAP server's test mailboxes, as TestMailAPI.
func TestMailMailboxes(t *testing.T) {
	base, users := mailTestEnv(t)
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}}
	})
	ctx := context.Background()
	ivy := e.user("ivy", false, "user")
	c := e.client()
	must(t, c.signin("ivy", pw), 200)
	add := func(u mailUser) map[string]any {
		return must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": u.login, "secret": u.password, "auth": "password"}), 201).body["account"].(map[string]any)
	}
	list := func() []map[string]any {
		var out []map[string]any
		for _, a := range must(t, c.do("GET", "/api/v1/mail/accounts", nil), 200).body["accounts"].([]any) {
			out = append(out, a.(map[string]any))
		}
		return out
	}

	// Colours: picked in order, each mailbox its own.
	first, second := add(users[0]), add(users[1])
	if first["colour"] != "blue" || second["colour"] != "orange" || first["native"] != false {
		t.Fatalf("new mailboxes: %v %v", first, second)
	}
	// Changed by the owner; signing in again keeps the choice.
	id1 := int(first["id"].(float64))
	got := must(t, c.do("PATCH", fmt.Sprintf("/api/v1/mail/accounts/%d", id1), map[string]string{"colour": "teal"}), 200).body["account"].(map[string]any)
	if got["colour"] != "teal" {
		t.Fatalf("after the change: %v", got)
	}
	if again := add(users[0]); again["colour"] != "teal" {
		t.Fatalf("signing in again changed the colour: %v", again)
	}
	// Not one of the colours, or not theirs: refused.
	if r := c.do("PATCH", fmt.Sprintf("/api/v1/mail/accounts/%d", id1), map[string]string{"colour": "#ff0000"}); r.status != 422 {
		t.Fatalf("a made-up colour: %d %s", r.status, r.raw)
	}
	e.user("otto", false, "user")
	o := e.client()
	must(t, o.signin("otto", pw), 200)
	must(t, o.do("PATCH", fmt.Sprintf("/api/v1/mail/accounts/%d", id1), map[string]string{"colour": "pink"}), 404)

	// The native mailbox: an admin connects it (here the service the
	// command line calls), twice without harm. It comes first.
	me := mailapp.User{ID: ivy.ID, Username: "ivy", Name: "ivy"}
	n1, err := e.app.Mail.SetNative(ctx, me, base, users[2].login, users[2].password)
	if err != nil {
		t.Fatal(err)
	}
	n2, err := e.app.Mail.SetNative(ctx, me, base, users[2].login, users[2].password)
	if err != nil || n2.ID != n1.ID {
		t.Fatalf("setting it again: %v %d vs %d", err, n2.ID, n1.ID)
	}
	// Blue went free when the first mailbox turned teal: the third takes it.
	l := list()
	if len(l) != 3 || int(l[0]["id"].(float64)) != int(n1.ID) || l[0]["native"] != true || l[0]["colour"] != "blue" {
		t.Fatalf("with a native mailbox: %v", l)
	}
	// The person cannot remove it; an additional one they can.
	if r := c.do("DELETE", fmt.Sprintf("/api/v1/mail/accounts/%d", n1.ID), nil); r.status != 403 || r.code() != "native_mailbox" {
		t.Fatalf("removing the native mailbox: %d %s", r.status, r.raw)
	}
	must(t, c.do("DELETE", fmt.Sprintf("/api/v1/mail/accounts/%d", int(second["id"].(float64))), nil), 204)

	// Moving the mark to another login leaves one native mailbox.
	n3, err := e.app.Mail.SetNative(ctx, me, base, users[0].login, users[0].password)
	if err != nil || n3.ID != int64(id1) {
		t.Fatalf("moving the mark: %v %d", err, n3.ID)
	}
	l = list()
	natives := 0
	for _, a := range l {
		if a["native"] == true {
			natives++
		}
	}
	if natives != 1 || int(l[0]["id"].(float64)) != id1 {
		t.Fatalf("after moving the mark: %v", l)
	}
	// The admin's remove, then again: nothing left to remove.
	if _, err := e.app.Mail.RemoveNative(ctx, me); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Mail.RemoveNative(ctx, me); err != mailapp.ErrNoAccount {
		t.Fatalf("removing it twice: %v", err)
	}
	if l = list(); len(l) != 1 || l[0]["native"] != false {
		t.Fatalf("after the admin's remove: %v", l)
	}
}
