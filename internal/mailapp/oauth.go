package mailapp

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
	"strings"
	"sync"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jmap"
	"hearth/internal/kv"
)

// Signing in to a mailbox with the mail server's own page: the OAuth 2.0
// authorisation code flow with PKCE (RFC 6749, 7636). Hearth never sees
// the mail password and the server can revoke the grant on its own.
//
// How Hearth names itself to a server is decided from the server's
// metadata (RFC 8414) and the settings, never by trial and error:
//   - a client registered for Hearth (MAIL_OAUTH_CLIENTS, by issuer), for
//     servers that accept only registered clients (Hearth Mail);
//   - the client ID metadata document: the client_id is the URL of
//     /api/v1/mail/oauth/client.json, which the server reads (Stalwart);
//   - dynamic client registration (RFC 7591), once per issuer, kept in
//     mail_oauth_clients;
//   - none of those: the server offers no OAuth for apps, and the person
//     uses a password or token.
//
// Gmail and Microsoft over IMAP use their own OAuth (XOAUTH2) when Hearth
// has a client for them (MAIL_GOOGLE_*, MAIL_MICROSOFT_*).

// Scope asked of JMAP servers: mail, and a refresh token.
const jmapScope = "urn:ietf:params:oauth:scope:mail offline_access"

// ErrNoOAuth: the server has no OAuth sign-in for apps.
var ErrNoOAuth = fault.New(400, "no_oauth", "This mail server does not let apps sign in with its own page. Use a password or an app password.")

// serverMeta is the part of RFC 8414 metadata Hearth uses.
type serverMeta struct {
	Issuer                 string `json:"issuer"`
	AuthorizationEndpoint  string `json:"authorization_endpoint"`
	TokenEndpoint          string `json:"token_endpoint"`
	RevocationEndpoint     string `json:"revocation_endpoint"`
	RegistrationEndpoint   string `json:"registration_endpoint"`
	MetadataDocumentClient bool   `json:"client_id_metadata_document_supported"`
	base                   string
}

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

var (
	metaMu    sync.Mutex
	metaCache = map[string]struct {
		m  serverMeta
		at time.Time
	}{}
)

// metadata fetches a server's OAuth metadata, cached for an hour (every
// renewal needs the token endpoint, which is kept on the account anyway).
func (s *Service) metadata(ctx context.Context, base string) (serverMeta, error) {
	metaMu.Lock()
	if c, ok := metaCache[base]; ok && time.Since(c.at) < time.Hour {
		metaMu.Unlock()
		return c.m, nil
	}
	metaMu.Unlock()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/.well-known/oauth-authorization-server", nil)
	if err != nil {
		return serverMeta{}, err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return serverMeta{}, ErrNoOAuth
	}
	defer resp.Body.Close()
	var m serverMeta
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m) != nil ||
		m.AuthorizationEndpoint == "" || m.TokenEndpoint == "" {
		return serverMeta{}, ErrNoOAuth
	}
	m.base = base
	if m.Issuer == "" {
		m.Issuer = base
	}
	metaMu.Lock()
	metaCache[base] = struct {
		m  serverMeta
		at time.Time
	}{m, time.Now()}
	metaMu.Unlock()
	return m, nil
}

// clientChoice is the client_id Hearth uses with a server, registering
// first where the server wants that.
func (s *Service) clientChoice(ctx context.Context, m serverMeta) (string, error) {
	if id, ok := s.cfg.OAuthClients[strings.TrimRight(m.Issuer, "/")]; ok {
		return id, nil
	}
	if m.MetadataDocumentClient {
		return s.ClientMetadataURL(), nil
	}
	if m.RegistrationEndpoint == "" {
		return "", ErrNoOAuth
	}
	q := store.New(s.pool)
	if id, err := q.MailOAuthClient(ctx, m.Issuer); err == nil {
		return id, nil
	}
	return s.register(ctx, m)
}

