package idptest

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestProvider walks the authorization code flow against the throwaway
// provider by hand, as Hearth's client will (PKCE S256, state, nonce,
// offline_access), and records how the provider answers for a person it
// disabled, enabled again and deleted. It documents the provider as much
// as it tests the helper: Hearth's account check rests on these answers.
func TestProvider(t *testing.T) {
	p := FromEnv(t)
	d := discover(t, p)
	callback := "http://localhost:" + envOr("E2E_PORT", "18930") + "/api/v1/auth/sso/callback"

	// The first sign-in: claims and a refresh token.
	tok := codeFlow(t, p, d, callback, "alice", "")
	claims := idClaims(t, tok.IDToken)
	if claims["sub"] == nil || claims["email"] != "alice@example.org" || claims["email_verified"] != true {
		t.Fatalf("alice's ID token: %v", claims)
	}
	switch p.Kind {
	case Keycloak:
		if g, _ := claims["groups"].([]any); len(g) != 2 {
			t.Fatalf("groups claim: %v", claims["groups"])
		}
	case Zitadel:
		roles, _ := claims["urn:zitadel:iam:org:project:roles"].(map[string]any)
		if roles["staff"] == nil || roles["ward-4"] == nil {
			t.Fatalf("roles claim: %v", claims["urn:zitadel:iam:org:project:roles"])
		}
	}
	if tok.RefreshToken == "" {
		t.Fatal("no refresh token for offline_access")
	}
	refresh := tok.RefreshToken
	refresh = mustRefresh(t, p, d, refresh)

	// carol's address is not verified, and the token says so.
	if c := idClaims(t, codeFlow(t, p, d, callback, "carol", "").IDToken); c["email_verified"] == true {
		t.Fatalf("carol's address counted as verified: %v", c)
	}

	// A second sign-in that must ask again (Hearth's confirmation).
	again := idClaims(t, codeFlow(t, p, d, callback, "alice", "login").IDToken)
	if again["auth_time"] == nil {
		t.Logf("no auth_time in a prompt=login token: %v", again)
	}

	// Disabled at the provider.
	p.Disable(t, "alice")
	status, code := tryRefresh(t, p, d, refresh)
	t.Logf("%s, disabled: refresh answers %d %q", p.Kind, status, code)
	if status == http.StatusOK {
		t.Fatal("a disabled person's refresh token still works")
	}
	_, err := p.TryLogin(authorize(t, p, d, callback, ""), "alice", p.Password("alice"))
	t.Logf("%s, disabled: sign-in refused: %v (%v)", p.Kind, errors.Is(err, ErrRefused), err)
	if err == nil {
		t.Fatal("a disabled person signed in")
	}
	p.Enable(t, "alice")
	status, code = tryRefresh(t, p, d, refresh)
	t.Logf("%s, enabled again: the old refresh token answers %d %q", p.Kind, status, code)
	refresh = codeFlow(t, p, d, callback, "alice", "").RefreshToken
	refresh = mustRefresh(t, p, d, refresh)

	// Revoked offline tokens (Keycloak) without disabling.
	if p.Kind == Keycloak {
		p.RevokeOfflineTokens(t, "alice")
		status, code = tryRefresh(t, p, d, refresh)
		t.Logf("%s, offline tokens revoked: refresh answers %d %q", p.Kind, status, code)
	}

	// Back-channel logout to a listener on the host.
	backchannel(t, p, d, callback)

	// Deleted at the provider.
	p.CreateUser(t, "dave", "dave@example.org", true, []string{"staff"})
	dave := codeFlow(t, p, d, callback, "dave", "").RefreshToken
	p.Delete(t, "dave")
	status, code = tryRefresh(t, p, d, dave)
	t.Logf("%s, deleted: refresh answers %d %q", p.Kind, status, code)
	if status == http.StatusOK {
		t.Fatal("a deleted person's refresh token still works")
	}
}

// backchannel registers a listener on the host as the client's
// back-channel logout address, ends alice's sessions at the provider and
// reports whether a logout token arrived.
func backchannel(t *testing.T, p *IdP, d discovery, callback string) {
	ln, err := net.Listen("tcp", ":0") // both families: host.docker.internal may be IPv6
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan url.Values, 4)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		got <- r.PostForm
	})}
	go srv.Serve(ln)
	defer srv.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	t.Run("backchannel", func(t *testing.T) { backchannelRun(t, p, d, callback, port, got) })
}

