// Package idptest drives a throwaway OpenID Connect provider (Keycloak or
// Zitadel, started by scripts/idp-server.sh) from Go tests, for Hearth's
// sign-in through an organisation's provider (docs/plans/organisations.md,
// O10a). Hearth is the provider's client only; these tests need the real
// thing on the other side, never a stand-in, because what matters is how a
// real provider answers: its tokens and claims, its refusals for a person
// it disabled or deleted, its back-channel logout.
//
// The helper plays two parts:
//
//   - the person's browser (Login): it follows Hearth's authorization
//     address to the provider, signs in as a login page would, and hands
//     back the redirect to Hearth's callback without following it, so the
//     test sends it to Hearth itself;
//   - the provider's admin (Disable, Enable, Delete, CreateUser, logout):
//     through its admin API, with the credentials the script printed.
//
// IDP_TEST_ISSUER and the other IDP_TEST_* settings come from
// `eval "$(scripts/idp-server.sh keycloak)"`; a test without them is
// skipped with a message, never run against anything else.
package idptest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// Kinds of provider.
const (
	Keycloak = "keycloak"
	Zitadel  = "zitadel"
)

// IdP is one running throwaway provider.
type IdP struct {
	Kind         string
	Issuer       string
	ClientID     string
	ClientSecret string
	// adminURL is the admin API's base; admin its credential (Keycloak
	// "user:password", Zitadel an instance owner's token); login the
	// Zitadel login client's token (the Session API).
	adminURL, admin, login string

	mu        sync.Mutex
	passwords map[string]string
	http      *http.Client
}

// FromEnv is the provider the IDP_TEST_* settings describe, or a skip.
func FromEnv(t testing.TB) *IdP {
	t.Helper()
	p := &IdP{Kind: os.Getenv("IDP_TEST_KIND"), Issuer: strings.TrimRight(os.Getenv("IDP_TEST_ISSUER"), "/"),
		ClientID: os.Getenv("IDP_TEST_CLIENT_ID"), ClientSecret: os.Getenv("IDP_TEST_CLIENT_SECRET"),
		adminURL: strings.TrimRight(os.Getenv("IDP_TEST_ADMIN_URL"), "/"), admin: os.Getenv("IDP_TEST_ADMIN"),
		login: os.Getenv("IDP_TEST_LOGIN_TOKEN"), passwords: map[string]string{},
		http: &http.Client{Timeout: 30 * time.Second}}
	if p.Issuer == "" {
		t.Skip("no throwaway identity provider: eval \"$(scripts/idp-server.sh keycloak)\" (or zitadel) first")
	}
	if p.Kind != Keycloak && p.Kind != Zitadel {
		t.Fatalf("IDP_TEST_KIND %q is neither keycloak nor zitadel", p.Kind)
	}
	for _, f := range strings.Fields(os.Getenv("IDP_TEST_USERS")) {
		name, pw, _ := strings.Cut(f, ":")
		p.passwords[name] = pw
	}
	return p
}

// Password is a person's password at the provider ("" for nobody known).
func (p *IdP) Password(user string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.passwords[user]
}

// Email is a person's address: every person made here is
// <name>@example.org.
func (p *IdP) Email(user string) string { return user + "@example.org" }

