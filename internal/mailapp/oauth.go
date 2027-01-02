package mailapp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/fault"
	"hearth/internal/jmap"
	"hearth/internal/kv"
)

// Signing in to a Gmail or Microsoft mailbox over IMAP with the provider's
// own OAuth (XOAUTH2): the authorisation code flow with PKCE (RFC 6749,
// 7636), when Hearth has a client for the provider (MAIL_GOOGLE_*,
// MAIL_MICROSOFT_*). Hearth never sees the mail password and the provider
// can revoke the grant on its own.
//
// A JMAP server's own sign-in page is not used: a JMAP mailbox signs in
// with a password, app password or token (AddWithSecret), and a Hearth
// Mail mailbox with a Hearth app password (2026-12-10: Hearth Mail has no
// OAuth sign-in; docs/decisions.md, "Mail OAuth only for Google and
// Microsoft").

// ErrNoOAuth: no OAuth sign-in for this mailbox.
var ErrNoOAuth = fault.New(400, "no_oauth", "This mailbox does not sign in with its provider's page here. Use a password or an app password.")

// providers are the OAuth servers of the big IMAP providers.
var providers = map[string]struct {
	auth, token, revoke, scope string
	extra                      url.Values
}{
	"google": {"https://accounts.google.com/o/oauth2/v2/auth", "https://oauth2.googleapis.com/token", "https://oauth2.googleapis.com/revoke",
		"https://mail.google.com/ openid email", url.Values{"access_type": {"offline"}, "prompt": {"consent"}}},
	"microsoft": {"https://login.microsoftonline.com/common/oauth2/v2.0/authorize", "https://login.microsoftonline.com/common/oauth2/v2.0/token", "",
		"https://outlook.office.com/IMAP.AccessAsUser.All https://outlook.office.com/SMTP.Send offline_access openid email", nil},
}

// RedirectURI is where the providers send the browser back.
func (s *Service) RedirectURI() string { return s.origin + "/api/v1/mail/oauth/callback" }

// providerSecret is the client secret of google or microsoft (they want
// one even with PKCE).
func (s *Service) providerSecret(p string) string {
	switch p {
	case "google":
		return s.cfg.GoogleClientSecret
	case "microsoft":
		return s.cfg.MicrosoftClientSecret
	}
	return ""
}

func (s *Service) providerClient(p string) string {
	switch p {
	case "google":
		return s.cfg.GoogleClientID
	case "microsoft":
		return s.cfg.MicrosoftClientID
	}
	return ""
}

// ProviderAvailable says whether Hearth can sign in to google or
// microsoft accounts with their OAuth.
func (s *Service) ProviderAvailable(p string) bool { return s.providerClient(p) != "" && s.imap != nil }

// pendingSignIn is a started sign-in, kept in Valkey until the browser
// comes back (ten minutes at most), bound to the person who started it.
type pendingSignIn struct {
	UserID    int64         `json:"u"`
	Verifier  string        `json:"v"`
	Client    OAuthClient   `json:"c"`
	LoginHint string        `json:"h,omitempty"`
	IMAP      *IMAPSettings `json:"i,omitempty"`
}

const pendingTTL = 10 * time.Minute

func pendingKey(state string) string { return kv.Prefix + "mail:oauth:" + state }

