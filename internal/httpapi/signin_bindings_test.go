package httpapi_test

import (
	"net/http"
	"strings"
	"testing"

	"hearth/internal/kerberos/krbtest"
)

// Who a sign-in may land in (docs/decisions.md, 2026-12-07, "A realm user
// lands only in an account bound to it"): a Kerberos principal finds an
// account by a link Kerberos or a person made on purpose, or by the
// account's whole address at the realm's mail domain; a push token never
// moves silently from a signed-in person to someone else; a guest has no
// way in but the mailed code.

// kerberosLink links an account to a principal as the admin does.
func kerberosLink(t *testing.T, admin *client, username, principal string) resp {
	t.Helper()
	return admin.do("PUT", "/api/v1/admin/kerberos/links", map[string]string{"username": username, "principal": principal})
}

// TestKerberosEmailWholeAddress: the email mapping matches the account's
// whole address at the mail domain the admins set for the realm, never a
// local part at any domain. A member who gave themselves alice@ elsewhere
// is not where the realm's alice lands; the mapping cannot be saved
// without the domain.
func TestKerberosEmailWholeAddress(t *testing.T) {
	e := newEnv(t)
	e.user("root", true, "user")
	e.user("carol", false, "user")
	e.setProfile("carol", "Carol", "c.smith@corp.example")
	e.user("mallory", false, "user")
	e.setProfile("mallory", "", "alice@elsewhere.example")
	admin := e.client()
	must(t, admin.signin("root", pw), 200)
	r := krbtest.New(t, "CORP.EXAMPLE", "localhost")
	try := func(name string) resp {
		return negotiate(e.client(), "/api/v1/auth/kerberos", r.Token(t, krbtest.Ticket{Client: name}).Header())
	}

	if got := kerberosSetup(admin, r, r.Keytab(t), map[string]any{"mapping": "email"}); got.status != 422 || got.code() != "mailDomain" {
		t.Fatalf("email mapping without a mail domain: %d %s", got.status, got.raw)
	}
	must(t, kerberosSetup(admin, r, r.Keytab(t), map[string]any{"mapping": "email", "mailDomain": "Corp.Example"}), 200)
	ok := must(t, try("C.Smith"), 200)
	if ok.body["user"].(map[string]any)["username"] != "carol" {
		t.Fatalf("by address: %s", ok.raw)
	}
	if got := try("alice"); got.status != 403 || got.code() != "kerberos_no_account" {
		t.Fatalf("the realm's alice landed in another domain's alice@: %d %s", got.status, got.raw)
	}
}

// TestKerberosNeedsLink: under the username mapping, an account that
// Kerberos did not make is reached only once it is linked: by an admin,
// or by its person signed in some other way presenting the ticket. A
// same-named account made through open sign-up is never entered by the
// realm's user of that name.
func TestKerberosNeedsLink(t *testing.T) {
	e := newEnv(t)
	e.user("root", true, "user")
	e.user("ceo", false, "user")
	bob := e.user("bob", false, "user")
	e.user("gus", false, "guest")
	admin := e.client()
	must(t, admin.signin("root", pw), 200)
	r := krbtest.New(t, "CORP.EXAMPLE", "localhost")
	must(t, kerberosSetup(admin, r, r.Keytab(t), map[string]any{"unknown": "create"}), 200)
	must(t, admin.do("PUT", "/api/v1/admin/signin-settings", map[string]any{"emailCodes": true, "signup": "open", "signupDomains": []string{}}), 200)
	try := func(name string) resp {
		return negotiate(e.client(), "/api/v1/auth/kerberos", r.Token(t, krbtest.Ticket{Client: name}).Header())
	}

	if got := try("ceo"); got.status != 403 || got.code() != "kerberos_not_linked" {
		t.Fatalf("an unlinked same-named account was entered: %d %s", got.status, got.raw)
	}

	// The person links it, signed in with their password.
	c := e.client()
	must(t, c.signin("ceo", pw), 200)
	if got := negotiate(c, "/api/v1/me/kerberos-link", ""); got.status != 401 || got.header.Get("WWW-Authenticate") != "Negotiate" {
		t.Fatalf("link challenge: %d %s", got.status, got.raw)
	}
	must(t, negotiate(c, "/api/v1/me/kerberos-link", r.Token(t, krbtest.Ticket{Client: "ceo"}).Header()), 200)
	if got := must(t, try("ceo"), 200); got.body["user"].(map[string]any)["username"] != "ceo" {
		t.Fatalf("linked: %s", got.raw)
	}
	// The principal is ceo's now: nobody else links it.
	b := e.client()
	must(t, b.signin("bob", pw), 200)
	if got := negotiate(b, "/api/v1/me/kerberos-link", r.Token(t, krbtest.Ticket{Client: "ceo"}).Header()); got.status != 409 || got.code() != "kerberos_linked_elsewhere" {
		t.Fatalf("a second link to one principal: %d %s", got.status, got.raw)
	}
	// Unlinked, the account is out of reach again.
	must(t, c.do("DELETE", "/api/v1/me/kerberos-link", nil), 204)
	if got := try("ceo"); got.status != 403 || got.code() != "kerberos_not_linked" {
		t.Fatalf("after unlinking: %d %s", got.status, got.raw)
	}

	// An admin links an account to a principal of another name.
	must(t, kerberosLink(t, admin, "bob", "robert@CORP.EXAMPLE"), 200)
	if got := must(t, try("robert"), 200); got.body["user"].(map[string]any)["username"] != "bob" {
		t.Fatalf("admin's link: %s", got.raw)
	}
	if got := kerberosLink(t, admin, "gus", "gus@CORP.EXAMPLE"); got.status != 422 {
		t.Fatalf("a guest linked: %d %s", got.status, got.raw)
	}
	for _, bad := range []string{"robert", "a/b@CORP.EXAMPLE", "@CORP.EXAMPLE", "x@"} {
		if got := kerberosLink(t, admin, "ceo", bad); got.status != 422 {
			t.Fatalf("principal %q: %d %s", bad, got.status, got.raw)
		}
	}
	must(t, admin.do("DELETE", "/api/v1/admin/kerberos/links/"+itoa(bob.ID), nil), 204)
	// Unlinked, robert no longer reaches bob's account (accounts are
	// made here, so the realm's robert gets one of his own).
	if got := must(t, try("robert"), 200); got.body["user"].(map[string]any)["username"] != "robert" {
		t.Fatalf("after the admin unlinked: %s", got.raw)
	}

	// An account Kerberos makes is linked as it is made.
	made := must(t, try("erin"), 200)
	if again := must(t, try("erin"), 200); again.body["user"].(map[string]any)["id"] != made.body["user"].(map[string]any)["id"] {
		t.Fatal("a second sign-in found another account")
	}
}

