package sso

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/audit"
	"hearth/internal/auth"
	"hearth/internal/auth/password"
	"hearth/internal/auth/session"
	"hearth/internal/auth/tries"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/kv"
	"hearth/internal/oidc"
	"hearth/internal/users"
)

// The round trip. A browser starts at GET /auth/sso/start, which keeps
// the request's secrets (state, nonce, PKCE verifier) in Valkey under
// the state's hash, gives the browser a cookie that binds the trip to it
// (so nobody can make someone else's browser finish a sign-in they
// began: login CSRF), and sends it to the provider. The provider sends
// it back to the callback, which takes the record (once), checks the
// cookie, exchanges the code, checks the ID token, and finds or makes
// the account. A browser is then signed in at once.
//
// The native app starts with POST /auth/sso/app/start and its own
// verifier's hash (PKCE again, between the app and Hearth), opens the
// address in the system's browser sheet (ASWebAuthenticationSession,
// Custom Tabs), and the callback hands it a one-time code at
// /app/signin/sso, the app's associated link; the app trades code and
// verifier for its session. A code caught by another app is useless
// without the verifier.

// FlowTTL is how long a round trip may take: the provider's own sign-in,
// perhaps with its second step.
const FlowTTL = 10 * time.Minute

// codeTTL is how long the app's code and a link ticket wait.
const (
	codeTTL = 2 * time.Minute
	linkTTL = 10 * time.Minute
)

// confirmWithin is how recent the provider's sign-in must be for a
// confirmation round trip (its auth_time).
const confirmWithin = 5 * time.Minute

// flowRec is a round trip's record in Valkey.
type flowRec struct {
	Verifier string `json:"v"`
	Nonce    string `json:"n"`
	Next     string `json:"next,omitempty"`
	// Bind is the SHA-256 of the browser's cookie (web); Challenge the
	// app's verifier's (app).
	Bind      string `json:"b,omitempty"`
	App       bool   `json:"app,omitempty"`
	Challenge string `json:"c,omitempty"`
	// Confirm is the session a confirmation is for, and its account.
	Confirm string `json:"cf,omitempty"`
	UserID  int64  `json:"u,omitempty"`
	// Request is a SAML request's ID, which the answer must name.
	Request string `json:"rq,omitempty"`
}

// signinRec is what a provider sign-in established, waiting for the
// app's exchange (a code) or the person's password (a link ticket).
type signinRec struct {
	UserID    int64  `json:"u"`
	MFA       bool   `json:"m,omitempty"`
	SID       string `json:"s,omitempty"`
	App       bool   `json:"app,omitempty"`
	Challenge string `json:"c,omitempty"`
	// For a link: the provider's subject, the refresh token (sealed) and
	// the groups the claim names.
	Issuer  string   `json:"i,omitempty"`
	Subject string   `json:"sub,omitempty"`
	Refresh []byte   `json:"r,omitempty"`
	Values  []string `json:"g,omitempty"`
	// Over: the groups claim overflowed (Entra's groups overage); the
	// mapped groups stay as they are.
	Over bool   `json:"o,omitempty"`
	Next string `json:"next,omitempty"`
}

func hashHex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func randomToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func flowKey(state string) string { return kv.Prefix + "sso:flow:" + hashHex(state) }
func codeKey(code string) string  { return kv.Prefix + "sso:code:" + hashHex(code) }
func linkKey(t string) string     { return kv.Prefix + "sso:link:" + hashHex(t) }

// put stores a record under key for ttl, never over another.
func (s *Service) put(ctx context.Context, key string, v any, ttl time.Duration) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.d.KV.Do(ctx, s.d.KV.B().Set().Key(key).Value(string(b)).Nx().Px(ttl).Build()).Error()
}

