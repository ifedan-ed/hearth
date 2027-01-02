package httpapi_test

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/audit"
	"hearth/internal/oidc/oidctest"
	"hearth/internal/users"
)

// entraClaims are an Entra v2.0 ID token's shapes (no email_verified;
// tid, oid, ver), with more on top.
func entraClaims(more jwt.MapClaims) jwt.MapClaims {
	c := jwt.MapClaims{"email_verified": nil, "tid": "9188040d-6c67-4c5b-b112-36a304b66dad", "oid": "00000000-0000-0000-66f3-3332eca7ea81", "ver": "2.0"}
	for k, v := range more {
		c[k] = v
	}
	return c
}

// TestSSOEntra: with the provider's kind "entra", Hearth takes Entra's
// own signals for a verified address (xms_edov, verified_primary_email),
// links an existing account only with one of them and its password,
// leaves the mapped groups alone on a groups overage, disables someone
// only on Entra's codes for a removed account, and ends a provider
// session's sessions by front-channel logout. The tokens are synthetic,
// signed by the test provider's key with Entra's claim shapes.
func TestSSOEntra(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	for _, n := range []string{"dee", "eve", "fred"} {
		if _, err := e.app.Users.Create(ctx, audit.Actor{Name: "test"}, users.NewUser{Username: n, Email: n + "@hospital.org", Password: pw}); err != nil {
			t.Fatal(err)
		}
	}
	ward := groupID(t, e, "Ward 4")
	p := oidctest.New(t)
	p.Add(oidctest.Person{Sub: "sub-dee", Username: "dee@hospital.org", Email: "dee@hospital.org", Extra: entraClaims(jwt.MapClaims{"xms_edov": true})})
	p.Add(oidctest.Person{Sub: "sub-eve", Username: "eve@hospital.org", Email: "eve@hospital.org",
		Extra: entraClaims(jwt.MapClaims{"verified_primary_email": []string{"Eve@Hospital.org"}})})
	p.Add(oidctest.Person{Sub: "sub-fred", Username: "fred.x@hospital.org", Email: "fred@hospital.org", Extra: entraClaims(nil)})
	p.Add(oidctest.Person{Sub: "sub-gus", Username: "gus@hospital.org", Email: "gus@hospital.org", Groups: []string{"ward-4"},
		Extra: entraClaims(jwt.MapClaims{"xms_edov": true})})
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, ssoSetup(t, admin, p, map[string]any{"provider": "entra",
		"groups": []any{map[string]any{"value": "ward-4", "groupId": ward}}}), 200)
	got := must(t, admin.do("GET", "/api/v1/admin/sso", nil), 200)
	if got.body["settings"].(map[string]any)["provider"] != "entra" || !strings.HasSuffix(got.body["frontchannelUri"].(string), "/api/v1/auth/sso/frontchannel") {
		t.Fatalf("admin: %s", got.raw)
	}

	// xms_edov and a verified primary address each vouch for the address:
	// the existing account links with its password.
	for _, sub := range []string{"sub-dee", "sub-eve"} {
		p.SignInAs(sub)
		if loc := ssoTrip(t, e.client(), "/api/v1/auth/sso/start"); loc.Path != "/signin/sso/link" {
			t.Fatalf("%s: %v", sub, loc)
		}
	}
	// Neither: never linked by the address, and the address not kept.
	p.SignInAs("sub-fred")
	f := e.client()
	if loc := ssoTrip(t, f, "/api/v1/auth/sso/start"); loc.Path != "/" {
		t.Fatal(loc)
	}
	if u := must(t, ssoMe(t, f), 200).body["user"].(map[string]any); u["username"] == "fred" || u["email"] != "" {
		t.Fatalf("an address Entra did not vouch for: %v", u)
	}

	// Groups: mapped at first sign-in; an overage leaves them as they are
	// (a standard provider's empty claim would take them away).
	inWard := func(c *client) bool {
		u := must(t, ssoMe(t, c), 200).body["user"].(map[string]any)
		gs, _ := u["groups"].([]any)
		return len(gs) == 1 && gs[0].(map[string]any)["name"] == "Ward 4"
	}
	p.SignInAs("sub-gus")
	g := e.client()
	ssoTrip(t, g, "/api/v1/auth/sso/start")
	if !inWard(g) {
		t.Fatal("not mapped into the ward")
	}
	p.Set("sub-gus", func(x *oidctest.Person) {
		x.Groups = nil
		x.Extra = entraClaims(jwt.MapClaims{"xms_edov": true, "groups": nil, "_claim_names": map[string]any{"groups": "src1"},
			"_claim_sources": map[string]any{"src1": map[string]any{"endpoint": "https://graph.microsoft.com/v1.0/users/x/getMemberObjects"}}})
	})
	p.SignInAs("sub-gus")
	g2 := e.client()
	ssoTrip(t, g2, "/api/v1/auth/sso/start")
	if !inWard(g2) {
		t.Fatal("an overage took the mapped group away")
	}

	// Removal: a spent session's refusal (AADSTS700082) disables nobody;
	// a disabled account's (AADSTS50057) does.
	due := func() {
		if _, err := e.app.Pool.Exec(ctx, "UPDATE identity_links SET checked_at = now() - interval '1 hour'"); err != nil {
			t.Fatal(err)
		}
	}
	p.Set("sub-gus", func(x *oidctest.Person) { x.Disabled, x.RefusalCodes = true, []int{700082} })
	due()
	if n, err := e.app.SSO.Check(ctx); err != nil || n.Disabled != 0 {
		t.Fatalf("a spent token disabled someone: %+v %v", n, err)
	}
	// It is asked again in its turn, not first at every run.
	if n, err := e.app.SSO.Check(ctx); err != nil || n.Asked != 0 {
		t.Fatalf("a spent token asked again at once: %+v %v", n, err)
	}
	p.Set("sub-gus", func(x *oidctest.Person) { x.RefusalCodes = []int{50057} })
	due()
	if n, err := e.app.SSO.Check(ctx); err != nil || n.Disabled != 1 {
		t.Fatalf("a disabled account not disabled: %+v %v", n, err)
	}
	p.Set("sub-gus", func(x *oidctest.Person) { x.Disabled, x.RefusalCodes = false, nil })

	// Front-channel logout: another issuer ends nothing; the provider's
	// session id ends that browser's session; the page may be framed only
	// by the provider.
	p.SignInAs("sub-fred")
	h := e.client()
	ssoTrip(t, h, "/api/v1/auth/sso/start")
	front := "/api/v1/auth/sso/frontchannel?sid=sid-sub-fred&iss="
	if res, _ := e.client().raw("GET", front+url.QueryEscape("https://evil.example"), nil, nil); res.StatusCode != 200 {
		t.Fatalf("front-channel: %d", res.StatusCode)
	}
	must(t, ssoMe(t, h), 200)
	res, _ := e.client().raw("GET", front+url.QueryEscape(p.Issuer()), nil, nil)
	if csp := res.Header.Get("Content-Security-Policy"); res.StatusCode != 200 || !strings.Contains(csp, "frame-ancestors http://127.0.0.1") {
		t.Fatalf("front-channel answer: %d %q", res.StatusCode, csp)
	}
	must(t, ssoMe(t, h), 401)
}
