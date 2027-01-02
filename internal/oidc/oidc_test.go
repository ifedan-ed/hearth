package oidc_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/oidc"
	"hearth/internal/oidc/oidctest"
)

// client is Hearth's client of the fake provider.
func client(t *testing.T, p *oidctest.Provider) *oidc.Client {
	t.Helper()
	c, err := oidc.New(oidc.Config{Issuer: p.Issuer(), ClientID: p.Client, ClientSecret: p.Secret, RedirectURI: "http://localhost:1/cb",
		Scopes: []string{"profile", "email", "offline_access", "openid"}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// signIn runs the authorization request as a browser would and returns
// the code that comes back, for the start.
func signIn(t *testing.T, c *oidc.Client, st oidc.Start, o oidc.AuthOptions) (string, url.Values) {
	t.Helper()
	to, err := c.AuthURL(context.Background(), st, o)
	if err != nil {
		t.Fatal(err)
	}
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := hc.Get(to)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	back, _ := url.Parse(res.Header.Get("Location"))
	return back.Query().Get("code"), back.Query()
}

func TestCodeFlow(t *testing.T) {
	p := oidctest.New(t)
	p.Add(oidctest.Person{Username: "ada", Email: "ada@org.example", EmailVerified: true, Groups: []string{"ward-4"}, MFA: true})
	p.SignInAs("sub-ada")
	c := client(t, p)
	st := oidc.NewStart()
	to, _ := c.AuthURL(context.Background(), st, oidc.AuthOptions{})
	q, _ := url.Parse(to)
	// PKCE S256, state and nonce on every request; openid first and once.
	if v := q.Query(); v.Get("code_challenge") != oidc.Challenge(st.Verifier) || v.Get("code_challenge_method") != "S256" ||
		v.Get("state") != st.State || v.Get("nonce") != st.Nonce || v.Get("scope") != "openid profile email offline_access" || v.Get("prompt") != "" {
		t.Fatalf("authorization request: %v", v)
	}
	code, _ := signIn(t, c, st, oidc.AuthOptions{})
	tok, id, err := c.Exchange(context.Background(), code, st)
	if err != nil {
		t.Fatal(err)
	}
	if id.Subject != "sub-ada" || id.Claims.String("email") != "ada@org.example" || !id.Claims.Bool("email_verified") ||
		strings.Join(id.Claims.Values("groups"), ",") != "ward-4" || id.SID != "sid-sub-ada" || len(id.AMR) != 2 || tok.RefreshToken == "" {
		t.Fatalf("id token %+v, tokens %+v", id, tok)
	}
	// A code works once.
	if _, _, err := c.Exchange(context.Background(), code, st); !errors.Is(err, oidc.ErrInvalidGrant) {
		t.Fatalf("second use: %v", err)
	}
	// UserInfo for the same person merges; for another it is refused.
	if ui, err := c.UserInfo(context.Background(), tok.AccessToken, "sub-ada"); err != nil || ui.String("email") != "ada@org.example" {
		t.Fatalf("userinfo %v %v", ui, err)
	}
	if _, err := c.UserInfo(context.Background(), tok.AccessToken, "sub-eve"); err == nil {
		t.Fatal("userinfo of somebody else accepted")
	}
	// Refresh rotates; a disabled person's refresh is refused as
	// invalid_grant, which the checks read as "gone".
	t2, err := c.Refresh(context.Background(), tok.RefreshToken)
	if err != nil || t2.RefreshToken == "" || t2.RefreshToken == tok.RefreshToken {
		t.Fatalf("refresh %+v %v", t2, err)
	}
	p.Set("sub-ada", func(x *oidctest.Person) { x.Disabled = true })
	if _, err := c.Refresh(context.Background(), t2.RefreshToken); !errors.Is(err, oidc.ErrInvalidGrant) {
		t.Fatalf("disabled refresh: %v", err)
	}
	// A provider that is down is silence, not a refusal.
	p.Down = true
	if _, err := c.Refresh(context.Background(), "x"); !errors.Is(err, oidc.ErrUnavailable) {
		t.Fatalf("down: %v", err)
	}
}

// TestIDTokenChecks: every ID token Hearth must refuse is refused.
func TestIDTokenChecks(t *testing.T) {
	p := oidctest.New(t)
	p.Add(oidctest.Person{Username: "ada", Email: "ada@org.example"})
	p.SignInAs("sub-ada")
	c := client(t, p)
	cases := map[string]func(jwt.MapClaims){
		"wrong nonce":      func(m jwt.MapClaims) { m["nonce"] = "other" },
		"no nonce":         func(m jwt.MapClaims) { delete(m, "nonce") },
		"other audience":   func(m jwt.MapClaims) { m["aud"] = "someone-else" },
		"two audiences":    func(m jwt.MapClaims) { m["aud"] = []string{"hearth", "other"} },
		"other issuer":     func(m jwt.MapClaims) { m["iss"] = "https://evil.example" },
		"expired":          func(m jwt.MapClaims) { m["exp"] = time.Now().Add(-time.Hour).Unix() },
		"no expiry":        func(m jwt.MapClaims) { delete(m, "exp") },
		"issued in future": func(m jwt.MapClaims) { m["iat"] = time.Now().Add(time.Hour).Unix() },
		"nobody":           func(m jwt.MapClaims) { m["sub"] = "" },
	}
	for name, tamper := range cases {
		t.Run(name, func(t *testing.T) {
			p.Tamper = tamper
			st := oidc.NewStart()
			code, _ := signIn(t, c, st, oidc.AuthOptions{})
			if _, _, err := c.Exchange(context.Background(), code, st); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	// Two audiences with azp naming Hearth is fine.
	p.Tamper = func(m jwt.MapClaims) { m["aud"] = []string{"hearth", "other"}; m["azp"] = "hearth" }
	st := oidc.NewStart()
	code, _ := signIn(t, c, st, oidc.AuthOptions{})
	if _, _, err := c.Exchange(context.Background(), code, st); err != nil {
		t.Fatal(err)
	}
}

// TestUnsignedRefused: a token with alg none, or signed with the client
// secret (HS256), or by an unknown key, is never trusted.
func TestUnsignedRefused(t *testing.T) {
	p := oidctest.New(t)
	c := client(t, p)
	claims := jwt.MapClaims{"iss": p.Issuer(), "aud": p.Client, "sub": "x", "iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(), "nonce": "n"}
	none, _ := jwt.NewWithClaims(jwt.SigningMethodNone, claims).SignedString(jwt.UnsafeAllowNoneSignatureType)
	hs := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	hs.Header["kid"] = "k1"
	hsSigned, _ := hs.SignedString([]byte(p.Secret))
	for name, raw := range map[string]string{"none": none, "hs256": hsSigned} {
		if _, err := c.VerifyIDToken(context.Background(), raw, "n"); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	// The provider's own signature is accepted, a kid it never published
	// is not.
	if _, err := c.VerifyIDToken(context.Background(), p.Sign(claims), "n"); err != nil {
		t.Fatal(err)
	}
	other := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	other.Header["kid"] = "k9"
	if _, err := c.VerifyIDToken(context.Background(), mustSign(t, other), "n"); err == nil {
		t.Fatal("unknown key accepted")
	}
}

func mustSign(t *testing.T, tok *jwt.Token) string {
	t.Helper()
	// Any RSA key: not the provider's.
	k, err := rsaKey()
	if err != nil {
		t.Fatal(err)
	}
	s, err := tok.SignedString(k)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLogoutToken(t *testing.T) {
	p := oidctest.New(t)
	c := client(t, p)
	l, err := c.VerifyLogoutToken(context.Background(), p.LogoutToken("sub-ada"))
	if err != nil || l.Subject != "sub-ada" || l.SID != "sid-sub-ada" {
		t.Fatalf("%+v %v", l, err)
	}
	// An ID token is not a logout token.
	idt := p.Sign(jwt.MapClaims{"iss": p.Issuer(), "aud": p.Client, "sub": "x", "iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(), "nonce": "n"})
	if _, err := c.VerifyLogoutToken(context.Background(), idt); err == nil {
		t.Fatal("an ID token passed as a logout token")
	}
	// The provider's session alone is enough (Back-Channel Logout 1.0, 2.4);
	// neither is not.
	token := func(more jwt.MapClaims) string {
		m := jwt.MapClaims{"iss": p.Issuer(), "aud": p.Client, "iat": time.Now().Unix(), "events": map[string]any{oidc.LogoutEvent: map[string]any{}}}
		for k, v := range more {
			m[k] = v
		}
		return p.Sign(m)
	}
	if l, err := c.VerifyLogoutToken(context.Background(), token(jwt.MapClaims{"sid": "s1"})); err != nil || l.SID != "s1" || l.Subject != "" {
		t.Fatalf("a session alone: %+v %v", l, err)
	}
	if _, err := c.VerifyLogoutToken(context.Background(), token(nil)); err == nil {
		t.Fatal("a logout of nobody accepted")
	}
	// An ID token still names somebody.
	nobody := p.Sign(jwt.MapClaims{"iss": p.Issuer(), "aud": p.Client, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(), "nonce": "n"})
	if _, err := c.VerifyIDToken(context.Background(), nobody, "n"); err == nil {
		t.Fatal("an ID token of nobody accepted")
	}
}

func TestIssuerRule(t *testing.T) {
	for issuer, ok := range map[string]bool{"https://id.example.org": true, "http://127.0.0.1:8080/realms/x": true, "http://localhost:9": true,
		"http://id.example.org": false, "https://id.example.org?x=1": false, "ftp://id.example.org": false, "id.example.org": false} {
		if err := oidc.CheckIssuer(issuer); (err == nil) != ok {
			t.Errorf("%s: %v", issuer, err)
		}
	}
	// A discovery document naming another issuer is refused.
	p := oidctest.New(t)
	c, _ := oidc.New(oidc.Config{Issuer: strings.Replace(p.Issuer(), "127.0.0.1", "localhost", 1), ClientID: "hearth"})
	if _, err := c.Discover(context.Background()); err == nil {
		t.Fatal("discovery of another issuer accepted")
	}
}

func TestClaimValues(t *testing.T) {
	cl := oidc.Claims{"a": "one", "b": []any{"x", 1, "y"}, "c": map[string]any{"staff": map[string]any{}, "admin": nil}, "d": true, "e": "true"}
	if v := cl.Values("a"); len(v) != 1 || v[0] != "one" {
		t.Fatal(v)
	}
	if v := strings.Join(cl.Values("b"), ","); v != "x,y" {
		t.Fatal(v)
	}
	if v := strings.Join(cl.Values("c"), ","); v != "admin,staff" {
		t.Fatal(v)
	}
	if !cl.Bool("d") || !cl.Bool("e") || cl.Bool("a") {
		t.Fatal("bools")
	}
}
