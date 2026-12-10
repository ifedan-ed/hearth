package mailconsole

import (
	"crypto/ed25519"
	"crypto/rand"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/config"
)

// testService signs with a fresh key at a fixed time; no Valkey (the gate
// is tested through the API, internal/httpapi mailconsole_test.go).
func testService(t *testing.T) (*Service, ed25519.PublicKey, time.Time) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse("https://mail-admin.example.org")
	at := time.Unix(1_800_000_000, 0)
	return &Service{cfg: config.MailConsole{URL: u, Account: "admin@example.org", Key: priv}, issuer: "https://hearth.example.org",
		now: func() time.Time { return at }}, pub, at
}

const challenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"

func request() url.Values {
	return url.Values{"response_type": {"code"}, "client_id": {ClientID}, "redirect_uri": {"https://mail-admin.example.org/oauth/callback"},
		"state": {"s1"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}, "theme": {"dark"}}
}

// TestParseAuthorize: only the console's own authorization request, an
// S256 code flow back to the console's host, is answered.
func TestParseAuthorize(t *testing.T) {
	s, _, _ := testService(t)
	if _, err := s.ParseAuthorize(request()); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string][2]string{
		"another host":         {"redirect_uri", "https://evil.example/oauth/callback"},
		"http":                 {"redirect_uri", "http://mail-admin.example.org/oauth/callback"},
		"a user in the URI":    {"redirect_uri", "https://x@mail-admin.example.org/oauth/callback"},
		"another path":         {"redirect_uri", "https://mail-admin.example.org/elsewhere"},
		"a query":              {"redirect_uri", "https://mail-admin.example.org/oauth/callback?to=x"},
		"another client":       {"client_id", "an-app"},
		"a fragment":           {"redirect_uri", "https://mail-admin.example.org/cb#x"},
		"a look-alike host":    {"redirect_uri", "https://mail-admin.example.org.evil.example/cb"},
		"plain PKCE":           {"code_challenge_method", "plain"},
		"no challenge":         {"code_challenge", ""},
		"a challenge too long": {"code_challenge", challenge + "A"},
		"an implicit flow":     {"response_type", "token"},
		"no client":            {"client_id", ""},
		"a control character":  {"state", "a\nb"},
	} {
		q := request()
		q.Set(change[0], change[1])
		if _, err := s.ParseAuthorize(q); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestAssert: the assertion's claims and signature, and where it goes.
func TestAssert(t *testing.T) {
	s, pub, at := testService(t)
	a, err := s.ParseAuthorize(request())
	if err != nil {
		t.Fatal(err)
	}
	to, jti, err := s.Assert(42, "dan", a)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(to)
	if u.Scheme+"://"+u.Host != "https://mail-admin.example.org" || u.Path != AuthorizePath {
		t.Fatalf("sent to %s", to)
	}
	q := u.Query()
	for k, want := range map[string]string{"client_id": ClientID, "state": "s1", "code_challenge": challenge, "code_challenge_method": "S256",
		"redirect_uri": "https://mail-admin.example.org/oauth/callback", "response_type": "code", "theme": "dark"} {
		if q.Get(k) != want {
			t.Errorf("%s = %q", k, q.Get(k))
		}
	}
	var c Claims
	_, err = jwt.ParseWithClaims(q.Get(AssertionParam), &c, func(*jwt.Token) (any, error) { return pub, nil },
		jwt.WithValidMethods([]string{"EdDSA"}), jwt.WithTimeFunc(func() time.Time { return at }),
		jwt.WithIssuer("https://hearth.example.org"), jwt.WithAudience("https://mail-admin.example.org"), jwt.WithExpirationRequired())
	if err != nil {
		t.Fatal(err)
	}
	if c.Subject != "42" || c.Name != "dan" || c.Account != "admin@example.org" || c.PKCE != challenge || c.ID != jti || len(jti) < 32 ||
		c.ExpiresAt.Sub(c.IssuedAt.Time) != AssertionTTL || !c.IssuedAt.Equal(at) {
		t.Fatalf("claims: %+v", c)
	}
	// Another key does not verify it.
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := jwt.Parse(q.Get(AssertionParam), func(*jwt.Token) (any, error) { return other, nil },
		jwt.WithTimeFunc(func() time.Time { return at })); err == nil {
		t.Fatal("verified with another key")
	}
	// Each assertion has its own id.
	if _, jti2, _ := s.Assert(42, "dan", a); jti2 == jti || strings.TrimSpace(jti2) == "" {
		t.Fatal("ids repeat")
	}
}