func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// StartOAuth begins signing in to a Gmail or Microsoft mailbox and
// returns the address to send the browser to. input is the address typed;
// provider is google or microsoft. fresh asks the provider for its sign-in
// form even when the browser is signed in there already, so a second
// mailbox can be added.
func (s *Service) StartOAuth(ctx context.Context, u User, input, provider string, fresh bool) (string, error) {
	state, verifier := randomToken(), randomToken()
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{"response_type": {"code"}, "redirect_uri": {s.RedirectURI()}, "state": {state},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
	p := pendingSignIn{UserID: u.ID, Verifier: verifier}
	pr, ok := providers[provider]
	if !ok || !s.ProviderAvailable(provider) {
		return "", ErrNoOAuth
	}
	probe, err := s.ProbeAddress(ctx, input)
	if err != nil || probe.Provider != provider || probe.IMAP == nil {
		return "", fault.New(400, "bad_address", "Enter the mailbox's address")
	}
	p.IMAP, p.LoginHint = probe.IMAP, probe.LoginHint
	p.Client = OAuthClient{Issuer: provider, ClientID: s.providerClient(provider), TokenEndpoint: pr.token, RevocationEndpoint: pr.revoke, Provider: provider}
	endpoint := pr.auth
	q.Set("scope", pr.scope)
	for k, v := range pr.extra {
		q[k] = v
	}
	q.Set("client_id", p.Client.ClientID)
	if p.LoginHint != "" {
		q.Set("login_hint", p.LoginHint)
	}
	if fresh {
		q.Set("prompt", "login")
		if provider == "google" {
			// Google knows no "login", and without consent it gives no
			// refresh token: the mailbox would be signed out in an hour.
			q.Set("prompt", "select_account consent")
		}
	}
	raw, _ := json.Marshal(p)
	if err := s.kv.Do(ctx, s.kv.B().Set().Key(pendingKey(state)).Value(string(raw)).Px(pendingTTL).Build()).Error(); err != nil {
		return "", err
	}
	sep := "?"
	if strings.Contains(endpoint, "?") {
		sep = "&"
	}
	return endpoint + sep + q.Encode(), nil
}

// FinishOAuth completes a sign-in the browser came back from: the code is
// exchanged, the account checked against its server and saved (or
// renewed, when the same login was there already).
func (s *Service) FinishOAuth(ctx context.Context, u User, state, code string) (MailAccount, error) {
	raw, err := s.kv.Do(ctx, s.kv.B().Getdel().Key(pendingKey(state)).Build()).ToString()
	if valkey.IsValkeyNil(err) {
		return MailAccount{}, fault.New(400, "oauth_expired", "The sign-in took too long or was already used. Try again.")
	}
	if err != nil {
		return MailAccount{}, err
	}
	var p pendingSignIn
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return MailAccount{}, err
	}
	// The state is bound to whoever started: another person's browser
	// cannot finish it into their own account.
	if p.UserID != u.ID {
		return MailAccount{}, fault.New(400, "oauth_other_user", "This sign-in was started by someone else")
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {s.RedirectURI()},
		"client_id": {p.Client.ClientID}, "code_verifier": {p.Verifier}}
	if secret := s.providerSecret(p.Client.Provider); secret != "" {
		form.Set("client_secret", secret)
	}
	tok, _, err := s.tokenRequest(ctx, p.Client.TokenEndpoint, form)
	if err != nil {
		return MailAccount{}, fault.New(502, "oauth_exchange", err.Error())
	}
	sec := Secret{Refresh: tok.RefreshToken, Access: tok.AccessToken, Expires: tok.expiry()}
	if p.IMAP == nil {
		// A sign-in started before the JMAP servers' own pages went
		return MailAccount{}, ErrNoOAuth
	}
	return s.finishIMAPOAuth(ctx, u, p, tok, sec)
}

// finishIMAPOAuth saves a Gmail or Microsoft account signed in with
// their OAuth; the address is the one in the ID token, which came
// straight from the provider's token endpoint over TLS (OpenID Connect
// Core 3.1.3.7 lets a client trust it on that ground).
func (s *Service) finishIMAPOAuth(ctx context.Context, u User, p pendingSignIn, tok tokenAnswer, sec Secret) (MailAccount, error) {
	email := emailFromIDToken(tok.IDToken)
	if email == "" {
		email = p.LoginHint
	}
	im := *p.IMAP
	im.Username, im.Email = email, email
	if im.Name == "" {
		im.Name = u.Name
	}
	st := Settings{OAuth: &p.Client, IMAP: &im}
	a := MailAccount{Kind: KindIMAP, Auth: AuthOAuth, Server: im.Host, Username: email, settings: st, Provider: p.Client.Provider}
	if err := s.tryIMAP(ctx, a, sec); err != nil {
		return MailAccount{}, err
	}
	return s.save(ctx, u, KindIMAP, AuthOAuth, im.Host, email, st, sec, false)
}

