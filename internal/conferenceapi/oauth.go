package conferenceapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// OAuthConfig belongs to one confidential client registration. RedirectURL
// is the exact registered callback, taken from trusted installation settings.
type OAuthConfig struct {
	Provider     Provider
	ClientID     string
	ClientSecret string `json:"-"`
	RedirectURL  string
}

// CallbackURL is a provider's fixed sign-in callback on Hearth's public
// origin: what the installation registers at the provider, and what the
// settings (internal/config) and Administration, Meetings both show.
func CallbackURL(public *url.URL, p Provider) string {
	return public.String() + "/api/v1/meeting-connections/" + string(p) + "/callback"
}

// Authorization carries the browser redirect and the server-only verifier.
// The verifier belongs with the pending state and never goes to the browser.
type Authorization struct {
	URL      string `json:"-"`
	Verifier string `json:"-"`
}

// Tokens are server-only. Seal the refresh token before storing it, including
// any replacement issued by Refresh. The client keeps no per-host cache.
type Tokens struct {
	AccessToken  string `json:"-"`
	RefreshToken string `json:"-"`
	Expiry       time.Time
}

func (OAuthConfig) String() string     { return "conference OAuth client" }
func (OAuthConfig) GoString() string   { return "conference OAuth client" }
func (Authorization) String() string   { return "conference authorisation" }
func (Authorization) GoString() string { return "conference authorisation" }
func (Tokens) String() string          { return "conference credentials" }
func (Tokens) GoString() string        { return "conference credentials" }

// OAuthScopes adds the identity and offline permissions to the delegated
// meeting scopes. Zoom issues refresh tokens without a separate scope.
func OAuthScopes(p Provider) []string {
	switch p {
	case GoogleMeet:
		return append(Scopes(p), "openid", "email")
	case Zoom:
		return append(Scopes(p), "user:read:user")
	case Teams:
		return append(Scopes(p), "User.Read", "offline_access")
	case Webex:
		// Webex issues refresh tokens to every integration.
		return append(Scopes(p), "spark:people_read")
	}
	return nil
}

// Validate checks a registration locally, without starting a sign-in.
func (cfg OAuthConfig) Validate() error {
	_, err := cfg.config()
	return err
}

// Pin the client authentication method too. Automatic discovery can send
// an authorization code or rotating refresh token twice after a lost reply.
func (cfg OAuthConfig) config() (*oauth2.Config, error) {
	var endpoint oauth2.Endpoint
	switch cfg.Provider {
	case GoogleMeet:
		endpoint = oauth2.Endpoint{
			AuthURL:   "https://accounts.google.com/o/oauth2/v2/auth",
			TokenURL:  "https://oauth2.googleapis.com/token",
			AuthStyle: oauth2.AuthStyleInParams,
		}
	case Zoom:
		endpoint = oauth2.Endpoint{
			AuthURL:   "https://zoom.us/oauth/authorize",
			TokenURL:  "https://zoom.us/oauth/token",
			AuthStyle: oauth2.AuthStyleInHeader,
		}
	case Teams:
		const base = "https://login.microsoftonline.com/organizations/oauth2/v2.0/"
		endpoint = oauth2.Endpoint{
			AuthURL:   base + "authorize",
			TokenURL:  base + "token",
			AuthStyle: oauth2.AuthStyleInParams,
		}
	case Webex:
		endpoint = oauth2.Endpoint{
			AuthURL:   webexAPI + "authorize",
			TokenURL:  webexAPI + "access_token",
			AuthStyle: oauth2.AuthStyleInParams,
		}
	default:
		return nil, ErrUnsupported
	}
	// The client ID goes into the browser URL. Refuse a copied secret.
	if !opaque(cfg.ClientID, 1024) || strings.Contains(cfg.ClientID, ":") || cfg.ClientID == cfg.ClientSecret ||
		!opaque(cfg.ClientSecret, 4096) || !opaque(cfg.RedirectURL, 2048) {
		return nil, ErrInvalid
	}
	u, err := url.Parse(cfg.RedirectURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		strings.ContainsAny(cfg.RedirectURL, "?#\\") || strings.HasSuffix(u.Host, ":") {
		return nil, ErrInvalid
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return nil, ErrInvalid
		}
	}
	return &oauth2.Config{
		ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret, RedirectURL: cfg.RedirectURL,
		Endpoint: endpoint, Scopes: OAuthScopes(cfg.Provider),
	}, nil
}

func opaque(s string, maxLen int) bool {
	if len(s) == 0 || len(s) > maxLen {
		return false
	}
	for i := range len(s) {
		if s[i] < '!' || s[i] > '~' {
			return false
		}
	}
	return true
}

var (
	stateValue    = regexp.MustCompile(`^[A-Za-z0-9._~-]{22,256}$`)
	verifierValue = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)
)

