// Package oauthtoken gives the cloud drive backends (Google Drive,
// OneDrive, Dropbox) their access tokens from a stored refresh token.
//
// The refresh token belongs to the mount and is kept by Hearth sealed with
// its master key; this package never stores anything. Some providers hand
// out a new refresh token with each refresh (Microsoft always, Dropbox and
// Google sometimes), so whenever the token changes, Save is called with
// it: the caller re-seals and stores it, and a restart does not lose
// access.
package oauthtoken

import (
	"context"
	"errors"
	"sync"

	"golang.org/x/oauth2"
)

// Config is one mount's OAuth client and its refresh token.
type Config struct {
	ClientID     string
	ClientSecret string
	// AuthURL and TokenURL are the provider's endpoints (the backends fill
	// them in; tests point them at a fake).
	AuthURL  string
	TokenURL string
	Scopes   []string
	// RefreshToken is the stored refresh token.
	RefreshToken string
	// Save, if set, receives the refresh token whenever the provider
	// replaces it. An error is logged by the caller's next request failing,
	// never ignored here: it is returned from Token.
	Save func(refreshToken string) error
}

// ErrNoRefreshToken: the mount was never connected (no OAuth consent yet).
var ErrNoRefreshToken = errors.New("oauth: not connected yet (no refresh token)")

// Source returns a token source that refreshes as needed and reports a
// replaced refresh token through cfg.Save.
func Source(ctx context.Context, cfg Config) (oauth2.TokenSource, error) {
	if cfg.RefreshToken == "" {
		return nil, ErrNoRefreshToken
	}
	oc := &oauth2.Config{ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret, Scopes: cfg.Scopes,
		Endpoint: oauth2.Endpoint{AuthURL: cfg.AuthURL, TokenURL: cfg.TokenURL}}
	base := oc.TokenSource(context.WithoutCancel(ctx), &oauth2.Token{RefreshToken: cfg.RefreshToken})
	return &saving{base: base, last: cfg.RefreshToken, save: cfg.Save}, nil
}

type saving struct {
	base oauth2.TokenSource
	save func(string) error
	mu   sync.Mutex
	last string
}

func (s *saving) Token() (*oauth2.Token, error) {
	t, err := s.base.Token()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.RefreshToken != "" && t.RefreshToken != s.last {
		if s.save != nil {
			if err := s.save(t.RefreshToken); err != nil {
				return nil, err
			}
		}
		s.last = t.RefreshToken
	}
	return t, nil
}