// emailFromIDToken reads the email claim of a JWT without checking its
// signature (see finishIMAPOAuth for why that is sound here).
func emailFromIDToken(t string) string {
	parts := strings.Split(t, ".")
	if len(parts) != 3 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var c struct {
		Email string `json:"email"`
		UPN   string `json:"preferred_username"`
	}
	if json.Unmarshal(raw, &c) != nil {
		return ""
	}
	if c.Email != "" {
		return c.Email
	}
	if strings.Contains(c.UPN, "@") {
		return c.UPN
	}
	return ""
}

// revoke tells the server a grant is no longer wanted. Best effort: the
// local copy is deleted either way, and an unreachable server lets the
// grant expire by itself.
func (s *Service) revoke(ctx context.Context, a MailAccount, sec Secret) {
	c := a.settings.OAuth
	if c == nil || c.RevocationEndpoint == "" || sec.Refresh == "" {
		return
	}
	form := url.Values{"token": {sec.Refresh}, "token_type_hint": {"refresh_token"}, "client_id": {c.ClientID}}
	if secret := s.providerSecret(c.Provider); secret != "" {
		form.Set("client_secret", secret)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.RevocationEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if resp, err := s.http.Do(req); err == nil {
		resp.Body.Close()
	}
}

// AddWithSecret adds a JMAP mailbox signed in with a password, app
// password or API token. The secret is checked against the server
// before anything is stored.
func (s *Service) AddWithSecret(ctx context.Context, u User, input, username, secret, auth string) (MailAccount, error) {
	return s.addWithSecret(ctx, u, input, username, secret, auth, false)
}

// addWithSecret is AddWithSecret; native: the person's own Hearth Mail
// mailbox, which no mail policy refuses (SetNative).
func (s *Service) addWithSecret(ctx context.Context, u User, input, username, secret, auth string, native bool) (MailAccount, error) {
	if auth != AuthPassword && auth != AuthToken {
		return MailAccount{}, fault.New(400, "bad_auth", "Choose a password or a token")
	}
	if strings.TrimSpace(secret) == "" {
		return MailAccount{}, fault.New(400, "no_secret", "Enter the password or token")
	}
	probe, err := s.ProbeAddress(ctx, input)
	if err != nil {
		return MailAccount{}, err
	}
	if probe.Kind != KindJMAP {
		return MailAccount{}, fault.New(400, "no_jmap", "No JMAP mail server answers at this address. Add it as an IMAP account instead.")
	}
	if username == "" {
		username = probe.LoginHint
	}
	sec := Secret{Password: secret}
	if auth == AuthToken {
		sec = Secret{Token: secret}
	}
	a := MailAccount{Kind: KindJMAP, Auth: auth, Username: username}
	st := Settings{SessionURL: probe.Server + "/.well-known/jmap"}
	conn := jmap.NewHTTPConn(st.SessionURL, func(context.Context, bool) (string, error) { return authorization(a, sec), nil }, s.transport)
	sess, err := firstSession(ctx, conn)
	if errors.Is(err, jmap.ErrUnauthorized) {
		return MailAccount{}, fault.New(400, "wrong_secret", "The mail server did not accept this sign-in")
	}
	if f := busyFault(err); f != nil {
		return MailAccount{}, f
	}
	if err != nil {
		return MailAccount{}, fault.New(502, "jmap_session", err.Error())
	}
	if username == "" {
		username = sess.Username
	}
	return s.save(ctx, u, KindJMAP, auth, probe.Server, username, st, sec, native)
}

// busyWait is the longest a new mailbox's first session waits for a busy
// mail server (jmap.BusyError) before the person is told it is busy;
// busyPause is the wait when the server named none.
const (
	busyWait  = 5 * time.Second
	busyPause = time.Second
)

// firstSession opens a mailbox's session while it is being added. A mail
// server's limit on requests per sign-in is shared with the person's
// other apps (a phone, a desktop program), so it can be reached for a
// moment by no fault of the add: the session is asked once more after
// the wait the server named (busyPause if none), when that is at most
// busyWait. A longer wait is not held in the person's request.
func firstSession(ctx context.Context, conn *jmap.HTTPConn) (*jmap.Session, error) {
	sess, err := conn.Session(ctx)
	var busy *jmap.BusyError
	if !errors.As(err, &busy) || busy.After > busyWait {
		return sess, err
	}
	wait := busy.After
	if wait == 0 {
		wait = busyPause
	}
	select {
	case <-time.After(wait):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return conn.Session(ctx)
}

// busyFault is what the person is told when the mail server is still
// busy: try again, rather than a server failure that reads as broken.
func busyFault(err error) error {
	var busy *jmap.BusyError
	if !errors.As(err, &busy) {
		return nil
	}
	return fault.New(503, "mail_busy", "The mail server is busy just now. Try again in a minute.")
}

// AddIMAP adds an IMAP and SMTP mailbox signed in with a password or app
// password, after checking both servers take it.
func (s *Service) AddIMAP(ctx context.Context, u User, im IMAPSettings, password string) (MailAccount, error) {
	if s.imap == nil {
		return MailAccount{}, ErrNoIMAP
	}
	im.Host, im.SMTPHost = strings.ToLower(strings.TrimSpace(im.Host)), strings.ToLower(strings.TrimSpace(im.SMTPHost))
	im.Username, im.Email = strings.TrimSpace(im.Username), strings.TrimSpace(im.Email)
	if im.Host == "" || im.SMTPHost == "" || im.Username == "" || !emailRe.MatchString(im.Email) || password == "" {
		return MailAccount{}, fault.New(400, "imap_incomplete", "Fill in the address, the servers, the user name and the password")
	}
	if !s.cfg.AllowPrivate && (im.Security == "none" || im.SMTPSecurity == "none") {
		return MailAccount{}, fault.New(400, "imap_plain", "Mail servers are reached over TLS only")
	}
	if im.Name == "" {
		im.Name = u.Name
	}
	sec := Secret{Password: password}
	a := MailAccount{Kind: KindIMAP, Auth: AuthPassword, Server: im.Host, Username: im.Username, settings: Settings{IMAP: &im}}
	if err := s.tryIMAP(ctx, a, sec); err != nil {
		return MailAccount{}, err
	}
	return s.save(ctx, u, KindIMAP, AuthPassword, im.Host, im.Username, Settings{IMAP: &im}, sec, false)
}

// tryIMAP opens an IMAP account once and lists its folders, so a wrong
// password or server is said at once, not after saving.
func (s *Service) tryIMAP(ctx context.Context, a MailAccount, sec Secret) error {
	if s.imap == nil {
		return ErrNoIMAP
	}
	var xo XOAuth2
	if a.Auth == AuthOAuth {
		xo = func(context.Context, bool) (string, error) { return sec.Access, nil }
	}
	conn, err := s.imap(ctx, a, *a.settings.IMAP, sec, xo)
	if err != nil {
		return fault.New(400, "imap_connect", err.Error())
	}
	defer conn.Close()
	sess, err := conn.Session(ctx)
	if err == nil {
		var r *jmap.Response
		if r, err = jmap.Run(ctx, conn, jmap.Using, jmap.Call("Mailbox/get", map[string]any{"accountId": sess.MailAccount(), "ids": nil}, "m")); err == nil {
			// A refusal comes back as the call's error, not the request's.
			err = r.Get("m", nil)
		}
	}
	if err != nil {
		return fault.New(400, "imap_connect", err.Error())
	}
	return nil
}
