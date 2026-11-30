package idptest

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// Keycloak's side: its login form, and its admin REST API on the realm
// "hearth" (scripts/idptest/setup.py made it).

// password is a made-up password that meets both providers' default
// rules (upper, lower, digit, symbol).
func password() string {
	b := make([]byte, 15)
	rand.Read(b)
	return "Aa1!" + base64.RawURLEncoding.EncodeToString(b)
}

// formAction is the action of Keycloak's login form (id kc-form-login).
var formAction = regexp.MustCompile(`(?s)<form[^>]*id="kc-form-login"[^>]*action="([^"]+)"|<form[^>]*action="([^"]+)"[^>]*id="kc-form-login"`)

// keycloakForm posts the username and password to the login form that
// page (at at) holds, and returns the answer (the redirect onward).
func (p *IdP) keycloakForm(c *http.Client, at *url.URL, page []byte, user, pw string) (*http.Response, error) {
	res, err := keycloakPost(c, at, page, user, pw)
	if err != nil {
		return nil, err
	}
	if res.StatusCode == http.StatusOK {
		// The form again, with its message: refused.
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		return nil, fmt.Errorf("%w: %s (%s)", ErrRefused, user, kcMessage(b))
	}
	return res, nil
}

// keycloakPost posts the username and password to the login form page
// holds and returns Keycloak's answer, whatever it is (a SAML answer is
// a page of its own).
func keycloakPost(c *http.Client, at *url.URL, page []byte, user, pw string) (*http.Response, error) {
	m := formAction.FindSubmatch(page)
	if m == nil {
		// No form: Keycloak shows an error page (a disabled person who
		// still had a session, a bad request).
		return nil, fmt.Errorf("%w: no login form at %s: %.300s", ErrRefused, at, page)
	}
	action := string(m[1])
	if action == "" {
		action = string(m[2])
	}
	to, err := at.Parse(html.UnescapeString(action))
	if err != nil {
		return nil, err
	}
	res, err := c.PostForm(to.String(), url.Values{"username": {user}, "password": {pw}, "credentialId": {""}})
	if err != nil {
		return nil, fmt.Errorf("idptest: posting Keycloak's login form: %w", err)
	}
	return res, nil
}

// kcMessage is the message Keycloak's login page shows, for the report.
var kcError = regexp.MustCompile(`(?s)id="input-error"[^>]*>\s*([^<]+)|kc-feedback-text">\s*([^<]+)|class="pf-v5-c-alert__title[^"]*"[^>]*>\s*([^<]+)`)

func kcMessage(page []byte) string {
	if m := kcError.FindSubmatch(page); m != nil {
		for _, g := range m[1:] {
			if s := strings.TrimSpace(string(g)); s != "" {
				return html.UnescapeString(s)
			}
		}
	}
	return "login page shown again"
}

// keycloakAdmin is the realm's admin API.
func (p *IdP) keycloakAdmin() string { return p.adminURL + "/admin/realms/hearth" }

// keycloakToken is an admin's access token (asked for each time: it
// lives a minute, and a test calls the admin API a few times at most).
func (p *IdP) keycloakToken(t testing.TB) string {
	t.Helper()
	user, pw, _ := strings.Cut(p.admin, ":")
	res, err := p.http.PostForm(p.adminURL+"/realms/master/protocol/openid-connect/token",
		url.Values{"grant_type": {"password"}, "client_id": {"admin-cli"}, "username": {user}, "password": {pw}})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := decode(res, &tok); err != nil || tok.AccessToken == "" {
		t.Fatalf("idptest: Keycloak admin token: %d %v", res.StatusCode, err)
	}
	return "Bearer " + tok.AccessToken
}

// keycloakUser is a person's id in the realm.
func (p *IdP) keycloakUser(t testing.TB, user string) string {
	t.Helper()
	var found []struct{ ID string }
	p.do(t, "GET", p.keycloakAdmin()+"/users?exact=true&username="+url.QueryEscape(user), p.keycloakToken(t), nil, &found)
	if len(found) != 1 {
		t.Fatalf("idptest: Keycloak has %d people named %s", len(found), user)
	}
	return found[0].ID
}

func (p *IdP) keycloakSetEnabled(t testing.TB, user string, on bool) {
	t.Helper()
	p.do(t, "PUT", p.keycloakAdmin()+"/users/"+p.keycloakUser(t, user), p.keycloakToken(t), map[string]any{"enabled": on}, nil)
}

// keycloakBackchannel sets the client's back-channel logout address, with
// the session id in the logout token.
func (p *IdP) keycloakBackchannel(t testing.TB, u string) {
	t.Helper()
	tok := p.keycloakToken(t)
	var clients []map[string]any
	p.do(t, "GET", p.keycloakAdmin()+"/clients?clientId="+url.QueryEscape(p.ClientID), tok, nil, &clients)
	if len(clients) != 1 {
		t.Fatalf("idptest: Keycloak has %d clients %s", len(clients), p.ClientID)
	}
	c := clients[0]
	attrs, _ := c["attributes"].(map[string]any)
	if attrs == nil {
		attrs = map[string]any{}
	}
	attrs["backchannel.logout.url"] = u
	attrs["backchannel.logout.session.required"] = "true"
	c["attributes"] = attrs
	// Keycloak 26 makes new clients front-channel, and then never sends
	// the back-channel logout.
	c["frontchannelLogout"] = false
	p.do(t, "PUT", p.keycloakAdmin()+"/clients/"+c["id"].(string), tok, c, nil)
}

// keycloakLogout ends each of the person's sessions one by one (the
// admin API's per-session delete, which sends the back-channel logout;
// the per-person "logout" call in Keycloak 26 ends them without one).
func (p *IdP) keycloakLogout(t testing.TB, user string) {
	t.Helper()
	tok := p.keycloakToken(t)
	var sessions []struct{ ID string }
	p.do(t, "GET", p.keycloakAdmin()+"/users/"+p.keycloakUser(t, user)+"/sessions", tok, nil, &sessions)
	for _, s := range sessions {
		p.do(t, "DELETE", p.keycloakAdmin()+"/sessions/"+s.ID, tok, nil, nil)
	}
}

// keycloakRedirect adds a redirect URI (and its origin's root as a
// post-logout address) to the client.
func (p *IdP) keycloakRedirect(t testing.TB, uri string) {
	t.Helper()
	tok := p.keycloakToken(t)
	var clients []map[string]any
	p.do(t, "GET", p.keycloakAdmin()+"/clients?clientId="+url.QueryEscape(p.ClientID), tok, nil, &clients)
	if len(clients) != 1 {
		t.Fatalf("idptest: Keycloak has %d clients %s", len(clients), p.ClientID)
	}
	c := clients[0]
	uris, _ := c["redirectUris"].([]any)
	c["redirectUris"] = append(uris, uri)
	p.do(t, "PUT", p.keycloakAdmin()+"/clients/"+c["id"].(string), tok, c, nil)
}
