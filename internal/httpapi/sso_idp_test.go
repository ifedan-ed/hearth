package httpapi_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/testenv/idptest"
)

// TestSSORealProvider is the organisation's sign-in against a real
// provider in a throwaway container: Keycloak or Zitadel, whichever
// scripts/idp-server.sh started (it skips without one). The fake
// provider's tests (sso_test.go) bend the rules; this one proves the
// claims, the refusals and the logout of the real thing.
//
//	eval "$(scripts/idp-server.sh keycloak)"   # or zitadel
//	go test ./internal/httpapi -run TestSSORealProvider
func TestSSORealProvider(t *testing.T) {
	p := idptest.FromEnv(t)
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	ward := groupID(t, e, "Ward 4")
	p.AllowRedirect(t, e.base+"/api/v1/auth/sso/callback")
	groupsClaim := "groups"
	if p.Kind == idptest.Zitadel {
		groupsClaim = "urn:zitadel:iam:org:project:roles"
	}
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, admin.do("PUT", "/api/v1/admin/sso", map[string]any{"enabled": true, "provider": "oidc", "name": "Hospital", "issuer": p.Issuer, "clientId": p.ClientID,
		"clientSecret": p.ClientSecret, "scopes": []string{"openid", "profile", "email", "offline_access"}, "claimUsername": "preferred_username",
		"claimEmail": "email", "claimName": "name", "claimGroups": groupsClaim, "accounts": "create", "trustMfa": false, "signoutProvider": true,
		"groups": []any{map[string]any{"value": "ward-4", "groupId": ward}}}), 200)

	// trip signs user in at the provider for the browser c, from start.
	trip := func(c *client, user, start string) *url.URL {
		t.Helper()
		to := c.hop(t, e.base+start)
		back := p.Login(t, to.String(), user, p.Password(user))
		return c.hop(t, back.String())
	}

	// alice: an account from the claims, in the mapped group.
	a := e.client()
	if loc := trip(a, "alice", "/api/v1/auth/sso/start"); loc.Path != "/" || loc.RawQuery != "" {
		t.Fatalf("alice landed on %s", loc)
	}
	u := must(t, ssoMe(t, a), 200).body["user"].(map[string]any)
	if u["email"] != p.Email("alice") || u["noPassword"] != true {
		t.Fatalf("alice: %v", u)
	}
	if gs := u["groups"].([]any); len(gs) != 1 || gs[0].(map[string]any)["name"] != "Ward 4" {
		t.Fatalf("alice's groups: %v", gs)
	}
	alice := mustUser(t, e, u["username"].(string))
	// carol's address is not verified there: an account without it.
	c := e.client()
	trip(c, "carol", "/api/v1/auth/sso/start")
	if cu := must(t, ssoMe(t, c), 200).body["user"].(map[string]any); cu["email"] != "" {
		t.Fatalf("carol kept an unverified address: %v", cu)
	}
	// A confirmation is a fresh sign-in there (prompt=login, max_age=0).
	if loc := trip(a, "alice", "/api/v1/auth/sso/start?confirm=1"); loc.Path != "/signin/sso/done" || loc.Query().Get("ok") != "1" {
		t.Fatalf("confirm: %s", loc)
	}
	// Sign-out goes on to the provider's own.
	if next, _ := must(t, c.do("POST", "/api/v1/auth/signout", nil), 200).body["next"].(string); !strings.HasPrefix(next, "http") {
		t.Fatal("no provider sign-out")
	}

	due := func() {
		t.Helper()
		if _, err := e.app.Pool.Exec(ctx, "UPDATE identity_links SET checked_at = now() - interval '1 hour'"); err != nil {
			t.Fatal(err)
		}
	}
	// Known there: the check keeps everyone.
	due()
	if n, err := e.app.SSO.Check(ctx); err != nil || n.Asked < 2 || n.Disabled != 0 || n.Silent != 0 {
		t.Fatalf("check: %+v %v", n, err)
	}
	// Disabled there: disabled here at the next check, the session gone.
	p.Disable(t, "alice")
	due()
	if n, err := e.app.SSO.Check(ctx); err != nil || n.Disabled != 1 {
		t.Fatalf("after disable: %+v %v", n, err)
	}
	must(t, ssoMe(t, a), 401)
	if got, _ := e.app.Users.Get(ctx, alice.ID); !got.Disabled {
		t.Fatal("alice still enabled")
	}
	// Enabled there again: her next sign-in enables her here.
	p.Enable(t, "alice")
	a = e.client()
	trip(a, "alice", "/api/v1/auth/sso/start")
	must(t, ssoMe(t, a), 200)

	// bob, deleted there after signing in: disabled here.
	b := e.client()
	trip(b, "bob", "/api/v1/auth/sso/start")
	bob := mustUser(t, e, must(t, ssoMe(t, b), 200).body["user"].(map[string]any)["username"].(string))
	p.Delete(t, "bob")
	due()
	if _, err := e.app.SSO.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.app.Users.Get(ctx, bob.ID); !got.Disabled {
		t.Fatal("bob still enabled")
	}

	// Back-channel logout. Keycloak sends none for an offline_access
	// sign-in (measured), so only Zitadel's is proven here.
	if p.Kind != idptest.Zitadel {
		return
	}
	ln, err := net.Listen("tcp", ":0") // both families: host.docker.internal is IPv6 too inside the container
	if err != nil {
		t.Fatal(err)
	}
	target, _ := url.Parse(e.base)
	go func() { _ = http.Serve(ln, httputil.NewSingleHostReverseProxy(target)) }()
	t.Cleanup(func() { ln.Close() })
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	p.SetBackchannelLogout(t, "http://host.docker.internal:"+port+"/api/v1/auth/sso/logout")
	a = e.client()
	trip(a, "alice", "/api/v1/auth/sso/start")
	must(t, ssoMe(t, a), 200)
	p.LogoutUser(t, "alice")
	for i := 0; ; i++ {
		if r := ssoMe(t, a); r.status == 401 {
			break
		}
		if i == 100 {
			t.Fatal("the provider's logout did not end the session")
		}
		time.Sleep(100 * time.Millisecond)
	}
}
