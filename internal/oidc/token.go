package oidc

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Claims are a token's or UserInfo's claims as sent.
type Claims map[string]any

// String is a claim as text ("" when absent or not text).
func (c Claims) String(name string) string {
	s, _ := c[name].(string)
	return s
}

// Bool is a claim as a boolean; some providers send "true" as text.
func (c Claims) Bool(name string) bool {
	switch v := c[name].(type) {
	case bool:
		return v
	case string:
		return v == "true"
	}
	return false
}

// Values is a claim as a list of words: a string, a list of strings, or
// an object whose keys are the values (Zitadel's project roles,
// urn:zitadel:iam:org:project:roles, are {"role": {...}}).
func (c Claims) Values(name string) []string {
	switch v := c[name].(type) {
	case string:
		if v == "" {
			return nil
		}
		return []string{v}
	case []any:
		out := make([]string, 0, len(v))
		for _, x := range v {
			if s, ok := x.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	case map[string]any:
		out := make([]string, 0, len(v))
		for k := range v {
			out = append(out, k)
		}
		slices.Sort(out)
		return out
	}
	return nil
}

// IDToken is a checked ID token: who (Subject) at which provider
// (Issuer), when they signed in there, and every claim for the mapping.
type IDToken struct {
	Issuer   string
	Subject  string
	AuthTime time.Time
	// SID is the provider's session id, when it sends one: a
	// back-channel logout names it.
	SID    string
	AMR    []string
	Claims Claims
}

// skew is the clock difference allowed between Hearth and the provider.
const skew = 2 * time.Minute

// algs are the signatures Hearth accepts: asymmetric only.
var algs = []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512"}

// VerifyIDToken checks an ID token: the signature with the provider's
// published key named in it, the issuer, the audience (with azp when
// there are several), expiry and issue time with a little skew, and the
// nonce of the request it answers.
func (c *Client) VerifyIDToken(ctx context.Context, raw, nonce string) (*IDToken, error) {
	cl, err := c.verify(ctx, raw, true)
	if err != nil {
		return nil, err
	}
	if cl.String("sub") == "" {
		return nil, errors.New("oidc: the token names nobody")
	}
	if n := cl.String("nonce"); nonce == "" || n != nonce {
		return nil, errors.New("oidc: the ID token's nonce is not this sign-in's")
	}
	return idTokenOf(cl), nil
}

// idTokenOf reads the standard claims Hearth uses.
func idTokenOf(cl Claims) *IDToken {
	t := &IDToken{Issuer: cl.String("iss"), Subject: cl.String("sub"), SID: cl.String("sid"), AMR: cl.Values("amr"), Claims: cl}
	if at, ok := cl["auth_time"].(float64); ok {
		t.AuthTime = time.Unix(int64(at), 0)
	}
	return t
}

// verify checks a token's signature and the claims every token Hearth
// takes shares: issuer, audience, and the times (an expiry required when
// exp is: ID tokens, not logout tokens).
func (c *Client) verify(ctx context.Context, raw string, exp bool) (Claims, error) {
	opts := []jwt.ParserOption{jwt.WithValidMethods(algs), jwt.WithLeeway(skew), jwt.WithTimeFunc(c.now), jwt.WithIssuer(c.cfg.Issuer),
		jwt.WithAudience(c.cfg.ClientID), jwt.WithIssuedAt()}
	if exp {
		opts = append(opts, jwt.WithExpirationRequired())
	}
	var mc jwt.MapClaims
	_, err := jwt.ParseWithClaims(raw, &mc, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		k, err := c.key(ctx, kid, t.Method.Alg())
		if err != nil {
			return nil, err
		}
		return k.key, nil
	}, opts...)
	if err != nil {
		return nil, fmt.Errorf("oidc: token refused: %w", err)
	}
	cl := Claims(mc)
	// With several audiences the token must have been issued to Hearth.
	if aud, ok := cl["aud"].([]any); ok && len(aud) > 1 && cl.String("azp") != c.cfg.ClientID {
		return nil, errors.New("oidc: the token was issued to another client")
	}
	return cl, nil
}

// LogoutEvent is the event a back-channel logout token carries.
const LogoutEvent = "http://schemas.openid.net/event/backchannel-logout"

// Logout is a checked back-channel logout: the subject, the provider's
// session, or both.
type Logout struct {
	Subject string
	SID     string
}

