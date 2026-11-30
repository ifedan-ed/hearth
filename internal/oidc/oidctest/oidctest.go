// Package oidctest is a small OpenID Connect provider for tests: enough
// of one (discovery, an authorization endpoint that signs in whoever the
// test says, the token endpoint with codes and refresh tokens, UserInfo,
// keys, back-channel logout tokens) to drive Hearth's sign-in through an
// organisation's provider in Go tests without a container. The real
// providers (Keycloak, Zitadel) are tested with internal/testenv/idptest;
// this one lets a test bend the rules (a wrong nonce, an expired token, a
// disabled person) that a real provider will not on request.
package oidctest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Person is somebody the provider knows.
type Person struct {
	Sub           string
	Username      string
	Email         string
	EmailVerified bool
	Name          string
	Groups        []string
	// MFA: their sign-in asks a second step (amr carries mfa).
	MFA bool
	// Disabled: refresh tokens are refused, as a real provider's are
	// once someone is disabled or deleted.
	Disabled bool
	// Extra claims for their ID token, set last (a nil value takes a
	// claim out): another provider's shapes, as Microsoft Entra's.
	Extra jwt.MapClaims
	// RefusalCodes go with a refused refresh as error_codes, as Entra
	// sends its AADSTS numbers.
	RefusalCodes []int
}

// Provider is the fake provider, served by httptest.
type Provider struct {
	t      testing.TB
	srv    *httptest.Server
	key    *rsa.PrivateKey
	kid    string
	Client string
	Secret string

	mu      sync.Mutex
	people  map[string]*Person
	next    string // who signs in at the next authorization
	codes   map[string]grant
	refresh map[string]string // refresh token -> sub
	// Tamper changes the next ID token's claims before it is signed.
	Tamper func(claims jwt.MapClaims)
	// Refreshes counts refresh grants asked.
	Refreshes int
	// Down: the token endpoint answers 503 (a provider that is down).
	Down bool
}

type grant struct {
	sub, nonce, challenge, redirect string
	fresh                           bool
}

// New starts a provider whose client is "hearth" with a secret.
func New(t testing.TB) *Provider {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &Provider{t: t, key: k, kid: "k1", Client: "hearth", Secret: "s3cret", people: map[string]*Person{}, codes: map[string]grant{}, refresh: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("/authorize", p.authorize)
	mux.HandleFunc("/token", p.token)
	mux.HandleFunc("/userinfo", p.userinfo)
	mux.HandleFunc("/keys", p.keys)
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)
	return p
}

// Issuer is the provider's issuer (http on 127.0.0.1, which Hearth
// accepts for loopback only).
func (p *Provider) Issuer() string { return p.srv.URL }

// Add makes a person known.
func (p *Provider) Add(x Person) *Person {
	p.mu.Lock()
	defer p.mu.Unlock()
	if x.Sub == "" {
		x.Sub = "sub-" + x.Username
	}
	p.people[x.Sub] = &x
	return p.people[x.Sub]
}

// SignInAs says who the next authorization signs in.
func (p *Provider) SignInAs(sub string) {
	p.mu.Lock()
	p.next = sub
	p.mu.Unlock()
}

// Set changes a person under the lock.
func (p *Provider) Set(sub string, f func(*Person)) {
	p.mu.Lock()
	f(p.people[sub])
	p.mu.Unlock()
}

func (p *Provider) discovery(w http.ResponseWriter, _ *http.Request) {
	b := p.srv.URL
	writeJSON(w, map[string]any{"issuer": b, "authorization_endpoint": b + "/authorize", "token_endpoint": b + "/token",
		"userinfo_endpoint": b + "/userinfo", "jwks_uri": b + "/keys", "end_session_endpoint": b + "/logout",
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic"}, "code_challenge_methods_supported": []string{"S256"},
		"backchannel_logout_supported": true})
}

