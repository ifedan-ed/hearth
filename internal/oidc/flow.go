package oidc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Start is one authorization request's secrets: the state that comes
// back with the code, the nonce the ID token must carry, and the PKCE
// verifier the exchange sends. The caller keeps all three (internal/sso
// keeps them in Valkey, never in the browser) until the callback.
type Start struct {
	State    string
	Nonce    string
	Verifier string
}

// random is n random bytes as base64url (no padding).
func random(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// NewStart makes fresh secrets: 256 bits each.
func NewStart() Start { return Start{State: random(32), Nonce: random(32), Verifier: random(32)} }

// Challenge is PKCE's S256 challenge of a verifier.
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// AuthOptions change one authorization request.
type AuthOptions struct {
	// Fresh asks the provider to sign the person in again now (prompt
	// login, max_age 0): a confirmation before security changes, whose
	// ID token's auth_time is then checked.
	Fresh bool
	// LoginHint names the account to sign in, when known.
	LoginHint string
}

// AuthURL is where the browser goes to sign in at the provider.
func (c *Client) AuthURL(ctx context.Context, st Start, o AuthOptions) (string, error) {
	d, err := c.Discover(ctx)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(d.AuthorizationEndpoint)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", c.cfg.ClientID)
	q.Set("redirect_uri", c.cfg.RedirectURI)
	q.Set("scope", strings.Join(c.scopes(), " "))
	q.Set("state", st.State)
	q.Set("nonce", st.Nonce)
	q.Set("code_challenge", Challenge(st.Verifier))
	q.Set("code_challenge_method", "S256")
	if o.Fresh {
		q.Set("prompt", "login")
		q.Set("max_age", "0")
	}
	if o.LoginHint != "" {
		q.Set("login_hint", o.LoginHint)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// scopes are the configured ones, with openid always first.
func (c *Client) scopes() []string {
	out := []string{"openid"}
	for _, s := range c.cfg.Scopes {
		if s != "openid" && s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// Tokens is a token endpoint's answer.
type Tokens struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	ExpiresIn    int    `json:"expires_in"`
}

// tokenError is the token endpoint's refusal (RFC 6749 5.2).
type tokenError struct {
	Error       string `json:"error"`
	Description string `json:"error_description"`
	// Codes: Microsoft Entra's own numbers for the refusal (AADSTS...),
	// which tell a person disabled from a session that only expired.
	Codes []int `json:"error_codes"`
}

// GrantError is ErrInvalidGrant with the provider's own codes, when it
// sends any (errors.Is(err, ErrInvalidGrant) holds).
type GrantError struct {
	Codes []int
}

func (e *GrantError) Error() string        { return ErrInvalidGrant.Error() }
func (e *GrantError) Is(target error) bool { return target == ErrInvalidGrant }

// Exchange trades the code for tokens and checks the ID token against
// the nonce of this request. Nothing in the answer is used before the
// ID token's checks pass.
func (c *Client) Exchange(ctx context.Context, code string, st Start) (Tokens, *IDToken, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {c.cfg.RedirectURI},
		"code_verifier": {st.Verifier}}
	t, err := c.token(ctx, form)
	if err != nil {
		return Tokens{}, nil, err
	}
	if t.IDToken == "" {
		return Tokens{}, nil, errors.New("oidc: the provider sent no ID token")
	}
	id, err := c.VerifyIDToken(ctx, t.IDToken, st.Nonce)
	if err != nil {
		return Tokens{}, nil, err
	}
	return t, id, nil
}

// Refresh uses a refresh token: ErrInvalidGrant when the provider ended
// it (the person was disabled or deleted there, or the grant revoked;
// both providers measured accept the same token again once the person
// is enabled there),
// ErrUnavailable when it could not say. The answer may carry a new
// refresh token (rotation), which replaces the old one.
func (c *Client) Refresh(ctx context.Context, refresh string) (Tokens, error) {
	return c.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}})
}

// token posts to the token endpoint with the client's authentication:
// HTTP Basic unless the provider lists only client_secret_post; none for
// a public client.
func (c *Client) token(ctx context.Context, form url.Values) (Tokens, error) {
	d, err := c.Discover(ctx)
	if err != nil {
		return Tokens{}, err
	}
	basic := c.cfg.ClientSecret != "" && (len(d.TokenAuthMethods) == 0 || slices.Contains(d.TokenAuthMethods, "client_secret_basic"))
	switch {
	case c.cfg.ClientSecret == "":
		form.Set("client_id", c.cfg.ClientID)
	case !basic:
		form.Set("client_id", c.cfg.ClientID)
		form.Set("client_secret", c.cfg.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Tokens{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if basic {
		// RFC 6749 2.3.1: both parts form-encoded before Basic.
		req.SetBasicAuth(url.QueryEscape(c.cfg.ClientID), url.QueryEscape(c.cfg.ClientSecret))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return Tokens{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Tokens{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if resp.StatusCode >= 500 {
		return Tokens{}, fmt.Errorf("%w: HTTP %d", ErrUnavailable, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		var te tokenError
		_ = json.Unmarshal(body, &te)
		// The grant itself refused. Zitadel answers a disabled or
		// deleted person's refresh with invalid_request (measured on
		// v4.19.5), Keycloak with invalid_grant. A refused client
		// (invalid_client: a wrong secret) is the configuration's fault
		// and says nothing about the person, so it is not one.
		if resp.StatusCode == http.StatusBadRequest && (te.Error == "invalid_grant" || te.Error == "invalid_request") {
			return Tokens{}, &GrantError{Codes: te.Codes}
		}
		return Tokens{}, fmt.Errorf("oidc: the token endpoint answered HTTP %d %s", resp.StatusCode, te.Error)
	}
	var t Tokens
	if err := json.Unmarshal(body, &t); err != nil {
		return Tokens{}, err
	}
	return t, nil
}

// UserInfo reads the provider's UserInfo claims with an access token. Its
// sub must be the ID token's: claims of somebody else are never merged.
// No endpoint: nil, nil.
func (c *Client) UserInfo(ctx context.Context, access, sub string) (Claims, error) {
	d, err := c.Discover(ctx)
	if err != nil || d.UserinfoEndpoint == "" {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.UserinfoEndpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("oidc: userinfo answered HTTP %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); strings.HasPrefix(ct, "application/jwt") {
		// A signed UserInfo answer: not asked for (Hearth registers none).
		return nil, errors.New("oidc: signed userinfo answers are not supported")
	}
	var cl Claims
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&cl); err != nil {
		return nil, err
	}
	if s, _ := cl["sub"].(string); s != sub {
		return nil, errors.New("oidc: userinfo is for someone else")
	}
	return cl, nil
}

// EndSessionURL is where Hearth's sign-out sends the browser to sign out
// at the provider too ("" when the provider has none): RP-initiated
// logout with the client id and the address to come back to, which must
// be registered at the provider.
func (c *Client) EndSessionURL(ctx context.Context, back string) (string, error) {
	d, err := c.Discover(ctx)
	if err != nil || d.EndSessionEndpoint == "" {
		return "", err
	}
	u, err := url.Parse(d.EndSessionEndpoint)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("client_id", c.cfg.ClientID)
	q.Set("post_logout_redirect_uri", back)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Expiry is when tokens with expires_in run out, from now.
func (t Tokens) Expiry(now time.Time) time.Time {
	return now.Add(time.Duration(t.ExpiresIn) * time.Second)
}
