package httpapi_test

import (
	"testing"

	"hearth/internal/auth"
)

// TestFailedMailIsSentAgain: a code whose mail the server refused is mailed
// when asked for again at once, never said to be sent: at the second step's
// setup, and for a new address.
func TestFailedMailIsSentAgain(t *testing.T) {
	e, mail := selfEnv(t)
	e.user("boss", true, "")
	e.user("medic", false, "")
	e.setProfile("medic", "", "medic@hospital.org")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)

	change := map[string]string{"displayName": "Boss", "email": "boss@hospital.org"}
	e.app.Auth.SetGuestMailer(brokenMail{})
	must(t, admin.do("PATCH", "/api/v1/me/profile", change), 502)
	e.app.Auth.SetGuestMailer(mail)
	must(t, admin.do("PATCH", "/api/v1/me/profile", change), 200)
	if n := mail.count(); n != 1 || mail.sent[0].To != "boss@hospital.org" {
		t.Fatalf("the new address's code: %+v", mail.sent)
	}

	must(t, admin.do("PUT", "/api/v1/admin/security/methods", map[string]any{"methods": []string{"email_code", "passkey"}}), 204)
	setPolicy(t, admin, 0, map[string]any{"twoFactor": true, "graceSignins": 0, "graceDays": 0})
	c := e.client()
	must(t, c.signin("medic", pw), 200)
	e.app.Auth.SetGuestMailer(brokenMail{})
	must(t, c.do("POST", "/api/v1/auth/setup/email-code", nil), 502)
	e.app.Auth.SetGuestMailer(mail)
	must(t, c.do("POST", "/api/v1/auth/setup/email-code", nil), 204)
	if n := mail.count(); n != 2 || mail.sent[1].To != "medic@hospital.org" {
		t.Fatalf("the setup's code: %+v", mail.sent)
	}
}

// TestFirstAddressAskedForAgain: after another address in between, the
// first one's new code is the one that counts; the same one twice running is
// one mail.
func TestFirstAddressAskedForAgain(t *testing.T) {
	e, mail := selfEnv(t)
	e.user("ada", false, "")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	for _, a := range []string{"one@firm.org", "one@firm.org", "two@firm.org", "one@firm.org"} {
		if r := must(t, c.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "Ada", "email": a}), 200); r.body["pendingEmail"] != a {
			t.Fatalf("waiting: %s", r.raw)
		}
	}
	if n := mail.count(); n != 3 || mail.sent[2].To != "one@firm.org" {
		t.Fatalf("%d mails: %+v", n, mail.sent)
	}
	if r := must(t, c.do("POST", "/api/v1/me/email/confirm", map[string]string{"code": mail.last(t)}), 200); r.body["email"] != "one@firm.org" {
		t.Fatal(r.raw)
	}
}

// TestImpatientCodesAreNotCounted: asking again within the wait mails
// nothing and is none of the hour's mails.
func TestImpatientCodesAreNotCounted(t *testing.T) {
	e, mail := selfEnv(t)
	eve := e.user("eve", false, "")
	e.setProfile("eve", "", "eve@hospital.org")
	c := e.client()
	for range auth.MailsPerAccount + 1 {
		askCode(t, e, c, "eve")
	}
	if _, err := e.app.KV.Do(t.Context(), e.app.KV.B().Del().Key("auth:guestcode-sent:"+itoa(eve.ID)).Build()).AsInt64(); err != nil {
		t.Fatal(err)
	}
	askCode(t, e, c, "eve")
	if n := mail.count(); n != 2 {
		t.Fatalf("%d codes mailed, want 2", n)
	}
}