// TestPushTokenNotMoved: a push token registered by one person's live
// app session is not taken over by another account's registration; once
// that session has ended it may be.
func TestPushTokenNotMoved(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	e.user("eve", false, "user")
	tok := strings.Repeat("ab", 32)
	body := map[string]string{"platform": "ios", "token": tok, "environment": "production"}

	d := e.appClient()
	must(t, d.signin("dan", pw), 200)
	must(t, d.do("POST", "/api/v1/push/devices", body), 204)
	v := e.appClient()
	must(t, v.signin("eve", pw), 200)
	if got := v.do("POST", "/api/v1/push/devices", body); got.status != 409 || got.code() != "push_token_taken" {
		t.Fatalf("another account took a live token: %d %s", got.status, got.raw)
	}
	// Dan's own second registration is no change.
	must(t, d.do("POST", "/api/v1/push/devices", body), 204)
	// Dan's session ends (the phone signed out elsewhere, say): the token
	// is free.
	must(t, d.do("POST", "/api/v1/auth/signout", nil), 204)
	must(t, v.do("POST", "/api/v1/push/devices", body), 204)
}

// TestPushTokenSamePhone: somebody signed out of a phone while Hearth was
// out of reach, so their session lives on. The next person's registration
// from that phone, which its key proves, takes the token over; anybody else
// who knows the token, with another key or none, still does not.
func TestPushTokenSamePhone(t *testing.T) {
	e := newEnv(t)
	dan := e.user("dan", false, "user")
	eve := e.user("eve", false, "user")
	e.user("mal", false, "user")
	tok := strings.Repeat("ab", 32)
	body := map[string]string{"platform": "ios", "token": tok, "environment": "production"}
	phone, other := strings.Repeat("1f", 32), strings.Repeat("2e", 32)
	register := func(c *client, key string) resp {
		t.Helper()
		if key != "" {
			c.extra = http.Header{"X-Hearth-Phone-Key": {key}}
		}
		return c.do("POST", "/api/v1/push/devices", body)
	}
	owner := func() (id int64) {
		t.Helper()
		if err := e.app.Pool.QueryRow(t.Context(), `SELECT user_id FROM push_devices WHERE token = $1`, tok).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	app := func(name string) *client {
		c := e.appClient()
		must(t, c.signin(name, pw), 200)
		return c
	}
	d, v, m := app("dan"), app("eve"), app("mal")

	// Registered by an app that sends no key: no key opens it.
	must(t, register(d, ""), 204)
	for _, key := range []string{"", phone} {
		if got := register(m, key); got.status != 409 || got.code() != "push_token_taken" {
			t.Fatalf("a token without a key taken with %q: %d %s", key, got.status, got.raw)
		}
	}
	must(t, register(d, phone), 204)
	for _, key := range []string{"", other} {
		if got := register(m, key); got.status != 409 || got.code() != "push_token_taken" {
			t.Fatalf("another's token taken with %q: %d %s", key, got.status, got.raw)
		}
	}
	if owner() != dan.ID {
		t.Fatal("the token left Dan's phone")
	}
	must(t, register(v, phone), 204)
	if owner() != eve.ID {
		t.Fatal("the token is still Dan's")
	}
	// Dan's session itself is not touched.
	must(t, d.do("GET", "/api/v1/tasks/lists", nil), 200)
	if got := register(v, "short"); got.status != 422 {
		t.Fatalf("a key of another shape: %d", got.status)
	}
}

// TestGuestOnlyMailedCodes: a guest gets no passkey and no app password,
// from the web, the phone profile or the app.
func TestGuestOnlyMailedCodes(t *testing.T) {
	e := newEnv(t)
	e.user("gus", false, "guest")
	g := e.client()
	must(t, g.signin("gus", pw), 200)
	if got := g.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "laptop"}); got.status != 403 {
		t.Fatalf("a guest made an app password: %d %s", got.status, got.raw)
	}
	if got := g.do("POST", "/api/v1/me/passkeys/begin", nil); got.status != 403 {
		t.Fatalf("a guest began a passkey: %d %s", got.status, got.raw)
	}
	if got := g.do("POST", "/api/v1/me/dav-profile", map[string]any{"device": "phone"}); got.status != 403 {
		t.Fatalf("a guest made a phone profile: %d %s", got.status, got.raw)
	}
	a := e.appClient()
	must(t, a.signin("gus", pw), 200)
	if got := a.do("POST", "/api/v1/native/dav-accounts", map[string]any{"device": "phone"}); got.status != 403 {
		t.Fatalf("a guest's app made an app password: %d %s", got.status, got.raw)
	}
}