// take reads and deletes a record (once, even when two requests race);
// false when there is none.
func (s *Service) take(ctx context.Context, key string, v any) (bool, error) {
	raw, err := s.d.KV.Do(ctx, s.d.KV.B().Getdel().Key(key).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(raw, v)
}

// peek reads a record without using it up.
func (s *Service) peek(ctx context.Context, key string, v any) (bool, error) {
	raw, err := s.d.KV.Do(ctx, s.d.KV.B().Get().Key(key).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(raw, v)
}

// StartOptions are what a round trip is for.
type StartOptions struct {
	// Next is where a browser lands after signing in (a path of this
	// space, checked by the caller).
	Next string
	// App: the native app's trip, bound by Challenge (the base64url
	// SHA-256 of the app's own verifier).
	App       bool
	Challenge string
	// Confirm: a signed-in browser proving it is still the person, by a
	// fresh sign-in at the provider.
	Confirm *session.Session
}

// Begin starts a round trip: the provider's address and, for a browser,
// the value of the cookie that binds it.
func (s *Service) Begin(ctx context.Context, o StartOptions) (to, bind string, err error) {
	a := s.on(ctx)
	if a == nil {
		return "", "", errOff
	}
	if o.App && len(o.Challenge) != 43 {
		return "", "", fault.Invalid("challenge", "A PKCE S256 challenge is required")
	}
	if a.sp != nil {
		return s.beginSAML(ctx, a, o)
	}
	st := oidc.NewStart()
	rec := flowRec{Verifier: st.Verifier, Nonce: st.Nonce, Next: o.Next, App: o.App, Challenge: o.Challenge}
	if !o.App {
		bind = randomToken()
		rec.Bind = hashHex(bind)
	}
	if o.Confirm != nil {
		rec.Confirm, rec.UserID = o.Confirm.ID, o.Confirm.UserID
	}
	to, err = a.client.AuthURL(ctx, st, oidc.AuthOptions{Fresh: o.Confirm != nil})
	if err != nil {
		s.d.Log.WarnContext(ctx, "sso: the provider did not answer", "err", err)
		return "", "", errUnavailable
	}
	if err := s.put(ctx, flowKey(st.State), rec, FlowTTL); err != nil {
		return "", "", err
	}
	return to, bind, nil
}

var errUnavailable = fault.New(503, "sso_unavailable", "Your organisation's sign-in is not available right now")

// Refusal codes the browser's sign-in page shows (?sso=<code>).
const (
	CodeExpired   = "expired"
	CodeCancelled = "cancelled"
	CodeFailed    = "failed"
	CodeNoAccount = "no_account"
	CodeDisabled  = "account_disabled"
	CodeOff       = "off"
	CodeOther     = "other_account"
	CodeTooMany   = "too_many"
	// CodeUnavailable: the provider could not be reached.
	CodeUnavailable = "unavailable"
)

// Outcome is where the callback sends the browser, and the session it
// made (nil for none).
type Outcome struct {
	Next   string
	Result *auth.Result
}

// Paths the callback sends to (the web app's pages).
const (
	// DonePath closes the confirmation's window (or goes home).
	DonePath = "/signin/sso/done"
	// LinkPath asks for the password once, the ticket after #.
	LinkPath = "/signin/sso/link"
	// AppPath is the app's associated link: ?c=<code>, ?l=<ticket> or
	// ?e=<refusal>.
	AppPath = "/app/signin/sso"
)

// refused is the outcome of a refusal: the sign-in page with its code,
// or the app's link with it.
func refused(app bool, code string) Outcome {
	if app {
		return Outcome{Next: AppPath + "?e=" + code}
	}
	return Outcome{Next: "/?sso=" + code}
}

// Callback finishes a round trip from the provider's answer (query) and
// the browser's binding cookie. Every refusal lands on a page that says
// why in a word; nothing about the provider's answer is echoed.
func (s *Service) Callback(ctx context.Context, c auth.Client, query url.Values, cookie string) (Outcome, error) {
	var rec flowRec
	// The state is a one-time token: counted as one (internal/auth
	// Ticket), and good only in the browser that began the trip.
	err := s.d.Auth.Ticket(ctx, c, tries.SSO, errGone, func() (bool, error) {
		if query.Get("state") == "" {
			return false, nil
		}
		ok, err := s.take(ctx, flowKey(query.Get("state")), &rec)
		bound := rec.App || (cookie != "" && subtle.ConstantTimeCompare([]byte(hashHex(cookie)), []byte(rec.Bind)) == 1)
		return ok && bound, err
	})
	if f, ok := fault.As(err); ok && f.Status == 429 {
		return refused(false, CodeTooMany), nil
	}
	if errors.Is(err, errGone) {
		return refused(false, CodeExpired), nil
	}
	if err != nil {
		return Outcome{}, err
	}
	a := s.on(ctx)
	if a == nil || a.client == nil {
		return refused(rec.App, CodeOff), nil
	}
	if e := query.Get("error"); e != "" {
		code := CodeFailed
		if e == "access_denied" || e == "login_required" || e == "interaction_required" {
			code = CodeCancelled
		}
		return refused(rec.App, code), nil
	}
	tokens, id, err := a.client.Exchange(ctx, query.Get("code"), oidc.Start{Nonce: rec.Nonce, Verifier: rec.Verifier})
	if err != nil {
		s.d.Log.WarnContext(ctx, "sso: the sign-in was not accepted", "err", err)
		if errors.Is(err, oidc.ErrUnavailable) {
			return refused(rec.App, CodeUnavailable), nil
		}
		return refused(rec.App, CodeFailed), nil
	}
	claims := id.Claims
	if tokens.AccessToken != "" {
		// Profile claims are often in UserInfo only (Zitadel without
		// "user info inside the ID token"); the ID token's win.
		if ui, err := a.client.UserInfo(ctx, tokens.AccessToken, id.Subject); err != nil {
			s.d.Log.WarnContext(ctx, "sso: userinfo not read", "err", err)
		} else {
			merged := oidc.Claims{}
			for k, v := range ui {
				merged[k] = v
			}
			for k, v := range claims {
				merged[k] = v
			}
			claims = merged
		}
	}
	refresh, err := s.sealRefresh(a, tokens.RefreshToken)
	if err != nil {
		return Outcome{}, err
	}
	si := signin{Subject: id.Subject, SID: id.SID, AuthTime: id.AuthTime, Claims: claims, Refresh: refresh,
		MFA: a.row.TrustMfa && (slices.Contains(id.AMR, "mfa") || slices.Contains(oidc.Claims(claims).Values("amr"), "mfa"))}
	return s.finish(ctx, c, a, rec, si)
}

// signin is what the provider's sign-in established about the person,
// whichever the protocol (an OpenID Connect ID token, a SAML assertion).
type signin struct {
	// Subject is the person's stable name at the provider (sub, the
	// NameID); SID the provider's session (sid, the SessionIndex).
	Subject, SID string
	// AuthTime is when the provider signed the person in.
	AuthTime time.Time
	// Claims are the claims or attributes the settings' names read.
	Claims oidc.Claims
	// MFA: the provider says it asked a second step, and the admins
	// count that.
	MFA bool
	// Refresh is the sealed refresh token to keep (OpenID Connect with
	// offline_access only).
	Refresh []byte
}

// finish ends a round trip either protocol made: a confirmation, a
// refusal, a link ticket, the app's code, or a browser signed in.
func (s *Service) finish(ctx context.Context, c auth.Client, a *active, rec flowRec, si signin) (Outcome, error) {
	if rec.Confirm != "" {
		return s.confirmed(ctx, a, rec, si)
	}
	uid, ticket, code, err := s.resolve(ctx, a, si, rec)
	if err != nil {
		return Outcome{}, err
	}
	mfa, sid := si.MFA, si.SID
	switch {
	case code != "":
		return refused(rec.App, code), nil
	case ticket != "":
		if rec.App {
			return Outcome{Next: AppPath + "?l=" + ticket}, nil
		}
		return Outcome{Next: LinkPath + "#" + ticket}, nil
	case rec.App:
		appCode := randomToken()
		if err := s.put(ctx, codeKey(appCode), signinRec{UserID: uid, MFA: mfa, SID: sid, App: true, Challenge: rec.Challenge}, codeTTL); err != nil {
			return Outcome{}, err
		}
		return Outcome{Next: AppPath + "?c=" + appCode}, nil
	}
	res, err := s.d.Auth.SignInSSO(ctx, c, uid, mfa, sid)
	if f, ok := fault.As(err); ok && f.Status < 500 {
		return refused(false, f.Code), nil
	}
	if err != nil {
		return Outcome{}, err
	}
	next := rec.Next
	if next == "" {
		next = "/"
	}
	return Outcome{Next: next, Result: &res}, nil
}

// refreshContext binds a sealed refresh token to its purpose.
const refreshContext = "sso:refresh"

// sealRefresh seals a refresh token worth keeping: only with
// offline_access (keepsRefresh); nil otherwise.
func (s *Service) sealRefresh(a *active, token string) ([]byte, error) {
	if token == "" || !a.keepsRefresh() {
		return nil, nil
	}
	return s.d.Box.Seal([]byte(token), refreshContext)
}

// confirmed finishes a confirmation round trip: the provider signed the
// same person in just now.
func (s *Service) confirmed(ctx context.Context, a *active, rec flowRec, si signin) (Outcome, error) {
	done := Outcome{Next: DonePath + "?ok=0"}
	q := store.New(s.d.Pool)
	link, err := q.LinkOfUser(ctx, store.LinkOfUserParams{Issuer: a.row.Issuer, UserID: rec.UserID})
	if db.NotFound(err) || (err == nil && link.Subject != si.Subject) {
		return done, nil
	}
	if err != nil {
		return Outcome{}, err
	}
	if si.AuthTime.IsZero() || time.Since(si.AuthTime) > confirmWithin {
		return done, nil
	}
	sess, err := s.d.Auth.Sessions().Find(ctx, rec.UserID, rec.Confirm)
	if err != nil || sess == nil {
		return done, err
	}
	if si.Refresh != nil {
		if err := q.SetLinkRefresh(ctx, store.SetLinkRefreshParams{ID: link.ID, RefreshEnc: si.Refresh}); err != nil {
			return Outcome{}, err
		}
	}
	if err := s.d.Auth.ConfirmSSO(ctx, sess); err != nil {
		return Outcome{}, err
	}
	return Outcome{Next: DonePath + "?ok=1"}, nil
}

// resolve finds or makes the account of a provider's sign-in: the linked
// one (enabled again if only the provider had disabled it), else the
// open invitation of the verified address, else (accounts made at first
// sign-in) a new one. An existing account with that verified address is
// linked only once its owner gives its password (a ticket), or at once
// when the directory made it without one. A code is a refusal.
func (s *Service) resolve(ctx context.Context, a *active, si signin, rec flowRec) (uid int64, ticket, code string, err error) {
	q := store.New(s.d.Pool)
	claims, refresh := si.Claims, si.Refresh
	values := claims.Values(a.row.ClaimGroups)
	if a.row.ClaimGroups == "" {
		values = nil
	}
	over := a.row.ClaimGroups != "" && groupsOverflowed(claims, a.row.ClaimGroups)
	if over {
		s.d.Log.WarnContext(ctx, "sso: the groups claim overflowed; mapped groups left as they are")
	}
	link, err := q.LinkBySubject(ctx, store.LinkBySubjectParams{Issuer: a.row.Issuer, Subject: si.Subject})
	switch {
	case err == nil:
		if link.DisabledAt != nil {
			if link.DisabledBy == nil || *link.DisabledBy != "provider" {
				return 0, "", CodeDisabled, nil
			}
			if _, err := s.d.Users.EnableByProvider(ctx, link.UserID); err != nil {
				return 0, "", "", err
			}
		}
		if refresh == nil {
			refresh = link.RefreshEnc // the provider gave no new one: keep asking with the old
		}
		if err := q.TouchLink(ctx, store.TouchLinkParams{ID: link.ID, RefreshEnc: refresh}); err != nil {
			return 0, "", "", err
		}
		return link.UserID, "", "", s.syncGroups(ctx, a, link.UserID, values, over)
	case !db.NotFound(err):
		return 0, "", "", err
	}
	email := claims.String(a.row.ClaimEmail)
	verified := a.emailVerified(claims, email)
	if verified {
		row, err := q.AccountByEmail(ctx, email)
		switch {
		case err == nil:
			// The address is an account's already: linked only by its
			// owner's password, never by the address alone, but for the
			// directory's own accounts (directoryMade).
			if row.Kind == users.KindGuest {
				return 0, "", CodeNoAccount, nil
			}
			made := false
			if row.PasswordHash == password.None {
				if made, err = s.directoryMade(ctx, q, row); err != nil {
					return 0, "", "", err
				}
				if !made {
					return 0, "", CodeNoAccount, nil
				}
			}
			if _, err := q.LinkOfUser(ctx, store.LinkOfUserParams{Issuer: a.row.Issuer, UserID: row.ID}); err == nil {
				return 0, "", CodeOther, nil
			} else if !db.NotFound(err) {
				return 0, "", "", err
			}
			if row.DisabledAt != nil {
				return 0, "", CodeDisabled, nil
			}
			if made {
				if err := s.linkMade(ctx, a, row, si.Subject, refresh); err != nil {
					return 0, "", "", err
				}
				return row.ID, "", "", s.syncGroups(ctx, a, row.ID, values, over)
			}
			ticket := randomToken()
			err := s.put(ctx, linkKey(ticket), signinRec{UserID: row.ID, MFA: si.MFA, SID: si.SID, App: rec.App, Challenge: rec.Challenge,
				Issuer: a.row.Issuer, Subject: si.Subject, Refresh: refresh, Values: values, Over: over, Next: rec.Next}, linkTTL)
			return 0, ticket, "", err
		case !db.NotFound(err):
			return 0, "", "", err
		}
	} else {
		email = "" // an address the provider does not vouch for is not kept
	}
	_, want := a.managedGroups(values)
	x := users.External{Username: claims.String(a.row.ClaimUsername), Email: email, DisplayName: claims.String(a.row.ClaimName), GroupIDs: want}
	how := "invite"
	x.Link = func(q *store.Queries, userID int64) error {
		_, err := q.CreateLink(ctx, store.CreateLinkParams{UserID: userID, Issuer: a.row.Issuer, Subject: si.Subject, LinkedBy: how, RefreshEnc: refresh})
		return err
	}
	if verified {
		u, err := s.d.Users.AcceptInviteExternal(ctx, x)
		if err == nil {
			return u.ID, "", "", nil
		}
		if !errors.Is(err, users.ErrNoInvite) {
			return 0, "", "", err
		}
	}
	if a.row.Accounts != AccountsCreate {
		return 0, "", CodeNoAccount, nil
	}
	how = "created"
	u, err := s.d.Users.CreateExternal(ctx, x)
	if f, ok := fault.As(err); ok && f.Status < 500 {
		s.d.Log.WarnContext(ctx, "sso: the account could not be made", "code", f.Code)
		return 0, "", CodeNoAccount, nil
	}
	return u.ID, "", "", err
}

// directoryMade says whether an account without a password may be linked
// by the provider's verified address alone: one the organisation's
// directory keeps (internal/scim), whose way in the provider is. Never an
// admin's, and never one with a second step of its own, which a link
// would walk around (ConfirmLink).
func (s *Service) directoryMade(ctx context.Context, q *store.Queries, row store.User) (bool, error) {
	if row.IsAdmin {
		return false, nil
	}
	if _, err := q.SCIMUser(ctx, row.ID); err != nil {
		return false, errOr(err, nil)
	}
	second, err := s.d.Auth.OwnSecondStep(ctx, row.ID)
	return !second, err
}

// linkMade links a directory's account to the provider's subject at its
// first sign-in there.
func (s *Service) linkMade(ctx context.Context, a *active, row store.User, subject string, refresh []byte) error {
	return db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if _, err := q.CreateLink(ctx, store.CreateLinkParams{UserID: row.ID, Issuer: a.row.Issuer, Subject: subject, LinkedBy: "email", RefreshEnc: refresh}); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Actor{ID: row.ID, Name: row.Username}, audit.IdentityLinked, audit.UserTarget(row.ID, row.Username),
			map[string]any{"how": "directory", "provider": a.row.Name})
	})
}

