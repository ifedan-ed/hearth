package httpapi_test

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/saml"
	"hearth/internal/saml/samltest"
	"hearth/internal/users"
)

// SAML sign-in (internal/sso saml.go, internal/saml; organisations.md
// section 16) against the identity provider in internal/saml/samltest;
// the real one (Keycloak) is TestSAMLRealProvider.

// samlSetup saves a SAML provider as the admin; over's fields override
// the defaults.
func samlSetup(t *testing.T, admin *client, p *samltest.Provider, over map[string]any) resp {
	t.Helper()
	body := map[string]any{"enabled": true, "provider": "saml", "name": "Clinic", "metadataUrl": p.MetadataURL(), "claimUsername": "uid",
		"claimEmail": "mail", "claimName": "displayName", "claimGroups": "groups", "accounts": "create", "trustMfa": false, "signoutProvider": false,
		"trustEmail": true, "groups": []any{}}
	for k, v := range over {
		body[k] = v
	}
	return admin.do("PUT", "/api/v1/admin/sso", body)
}

// post sends a form like the provider's page does (no redirect followed)
// and returns where Hearth sends the browser.
func (c *client) post(t *testing.T, u string, form url.Values) *url.URL {
	t.Helper()
	req, _ := http.NewRequest("POST", u, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// The provider's page is another site.
	req.Header.Set("Origin", "https://idp.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	res, err := c.noFollow().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode/100 != 3 {
		t.Fatalf("POST %s: %d %s", u, res.StatusCode, b)
	}
	loc, _ := res.Request.URL.Parse(res.Header.Get("Location"))
	return loc
}

// samlTrip is a browser's SAML round trip: Hearth's start, the provider's
// answer posted to the ACS, and the finish; it returns where the browser
// lands.
func samlTrip(t *testing.T, c *client, p *samltest.Provider, start string) *url.URL {
	t.Helper()
	to := c.hop(t, c.e.base+start)
	acs, form := p.Answer(to.String())
	next := c.post(t, acs, form)
	if next.Path != "/api/v1/auth/sso/saml/finish" {
		return next
	}
	return c.hop(t, next.String())
}

// person is a provider's person with the attributes samlSetup reads.
func samlPerson(id, user, email, name string, groups ...string) samltest.Person {
	return samltest.Person{NameID: id, Attributes: map[string][]string{"uid": {user}, "mail": {email}, "displayName": {name}, "groups": groups}}
}

func TestSAMLSignIn(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	ward := groupID(t, e, "Ward 4")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)

	// Hearth's metadata is there before any provider: the admin page
	// shows it to copy, and its address serves it.
	got := must(t, admin.do("GET", "/api/v1/admin/sso", nil), 200)
	sp := got.body["sp"].(map[string]any)
	if sp["entityId"] != e.base+saml.MetadataPath || sp["acs"] != e.base+saml.ACSPath || !strings.Contains(sp["metadata"].(string), "AssertionConsumerService") {
		t.Fatalf("service provider: %v", sp)
	}
	if md := get(t, e.base+saml.MetadataPath); !strings.Contains(md, `entityID="`+e.base+saml.MetadataPath+`"`) || !strings.Contains(md, `use="encryption"`) {
		t.Fatalf("metadata: %.400s", md)
	}

	p := samltest.New(t, e.base+saml.MetadataPath)
	// Metadata that is not a provider's, and an address that does not
	// answer, are refused at save.
	must(t, samlSetup(t, admin, p, map[string]any{"metadataUrl": "", "metadata": "<x/>"}), 422)
	must(t, samlSetup(t, admin, p, map[string]any{"metadataUrl": "http://127.0.0.1:1/md"}), 422)
	saved := must(t, samlSetup(t, admin, p, map[string]any{"groups": []any{map[string]any{"value": "ward-4", "groupId": ward}}}), 200)
	if saved.body["issuer"] != p.EntityID() {
		t.Fatalf("issuer: %s", saved.raw)
	}
	// Pasted metadata works the same.
	must(t, samlSetup(t, admin, p, map[string]any{"metadataUrl": "", "metadata": string(p.Metadata()),
		"groups": []any{map[string]any{"value": "ward-4", "groupId": ward}}}), 200)
	if page := get(t, e.base+"/"); !strings.Contains(page, `"sso":{"name":"Clinic"}`) {
		t.Fatal("no button in the signed-out page")
	}

	// A first sign-in (encrypted, as Hearth's metadata offers a key)
	// makes the account from the attributes, in the mapped group.
	p.SignInAs(samlPerson("pid-ada", "Ada", "ada@clinic.org", "Ada L", "ward-4"))
	b := e.client()
	if loc := samlTrip(t, b, p, "/api/v1/auth/sso/start?next=/files"); loc.Path != "/files" {
		t.Fatalf("landed on %s", loc)
	}
	u := must(t, ssoMe(t, b), 200).body["user"].(map[string]any)
	if u["username"] != "ada" || u["email"] != "ada@clinic.org" || u["displayName"] != "Ada L" || u["noPassword"] != true {
		t.Fatalf("account: %v", u)
	}
	if gs := u["groups"].([]any); len(gs) != 1 || gs[0].(map[string]any)["name"] != "Ward 4" {
		t.Fatalf("groups: %v", gs)
	}
	// Again: the same account (by issuer and subject), groups followed.
	p.SignInAs(samlPerson("pid-ada", "Ada", "ada@clinic.org", "Ada L"))
	samlTrip(t, e.client(), p, "/api/v1/auth/sso/start")
	ada, _ := e.app.Users.ByUsername(ctx, "ada")
	if again, _ := e.app.Users.Get(ctx, ada.ID); len(again.Groups) != 0 {
		t.Fatalf("groups after sync: %v", again.Groups)
	}

	// Bound to the browser that began it: the answer posted in another
	// browser finishes nothing, and an answer works once.
	c1 := e.client()
	to := c1.hop(t, e.base+"/api/v1/auth/sso/start")
	acs, form := p.Answer(to.String())
	other := e.client()
	if loc := other.hop(t, other.post(t, acs, form).String()); loc.RawQuery != "sso=expired" {
		t.Fatalf("another browser: %s", loc)
	}
	if loc := c1.post(t, acs, form); loc.RawQuery != "sso=expired" {
		t.Fatalf("the answer again: %s", loc)
	}

	// The provider's rules: an assertion without its own signature, a
	// plain one when encrypted ones are required, a transient subject.
	fails := func(what string) {
		t.Helper()
		if loc := samlTrip(t, e.client(), p, "/api/v1/auth/sso/start"); loc.RawQuery != "sso=failed" {
			t.Fatalf("%s: %s", what, loc)
		}
	}
	p.Unsigned = true
	fails("unsigned assertion")
	p.Unsigned = false
	must(t, samlSetup(t, admin, p, map[string]any{"encrypted": true}), 200)
	p.Plain = true
	fails("plain assertion")
	p.Plain = false
	samlTrip(t, e.client(), p, "/api/v1/auth/sso/start")
	tr := samlPerson("t-1", "tim", "tim@clinic.org", "Tim")
	tr.Format = "urn:oasis:names:tc:SAML:2.0:nameid-format:transient"
	p.SignInAs(tr)
	fails("transient subject")

	// Started at the provider: refused until allowed, then signed in.
	p.SignInAs(samlPerson("pid-ada", "Ada", "ada@clinic.org", "Ada L"))
	i := e.client()
	acs, form = p.Unsolicited("")
	if loc := i.post(t, acs, form); loc.RawQuery != "sso=expired" {
		t.Fatalf("unsolicited while not allowed: %s", loc)
	}
	must(t, samlSetup(t, admin, p, map[string]any{"idpInitiated": true}), 200)
	acs, form = p.Unsolicited("")
	if loc := i.hop(t, i.post(t, acs, form).String()); loc.Path != "/" {
		t.Fatalf("unsolicited: %s", loc)
	}
	if must(t, ssoMe(t, i), 200).body["user"].(map[string]any)["username"] != "ada" {
		t.Fatal("not ada")
	}
	// An unsolicited answer still works once.
	if loc := i.post(t, acs, form); loc.Path == "/api/v1/auth/sso/saml/finish" {
		if loc = i.hop(t, loc.String()); loc.RawQuery != "sso=failed" {
			t.Fatalf("replayed: %s", loc)
		}
	}

	// Addresses the admins do not trust are not kept.
	must(t, samlSetup(t, admin, p, map[string]any{"trustEmail": false}), 200)
	p.SignInAs(samlPerson("pid-ben", "ben", "ben@clinic.org", "Ben"))
	bb := e.client()
	samlTrip(t, bb, p, "/api/v1/auth/sso/start")
	if bu := must(t, ssoMe(t, bb), 200).body["user"].(map[string]any); bu["username"] != "ben" || bu["email"] != "" {
		t.Fatalf("untrusted address kept: %v", bu)
	}
}

