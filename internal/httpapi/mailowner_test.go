package httpapi_test

import (
	"context"
	"testing"

	"hearth/internal/config"
)

// TestMailSigninByAssignment: whose mailbox an address is comes from
// Hearth's own record of the assignment (mail_provisioned), on the
// channel alone, with no mail server: a person owns several; a Mail app
// password of theirs opens each, one bound to a mailbox that one only,
// also on DAV; an assignment overrules a native connection someone else
// still holds; a mailbox kept for deletion or unassigned is nobody's.
func TestMailSigninByAssignment(t *testing.T) {
	e, srv := channelEnv(t)
	ctx := context.Background()
	ada := e.user("ada", false, "user")
	bob := e.user("bob", false, "user")
	e.setNative(ada.ID, "ada@corp.example")
	// Bob still holds shop@ as a native connection from before; the
	// admin has since assigned it to Ada.
	e.setNative(bob.ID, "shop@corp.example")
	row := func(userID *int64, address string, extra string) int64 {
		t.Helper()
		var id int64
		if err := e.app.Pool.QueryRow(ctx, `INSERT INTO mail_provisioned (user_id, address, remote_id, assigned, delete_at)
			VALUES ($1, $2, $3, true, `+extra+`) RETURNING id`, userID, address, "r-"+address).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	row(&ada.ID, "shop@corp.example", "NULL")
	row(&ada.ID, "press@corp.example", "NULL")
	row(nil, "gone@corp.example", "now() + interval '7 days'")

	a, b := e.client(), e.client()
	must(t, a.signin("ada", pw), 200)
	must(t, b.signin("bob", pw), 200)
	all, login, _ := newAppPassword(t, a, "Thunderbird", "mail")
	if login != "ada@corp.example" {
		t.Fatalf("the name to type: %q", login)
	}
	r := must(t, a.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "Till", "scope": "mail", "mailbox": "press@corp.example"}), 200)
	one := r.body["secret"].(string)
	if r.body["loginName"] != "press@corp.example" {
		t.Fatalf("the name to type for one mailbox: %v", r.body["loginName"])
	}
	bobs, _, _ := newAppPassword(t, b, "Bob's phone", "mail")

	for _, c := range []struct {
		what, login, secret string
		want                int
	}{
		{"her password on her native mailbox", "ada@corp.example", all, 200},
		{"her password on an assigned mailbox", "shop@corp.example", all, 200},
		{"her password on the other assigned mailbox", "Press@Corp.Example", all, 200},
		{"the password for press on press", "press@corp.example", one, 200},
		{"the password for press on shop", "shop@corp.example", one, 401},
		{"the password for press on her native mailbox", "ada@corp.example", one, 401},
		{"Bob's password on the mailbox assigned away from him", "shop@corp.example", bobs, 401},
		{"her password on a mailbox kept for deletion", "gone@corp.example", all, 401},
		{"her password on nobody's mailbox", "nobody@corp.example", all, 401},
	} {
		if status, _, _ := mailAuth(t, srv, c.login, c.secret, "imap", "198.51.100.30"); status != c.want {
			t.Errorf("%s: %d, want %d", c.what, status, c.want)
		}
	}
	// A password bound to a mailbox is for that mailbox's mail: never
	// calendars and contacts, under any name.
	for _, name := range []string{"ada", "press@corp.example"} {
		// 401, or 429 once the same refused secret was sent a third time.
		if got := e.dav("PROPFIND", "/remote.php/dav/calendars/ada/", name, one); got != 401 && got != 429 {
			t.Errorf("the password for one mailbox on CalDAV as %s: %d, want a refusal", name, got)
		}
	}
	// Her ordinary Mail password opens them under any of her mailboxes'
	// names (a phone sends the mailbox's address).
	if got := e.dav("PROPFIND", "/remote.php/dav/calendars/ada/", "shop@corp.example", all); got != 207 {
		t.Errorf("her Mail password on CalDAV as an assigned mailbox: %d, want 207", got)
	}
	// Settings names her mailboxes, and the password's mailbox.
	sec := must(t, a.do("GET", "/api/v1/me/security", nil), 200)
	if got := sec.body["mailboxes"].([]any); len(got) != 2 {
		t.Errorf("mailboxes in Settings: %v", got)
	}
	for _, x := range sec.body["appPasswords"].([]any) {
		m := x.(map[string]any)
		if m["name"] == "Till" && m["mailbox"] != "press@corp.example" {
			t.Errorf("the listed password for one mailbox: %v", m)
		}
	}
	// Not hers: refused.
	must(t, b.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "x", "scope": "mail", "mailbox": "press@corp.example"}), 422)
	must(t, a.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "x", "scope": "dav", "mailbox": "press@corp.example"}), 422)
}

