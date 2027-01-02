package mailapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/db/store"
	"hearth/internal/jmap"
	"hearth/internal/kv"
)

// Secret is what signs an account in: a password, an API token, or an
// OAuth grant. It lives sealed in mail_accounts.secret and in memory on
// the instance that uses it; it is never sent to a browser.
type Secret struct {
	// Password is a password or app password (Basic, IMAP LOGIN).
	Password string `json:"password,omitempty"`
	// Token is an API token (JMAP Bearer).
	Token string `json:"token,omitempty"`
	// Refresh, Access and Expires are an OAuth grant.
	Refresh string    `json:"refresh,omitempty"`
	Access  string    `json:"access,omitempty"`
	Expires time.Time `json:"expires,omitzero"`
}

func (s *Service) seal(id int64, sec Secret) ([]byte, error) {
	raw, err := json.Marshal(sec)
	if err != nil {
		return nil, err
	}
	return s.box.Seal(raw, sealContext(id))
}

// secretOf reads and opens an account's secret.
func (s *Service) secretOf(ctx context.Context, id int64) (Secret, error) {
	row, err := store.New(s.pool).MailAccountByID(ctx, id)
	if err != nil {
		return Secret{}, err
	}
	raw, err := s.box.Open(row.Secret, sealContext(id))
	if err != nil {
		return Secret{}, err
	}
	var sec Secret
	err = json.Unmarshal(raw, &sec)
	return sec, err
}

// refreshMargin: an access token with less left than this is renewed
// before use rather than sent and refused.
const refreshMargin = 2 * time.Minute

// access returns an account's usable credential: the password or token
// as it is, or an OAuth access token, renewed first when it is about to
// expire or force is set (the server refused it).
func (s *Service) access(ctx context.Context, a MailAccount, e *connEntry, force bool) (Secret, error) {
	e.mu.Lock()
	sec := e.secret
	e.mu.Unlock()
	if a.Auth != AuthOAuth {
		return sec, nil
	}
	if !force && sec.Access != "" && time.Until(sec.Expires) > refreshMargin {
		return sec, nil
	}
	fresh, err := s.renew(ctx, a, sec.Access)
	if err != nil {
		return Secret{}, err
	}
	e.mu.Lock()
	e.secret = fresh
	e.mu.Unlock()
	return fresh, nil
}

// authorization is a JMAP account's Authorization header.
func authorization(a MailAccount, sec Secret) string {
	switch a.Auth {
	case AuthPassword:
		user := a.Username
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+sec.Password))
	case AuthToken:
		return "Bearer " + sec.Token
	default:
		return "Bearer " + sec.Access
	}
}

// renew gets a new access token with the refresh token. Only one renewal
// per account runs at a time across every instance (a Valkey lock),
// because servers that rotate refresh tokens (Microsoft always, Hearth Mail
// sometimes) invalidate the old one: two renewals racing would sign the
// account out. After taking the lock the stored grant is read again; if
// another instance renewed meanwhile, its token is used.
func (s *Service) renew(ctx context.Context, a MailAccount, refused string) (Secret, error) {
	unlock, err := s.lock(ctx, "mail:renew:"+a.Ref(), 30*time.Second)
	if err != nil {
		return Secret{}, err
	}
	defer unlock()
	// Gone through with though the request is given up: the server may have
	// ended the old refresh token before the new one is stored. Shorter
	// than the lock.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
	defer cancel()
	sec, err := s.secretOf(ctx, a.ID)
	if err != nil {
		return Secret{}, err
	}
	if sec.Access != "" && sec.Access != refused && time.Until(sec.Expires) > refreshMargin {
		return sec, nil
	}
	c := a.settings.OAuth
	if c == nil || sec.Refresh == "" {
		return Secret{}, ErrNeedsSignIn
	}
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {sec.Refresh}, "client_id": {c.ClientID}}
	if secret := s.providerSecret(c.Provider); secret != "" {
		form.Set("client_secret", secret)
	}
	tok, status, err := s.tokenRequest(ctx, c.TokenEndpoint, form)
	if err != nil {
		if status == http.StatusBadRequest || status == http.StatusUnauthorized {
			// invalid_grant and the like: the grant is gone.
			s.setState(ctx, a, "Signed out", true)
			return Secret{}, ErrNeedsSignIn
		}
		return Secret{}, err
	}
	next := Secret{Refresh: sec.Refresh, Access: tok.AccessToken, Expires: tok.expiry()}
	if tok.RefreshToken != "" {
		next.Refresh = tok.RefreshToken
	}
	sealed, err := s.seal(a.ID, next)
	if err != nil {
		return Secret{}, err
	}
	if err := store.New(s.pool).SetMailSecret(ctx, store.SetMailSecretParams{ID: a.ID, Secret: sealed}); err != nil {
		return Secret{}, err
	}
	return next, nil
}