// TestSAMLAccounts: invitation only, linking an existing account with its
// password, and the SSO-only policy, as for OpenID Connect.
func TestSAMLAccounts(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	boss := e.user("boss", true, "")
	nurse := e.user("nurse", false, "")
	mail := &codeMail{}
	e.app.Users.SetMailer(mail, e.base)
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	p := samltest.New(t, e.base+saml.MetadataPath)
	must(t, samlSetup(t, admin, p, map[string]any{"accounts": "invite"}), 200)

	// A stranger is refused; an invitation of the address is accepted.
	p.SignInAs(samlPerson("pid-bo", "bo", "bo@clinic.org", "Bo"))
	if loc := samlTrip(t, e.client(), p, "/api/v1/auth/sso/start"); loc.RawQuery != "sso=no_account" {
		t.Fatal(loc)
	}
	in, err := e.app.Users.Inviter(ctx, users.User{ID: boss.ID, Username: "boss", IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Users.CreateInvite(ctx, in, users.NewInvite{Email: "bo@clinic.org", DisplayName: "Bo", Days: 7}); err != nil {
		t.Fatal(err)
	}
	if loc := samlTrip(t, e.client(), p, "/api/v1/auth/sso/start"); loc.Path != "/" || loc.RawQuery != "" {
		t.Fatal(loc)
	}

	// An account with the address is linked after its password, once.
	dee, err := e.app.Users.Create(ctx, audit.Actor{Name: "test"}, users.NewUser{Username: "dee", Email: "dee@clinic.org", Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	p.SignInAs(samlPerson("pid-dee", "d.smith", "dee@clinic.org", "Dee"))
	b := e.client()
	loc := samlTrip(t, b, p, "/api/v1/auth/sso/start")
	if loc.Path != "/signin/sso/link" || len(loc.Fragment) != 43 {
		t.Fatal(loc)
	}
	r := must(t, b.do("POST", "/api/v1/auth/sso/link", map[string]string{"ticket": loc.Fragment, "password": pw}), 200)
	if r.body["user"].(map[string]any)["id"].(float64) != float64(dee.ID) {
		t.Fatal(r.raw)
	}
	c := e.client()
	if loc := samlTrip(t, c, p, "/api/v1/auth/sso/start"); loc.Path != "/" {
		t.Fatal(loc)
	}

	// Organisation sign-in only: the nurse's password is refused while
	// the SAML provider is on; the admins keep theirs.
	setPolicy(t, admin, 0, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "ssoOnly": true})
	if r := must(t, e.client().signin("nurse", pw), 403); r.code() != "sso_required" {
		t.Fatal(r.raw)
	}
	must(t, e.client().signin("boss", pw), 200)
	_ = nurse
}

// TestSAMLLogout: single logout both ways, and a confirmation by a fresh
// sign-in at the provider.
func TestSAMLLogout(t *testing.T) {
	e := newEnv(t)
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	p := samltest.New(t, e.base+saml.MetadataPath)
	must(t, samlSetup(t, admin, p, map[string]any{"signoutProvider": true}), 200)
	p.SignInAs(samlPerson("pid-cy", "cy", "cy@clinic.org", "Cy"))

	// The provider's logout ends the browser session of its session
	// index; an unsigned request ends nothing.
	b := e.client()
	samlTrip(t, b, p, "/api/v1/auth/sso/start")
	idx := p.LastSessionIndex()
	slo := e.base + saml.SLOPath
	req, _ := http.NewRequest("POST", slo, strings.NewReader(p.LogoutRequest(slo, "pid-cy", idx, true).Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 422 {
		t.Fatalf("unsigned logout: %v %v", res, err)
	}
	must(t, ssoMe(t, b), 200)
	if back := e.client().post(t, slo, p.LogoutRequest(slo, "pid-cy", idx, false)); !strings.HasPrefix(back.String(), p.MetadataURL()[:len(p.MetadataURL())-len("/metadata")]+"/slo") ||
		back.Query().Get("SAMLResponse") == "" || back.Query().Get("Signature") == "" {
		t.Fatalf("logout answer: %s", back)
	}
	if r := b.do("GET", "/api/v1/auth/me", nil); r.status == 200 && r.body["signedIn"] == true {
		t.Fatal("still signed in after the provider's logout")
	}

	// Hearth's sign-out goes on to the provider's, whose answer comes
	// back to the single logout address and lands on the start.
	c := e.client()
	samlTrip(t, c, p, "/api/v1/auth/sso/start")
	must(t, ssoMe(t, c), 200) // the session's CSRF token, as the page reads it
	next, _ := must(t, c.do("POST", "/api/v1/auth/signout", nil), 200).body["next"].(string)
	if !strings.Contains(next, "SAMLRequest=") {
		t.Fatalf("sign-out: %q", next)
	}
	back, _ := url.Parse(p.LogoutAnswer(next))
	if loc := c.hop(t, back.String()); loc.Path != "/" {
		t.Fatalf("after the provider's sign-out: %s", loc)
	}
}