// Authorize takes a fresh, random URL-safe state supplied by the caller.
// Bind it to the initiating user, session, provider and registration. The
// caller must check and consume it once before invoking Exchange.
func (cfg OAuthConfig) Authorize(state string) (Authorization, error) {
	oc, err := cfg.config()
	if err != nil {
		return Authorization{}, err
	}
	if !stateValue.MatchString(state) {
		return Authorization{}, ErrInvalid
	}
	var result Authorization
	var opts []oauth2.AuthCodeOption
	// Zoom's PKCE flow uses a separate public client ID without a secret.
	// Hearth uses Zoom's server-side confidential flow with HTTP Basic.
	if cfg.Provider != Zoom {
		result.Verifier = oauth2.GenerateVerifier()
		opts = append(opts, oauth2.S256ChallengeOption(result.Verifier))
	}
	if cfg.Provider == GoogleMeet {
		opts = append(opts, oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent"))
	}
	result.URL = oc.AuthCodeURL(state, opts...)
	return result, nil
}

// Exchange redeems one checked callback. Resolve Identity with the returned
// access token before enabling an organiser's connection.
func (c *Client) Exchange(ctx context.Context, cfg OAuthConfig, code, verifier string) (Tokens, error) {
	oc, err := cfg.config()
	if err != nil {
		return Tokens{}, err
	}
	if !opaque(code, 16<<10) || (cfg.Provider == Zoom && verifier != "") ||
		(cfg.Provider != Zoom && !verifierValue.MatchString(verifier)) {
		return Tokens{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Tokens{}, err
	}
	var opts []oauth2.AuthCodeOption
	if verifier != "" {
		opts = append(opts, oauth2.VerifierOption(verifier))
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, c.http)
	t, err := oc.Exchange(ctx, code, opts...)
	return checkedTokens(ctx, cfg.Provider, t, err)
}

// Refresh performs a single exchange. Serialize refreshes for a connection,
// save the returned refresh token atomically, then recheck the account
// binding before using the access token. A lost response can mean rotation.
func (c *Client) Refresh(ctx context.Context, cfg OAuthConfig, refreshToken string) (Tokens, error) {
	oc, err := cfg.config()
	if err != nil {
		return Tokens{}, err
	}
	if !opaque(refreshToken, 32<<10) {
		return Tokens{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Tokens{}, err
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, c.http)
	// x/oauth2 retains the previous token if the provider omits a new one.
	t, err := oc.TokenSource(ctx, &oauth2.Token{RefreshToken: refreshToken}).Token()
	return checkedTokens(ctx, cfg.Provider, t, err)
}

func checkedTokens(ctx context.Context, p Provider, t *oauth2.Token, err error) (Tokens, error) {
	if err != nil {
		return Tokens{}, tokenError(ctx, err)
	}
	if t == nil {
		return Tokens{}, ErrAmbiguous
	}
	kind := t.TokenType
	if kind == "" && p == Webex {
		// Webex's token reply names no type; its tokens are bearer tokens.
		kind = "Bearer"
	}
	if !strings.EqualFold(kind, "Bearer") || t.Expiry.IsZero() || !t.Valid() ||
		len(t.AccessToken) > 16<<10 || !bearer.MatchString(t.AccessToken) {
		return Tokens{}, ErrAmbiguous
	}
	if !opaque(t.RefreshToken, 32<<10) {
		return Tokens{}, ErrAuth
	}
	// OAuth permits omission when the granted scopes match the request.
	if raw := t.Extra("scope"); raw != nil {
		scope, _ := raw.(string)
		granted := strings.Fields(scope)
		for _, required := range OAuthScopes(p) {
			if required == "offline_access" || slices.Contains(granted, required) {
				continue
			}
			if p == GoogleMeet && required == "email" && slices.Contains(granted, "https://www.googleapis.com/auth/userinfo.email") {
				continue
			}
			if p == Teams && slices.Contains(granted, "https://graph.microsoft.com/"+required) {
				continue
			}
			return Tokens{}, ErrForbidden
		}
	}
	return Tokens{AccessToken: t.AccessToken, RefreshToken: t.RefreshToken, Expiry: t.Expiry.UTC()}, nil
}

// Never propagate oauth2.RetrieveError. It can include the entire provider
// response, including private codes or a replacement token.
func tokenError(ctx context.Context, err error) error {
	var e *oauth2.RetrieveError
	if !errors.As(err, &e) || e.Response == nil {
		// No connection was made (the name was not found, or it was
		// refused), so the provider saw nothing and replaced no token.
		var dial *net.OpError
		if errors.As(err, &dial) && dial.Op == "dial" {
			return errors.Join(ErrNotDispatched, ctx.Err())
		}
		return errors.Join(ErrAmbiguous, ctx.Err())
	}
	switch e.Response.StatusCode {
	case http.StatusTooManyRequests:
		return &rateLimit{after: retryDelay(e.Response.Header.Get("Retry-After"))}
	case http.StatusUnauthorized:
		return ErrAuth
	case http.StatusForbidden:
		return ErrForbidden
	case http.StatusBadRequest, http.StatusOK:
		switch e.ErrorCode {
		case "invalid_grant", "invalid_token", "interaction_required", "login_required", "consent_required":
			return ErrAuth
		case "invalid_scope", "access_denied":
			return ErrForbidden
		}
		return ErrRejected
	}
	return ErrAmbiguous
}