// tokenAnswer is an OAuth token endpoint's answer (RFC 6749 5.1).
type tokenAnswer struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	IDToken      string `json:"id_token"`
	Error        string `json:"error"`
	Description  string `json:"error_description"`
}

func (t tokenAnswer) expiry() time.Time {
	if t.ExpiresIn <= 0 {
		// No lifetime stated: assume the common hour.
		return time.Now().Add(time.Hour)
	}
	return time.Now().Add(time.Duration(t.ExpiresIn) * time.Second)
}

// tokenRequest posts a form to a token endpoint. A refusal returns its
// HTTP status with the error.
func (s *Service) tokenRequest(ctx context.Context, endpoint string, form url.Values) (tokenAnswer, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenAnswer{}, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := s.http.Do(req)
	if err != nil {
		return tokenAnswer{}, 0, fmt.Errorf("the sign-in server is not reachable: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var t tokenAnswer
	_ = json.Unmarshal(body, &t)
	if resp.StatusCode != http.StatusOK || t.AccessToken == "" {
		msg := t.Description
		if msg == "" {
			msg = t.Error
		}
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return t, resp.StatusCode, fmt.Errorf("the sign-in server refused: %s", msg)
	}
	return t, resp.StatusCode, nil
}

// lock takes a Valkey lock, waiting for it up to the lock's own lifetime;
// the returned function releases it if it is still ours.
func (s *Service) lock(ctx context.Context, name string, ttl time.Duration) (func(), error) {
	key := kv.Prefix + name
	token := fmt.Sprintf("%d", time.Now().UnixNano())
	deadline := time.Now().Add(ttl)
	for {
		err := s.kv.Do(ctx, s.kv.B().Set().Key(key).Value(token).Nx().Px(ttl).Build()).Error()
		if err == nil {
			break
		}
		if !valkey.IsValkeyNil(err) {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, errors.New("mail: the sign-in is being renewed elsewhere; try again")
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return func() {
		// Delete only our own lock (it may have expired and been taken).
		_ = s.kv.Do(context.WithoutCancel(ctx), s.kv.B().Eval().
			Script(`if redis.call("get", KEYS[1]) == ARGV[1] then return redis.call("del", KEYS[1]) else return 0 end`).
			Numkeys(1).Key(key).Arg(token).Build()).Error()
	}, nil
}

// jmapAuth is the AuthFunc of a JMAP account's connection.
func (s *Service) jmapAuth(a MailAccount, e *connEntry) jmap.AuthFunc {
	return func(ctx context.Context, refresh bool) (string, error) {
		if refresh && a.Auth != AuthOAuth {
			// A password or token that was refused stays refused.
			s.setState(ctx, a, "Signed out", true)
			return "", jmap.ErrUnauthorized
		}
		sec, err := s.access(ctx, a, e, refresh)
		if err != nil {
			return "", err
		}
		return authorization(a, sec), nil
	}
}

// xoauth2 is an IMAP OAuth account's access-token source.
func (s *Service) xoauth2(a MailAccount, e *connEntry) XOAuth2 {
	if a.Auth != AuthOAuth {
		return nil
	}
	return func(ctx context.Context, refresh bool) (string, error) {
		sec, err := s.access(ctx, a, e, refresh)
		return sec.Access, err
	}
}