// authorize signs in the person SignInAs named and sends the browser
// back with a code, as a provider does after its own sign-in page.
func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p.mu.Lock()
	sub := p.next
	_, known := p.people[sub]
	p.mu.Unlock()
	back, _ := url.Parse(q.Get("redirect_uri"))
	out := back.Query()
	out.Set("state", q.Get("state"))
	if q.Get("client_id") != p.Client || q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" {
		out.Set("error", "invalid_request")
	} else if !known {
		out.Set("error", "access_denied")
	} else {
		code := random()
		p.mu.Lock()
		p.codes[code] = grant{sub: sub, nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri"), fresh: q.Get("max_age") == "0"}
		p.mu.Unlock()
		out.Set("code", code)
	}
	back.RawQuery = out.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound)
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	id, secret, ok := r.BasicAuth()
	id, _ = url.QueryUnescape(id)
	secret, _ = url.QueryUnescape(secret)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Down {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	if !ok || id != p.Client || secret != p.Secret {
		w.WriteHeader(http.StatusUnauthorized)
		writeJSON(w, map[string]string{"error": "invalid_client"})
		return
	}
	switch r.Form.Get("grant_type") {
	case "authorization_code":
		g, ok := p.codes[r.Form.Get("code")]
		delete(p.codes, r.Form.Get("code"))
		sum := sha256b64(r.Form.Get("code_verifier"))
		if !ok || sum != g.challenge || r.Form.Get("redirect_uri") != g.redirect {
			w.WriteHeader(http.StatusBadRequest)
			writeJSON(w, map[string]string{"error": "invalid_grant"})
			return
		}
		rt := random()
		p.refresh[rt] = g.sub
		writeJSON(w, map[string]any{"access_token": "at-" + g.sub, "token_type": "Bearer", "expires_in": 300, "refresh_token": rt,
			"id_token": p.idToken(p.people[g.sub], g.nonce, g.fresh)})
	case "refresh_token":
		p.Refreshes++
		sub, ok := p.refresh[r.Form.Get("refresh_token")]
		if !ok || p.people[sub] == nil || p.people[sub].Disabled {
			w.WriteHeader(http.StatusBadRequest)
			refusal := map[string]any{"error": "invalid_grant"}
			if x := p.people[sub]; x != nil && len(x.RefusalCodes) > 0 {
				refusal["error_codes"] = x.RefusalCodes
			}
			writeJSON(w, refusal)
			return
		}
		// Rotation, as Zitadel does: the old one stops working.
		delete(p.refresh, r.Form.Get("refresh_token"))
		rt := random()
		p.refresh[rt] = sub
		writeJSON(w, map[string]any{"access_token": "at-" + sub, "token_type": "Bearer", "expires_in": 300, "refresh_token": rt})
	default:
		w.WriteHeader(http.StatusBadRequest)
		writeJSON(w, map[string]string{"error": "unsupported_grant_type"})
	}
}

// idToken signs an ID token for a person (the caller holds the lock).
func (p *Provider) idToken(x *Person, nonce string, fresh bool) string {
	now := time.Now()
	c := jwt.MapClaims{"iss": p.srv.URL, "aud": p.Client, "sub": x.Sub, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"nonce": nonce, "auth_time": now.Unix(), "sid": "sid-" + x.Sub, "preferred_username": x.Username, "email": x.Email,
		"email_verified": x.EmailVerified, "name": x.Name, "groups": x.Groups}
	if x.MFA {
		c["amr"] = []string{"pwd", "mfa"}
	}
	if !fresh {
		c["auth_time"] = now.Add(-time.Hour).Unix()
	}
	for k, v := range x.Extra {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	if p.Tamper != nil {
		p.Tamper(c)
		p.Tamper = nil
	}
	return p.Sign(c)
}

// Sign signs claims with the provider's key.
func (p *Provider) Sign(c jwt.MapClaims) string {
	t := jwt.NewWithClaims(jwt.SigningMethodRS256, c)
	t.Header["kid"] = p.kid
	s, err := t.SignedString(p.key)
	if err != nil {
		p.t.Fatal(err)
	}
	return s
}

// LogoutToken is a back-channel logout token for a person's session.
func (p *Provider) LogoutToken(sub string) string {
	return p.Sign(jwt.MapClaims{"iss": p.srv.URL, "aud": p.Client, "sub": sub, "sid": "sid-" + sub, "iat": time.Now().Unix(), "jti": random(),
		"events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}}})
}

func (p *Provider) userinfo(w http.ResponseWriter, r *http.Request) {
	sub := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer at-")
	p.mu.Lock()
	x := p.people[sub]
	p.mu.Unlock()
	if x == nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	writeJSON(w, map[string]any{"sub": x.Sub, "email": x.Email})
}

func (p *Provider) keys(w http.ResponseWriter, _ *http.Request) {
	pub := p.key.PublicKey
	writeJSON(w, map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": p.kid, "use": "sig", "alg": "RS256",
		"n": base64.RawURLEncoding.EncodeToString(pub.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes())}}})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func random() string {
	b := make([]byte, 24)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// sha256b64 is PKCE's S256 of a verifier.
func sha256b64(v string) string {
	h := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(h[:])
}