// VerifyLogoutToken checks a back-channel logout token (Back-Channel
// Logout 1.0, 2.6): signed as ID tokens are, for Hearth, with the logout
// event, a subject or a session id, and no nonce. Expiry is not required
// by the spec; iat is, and a token much older than the skew is refused.
func (c *Client) VerifyLogoutToken(ctx context.Context, raw string) (Logout, error) {
	cl, err := c.verify(ctx, raw, false)
	if err != nil {
		return Logout{}, err
	}
	ev, _ := cl["events"].(map[string]any)
	if _, ok := ev[LogoutEvent]; !ok {
		return Logout{}, errors.New("oidc: not a logout token")
	}
	if _, ok := cl["nonce"]; ok {
		return Logout{}, errors.New("oidc: a logout token carries no nonce")
	}
	if iat, ok := cl["iat"].(float64); !ok || c.now().Sub(time.Unix(int64(iat), 0)) > 5*time.Minute {
		return Logout{}, errors.New("oidc: the logout token is old")
	}
	l := Logout{Subject: cl.String("sub"), SID: cl.String("sid")}
	if l.Subject == "" && l.SID == "" {
		return Logout{}, errors.New("oidc: the logout token names nobody")
	}
	return l, nil
}

// publicKey is one key of the provider's set.
type publicKey struct {
	alg string
	key crypto.PublicKey
}

// key is the provider's key kid for alg, fetching the set again (at most
// once a minute) when the kid is new: providers rotate keys.
func (c *Client) key(ctx context.Context, kid, alg string) (publicKey, error) {
	c.mu.Lock()
	stale := c.keys == nil || c.now().Sub(c.keysAt) > cacheFor
	k, ok := c.keys[kid]
	again := !ok && c.now().After(c.refetch)
	c.mu.Unlock()
	if stale || again {
		if err := c.fetchKeys(ctx); err != nil {
			return publicKey{}, err
		}
		c.mu.Lock()
		k, ok = c.keys[kid]
		c.mu.Unlock()
	}
	if !ok {
		return publicKey{}, errors.New("oidc: the token's key is not the provider's")
	}
	if k.alg != "" && k.alg != alg {
		return publicKey{}, errors.New("oidc: the token's algorithm is not its key's")
	}
	if !algFits(alg, k.key) {
		return publicKey{}, errors.New("oidc: the token's algorithm does not fit its key")
	}
	return k, nil
}

// algFits says whether a key can make an algorithm's signatures.
func algFits(alg string, k crypto.PublicKey) bool {
	switch k.(type) {
	case *rsa.PublicKey:
		return strings.HasPrefix(alg, "RS") || strings.HasPrefix(alg, "PS")
	case *ecdsa.PublicKey:
		return strings.HasPrefix(alg, "ES")
	}
	return false
}

// jwk is one key of a JWK Set, the fields of RSA and EC signing keys.
type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

// fetchKeys reads the provider's key set. Keys meant for encryption, of
// unknown kinds or malformed, are skipped.
func (c *Client) fetchKeys(ctx context.Context) error {
	d, err := c.Discover(ctx)
	if err != nil {
		return err
	}
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := c.getJSON(ctx, d.JWKSURI, &set); err != nil {
		return err
	}
	keys := map[string]publicKey{}
	for _, j := range set.Keys {
		if j.Use != "" && j.Use != "sig" {
			continue
		}
		k, err := j.public()
		if err != nil {
			continue
		}
		keys[j.Kid] = publicKey{alg: j.Alg, key: k}
	}
	c.mu.Lock()
	c.keys, c.keysAt, c.refetch = keys, c.now(), c.now().Add(time.Minute)
	c.mu.Unlock()
	return nil
}

func b64int(s string) (*big.Int, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(b) == 0 {
		return nil, errors.New("oidc: bad key number")
	}
	return new(big.Int).SetBytes(b), nil
}

// public is the JWK as a Go public key.
func (j jwk) public() (crypto.PublicKey, error) {
	switch j.Kty {
	case "RSA":
		n, err := b64int(j.N)
		if err != nil {
			return nil, err
		}
		e, err := b64int(j.E)
		if err != nil || !e.IsInt64() || e.Int64() < 3 {
			return nil, errors.New("oidc: bad RSA exponent")
		}
		if n.BitLen() < 2048 {
			return nil, errors.New("oidc: RSA key too short")
		}
		return &rsa.PublicKey{N: n, E: int(e.Int64())}, nil
	case "EC":
		var curve elliptic.Curve
		switch j.Crv {
		case "P-256":
			curve = elliptic.P256()
		case "P-384":
			curve = elliptic.P384()
		case "P-521":
			curve = elliptic.P521()
		default:
			return nil, errors.New("oidc: unknown curve")
		}
		x, err := b64int(j.X)
		if err != nil {
			return nil, err
		}
		y, err := b64int(j.Y)
		if err != nil {
			return nil, err
		}
		k := &ecdsa.PublicKey{Curve: curve, X: x, Y: y}
		if !curve.IsOnCurve(x, y) { //nolint:staticcheck // the check the key's parse needs
			return nil, errors.New("oidc: point not on curve")
		}
		return k, nil
	}
	return nil, errors.New("oidc: unknown key kind")
}
