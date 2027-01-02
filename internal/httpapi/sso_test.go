package httpapi_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/oidc"
	"hearth/internal/oidc/oidctest"
	"hearth/internal/saml"
	"hearth/internal/users"
)

// Sign-in through the organisation's identity provider (internal/sso,
// O10a), against the fake provider in internal/oidc/oidctest; the real
// ones (Keycloak, Zitadel) are in sso_idp_test.go.

// ssoSetup saves the provider as the admin; body's fields override the
// defaults.
func ssoSetup(t *testing.T, admin *client, p *oidctest.Provider, over map[string]any) resp {
	t.Helper()
	body := map[string]any{"enabled": true, "provider": "oidc", "name": "Hospital", "issuer": p.Issuer(), "clientId": p.Client, "clientSecret": p.Secret,
		"scopes": []string{"openid", "profile", "email", "offline_access"}, "claimUsername": "preferred_username", "claimEmail": "email",
		"claimName": "name", "claimGroups": "groups", "accounts": "create", "trustMfa": false, "signoutProvider": false, "groups": []any{}}
	for k, v := range over {
		body[k] = v
	}
	return admin.do("PUT", "/api/v1/admin/sso", body)
}

// noFollow is c's HTTP client without following redirects (same cookies).
func (c *client) noFollow() *http.Client {
	return &http.Client{Jar: c.hc.Jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// hop GETs a URL without following its redirect and returns where it
// points.
func (c *client) hop(t *testing.T, u string) *url.URL {
	t.Helper()
	req, _ := http.NewRequest("GET", u, nil)
	if c.app {
		req.Header.Set("X-Hearth-Client", "app")
	}
	res, err := c.noFollow().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode/100 != 3 {
		t.Fatalf("GET %s: %d", u, res.StatusCode)
	}
	loc, err := res.Request.URL.Parse(res.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// ssoTrip is a browser's round trip: Hearth's start, the provider (which
// signs in whoever it was told), and the callback; it returns where the
// callback sends the browser.
func ssoTrip(t *testing.T, c *client, path string) *url.URL {
	t.Helper()
	to := c.hop(t, c.e.base+path)
	back := c.hop(t, to.String())
	if !strings.HasSuffix(back.Path, "/api/v1/auth/sso/callback") {
		t.Fatalf("the provider sent the browser to %s", back)
	}
	return c.hop(t, back.String())
}

// ssoMe is the signed-in boot of c, after a round trip set its cookie.
func ssoMe(t *testing.T, c *client) resp {
	t.Helper()
	r := c.do("GET", "/api/v1/auth/me", nil)
	return r
}

func TestSSOSignIn(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	ward := groupID(t, e, "Ward 4")
	other := groupID(t, e, "Choir")
	p := oidctest.New(t)
	p.Add(oidctest.Person{Username: "Ada.L", Email: "ada@hospital.org", EmailVerified: true, Name: "Ada L", Groups: []string{"ward-4"}})
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)

	// Off: the start answers the sign-in page with "off", and the page
	// carries no button.
	if loc := e.client().hop(t, e.base+"/api/v1/auth/sso/start"); loc.RawQuery != "sso=off" {
		t.Fatal(loc)
	}
	// An issuer that does not answer is refused at save.
	must(t, ssoSetup(t, admin, p, map[string]any{"issuer": "http://127.0.0.1:1/x"}), 422)
	saved := must(t, ssoSetup(t, admin, p, map[string]any{"groups": []any{map[string]any{"value": "ward-4", "groupId": ward}}}), 200)
	if _, leaked := saved.body["clientSecret"]; leaked || saved.body["hasSecret"] != true {
		t.Fatalf("the secret: %s", saved.raw)
	}
	got := must(t, admin.do("GET", "/api/v1/admin/sso", nil), 200)
	if strings.Contains(string(got.raw), p.Secret) || got.body["redirectUri"] != e.base+"/api/v1/auth/sso/callback" {
		t.Fatalf("settings: %s", got.raw)
	}
	// Saving again without a secret keeps it.
	must(t, ssoSetup(t, admin, p, map[string]any{"clientSecret": "", "groups": []any{map[string]any{"value": "ward-4", "groupId": ward}}}), 200)

	// The first sign-in makes the account: from the claims, in the mapped
	// group, with no password of its own.
	p.SignInAs("sub-Ada.L")
	b := e.client()
	if loc := ssoTrip(t, b, "/api/v1/auth/sso/start?next=/files"); loc.Path != "/files" {
		t.Fatalf("landed on %s", loc)
	}
	m := must(t, ssoMe(t, b), 200)
	u := m.body["user"].(map[string]any)
	if u["username"] != "ada.l" || u["email"] != "ada@hospital.org" || u["displayName"] != "Ada L" || u["noPassword"] != true {
		t.Fatalf("account: %s", m.raw)
	}
	if gs := u["groups"].([]any); len(gs) != 1 || gs[0].(map[string]any)["name"] != "Ward 4" {
		t.Fatalf("groups: %v", gs)
	}
	if m.body["sso"].(map[string]any)["name"] != "Hospital" {
		t.Fatalf("boot: %s", m.raw)
	}
	ada, _ := e.app.Users.ByUsername(ctx, "ada.l")
	// No password signs in to it, not even the dummy's.
	must(t, e.client().signin("ada.l", "no account has this password"), 401)

	// The signed-out page offers the button.
	if page := get(t, e.base+"/"); !strings.Contains(page, `"sso":{"name":"Hospital"}`) {
		t.Fatal("no button in the signed-out page")
	}

	// The next sign-in is the same account; the claim's groups are
	// followed (only the mapped ones: an admin's own group stays).
	if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, ada.ID, []int64{ward, other}); err != nil {
		t.Fatal(err)
	}
	p.Set("sub-Ada.L", func(x *oidctest.Person) { x.Groups = nil })
	ssoTrip(t, e.client(), "/api/v1/auth/sso/start")
	again, _ := e.app.Users.Get(ctx, ada.ID)
	if len(again.Groups) != 1 || again.Groups[0].ID != other {
		t.Fatalf("groups after sync: %v", again.Groups)
	}
	if n, _, _ := e.app.Users.List(ctx, "ada", 0, 10); len(n) != 1 {
		t.Fatalf("%d accounts", len(n))
	}

	// The round trip is bound to the browser that began it: another
	// browser finishing it gets nothing, and a state works once.
	c1 := e.client()
	to := c1.hop(t, e.base+"/api/v1/auth/sso/start")
	back := c1.hop(t, to.String())
	if loc := e.client().hop(t, back.String()); loc.RawQuery != "sso=expired" {
		t.Fatalf("another browser: %s", loc)
	}
	if loc := c1.hop(t, back.String()); loc.RawQuery != "sso=expired" {
		t.Fatalf("the state again: %s", loc)
	}
	// A refused sign-in at the provider says so.
	p.SignInAs("sub-nobody")
	if loc := ssoTrip(t, e.client(), "/api/v1/auth/sso/start"); loc.RawQuery != "sso=cancelled" {
		t.Fatal(loc)
	}
	// The next is a path of this site or nothing.
	p.SignInAs("sub-Ada.L")
	if loc := ssoTrip(t, e.client(), "/api/v1/auth/sso/start?next=https://evil.example/"); loc.Path != "/" || loc.Host != strings.TrimPrefix(e.base, "http://") {
		t.Fatal(loc)
	}
}

// get is a page's body.
func get(t *testing.T, u string) string {
	t.Helper()
	res, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

// TestSSOInviteOnly: with accounts by invitation only, a stranger is
// refused, and an open invitation of the verified address is accepted
// by the sign-in (its groups, once).
func TestSSOInviteOnly(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	mail := &codeMail{}
	e.app.Users.SetMailer(mail, e.base)
	boss := e.user("boss", true, "")
	ward := groupID(t, e, "Ward 4")
	p := oidctest.New(t)
	p.Add(oidctest.Person{Username: "bo", Email: "bo@hospital.org", EmailVerified: true})
	p.Add(oidctest.Person{Username: "cy", Email: "cy@hospital.org", EmailVerified: false})
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, ssoSetup(t, admin, p, map[string]any{"accounts": "invite"}), 200)

	p.SignInAs("sub-bo")
	if loc := ssoTrip(t, e.client(), "/api/v1/auth/sso/start"); loc.RawQuery != "sso=no_account" {
		t.Fatal(loc)
	}
	in, err := e.app.Users.Inviter(ctx, users.User{ID: boss.ID, Username: "boss", IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Users.CreateInvite(ctx, in, users.NewInvite{Email: "bo@hospital.org", DisplayName: "Bo", GroupIDs: []int64{ward}, Days: 7}); err != nil {
		t.Fatal(err)
	}
	b := e.client()
	if loc := ssoTrip(t, b, "/api/v1/auth/sso/start"); loc.Path != "/" || loc.RawQuery != "" {
		t.Fatal(loc)
	}
	u := must(t, ssoMe(t, b), 200).body["user"].(map[string]any)
	if u["username"] != "bo" || u["displayName"] != "Bo" || len(u["groups"].([]any)) != 1 {
		t.Fatalf("%v", u)
	}
	if list, _ := e.app.Users.Invites(ctx, in); len(list) != 0 {
		t.Fatalf("invitation still open: %v", list)
	}
	// An address the provider does not vouch for accepts no invitation.
	if _, err := e.app.Users.CreateInvite(ctx, in, users.NewInvite{Email: "cy@hospital.org", Days: 7}); err != nil {
		t.Fatal(err)
	}
	p.SignInAs("sub-cy")
	if loc := ssoTrip(t, e.client(), "/api/v1/auth/sso/start"); loc.RawQuery != "sso=no_account" {
		t.Fatal(loc)
	}
}

// TestSSOLinkAsksOwnSecondStep: from the link on the provider alone signs
// the account in, so linking asks for all a sign-in to it asks. Dee has
// an authenticator app: her password alone does not link (it did until
// the identity audit of 2026-12-04, which let a password and a provider
// identity with her verified address around her second step for good);
// a wrong code does not either; a backup code does, and is used up.
func TestSSOLinkAsksOwnSecondStep(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	dee, err := e.app.Users.Create(ctx, audit.Actor{Name: "test"}, users.NewUser{Username: "dee", Email: "dee@hospital.org", Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	own := e.client()
	must(t, own.signin("dee", pw), 200)
	codes := withTOTP(t, own)
	p := oidctest.New(t)
	p.Add(oidctest.Person{Username: "d.smith", Email: "dee@hospital.org", EmailVerified: true})
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, ssoSetup(t, admin, p, nil), 200)

	p.SignInAs("sub-d.smith")
	b := e.client()
	loc := ssoTrip(t, b, "/api/v1/auth/sso/start")
	if loc.Path != "/signin/sso/link" {
		t.Fatal(loc)
	}
	ticket := loc.Fragment
	if info := must(t, b.do("POST", "/api/v1/auth/sso/link/info", map[string]string{"ticket": ticket}), 200); info.body["secondStep"] != true {
		t.Fatalf("the link's page is not told to ask for a code: %s", info.raw)
	}
	linked := func() int {
		var n int
		if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM identity_links WHERE user_id = $1`, dee.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if r := must(t, b.do("POST", "/api/v1/auth/sso/link", map[string]string{"ticket": ticket, "password": pw}), 401); r.code() != "second_step_required" {
		t.Fatal(r.raw)
	}
	if r := must(t, b.do("POST", "/api/v1/auth/sso/link", map[string]string{"ticket": ticket, "password": pw, "code": "000000"}), 401); r.code() != "wrong_code" {
		t.Fatal(r.raw)
	}
	if linked() != 0 {
		t.Fatal("linked by the password alone")
	}
	must(t, b.do("GET", "/api/v1/auth/me", nil), 401)
	r := must(t, b.do("POST", "/api/v1/auth/sso/link", map[string]string{"ticket": ticket, "password": pw, "code": codes[0]}), 200)
	if r.body["user"].(map[string]any)["id"].(float64) != float64(dee.ID) || linked() != 1 {
		t.Fatal(r.raw)
	}
	// The backup code was used up by the link.
	if left := must(t, b.do("GET", "/api/v1/me/security", nil), 200).body["backupCodes"].(map[string]any)["unused"]; left != float64(9) {
		t.Fatalf("%v backup codes left, want 9", left)
	}
}

// TestSSOLinkExisting: an account that has the provider's verified
// address is linked only after its owner gives its password, once.
func TestSSOLinkExisting(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	dee, err := e.app.Users.Create(ctx, audit.Actor{Name: "test"}, users.NewUser{Username: "dee", Email: "Dee@Hospital.org", Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	p := oidctest.New(t)
	p.Add(oidctest.Person{Username: "d.smith", Email: "dee@hospital.org", EmailVerified: true})
	p.Add(oidctest.Person{Sub: "sub-fake", Username: "fake", Email: "dee@hospital.org", EmailVerified: false})
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, ssoSetup(t, admin, p, nil), 200)

	p.SignInAs("sub-d.smith")
	b := e.client()
	loc := ssoTrip(t, b, "/api/v1/auth/sso/start")
	if loc.Path != "/signin/sso/link" || len(loc.Fragment) != 43 {
		t.Fatal(loc)
	}
	ticket := loc.Fragment
	info := must(t, b.do("POST", "/api/v1/auth/sso/link/info", map[string]string{"ticket": ticket}), 200)
	if info.body["username"] != "dee" || info.body["provider"] != "Hospital" {
		t.Fatal(info.raw)
	}
	if r := must(t, b.do("POST", "/api/v1/auth/sso/link", map[string]string{"ticket": ticket, "password": "wrong password!"}), 403); r.code() != "wrong_password" {
		t.Fatal(r.raw)
	}
	r := must(t, b.do("POST", "/api/v1/auth/sso/link", map[string]string{"ticket": ticket, "password": pw}), 200)
	if r.body["user"].(map[string]any)["id"].(float64) != float64(dee.ID) {
		t.Fatal(r.raw)
	}
	// Used once.
	must(t, e.client().do("POST", "/api/v1/auth/sso/link", map[string]string{"ticket": ticket, "password": pw}), 404)
	// From now on the provider signs straight in.
	c := e.client()
	if loc := ssoTrip(t, c, "/api/v1/auth/sso/start"); loc.Path != "/" {
		t.Fatal(loc)
	}
	if must(t, ssoMe(t, c), 200).body["user"].(map[string]any)["username"] != "dee" {
		t.Fatal("not dee")
	}
	// An unverified address never links: a new account, not dee.
	p.SignInAs("sub-fake")
	f := e.client()
	if loc := ssoTrip(t, f, "/api/v1/auth/sso/start"); loc.Path != "/" {
		t.Fatal(loc)
	}
	fu := must(t, ssoMe(t, f), 200).body["user"].(map[string]any)
	if fu["username"] == "dee" || fu["email"] != "" {
		t.Fatalf("unverified: %v", fu)
	}
}

// TestSSOOnlyPolicy: a group whose policy makes the provider the only
// way in cannot sign in with a password while the provider is on; the
// admins always can; the provider's own two-factor counts when trusted.
func TestSSOOnlyPolicy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	nurse := e.user("nurse", false, "")
	ward := groupID(t, e, "Ward 4")
	if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, nurse.ID, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	p := oidctest.New(t)
	p.Add(oidctest.Person{Username: "eve", Email: "eve@hospital.org", EmailVerified: true, MFA: true, Groups: []string{"ward-4"}})
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	setPolicy(t, admin, 0, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "ssoOnly": true})
	// The provider is not set up: the policy does not lock anyone out.
	must(t, e.client().signin("nurse", pw), 200)
	must(t, ssoSetup(t, admin, p, map[string]any{"groups": []any{map[string]any{"value": "ward-4", "groupId": ward}}}), 200)
	if r := must(t, e.client().signin("nurse", pw), 403); r.code() != "sso_required" {
		t.Fatal(r.raw)
	}
	must(t, e.client().signin("boss", pw), 200)
	// Off again: allowed again.
	must(t, ssoSetup(t, admin, p, map[string]any{"enabled": false}), 200)
	must(t, e.client().signin("nurse", pw), 200)

	// Two-factor required for Ward 4, with no grace: a sign-in through the
	// provider stops at the setup step, unless its own second step is
	// trusted.
	must(t, ssoSetup(t, admin, p, map[string]any{"groups": []any{map[string]any{"value": "ward-4", "groupId": ward}}}), 200)
	setPolicy(t, admin, ward, map[string]any{"twoFactor": true, "graceSignins": 0, "graceDays": 0})
	p.SignInAs("sub-eve")
	b := e.client()
	ssoTrip(t, b, "/api/v1/auth/sso/start")
	if r := b.do("GET", "/api/v1/auth/me", nil); r.status == 200 && r.body["signedIn"] == true {
		t.Fatalf("signed in past the setup step: %s", r.raw)
	}
	if page := b.page(t, "/"); !strings.Contains(page, `"setup":`) {
		t.Fatal("not at the setup step")
	}
	must(t, ssoSetup(t, admin, p, map[string]any{"trustMfa": true, "groups": []any{map[string]any{"value": "ward-4", "groupId": ward}}}), 200)
	c := e.client()
	ssoTrip(t, c, "/api/v1/auth/sso/start")
	must(t, ssoMe(t, c), 200)
	sess, _ := e.app.Auth.Sessions().List(ctx, mustUser(t, e, "eve").ID)
	found := false
	for _, s := range sess {
		found = found || s.Method == "sso+mfa"
	}
	if !found {
		t.Fatal("no sso+mfa session")
	}
}

// page is a page's body as c sees it (its cookies).
func (c *client) page(t *testing.T, path string) string {
	t.Helper()
	res, err := c.hc.Get(c.e.base + path)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

// TestSSOProviderRemoves: when the provider refuses a person's refresh
// (disabled or deleted there), the next check disables the account and
// ends its sessions, the app's too; a sign-in through the provider later
// enables it again; an admin's own Disable is never undone so; a
// provider that does not answer changes nothing.
func TestSSOProviderRemoves(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	p := oidctest.New(t)
	p.Add(oidctest.Person{Username: "fay", Email: "fay@hospital.org", EmailVerified: true})
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, ssoSetup(t, admin, p, nil), 200)
	p.SignInAs("sub-fay")
	b := e.client()
	ssoTrip(t, b, "/api/v1/auth/sso/start")
	must(t, ssoMe(t, b), 200)
	fay := mustUser(t, e, "fay")
	due := func() {
		if _, err := e.app.Pool.Exec(ctx, "UPDATE identity_links SET checked_at = now() - interval '1 hour'"); err != nil {
			t.Fatal(err)
		}
	}
	// Not due yet: nothing asked.
	if n, err := e.app.SSO.Check(ctx); err != nil || n.Asked != 0 {
		t.Fatalf("%+v %v", n, err)
	}
	// Due and still known: the token rotates, nothing else.
	due()
	if n, err := e.app.SSO.Check(ctx); err != nil || n.Asked != 1 || n.Disabled != 0 {
		t.Fatalf("%+v %v", n, err)
	}
	// Silence: nothing.
	due()
	p.Down = true
	if n, err := e.app.SSO.Check(ctx); err != nil || n.Silent != 1 {
		t.Fatalf("%+v %v", n, err)
	}
	must(t, ssoMe(t, b), 200)
	p.Down = false
	// Removed at the provider: disabled here, sessions gone.
	p.Set("sub-fay", func(x *oidctest.Person) { x.Disabled = true })
	if n, err := e.app.SSO.Check(ctx); err != nil || n.Disabled != 1 {
		t.Fatalf("%+v %v", n, err)
	}
	if got, _ := e.app.Users.Get(ctx, fay.ID); !got.Disabled {
		t.Fatal("still enabled")
	}
	must(t, ssoMe(t, b), 401)
	// Back at the provider: the next sign-in enables it.
	p.Set("sub-fay", func(x *oidctest.Person) { x.Disabled = false })
	c := e.client()
	ssoTrip(t, c, "/api/v1/auth/sso/start")
	must(t, ssoMe(t, c), 200)
	// An admin's Disable stays whatever the provider says.
	if err := e.app.Users.SetDisabled(ctx, audit.Actor{Name: "test"}, fay.ID, true); err != nil {
		t.Fatal(err)
	}
	if loc := ssoTrip(t, e.client(), "/api/v1/auth/sso/start"); loc.RawQuery != "sso=account_disabled" {
		t.Fatal(loc)
	}
}

// TestSSOLogoutAndConfirm: the provider's back-channel logout ends the
// browser sessions that came through it (not the app's); a fresh round
// trip confirms a session before security changes; Hearth's sign-out
// sends the browser on to the provider's when chosen.
func TestSSOLogoutAndConfirm(t *testing.T) {
	// Confirmations last two seconds here, so the test sees one lapse.
	e := newEnv(t, func(c *config.Config) { c.Sessions.Confirm = 2 * time.Second })
	e.user("boss", true, "")
	p := oidctest.New(t)
	p.Add(oidctest.Person{Username: "gil", Email: "gil@hospital.org", EmailVerified: true})
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, ssoSetup(t, admin, p, map[string]any{"signoutProvider": true}), 200)
	p.SignInAs("sub-gil")
	b := e.client()
	ssoTrip(t, b, "/api/v1/auth/sso/start")
	must(t, ssoMe(t, b), 200)

	// The app's round trip: its code needs its verifier.
	app := e.appClient()
	verifier := randomVerifier()
	start := must(t, app.do("POST", "/api/v1/auth/sso/app/start", map[string]string{"challenge": oidc.Challenge(verifier)}), 200)
	back := app.hop(t, start.body["url"].(string))
	end := app.hop(t, back.String())
	if end.Path != "/app/signin/sso" || end.Query().Get("c") == "" {
		t.Fatal(end)
	}
	code := end.Query().Get("c")
	must(t, app.do("POST", "/api/v1/auth/sso/app/exchange", map[string]string{"code": code, "verifier": randomVerifier()}), 401)
	start = must(t, app.do("POST", "/api/v1/auth/sso/app/start", map[string]string{"challenge": oidc.Challenge(verifier)}), 200)
	end = app.hop(t, app.hop(t, start.body["url"].(string)).String())
	r := must(t, app.do("POST", "/api/v1/auth/sso/app/exchange", map[string]string{"code": end.Query().Get("c"), "verifier": verifier}), 200)
	if r.body["token"] == nil {
		t.Fatal(r.raw)
	}
	// A browser cannot start the app's trip.
	must(t, e.client().do("POST", "/api/v1/auth/sso/app/start", map[string]string{"challenge": oidc.Challenge(verifier)}), 400)

	// Confirming: the session is not fresh, the round trip makes it so.
	time.Sleep(2100 * time.Millisecond)
	if ssoMe(t, b).body["confirmed"] == true {
		t.Fatal("fresh already")
	}
	if loc := ssoTrip(t, b, "/api/v1/auth/sso/start?confirm=1"); loc.Path != "/signin/sso/done" || loc.Query().Get("ok") != "1" {
		t.Fatal(loc)
	}
	if ssoMe(t, b).body["confirmed"] != true {
		t.Fatal("not confirmed")
	}

	// Sign-out goes on to the provider's.
	out := must(t, b.do("POST", "/api/v1/auth/signout", nil), 200)
	if next, _ := out.body["next"].(string); !strings.HasPrefix(next, p.Issuer()+"/logout?") || !strings.Contains(next, "post_logout_redirect_uri=") {
		t.Fatal(out.raw)
	}

	// Back-channel logout: a new browser session ends, the app stays.
	c := e.client()
	ssoTrip(t, c, "/api/v1/auth/sso/start")
	must(t, ssoMe(t, c), 200)
	post := func(token string) int {
		res, err := http.PostForm(e.base+"/api/v1/auth/sso/logout", url.Values{"logout_token": {token}})
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if st := post("not a token"); st != 422 {
		t.Fatalf("bad token: %d", st)
	}
	if st := post(p.LogoutToken("sub-gil")); st != 204 {
		t.Fatalf("logout: %d", st)
	}
	must(t, ssoMe(t, c), 401)
	must(t, app.do("GET", "/api/v1/auth/me", nil), 200)

	// The same when the provider names only its session.
	d := e.client()
	ssoTrip(t, d, "/api/v1/auth/sso/start")
	must(t, ssoMe(t, d), 200)
	if st := post(p.Sign(jwt.MapClaims{"iss": p.Issuer(), "aud": p.Client, "sid": "sid-sub-gil", "iat": time.Now().Unix(),
		"events": map[string]any{oidc.LogoutEvent: map[string]any{}}})); st != 204 {
		t.Fatalf("logout by session: %d", st)
	}
	must(t, ssoMe(t, d), 401)
	must(t, app.do("GET", "/api/v1/auth/me", nil), 200)
}

// TestSSOSaveTakesLargeMetadata: a SAML metadata file as large as is
// allowed is judged, not refused for the size of its request.
func TestSSOSaveTakesLargeMetadata(t *testing.T) {
	e := newEnv(t)
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	r := admin.do("PUT", "/api/v1/admin/sso", map[string]any{"enabled": true, "provider": "saml", "name": "Hospital", "accounts": "invite",
		"claimUsername": "uid", "claimEmail": "mail", "claimName": "displayName", "claimGroups": "", "scopes": []string{}, "groups": []any{},
		"trustMfa": false, "signoutProvider": false, "metadata": strings.Repeat("\n", saml.MaxMetadata)})
	if r.status == 413 || r.status >= 500 {
		t.Fatalf("status %d: %s", r.status, r.raw)
	}
}

// TestSSOCheckRetries: a disabling that failed part of the way is tried
// again at the next check, and one person's failure never stops the
// others' of the same round.
func TestSSOCheckRetries(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	p := oidctest.New(t)
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, ssoSetup(t, admin, p, nil), 200)
	names := []string{"ann", "ben", "cai", "dee", "eli", "fay"} // more than are asked at once
	for _, n := range names {
		p.Add(oidctest.Person{Username: n, Email: n + "@hospital.org", EmailVerified: true})
		p.SignInAs("sub-" + n)
		b := e.client()
		ssoTrip(t, b, "/api/v1/auth/sso/start")
		must(t, ssoMe(t, b), 200)
		p.Set("sub-"+n, func(x *oidctest.Person) { x.Disabled = true })
	}
	due := func() {
		t.Helper()
		if _, err := e.app.Pool.Exec(ctx, "UPDATE identity_links SET checked_at = now() - interval '1 hour'"); err != nil {
			t.Fatal(err)
		}
	}
	var down atomic.Bool
	var followed atomic.Int32
	e.app.Users.OnDisable(func(context.Context, int64, bool) error {
		if down.Load() {
			return errors.New("not answering")
		}
		followed.Add(1)
		return nil
	})
	down.Store(true)
	due()
	if n, err := e.app.SSO.Check(ctx); err == nil || n.Asked != len(names) || n.Silent != 0 {
		t.Fatalf("the failing round: %+v %v", n, err)
	}
	for _, n := range names {
		if !mustUser(t, e, n).Disabled {
			t.Fatalf("%s is still on after another's failure", n)
		}
	}
	down.Store(false)
	due()
	if n, err := e.app.SSO.Check(ctx); err != nil || n.Asked != len(names) || int(followed.Load()) != len(names) {
		t.Fatalf("the round after: %+v, %d followed, %v", n, followed.Load(), err)
	}
	// Done: not asked again.
	due()
	if n, err := e.app.SSO.Check(ctx); err != nil || n.Asked != 0 {
		t.Fatalf("asked again: %+v %v", n, err)
	}
}

// TestSSODirectoryAccount: an account the directory made (SCIM) has no
// password, and the provider is its way in: the first sign-in with its
// verified address opens that account. An address the provider does not
// vouch for, an admin's account and one the directory does not keep stay
// closed.
func TestSSODirectoryAccount(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	p := oidctest.New(t)
	must(t, ssoSetup(t, admin, p, map[string]any{"accounts": "invite"}), 200)
	must(t, admin.do("PUT", "/api/v1/admin/scim", map[string]any{"enabled": true}), 204)
	dir := scimClient{e: e, token: must(t, admin.do("POST", "/api/v1/admin/scim/token", nil), 200).body["token"].(string)}
	for _, n := range []string{"ada", "ben", "cai"} {
		must(t, dir.do(t, "POST", "/Users", map[string]any{"userName": n, "emails": []any{map[string]any{"value": n + "@hospital.org"}}}), 201)
	}
	if err := e.app.Users.SetAdmin(ctx, audit.Actor{Name: "test"}, mustUser(t, e, "ben").ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Pool.Exec(ctx, "DELETE FROM scim_users WHERE user_id = $1", mustUser(t, e, "cai").ID); err != nil {
		t.Fatal(err)
	}
	p.Add(oidctest.Person{Username: "ada", Email: "ada@hospital.org"})
	for _, n := range []string{"ben", "cai"} {
		p.Add(oidctest.Person{Username: n, Email: n + "@hospital.org", EmailVerified: true})
	}
	for _, n := range []string{"ada", "ben", "cai"} {
		p.SignInAs("sub-" + n)
		if loc := ssoTrip(t, e.client(), "/api/v1/auth/sso/start"); loc.RawQuery != "sso=no_account" {
			t.Fatalf("%s: %s", n, loc)
		}
	}
	p.Set("sub-ada", func(x *oidctest.Person) { x.EmailVerified = true })
	p.SignInAs("sub-ada")
	for range 2 { // linked at the first, by the link at the second
		b := e.client()
		ssoTrip(t, b, "/api/v1/auth/sso/start")
		if u, _ := must(t, ssoMe(t, b), 200).body["user"].(map[string]any); u == nil || u["username"] != "ada" {
			t.Fatalf("signed in as %v", u)
		}
	}
	if n := e.dbCount(`SELECT count(*) FROM audit_log WHERE action = $1 AND details->>'how' = 'directory'`, audit.IdentityLinked); n != 1 {
		t.Fatalf("%d links in the audit log", n)
	}
}

func randomVerifier() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