// syncGroups makes the mapped groups follow the claim; over leaves them
// as they are (the claim did not say).
func (s *Service) syncGroups(ctx context.Context, a *active, userID int64, values []string, over bool) error {
	if over {
		return nil
	}
	managed, want := a.managedGroups(values)
	return s.d.Users.SyncProviderGroups(ctx, userID, managed, want)
}

// LinkAccount is what the link page shows: the account's username and the
// provider's name. Not found when the ticket is gone.
type LinkAccount struct {
	Username string `json:"username"`
	Provider string `json:"provider"`
	// SecondStep: the account has an authenticator app or a passkey, so
	// linking asks for a code beside the password (ConfirmLink).
	SecondStep bool `json:"secondStep,omitempty"`
}

var errTicket = fault.New(404, "sso_link_gone", "Sign in through your organisation again")

// errGone is a one-time token that is unknown, used or expired (counted
// by auth.Ticket).
var errGone = errors.New("sso: no such round trip")

// ticket reads a one-time token's record (take: and uses it up),
// counted as a token Hearth checks.
func (s *Service) ticket(ctx context.Context, c auth.Client, key string, take bool, v any, also func() bool) error {
	return s.d.Auth.Ticket(ctx, c, tries.SSO, errTicket, func() (bool, error) {
		read := s.peek
		if take {
			read = s.take
		}
		ok, err := read(ctx, key, v)
		return ok && (also == nil || also()), err
	})
}

