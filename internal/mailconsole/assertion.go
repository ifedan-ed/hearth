package mailconsole

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/fault"
)

// AssertionTTL is how long an assertion is good for: the browser's two
// redirects, no more. The mail server allows a few seconds' clock skew
// on top and refuses a longer lifetime.
const AssertionTTL = 60 * time.Second

// AssertionParam is the query parameter that carries the assertion to
// the mail server's authorization endpoint.
const AssertionParam = "hearth_assertion"

// Claims is the assertion's body. Beside the registered claims (iss: Hearth's
// origin, aud: the console's origin, sub: the Hearth admin's id, jti: a
// one-use id the mail server remembers until expiry, iat, exp), it names
// the mail server account (acct), the Hearth admin's login for the mail
// server's log (name), and the console's PKCE challenge (pkce): the mail
// server takes the assertion only on the authorization request it was
// made for, so one copied from a URL cannot start a sign-in of its own.
type Claims struct {
	Account string `json:"acct"`
	Name    string `json:"name"`
	PKCE    string `json:"pkce"`
	jwt.RegisteredClaims
}

// Authorize is the console's authorization request, as the mail server
// passed it on: only what Hearth sends back, each checked.
type Authorize struct {
	ClientID    string
	RedirectURI string
	State       string
	Challenge   string
	Scope       string
	Nonce       string
	Theme       string
}

var errRequest = fault.New(400, "bad_console_request", "This is not the mail console's sign-in")

// ParseAuthorize reads and checks the console's authorization request: an
// authorization code with an S256 challenge, for the console's own client,
// returning to the console's callback exactly. Anything else is refused,
// so an assertion is never made for another client or sent anywhere but
// the console.
func (s *Service) ParseAuthorize(q url.Values) (Authorize, error) {
	a := Authorize{ClientID: q.Get("client_id"), RedirectURI: q.Get("redirect_uri"), State: q.Get("state"),
		Challenge: q.Get("code_challenge"), Scope: q.Get("scope"), Nonce: q.Get("nonce"), Theme: q.Get("theme")}
	if q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" {
		return Authorize{}, errRequest
	}
	if a.ClientID != ClientID || a.RedirectURI != s.cfg.Origin()+CallbackPath {
		return Authorize{}, errRequest
	}
	if !printable(a.State, 0, 1024) || !printable(a.Scope, 0, 1024) || !printable(a.Nonce, 0, 512) {
		return Authorize{}, errRequest
	}
	// RFC 7636: 43 to 128 characters of base64url; S256's is always 43.
	if len(a.Challenge) != 43 || strings.Trim(a.Challenge, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
		return Authorize{}, errRequest
	}
	if a.Theme != "" && a.Theme != "dark" && a.Theme != "light" {
		a.Theme = ""
	}
	return a, nil
}

// printable is s within [lo, hi] bytes of visible ASCII (and spaces).
func printable(s string, lo, hi int) bool {
	if len(s) < lo || len(s) > hi {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// Assert signs an assertion for a Hearth admin and answers where the
// browser goes with it: the console's host, which passes the request to
// the mail server's authorization endpoint. jti is the assertion's id,
// for the audit log.
func (s *Service) Assert(userID int64, login string, a Authorize) (to, jti string, err error) {
	now := s.now()
	jti = random()
	claims := Claims{Account: s.cfg.Account, Name: login, PKCE: a.Challenge, RegisteredClaims: jwt.RegisteredClaims{
		Issuer: s.issuer, Audience: jwt.ClaimStrings{s.cfg.Origin()}, Subject: strconv.FormatInt(userID, 10),
		ID: jti, IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(AssertionTTL)),
	}}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims).SignedString(s.cfg.Key)
	if err != nil {
		return "", "", err
	}
	q := url.Values{"response_type": {"code"}, "client_id": {a.ClientID}, "redirect_uri": {a.RedirectURI},
		"code_challenge": {a.Challenge}, "code_challenge_method": {"S256"}, AssertionParam: {signed}}
	for k, v := range map[string]string{"state": a.State, "scope": a.Scope, "nonce": a.Nonce, "theme": a.Theme} {
		if v != "" {
			q.Set(k, v)
		}
	}
	return s.cfg.Origin() + AuthorizePath + "?" + q.Encode(), jti, nil
}

// Account is the mail server account the console signs in as.
func (s *Service) Account() string { return s.cfg.Account }
