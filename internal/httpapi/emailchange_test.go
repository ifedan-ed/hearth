package httpapi_test

import (
	"context"
	"strings"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/users"
)

// TestOwnAddressNeedsItsCode: an account's address is an identity (a
// share with an address, an invitation, the signing certificate), so a
// person's own profile edit never sets one. A new address is mailed a
// code and stays unset until the code comes back from the session that
// asked; the address it replaces is told. Before the identity audit of
// 2026-12-04 PATCH /me/profile wrote any unclaimed address at once.
func TestOwnAddressNeedsItsCode(t *testing.T) {
	e := newEnv(t)
	mail := &codeMail{}
	e.app.Auth.SetGuestMailer(mail)
	ctx := context.Background()
	for _, u := range []users.NewUser{
		{Username: "ada", Email: "ada@hospital.org", Password: pw},
		{Username: "eve", Email: "eve@hospital.org", Password: pw},
	} {
		if _, err := e.app.Users.Create(ctx, audit.Actor{Name: "test"}, u); err != nil {
			t.Fatal(err)
		}
	}
	emailOf := func(name string) string { return mustUser(t, e, name).Email }
	c := e.client()
	must(t, c.signin("ada", pw), 200)

	// The name is saved, the address is not: it is named as waiting.
	r := must(t, c.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "Ada L", "email": "partner@firm.org"}), 200)
	if r.body["email"] != "ada@hospital.org" || r.body["pendingEmail"] != "partner@firm.org" || r.body["displayName"] != "Ada L" {
		t.Fatalf("the answer: %s", r.raw)
	}
	if got := emailOf("ada"); got != "ada@hospital.org" {
		t.Fatalf("the address was set without its code: %s", got)
	}
	if len(mail.sent) != 1 || mail.sent[0].To != "partner@firm.org" {
		t.Fatalf("the code's mail: %+v", mail.sent)
	}
	code := mail.last(t)

	// Another session of hers, and another person, cannot use the code.
	other := e.client()
	must(t, other.signin("ada", pw), 200)
	must(t, other.do("POST", "/api/v1/me/email/confirm", map[string]string{"code": code}), 401)
	eve := e.client()
	must(t, eve.signin("eve", pw), 200)
	must(t, eve.do("POST", "/api/v1/me/email/confirm", map[string]string{"code": code}), 401)
	if emailOf("ada") != "ada@hospital.org" || emailOf("eve") != "eve@hospital.org" {
		t.Fatal("an address changed with a code from another session")
	}

	// The code, from the session that asked: the address is hers, and
	// the one it replaces is told.
	r = must(t, c.do("POST", "/api/v1/me/email/confirm", map[string]string{"code": code}), 200)
	if r.body["email"] != "partner@firm.org" || emailOf("ada") != "partner@firm.org" {
		t.Fatalf("after the code: %s", r.raw)
	}
	notice := mail.sent[len(mail.sent)-1]
	if notice.To != "ada@hospital.org" || !strings.Contains(notice.Text, "p•••@firm.org") {
		t.Fatalf("the notice to the old address: %+v", notice)
	}
	// Once only.
	must(t, c.do("POST", "/api/v1/me/email/confirm", map[string]string{"code": code}), 401)

	// The same address again, in other letters, asks for nothing.
	before := len(mail.sent)
	r = must(t, c.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "Ada L", "email": "Partner@Firm.org"}), 200)
	if r.body["pendingEmail"] != nil || len(mail.sent) != before {
		t.Fatalf("the address one has was mailed a code: %s", r.raw)
	}
	// Another account's address is refused, and one no mail reaches.
	if r := must(t, c.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "Ada L", "email": "EVE@hospital.org"}), 409); r.code() != "email_taken" {
		t.Fatal(r.raw)
	}
	if r := must(t, c.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "X", "email": "ada@example.org"}), 422); r.code() != "email_unreachable" {
		t.Fatal(r.raw)
	}
	if got := mustUser(t, e, "ada"); got.DisplayName != "Ada L" || len(mail.sent) != before {
		t.Fatalf("a refused edit changed something: %+v, %d mails", got, len(mail.sent)-before)
	}
	// Taking one's address away needs no code.
	r = must(t, c.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "Ada L"}), 200)
	if r.body["email"] != "" || emailOf("ada") != "" {
		t.Fatalf("the address was not taken away: %s", r.raw)
	}
}

// TestOwnAddressWithoutMail: a server that sends no mail cannot prove an
// address, so a person's own edit sets none (an admin still can).
func TestOwnAddressWithoutMail(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "user")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	if r := must(t, c.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "Ada", "email": "partner@firm.org"}), 503); r.code() != "mail_off" {
		t.Fatal(r.raw)
	}
	if u := mustUser(t, e, "ada"); u.Email != "" || u.DisplayName != "" {
		t.Fatalf("a refused edit changed the account: %+v", u)
	}
	must(t, c.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "Ada"}), 200)
}

// TestGuestKeepsTheirAddress: a guest is their address (it is what was
// shared with, and how they sign in). They can change their display name,
// never the address, by no route; and Hearth's authority gives a guest no
// certificate (it would carry a name and address nobody checked).
func TestGuestKeepsTheirAddress(t *testing.T) {
	e := newEnv(t)
	mail := &codeMail{}
	e.app.Auth.SetGuestMailer(mail)
	ctx := context.Background()
	if _, err := e.app.Users.Create(ctx, audit.Actor{Name: "test"}, users.NewUser{Username: "gus@uni.ac.uk", Email: "gus@uni.ac.uk", Password: pw, Kind: users.KindGuest}); err != nil {
		t.Fatal(err)
	}
	g := e.client()
	must(t, g.signin("gus@uni.ac.uk", pw), 200)
	for _, email := range []string{"partner@firm.org", ""} {
		if r := must(t, g.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "Partner", "email": email}), 403); r.code() != "guest_address" {
			t.Fatal(r.raw)
		}
	}
	must(t, g.do("POST", "/api/v1/me/email/confirm", map[string]string{"code": "123456"}), 403)
	if u := mustUser(t, e, "gus@uni.ac.uk"); u.Email != "gus@uni.ac.uk" || u.DisplayName != "" || len(mail.sent) != 0 {
		t.Fatalf("a guest's refused edit changed something: %+v, %d mails", u, len(mail.sent))
	}
	// Their own name, with the address they have, is theirs to set.
	must(t, g.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "Gus", "email": "gus@uni.ac.uk"}), 200)
	// No certificate from Hearth's authority.
	must(t, g.do("POST", "/api/v1/signing/certificates/hearth", nil), 403)
}