// register is dynamic client registration (RFC 7591), once per issuer.
func (s *Service) register(ctx context.Context, m serverMeta) (string, error) {
	host := strings.TrimPrefix(strings.TrimPrefix(s.origin, "https://"), "http://")
	body, _ := json.Marshal(map[string]any{
		"client_name": "Hearth (" + host + ")", "client_uri": s.origin + "/",
		"redirect_uris": []string{s.RedirectURI()}, "grant_types": []string{"authorization_code", "refresh_token"},
		"response_types": []string{"code"}, "token_endpoint_auth_method": "none", "scope": jmapScope,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.RegistrationEndpoint, strings.NewReader(string(body)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := s.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("the mail server is not reachable: %w", err)
	}
	defer resp.Body.Close()
	var out struct {
		ClientID string `json:"client_id"`
	}
	if resp.StatusCode/100 != 2 || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out) != nil || out.ClientID == "" {
		return "", fault.New(502, "oauth_register", "The mail server did not register Hearth as an app")
	}
	if err := store.New(s.pool).SaveMailOAuthClient(ctx, store.SaveMailOAuthClientParams{Issuer: m.Issuer, ClientID: out.ClientID}); err != nil {
		return "", err
	}
	return out.ClientID, nil
}

// RedirectURI is where servers send the browser back.
func (s *Service) RedirectURI() string { return s.origin + "/api/v1/mail/oauth/callback" }

// ClientMetadataURL is the client ID metadata document's address, which
// is the client_id itself.
func (s *Service) ClientMetadataURL() string { return s.origin + "/api/v1/mail/oauth/client.json" }

// ClientMetadata is the document servers read to learn about Hearth.
func (s *Service) ClientMetadata() map[string]any {
	return map[string]any{
		"client_id": s.ClientMetadataURL(), "client_name": "Hearth", "client_uri": s.origin + "/",
		"redirect_uris": []string{s.RedirectURI()}, "grant_types": []string{"authorization_code", "refresh_token"},
		"response_types": []string{"code"}, "token_endpoint_auth_method": "none", "scope": jmapScope,
	}
}

// providerSecret is the client secret of google or microsoft (they want
// one even with PKCE); empty for mail servers' own OAuth.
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
	Base      string        `json:"b,omitempty"`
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

// StartOAuth begins signing in to a mailbox and returns the address to
// send the browser to. input is what the person typed (an address or a
// server); provider is google or microsoft for their IMAP OAuth. fresh
// asks the server for its sign-in form even when the browser is signed in
// there already, so a second mailbox on one server can be added.
func (s *Service) StartOAuth(ctx context.Context, u User, input, provider string, fresh bool) (string, error) {
	state, verifier := randomToken(), randomToken()
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{"response_type": {"code"}, "redirect_uri": {s.RedirectURI()}, "state": {state},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
	p := pendingSignIn{UserID: u.ID, Verifier: verifier}
	var endpoint string
	if provider != "" {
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
		endpoint = pr.auth
		q.Set("scope", pr.scope)
		for k, v := range pr.extra {
			q[k] = v
		}
	} else {
		probe, err := s.ProbeAddress(ctx, input)
		if err != nil {
			return "", err
		}
		if probe.Kind != KindJMAP || !probe.OAuth {
			return "", ErrNoOAuth
		}
		m, err := s.metadata(ctx, probe.Server)
		if err != nil {
			return "", err
		}
		id, err := s.clientChoice(ctx, m)
		if err != nil {
			return "", err
		}
		p.Base, p.LoginHint = probe.Server, probe.LoginHint
		p.Client = OAuthClient{Issuer: m.Issuer, ClientID: id, TokenEndpoint: m.TokenEndpoint, RevocationEndpoint: m.RevocationEndpoint}
		endpoint = m.AuthorizationEndpoint
		q.Set("scope", jmapScope)
	}
	q.Set("client_id", p.Client.ClientID)
	if p.LoginHint != "" {
		q.Set("login_hint", p.LoginHint)
	}
	if fresh {
		q.Set("prompt", "login")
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
	if p.IMAP != nil {
		return s.finishIMAPOAuth(ctx, u, p, tok, sec)
	}
	st := Settings{SessionURL: p.Base + "/.well-known/jmap", OAuth: &p.Client}
	// Who signed in: the session's username.
	conn := jmap.NewHTTPConn(st.SessionURL, func(context.Context, bool) (string, error) { return "Bearer " + sec.Access, nil }, s.transport)
	sess, err := firstSession(ctx, conn)
	if err != nil {
		if f := busyFault(err); f != nil {
			return MailAccount{}, f
		}
		return MailAccount{}, fault.New(502, "jmap_session", "The mail server accepted the sign-in but its mailbox did not open: "+err.Error())
	}
	return s.save(ctx, u, KindJMAP, AuthOAuth, p.Base, sess.Username, st, sec, false)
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
