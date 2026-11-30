// Package oidc is Hearth as an OpenID Connect client (a relying party) of
// an organisation's own identity provider: Zitadel, Keycloak, Microsoft
// Entra, Google Workspace, Okta (docs/plans/organisations.md, O10a).
// Hearth is never a provider itself.
//
// It is the protocol only, with no knowledge of accounts or sessions:
// discovery, the authorization code flow with PKCE (S256), state and
// nonce, the token exchange, the ID token's checks (signature against the
// provider's published keys, issuer, audience, expiry, nonce), the
// UserInfo claims, refresh (how Hearth learns that the provider has
// removed someone), and back-channel logout tokens. internal/sso puts it
// together with Hearth's accounts.
//
// Shaped as a small library of its own, rather than a dependency, so
// that every check is one read away and the allowed algorithms are a
// short list: RS256/384/512, PS256/384/512 and ES256/384/512, never
// "none" and never a symmetric key (a client secret must not be able to
// sign an ID token Hearth trusts).
package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Discovery is what the provider publishes at
// <issuer>/.well-known/openid-configuration, the fields Hearth uses.
type Discovery struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	UserinfoEndpoint      string   `json:"userinfo_endpoint"`
	JWKSURI               string   `json:"jwks_uri"`
	EndSessionEndpoint    string   `json:"end_session_endpoint"`
	TokenAuthMethods      []string `json:"token_endpoint_auth_methods_supported"`
	CodeChallengeMethods  []string `json:"code_challenge_methods_supported"`
	// BackchannelLogout: the provider can tell Hearth that someone signed
	// out there (OpenID Connect Back-Channel Logout 1.0).
	BackchannelLogout bool `json:"backchannel_logout_supported"`
}

// Config is one provider as an admin set it up (internal/sso keeps it).
type Config struct {
	// Issuer is the provider's issuer URL, exactly as it publishes it.
	Issuer   string
	ClientID string
	// ClientSecret is empty for a public client (PKCE alone).
	ClientSecret string
	// RedirectURI is Hearth's callback, registered at the provider.
	RedirectURI string
	Scopes      []string
}

// Errors the callers act on.
var (
	// ErrInvalidGrant: the provider refused a code or a refresh token
	// (RFC 6749 invalid_grant, or Zitadel's invalid_request for the same
	// thing). For a refresh token Hearth kept alive,
	// it means the provider ended the person's access: disabled,
	// deleted, or the grant revoked.
	ErrInvalidGrant = errors.New("oidc: the provider refused the grant")
	// ErrUnavailable: the provider could not be reached or answered with
	// a server error. Silence is never read as "gone".
	ErrUnavailable = errors.New("oidc: the provider is not available")
)

// Client talks to one provider. It is safe for concurrent use; the
// discovery document and the keys are kept in memory for an hour (and
// the keys fetched again when a token names one Hearth has not seen).
type Client struct {
	cfg  Config
	http *http.Client
	now  func() time.Time

	mu      sync.Mutex
	disc    *Discovery
	discAt  time.Time
	keys    map[string]publicKey
	keysAt  time.Time
	refetch time.Time
}

// cacheFor is how long discovery and keys are trusted without asking
// again: providers rotate keys with overlap, and a new kid triggers a
// fetch anyway.
const cacheFor = time.Hour

// timeout bounds every call to the provider: sign-in waits on it.
const timeout = 10 * time.Second

// New makes a Client. The issuer must be https, except on a loopback
// host (the throwaway providers of the tests): the browser is sent
// there, and the tokens' signatures are only as good as the keys'
// channel.
func New(cfg Config) (*Client, error) {
	if err := CheckIssuer(cfg.Issuer); err != nil {
		return nil, err
	}
	if cfg.ClientID == "" {
		return nil, errors.New("oidc: no client id")
	}
	return &Client{cfg: cfg, http: &http.Client{Timeout: timeout}, now: time.Now}, nil
}

// CheckIssuer refuses an issuer Hearth will not use: not an absolute
// http(s) URL, plain http beyond loopback, or carrying a query or
// fragment (the spec forbids both).
func CheckIssuer(issuer string) error {
	u, err := url.Parse(issuer)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return errors.New("oidc: the issuer must be a plain https URL")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if ip := net.ParseIP(host); (ip != nil && ip.IsLoopback()) || host == "localhost" {
			return nil
		}
	}
	return errors.New("oidc: the issuer must be a plain https URL")
}

// Config is the client's configuration.
func (c *Client) Config() Config { return c.cfg }

// SetClock replaces the clock (tests).
func (c *Client) SetClock(now func() time.Time) { c.now = now }

// Discover reads the provider's discovery document (cached). Its issuer
// must be the configured one exactly: a document that names another
// issuer could hand out another provider's keys.
func (c *Client) Discover(ctx context.Context) (*Discovery, error) {
	c.mu.Lock()
	if c.disc != nil && c.now().Sub(c.discAt) < cacheFor {
		d := c.disc
		c.mu.Unlock()
		return d, nil
	}
	c.mu.Unlock()
	var d Discovery
	if err := c.getJSON(ctx, strings.TrimSuffix(c.cfg.Issuer, "/")+"/.well-known/openid-configuration", &d); err != nil {
		return nil, err
	}
	if d.Issuer != c.cfg.Issuer {
		return nil, fmt.Errorf("oidc: the provider calls itself %q, not %q", d.Issuer, c.cfg.Issuer)
	}
	if d.AuthorizationEndpoint == "" || d.TokenEndpoint == "" || d.JWKSURI == "" {
		return nil, errors.New("oidc: the discovery document lacks an endpoint")
	}
	c.mu.Lock()
	c.disc, c.discAt = &d, c.now()
	c.mu.Unlock()
	return &d, nil
}

// getJSON GETs a URL and decodes its JSON, at most 1 MB.
func (c *Client) getJSON(ctx context.Context, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if resp.StatusCode >= 500 {
		return fmt.Errorf("%w: HTTP %d", ErrUnavailable, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("oidc: %s answered HTTP %d", u, resp.StatusCode)
	}
	return json.Unmarshal(body, v)
}
