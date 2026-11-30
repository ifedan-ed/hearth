package httpapi_test

import (
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/saml"
	"hearth/internal/testenv/idptest"
)

// TestSAMLRealProvider is SAML sign-in against Keycloak in a throwaway
// container as the identity provider (scripts/idp-server.sh keycloak; it
// skips without one): Keycloak imports Hearth's metadata, Hearth reads
// Keycloak's from its address, and a person signs in with signed and
// then encrypted assertions, gets the mapped group, confirms by a fresh
// sign-in there, and signs out at Keycloak through Hearth's sign-out.
//
//	eval "$(scripts/idp-server.sh keycloak)"
//	go test ./internal/httpapi -run TestSAMLRealProvider
func TestSAMLRealProvider(t *testing.T) {
	p := idptest.FromEnv(t)
	if p.Kind != idptest.Keycloak {
		t.Skip("SAML is tested against Keycloak")
	}
	e := newEnv(t)
	e.user("boss", true, "")
	ward := groupID(t, e, "Ward 4")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	spMetadata := []byte(get(t, e.base+saml.MetadataPath))
	p.SAMLClient(t, spMetadata, idptest.SAMLOptions{})
	setup := func(over map[string]any) {
		t.Helper()
		body := map[string]any{"enabled": true, "provider": "saml", "name": "Keycloak", "metadataUrl": p.SAMLMetadataURL(), "claimUsername": "uid",
			"claimEmail": "mail", "claimName": "displayName", "claimGroups": "groups", "accounts": "create", "trustMfa": false,
			"signoutProvider": true, "trustEmail": true, "groups": []any{map[string]any{"value": "ward-4", "groupId": ward}}}
		for k, v := range over {
			body[k] = v
		}
		must(t, admin.do("PUT", "/api/v1/admin/sso", body), 200)
	}
	setup(nil)

	// trip signs user in at Keycloak for the Hearth browser c, from
	// Hearth's start, posting Keycloak's answer to the ACS.
	trip := func(c *client, kc *idptest.SAMLBrowser, user, start string) *url.URL {
		t.Helper()
		to := c.hop(t, e.base+start)
		acs, form := kc.Login(t, to.String(), user, p.Password(user))
		if acs != e.base+saml.ACSPath {
			t.Fatalf("Keycloak answered to %s", acs)
		}
		next := c.post(t, acs, form)
		if next.Path != "/api/v1/auth/sso/saml/finish" {
			return next
		}
		return c.hop(t, next.String())
	}

	// People of this run's own (the provider keeps everyone; other tests
	// disable and delete its standing people).
	run := strconv.FormatInt(time.Now().UnixNano()%1e9, 36)
	ann, ben := "saml-ann-"+run, "saml-ben-"+run
	p.CreateUser(t, ann, ann+"@example.org", true, []string{"ward-4"})
	p.CreateUser(t, ben, ben+"@example.org", true, nil)

	a, kc := e.client(), p.Browser()
	if loc := trip(a, kc, ann, "/api/v1/auth/sso/start?next=/files"); loc.Path != "/files" {
		t.Fatalf("ann landed on %s", loc)
	}
	u := must(t, ssoMe(t, a), 200).body["user"].(map[string]any)
	if u["username"] != ann || u["email"] != ann+"@example.org" || u["noPassword"] != true {
		t.Fatalf("ann: %v", u)
	}
	if gs := u["groups"].([]any); len(gs) != 1 || gs[0].(map[string]any)["name"] != "Ward 4" {
		t.Fatalf("ann's groups: %v", gs)
	}

	// A confirmation is a fresh sign-in there (ForceAuthn).
	if loc := trip(a, kc, ann, "/api/v1/auth/sso/start?confirm=1"); loc.Path != "/signin/sso/done" || loc.Query().Get("ok") != "1" {
		t.Fatalf("confirm: %s", loc)
	}

	// Hearth's sign-out goes on to Keycloak's, which ends its session and
	// answers Hearth's single logout address.
	next, _ := must(t, a.do("POST", "/api/v1/auth/signout", nil), 200).body["next"].(string)
	if !strings.HasPrefix(next, p.Issuer) || !strings.Contains(next, "SAMLRequest=") {
		t.Fatalf("sign-out: %q", next)
	}
	to, form := kc.Follow(t, next)
	if !strings.HasPrefix(to, e.base+saml.SLOPath) {
		t.Fatalf("Keycloak's logout answered to %s", to)
	}
	var back *url.URL
	if form != nil {
		back = a.post(t, to, form)
	} else {
		back = a.hop(t, to)
	}
	if back.Path != "/" {
		t.Fatalf("after Keycloak's sign-out: %s", back)
	}
	// Keycloak's session is gone: the next start asks for the password.
	if _, _, err := kc.TryFollow(a.hop(t, e.base+"/api/v1/auth/sso/start").String()); err == nil {
		t.Fatal("Keycloak still had a session after the sign-out")
	}

	// Encrypted assertions only, with Keycloak encrypting to Hearth's
	// key from its metadata.
	p.SAMLClient(t, spMetadata, idptest.SAMLOptions{Encrypt: true})
	setup(map[string]any{"encrypted": true})
	b := e.client()
	if loc := trip(b, p.Browser(), ben, "/api/v1/auth/sso/start"); loc.Path != "/" || loc.RawQuery != "" {
		t.Fatalf("ben (encrypted): %s", loc)
	}
	if must(t, ssoMe(t, b), 200).body["user"].(map[string]any)["username"] != ben {
		t.Fatal("not ben")
	}
	// The same client without encryption is now refused.
	p.SAMLClient(t, spMetadata, idptest.SAMLOptions{})
	if loc := trip(e.client(), p.Browser(), ben, "/api/v1/auth/sso/start"); loc.RawQuery != "sso=failed" {
		t.Fatalf("plain under encrypted only: %s", loc)
	}
}