// Link reads a link ticket for its page.
func (s *Service) Link(ctx context.Context, c auth.Client, ticket string) (LinkAccount, error) {
	var rec signinRec
	if err := s.ticket(ctx, c, linkKey(ticket), false, &rec, nil); err != nil {
		return LinkAccount{}, err
	}
	a := s.on(ctx)
	if a == nil {
		return LinkAccount{}, errOff
	}
	row, err := store.New(s.d.Pool).GetUser(ctx, rec.UserID)
	if err != nil {
		return LinkAccount{}, errOr(err, errTicket)
	}
	second, err := s.d.Auth.OwnSecondStep(ctx, row.ID)
	if err != nil {
		return LinkAccount{}, err
	}
	return LinkAccount{Username: row.Username, Provider: a.row.Name, SecondStep: second}, nil
}

func errOr(err, other error) error {
	if err != nil && !db.NotFound(err) {
		return err
	}
	return other
}

// ConfirmLink links an existing account to the provider's subject once
// its owner gave its password (counted as a password try), and signs in.
// The app's ticket needs its verifier too.
//
// From the link on the provider alone signs this account in, so the link
// asks for everything a sign-in to the account asks: with an
// authenticator app or a passkey set up, the password is not enough and
// code is a code from the app or a backup code (auth
// CheckAccountSecondStep). Without that, someone holding the password
// and a provider identity with the same verified address walked around
// the account's second step for good (the identity audit of 2026-12-04).
func (s *Service) ConfirmLink(ctx context.Context, c auth.Client, ticket, password, code, verifier string) (auth.Result, error) {
	var rec signinRec
	err := s.ticket(ctx, c, linkKey(ticket), false, &rec, func() bool {
		return rec.App == c.App && (!rec.App || subtle.ConstantTimeCompare([]byte(oidc.Challenge(verifier)), []byte(rec.Challenge)) == 1)
	})
	if err != nil {
		return auth.Result{}, err
	}
	a := s.on(ctx)
	if a == nil || a.row.Issuer != rec.Issuer {
		return auth.Result{}, errOff
	}
	if err := s.d.Auth.CheckAccountPassword(ctx, c, rec.UserID, password); err != nil {
		return auth.Result{}, err
	}
	second, err := s.d.Auth.OwnSecondStep(ctx, rec.UserID)
	if err != nil {
		return auth.Result{}, err
	}
	if second {
		if err := s.d.Auth.CheckAccountSecondStep(ctx, c, rec.UserID, code); err != nil {
			return auth.Result{}, err
		}
	}
	// The ticket is used up only by the right password: two tabs racing
	// end with one link (the table's unique keys) and one refusal.
	if ok, err := s.take(ctx, linkKey(ticket), &rec); err != nil || !ok {
		return auth.Result{}, errOr(err, errTicket)
	}
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		row, err := q.GetUser(ctx, rec.UserID)
		if err != nil {
			return err
		}
		if _, err := q.CreateLink(ctx, store.CreateLinkParams{UserID: rec.UserID, Issuer: rec.Issuer, Subject: rec.Subject, LinkedBy: "email", RefreshEnc: rec.Refresh}); err != nil {
			if db.IsUniqueViolation(err) {
				return errTicket
			}
			return err
		}
		return audit.Record(ctx, q, audit.Actor{ID: row.ID, Name: row.Username}, audit.IdentityLinked, audit.UserTarget(row.ID, row.Username),
			map[string]any{"how": "verified_email", "provider": a.row.Name})
	})
	if err != nil {
		return auth.Result{}, err
	}
	s.d.Auth.NotifySecurity(ctx, rec.UserID, "Your account was linked to "+a.row.Name)
	if err := s.syncGroups(ctx, a, rec.UserID, rec.Values, rec.Over); err != nil {
		return auth.Result{}, err
	}
	return s.d.Auth.SignInSSO(ctx, c, rec.UserID, rec.MFA, rec.SID)
}