// TestNoMailServerAtAll: a Hearth deployed without any mail server (no
// MAIL_PROVISION_URL, no channel) is as it always was: nothing is
// assigned or offered, Settings names no mailboxes and offers no Mail
// app password, an ordinary app password is made and listed, Mail opens
// empty, and a person is deleted without anything of mail in the way.
func TestNoMailServerAtAll(t *testing.T) {
	e := newEnv(t)
	e.user("boss", true, "")
	ada := e.user("ada", false, "user")
	admin, a := e.client(), e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, a.signin("ada", pw), 200)

	sec := must(t, a.do("GET", "/api/v1/me/security", nil), 200)
	if sec.body["mailScope"] != false || len(sec.body["mailboxes"].([]any)) != 0 || sec.body["mailServer"] != nil {
		t.Errorf("Settings without a mail server: %s", sec.raw)
	}
	secret, login, _ := newAppPassword(t, a, "Laptop", "dav")
	if login != "ada" || secret == "" {
		t.Errorf("an ordinary app password: login %q", login)
	}
	must(t, a.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "x", "scope": "mail"}), 422)
	if got := e.dav("PROPFIND", "/remote.php/dav/calendars/ada/", "ada", secret); got != 207 {
		t.Errorf("the app password on CalDAV: %d", got)
	}
	if list := must(t, a.do("GET", "/api/v1/me/security", nil), 200).body["appPasswords"].([]any); len(list) != 1 {
		t.Errorf("listed app passwords: %d, want 1", len(list))
	}
	if n := len(must(t, a.do("GET", "/api/v1/mail/accounts", nil), 200).body["accounts"].([]any)); n != 0 {
		t.Errorf("%d mailboxes in Mail", n)
	}
	must(t, a.do("GET", "/api/v1/mail/boot", nil), 200)

	prov := must(t, admin.do("GET", "/api/v1/admin/mail/provisioning", nil), 200)
	if prov.body["status"].(map[string]any)["connected"] != false {
		t.Errorf("provisioning without a mail server: %s", prov.raw)
	}
	if r := admin.do("PUT", "/api/v1/admin/mail/mailboxes/abc/owner", map[string]any{"userId": ada.ID}); r.status != 409 {
		t.Errorf("assigning without a mail server: %d %s", r.status, r.raw)
	}
	if r := admin.do("DELETE", "/api/v1/admin/mail/mailboxes/abc/owner", nil); r.status != 409 {
		t.Errorf("unassigning without a mail server: %d %s", r.status, r.raw)
	}
	must(t, admin.do("DELETE", "/api/v1/admin/users/"+itoa(ada.ID), nil), 204)
}

// TestOutsideMailboxByPassword: a mailbox on a mail server that is not
// this Hearth's (Gmail, a Hearth Mail that lives somewhere else: here the
// throwaway server, with no management key set) is added in Mail by its
// address and password as before, is the person's own to hide, order and
// remove, and nothing of assignments touches it.
func TestOutsideMailboxByPassword(t *testing.T) {
	base, boxes := mailTestEnv(t)
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}}
	})
	e.user("ada", false, "user")
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	r := a.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": boxes[0].login, "secret": "not the password", "auth": "password"})
	if r.status != 400 {
		t.Fatalf("a wrong password: %d %s", r.status, r.raw)
	}
	one := must(t, a.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": boxes[0].login, "secret": boxes[0].password, "auth": "password"}), 201).body["account"].(map[string]any)
	two := must(t, a.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": boxes[1].login, "secret": boxes[1].password, "auth": "password"}), 201).body["account"].(map[string]any)
	for _, m := range []map[string]any{one, two} {
		if m["owned"] != false || m["native"] != false || m["hidden"] != false {
			t.Errorf("an outside mailbox: %v", m)
		}
	}
	id1, id2 := itoa(int64(one["id"].(float64))), itoa(int64(two["id"].(float64)))
	must(t, a.do("GET", "/api/v1/mail/accounts/"+id1+"/session", nil), 200)
	// Hers to order and hide.
	must(t, a.do("PUT", "/api/v1/mail/accounts/order", map[string]any{"ids": []any{two["id"], one["id"]}}), 204)
	list := must(t, a.do("GET", "/api/v1/mail/accounts", nil), 200).body["accounts"].([]any)
	if list[0].(map[string]any)["id"] != two["id"] {
		t.Errorf("order: %v", list)
	}
	if r := must(t, a.do("PATCH", "/api/v1/mail/accounts/"+id2, map[string]any{"hidden": true}), 200); r.body["account"].(map[string]any)["hidden"] != true {
		t.Errorf("hidden: %s", r.raw)
	}
	// And to remove.
	must(t, a.do("DELETE", "/api/v1/mail/accounts/"+id1, nil), 204)
	must(t, a.do("DELETE", "/api/v1/mail/accounts/"+id2, nil), 204)
	if n := len(must(t, a.do("GET", "/api/v1/mail/accounts", nil), 200).body["accounts"].([]any)); n != 0 {
		t.Errorf("%d mailboxes left", n)
	}
	// No Mail app password without the channel, and nothing is hers by
	// assignment.
	if sec := must(t, a.do("GET", "/api/v1/me/security", nil), 200); sec.body["mailScope"] != false || len(sec.body["mailboxes"].([]any)) != 0 {
		t.Errorf("Settings: %s", sec.raw)
	}
}