func backchannelRun(t *testing.T, p *IdP, d discovery, callback string, port int, got chan url.Values) {
	p.SetBackchannelLogout(t, "http://host.docker.internal:"+strconv.Itoa(port)+"/bc")
	// A sign-in with offline_access, as Hearth's (for its account check),
	// then one without: whether each leaves an online session at the
	// provider whose ending is sent.
	for _, sc := range []string{"openid profile email offline_access", "openid profile email"} {
		scope = sc
		codeFlow(t, p, d, callback, "alice", "")
		p.LogoutUser(t, "alice")
		select {
		case f := <-got:
			c := idClaims(t, f.Get("logout_token"))
			t.Logf("%s, scope %q: back-channel logout token: sub=%v sid=%v events=%v", p.Kind, sc, c["sub"] != nil, c["sid"] != nil, c["events"])
		case <-time.After(10 * time.Second):
			t.Logf("%s, scope %q: no back-channel logout within 10 s", p.Kind, sc)
		}
	}
	scope = "openid profile email offline_access"
}

type discovery struct {
	Authorization string `json:"authorization_endpoint"`
	Token         string `json:"token_endpoint"`
}

func discover(t *testing.T, p *IdP) discovery {
	res, err := http.Get(p.Issuer + "/.well-known/openid-configuration")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var d discovery
	if err := decode(res, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// scope is what authorize asks for (the back-channel test asks for an
// online session alone).
var scope = "openid profile email offline_access"

// flow is one authorization request's secrets.
type flow struct{ state, nonce, verifier string }

var lastFlow flow

func random() string {
	b := make([]byte, 24)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// authorize is an authorization address with fresh state, nonce and PKCE
// (kept in lastFlow for the exchange); prompt "" for none.
func authorize(t *testing.T, p *IdP, d discovery, callback, prompt string) string {
	lastFlow = flow{state: random(), nonce: random(), verifier: random() + random()}
	sum := sha256.Sum256([]byte(lastFlow.verifier))
	q := url.Values{"response_type": {"code"}, "client_id": {p.ClientID}, "redirect_uri": {callback},
		"scope": {scope}, "state": {lastFlow.state}, "nonce": {lastFlow.nonce},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
	if prompt != "" {
		q.Set("prompt", prompt)
		q.Set("max_age", "0")
	}
	return d.Authorization + "?" + q.Encode()
}

type tokens struct {
	IDToken      string `json:"id_token"`
	RefreshToken string `json:"refresh_token"`
	Error        string `json:"error"`
	Description  string `json:"error_description"`
}

// codeFlow signs user in and exchanges the code, checking state.
func codeFlow(t *testing.T, p *IdP, d discovery, callback, user, prompt string) tokens {
	t.Helper()
	cb := p.Login(t, authorize(t, p, d, callback, prompt), user, p.Password(user))
	if cb.Query().Get("state") != lastFlow.state || cb.Query().Get("code") == "" {
		t.Fatalf("callback: %s", cb)
	}
	status, tok := tokenCall(t, p, d, url.Values{"grant_type": {"authorization_code"}, "code": {cb.Query().Get("code")},
		"redirect_uri": {callback}, "code_verifier": {lastFlow.verifier}})
	if status != http.StatusOK {
		t.Fatalf("code exchange: %d %s", status, tok.Error)
	}
	if c := idClaims(t, tok.IDToken); c["nonce"] != lastFlow.nonce {
		t.Fatalf("nonce: %v", c["nonce"])
	}
	return tok
}

func tokenCall(t *testing.T, p *IdP, d discovery, form url.Values) (int, tokens) {
	t.Helper()
	req, _ := http.NewRequest("POST", d.Token, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(url.QueryEscape(p.ClientID), url.QueryEscape(p.ClientSecret))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	var tok tokens
	_ = json.Unmarshal(b, &tok)
	return res.StatusCode, tok
}

func tryRefresh(t *testing.T, p *IdP, d discovery, refresh string) (int, string) {
	status, tok := tokenCall(t, p, d, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}})
	if tok.Description != "" {
		return status, tok.Error + ": " + tok.Description
	}
	return status, tok.Error
}

// mustRefresh refreshes and returns the refresh token to use next (a
// provider may rotate it).
func mustRefresh(t *testing.T, p *IdP, d discovery, refresh string) string {
	status, tok := tokenCall(t, p, d, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}})
	if status != http.StatusOK {
		t.Fatalf("refresh: %d %s", status, tok.Error)
	}
	if tok.RefreshToken != "" {
		return tok.RefreshToken
	}
	return refresh
}

// idClaims reads a JWT's claims without checking its signature: this
// test documents the provider; Hearth's own client checks signatures.
func idClaims(t *testing.T, jwt string) map[string]any {
	t.Helper()
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("not a JWT: %.40q", jwt)
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var c map[string]any
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