var errCode = fault.New(401, "sso_code_refused", "Sign in through your organisation again")

// AppExchange trades the app's one-time code and its verifier for the
// app's session.
func (s *Service) AppExchange(ctx context.Context, c auth.Client, code, verifier string) (auth.Result, error) {
	if !c.App {
		return auth.Result{}, auth.ErrAppOnly
	}
	var rec signinRec
	err := s.d.Auth.Ticket(ctx, c, tries.SSO, errCode, func() (bool, error) {
		ok, err := s.take(ctx, codeKey(code), &rec)
		return ok && rec.App && subtle.ConstantTimeCompare([]byte(oidc.Challenge(verifier)), []byte(rec.Challenge)) == 1, err
	})
	if err != nil {
		return auth.Result{}, err
	}
	return s.d.Auth.SignInSSO(ctx, c, rec.UserID, rec.MFA, rec.SID)
}

// SignOutTo is where a browser goes after Hearth's sign-out of a session
// that signed in through the provider, when the admins chose to sign out
// there too ("" otherwise).
func (s *Service) SignOutTo(ctx context.Context, sess *session.Session) string {
	if sess == nil || !sess.ViaSSO() || sess.App {
		return ""
	}
	a := s.on(ctx)
	if a == nil || !a.row.SignoutProvider {
		return ""
	}
	if a.sp != nil {
		return s.samlSignOut(ctx, a, sess)
	}
	to, err := a.client.EndSessionURL(ctx, s.d.Origin+"/")
	if err != nil {
		s.d.Log.WarnContext(ctx, "sso: no sign-out address", "err", err)
		return ""
	}
	return to
}

// CanConfirm says whether a signed-in person can confirm through the
// provider (their account is linked to it, and it is on): the name to
// show, or "".
func (s *Service) CanConfirm(ctx context.Context, userID int64) string {
	a := s.on(ctx)
	if a == nil {
		return ""
	}
	if _, err := store.New(s.d.Pool).LinkOfUser(ctx, store.LinkOfUserParams{Issuer: a.row.Issuer, UserID: userID}); err != nil {
		return ""
	}
	return a.row.Name
}