// Login signs user in at the provider as their browser would, starting at
// authorizeURL (Hearth's redirect to the provider), and returns the
// provider's redirect back to the client (its callback, with code and
// state, or error) without following it. Each call is a new browser (its
// own cookies), so a second call signs in afresh; prompt=login and
// max_age=0 in the address are therefore always met. A refused sign-in
// fails the test; TryLogin returns it instead.
func (p *IdP) Login(t testing.TB, authorizeURL, user, password string) *url.URL {
	t.Helper()
	u, err := p.TryLogin(authorizeURL, user, password)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// ErrRefused: the provider would not sign the person in (a wrong
// password, a person disabled or deleted there).
var ErrRefused = errors.New("idptest: the provider refused the sign-in")

// TryLogin is Login returning a refused sign-in as an error wrapping
// ErrRefused (and any other trouble as an error of its own).
func (p *IdP) TryLogin(authorizeURL, user, password string) (*url.URL, error) {
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	iss, err := url.Parse(p.Issuer)
	if err != nil {
		return nil, err
	}
	next, err := url.Parse(authorizeURL)
	if err != nil {
		return nil, err
	}
	var res *http.Response
	for range 20 {
		if res == nil {
			if res, err = c.Get(next.String()); err != nil {
				return nil, fmt.Errorf("idptest: GET %s: %w", next, err)
			}
		}
		body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		switch {
		case res.StatusCode >= 300 && res.StatusCode < 400:
			loc, err := res.Request.URL.Parse(res.Header.Get("Location"))
			if err != nil {
				return nil, fmt.Errorf("idptest: bad redirect %q", res.Header.Get("Location"))
			}
			if loc.Host != iss.Host {
				return loc, nil // back to the client
			}
			if id := loc.Query().Get("authRequest"); p.Kind == Zitadel && id != "" {
				// Zitadel's login UI (v2) is not running: sign in as it
				// would, through the Session API.
				return p.zitadelLogin(id, user, password)
			}
			next, res = loc, nil
		case res.StatusCode == http.StatusOK && p.Kind == Keycloak:
			if res, err = p.keycloakForm(c, res.Request.URL, body, user, password); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("idptest: %s answered %d: %.300s", res.Request.URL, res.StatusCode, body)
		}
	}
	return nil, errors.New("idptest: too many redirects")
}

// do sends a JSON request to the admin API and decodes the answer into
// out (nil: ignored). auth is the Authorization header's value.
func (p *IdP) do(t testing.TB, method, u, auth string, in, out any) {
	t.Helper()
	if err := p.try(method, u, auth, in, out); err != nil {
		t.Fatal(err)
	}
}

// try is do returning its error instead.
func (p *IdP) try(method, u, auth string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, u, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", auth)
	res, err := p.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode >= 300 {
		return fmt.Errorf("idptest: %s %s: %d: %.400s", method, u, res.StatusCode, b)
	}
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}

// Disable deactivates a person at the provider: they can no longer sign
// in, and (what Hearth's check relies on) their refresh tokens stop
// working.
func (p *IdP) Disable(t testing.TB, user string) {
	t.Helper()
	if p.Kind == Keycloak {
		p.keycloakSetEnabled(t, user, false)
	} else {
		p.do(t, "POST", p.adminURL+"/v2/users/"+p.zitadelUser(t, user)+"/deactivate", p.bearer(), map[string]any{}, nil)
	}
}

// Enable is Disable undone.
func (p *IdP) Enable(t testing.TB, user string) {
	t.Helper()
	if p.Kind == Keycloak {
		p.keycloakSetEnabled(t, user, true)
	} else {
		p.do(t, "POST", p.adminURL+"/v2/users/"+p.zitadelUser(t, user)+"/reactivate", p.bearer(), map[string]any{}, nil)
	}
}

// Delete removes a person at the provider.
func (p *IdP) Delete(t testing.TB, user string) {
	t.Helper()
	if p.Kind == Keycloak {
		p.do(t, "DELETE", p.keycloakAdmin()+"/users/"+p.keycloakUser(t, user), p.keycloakToken(t), nil, nil)
	} else {
		p.do(t, "DELETE", p.adminURL+"/v2/users/"+p.zitadelUser(t, user), p.bearer(), nil, nil)
	}
	p.mu.Lock()
	delete(p.passwords, user)
	p.mu.Unlock()
}

// CreateUser makes a person (name, address, whether the address counts as
// verified, groups or roles among staff and ward-4) and returns their
// password. Tests give each person a name of their own, since the
// provider keeps everyone until it is thrown away.
func (p *IdP) CreateUser(t testing.TB, name, email string, verified bool, groups []string) string {
	t.Helper()
	pw := password()
	if p.Kind == Keycloak {
		paths := []string{}
		for _, g := range groups {
			paths = append(paths, "/"+g)
		}
		p.do(t, "POST", p.keycloakAdmin()+"/users", p.keycloakToken(t), map[string]any{
			"username": name, "email": email, "emailVerified": verified, "enabled": true,
			"firstName": name, "lastName": "Example", "requiredActions": []string{},
			"credentials": []map[string]any{{"type": "password", "value": pw, "temporary": false}}, "groups": paths}, nil)
	} else {
		var made struct{ UserID string }
		p.do(t, "POST", p.adminURL+"/v2/users/human", p.bearer(), map[string]any{
			"username": name, "profile": map[string]any{"givenName": name, "familyName": "Example"},
			"email":    map[string]any{"email": email, "isVerified": verified},
			"password": map[string]any{"password": pw, "changeRequired": false}}, &made)
		if len(groups) > 0 {
			p.do(t, "POST", p.adminURL+"/management/v1/users/"+made.UserID+"/grants", p.bearer(),
				map[string]any{"projectId": p.zitadelProject(t), "roleKeys": groups}, nil)
		}
	}
	p.mu.Lock()
	p.passwords[name] = pw
	p.mu.Unlock()
	return pw
}

// SetBackchannelLogout registers u as the client's back-channel logout
// address (the provider posts a logout token there when a person's
// session ends). The provider runs in a container: a server on the host
// is http://host.docker.internal:<port>/... from there.
func (p *IdP) SetBackchannelLogout(t testing.TB, u string) {
	t.Helper()
	if p.Kind == Keycloak {
		p.keycloakBackchannel(t, u)
	} else {
		p.zitadelBackchannel(t, u)
	}
}

// LogoutUser ends every session the person has at the provider, which
// then sends its back-channel logout to the client.
func (p *IdP) LogoutUser(t testing.TB, user string) {
	t.Helper()
	if p.Kind == Keycloak {
		p.keycloakLogout(t, user)
	} else {
		p.zitadelLogout(t, user)
	}
}

// RevokeOfflineTokens takes back the client's long-lived refresh tokens
// for a person without disabling them (Keycloak: the consent and its
// offline sessions; Zitadel: the person's refresh tokens).
func (p *IdP) RevokeOfflineTokens(t testing.TB, user string) {
	t.Helper()
	if p.Kind == Keycloak {
		p.do(t, "DELETE", p.keycloakAdmin()+"/users/"+p.keycloakUser(t, user)+"/consents/"+p.ClientID, p.keycloakToken(t), nil, nil)
	} else {
		p.zitadelRevokeRefresh(t, user)
	}
}

// AllowRedirect adds a redirect URI to the client: a Go test's Hearth
// listens on a port of its own (httptest), which the provider must
// accept as the callback.
func (p *IdP) AllowRedirect(t testing.TB, uri string) {
	t.Helper()
	if p.Kind == Keycloak {
		p.keycloakRedirect(t, uri)
	} else {
		p.zitadelRedirect(t, uri)
	}
}
