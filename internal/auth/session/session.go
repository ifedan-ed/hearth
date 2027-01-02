// Package session keeps browser sign-ins in Valkey, so every instance sees
// the same sessions and a sign-out or revocation takes effect everywhere at
// once.
//
// The browser holds a random 256-bit token in a cookie; Valkey holds only
// its SHA-256 (the session's ID), so a copy of Valkey's data does not let
// anyone sign in. Each session ends after a stretch unused (Idle) and in
// any case some time after sign-in (Max). A session is "pending" between
// the password and the second factor: it lives five minutes and opens
// nothing but the two-factor endpoints.
//
// The phone app's sessions (App) are the same records with another
// lifetime: they end only after AppIdle unused, never at a fixed time after
// sign-in, because a person's own phone should stay signed in for as long as
// it is used (Maintainer's rule for every app). The app sends its token as a
// Bearer header instead of a cookie (internal/httpapi).
//
// A web view's session (Parent set) is a browser session the app opened
// for its own web screens with a one-time ticket (internal/auth,
// webticket.go): a cookie like any browser's, with the browser
// lifetimes, that ends at the latest with the app session it came from.
package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/fault"
	"hearth/internal/kv"
	"hearth/internal/orgpolicy"
)

// States of a session.
const (
	// Pending: the password was right, the second factor is still due.
	Pending = "pending"
	// Full: signed in.
	Full = "full"
	// Setup: signed in as far as the account's own ways go, but a
	// two-factor policy's grace period is over (docs/plans/
	// organisations.md, O2): it opens nothing but setting up a way, and
	// lives SetupTTL.
	Setup = "setup"
)

// How a session was signed in (Session.Method). The names are stored in
// sessions and shown in the sessions list, so they never change.
const (
	SigninPassword           = "password"
	SigninPasswordTOTP       = "password+totp"
	SigninPasswordBackupCode = "password+backup_code"
	SigninPasswordPasskey    = "password+passkey"
	// SigninPasskey: a passkey alone, which must verify the person (PIN,
	// fingerprint, face), so it stands for both factors.
	SigninPasskey = "passkey"
	// SigninEmailCode: a code mailed to the account's address
	// (auth/guestcode.go): the only way a guest signs in, and a member's
	// way in without the password when the admins allow it.
	SigninEmailCode = "email_code"
	// A member's emailed code in place of the password (auth/guestcode.go),
	// then the account's own second step: mail replaces the password,
	// never an authenticator app or a passkey.
	SigninEmailCodeTOTP       = "email_code+totp"
	SigninEmailCodeBackupCode = "email_code+backup_code"
	SigninEmailCodePasskey    = "email_code+passkey"
	// SigninPasswordEmailCode: the password, then a code mailed to the
	// account's proven address (a way a two-factor policy may count,
	// O2). It proves the mailbox only, so SecondFactor stays false.
	SigninPasswordEmailCode = "password+email_code"
	// SigninSSO: through the organisation's identity provider (internal/
	// sso). What the provider asked is the provider's; for Hearth it is
	// one step.
	SigninSSO = "sso"
	// SigninSSOMFA: through the provider, which says it asked a second
	// step (its amr claim), and the admins chose to count that.
	SigninSSOMFA = "sso+mfa"
	// SigninKerberos: a Kerberos ticket from the computer's own sign-in
	// (internal/kerbsignin), which stands for the password: the account's
	// second step follows as after a password ("kerberos+totp" and the
	// rest, WithSecond).
	SigninKerberos = "kerberos"
	// SigninKerberosStrong: a Kerberos ticket the admins count as both
	// factors (smart cards, Windows Hello for Business): no second step,
	// and a two-factor policy is met.
	SigninKerberosStrong = "kerberos+strong"
)

// PendingTTL is how long a pending session waits for the second factor.
const PendingTTL = 5 * time.Minute

// SetupTTL is how long a setup session waits for a way to be set up:
// longer than a code, enough to install an authenticator app.
const SetupTTL = 15 * time.Minute

// Due is a two-factor policy's grace period as it stood at sign-in: the
// sign-ins left after this one and when it ends. The web asks once, in a
// dialog, to set a way up now (O2).
type Due struct {
	Signins int       `json:"signins"`
	Until   time.Time `json:"until"`
}

// Limits are an organisation's session limits for one person
// (docs/plans/organisations.md, O3; internal/orgpolicy): minutes unused
// and hours after sign-in, 0 for none. A browser's session ends at the
// shorter of these and the store's own; an app's session is never ended
// by them (the app locks instead, Boot.appLock), nor a web view's (it
// follows its app session).
//
// They also carry what the screens show of the person's policy (the
// encryption policy, O4), so Boot says it with no statement; the server
// enforces each rule where it acts, never from these alone.
type Limits struct {
	IdleMinutes int `json:"idle,omitempty"`
	MaxHours    int `json:"maxh,omitempty"`
	// E2EE is the person's encryption policy for new top folders
	// (orgpolicy E2EE*): the New folder dialog's switch.
	E2EE string `json:"e2ee,omitempty"`
	// Sharing is the person's sharing policy (orgpolicy.Sharing, O5):
	// what the share dialog offers.
	Sharing *orgpolicy.Sharing `json:"sharing,omitempty"`
	// CopilotOff: the AI policy switches the Copilot off (O8): its app is
	// left out of the launcher. internal/copilot refuses it by itself.
	CopilotOff bool `json:"copilotOff,omitempty"`
}

// Limiter is a person's limits now, for a session whose policy version
// is behind (the admins saved a policy since it was stamped).
type Limiter func(ctx context.Context, userID int64) (Limits, error)

// Extra is what a sign-in adds to a new session beyond who and how.
type Extra struct {
	Due *Due
	Limits
	// PolicyV is the policy version the limits were read at
	// (PolicyVersion).
	PolicyV int64
	// SID: the identity provider's session id (Session.SID).
	SID string
	// Client and Device name the app and the device of an app signed in on
	// the web page (Session.Client).
	Client, Device string
	// ConfirmedAt is when the person was confirmed, for a sign-in carried
	// over from a session that knows; zero: now, by this sign-in.
	ConfirmedAt time.Time
}

// touchEvery limits how often a session's last-seen time is written: often
// enough for the sessions list, rarely enough that requests cost no write.
const touchEvery = time.Minute

// Session is one signed-in browser.
type Session struct {
	ID     string `json:"-"`
	UserID int64  `json:"uid"`
	State  string `json:"state"`
	// CSRF is the token every changing request from this browser carries in
	// X-CSRF-Token (internal/httpapi).
	CSRF      string    `json:"csrf"`
	CreatedAt time.Time `json:"created"`
	LastSeen  time.Time `json:"seen"`
	// ConfirmedAt is the last time the password (or a passkey) was given:
	// at sign-in, and again for security changes after a while.
	ConfirmedAt time.Time `json:"confirmed"`
	// Method is how the person signed in: one of the Signin* names.
	Method    string `json:"method"`
	IP        string `json:"ip"`
	UserAgent string `json:"ua"`
	// App: the phone app's session (Bearer token, AppIdle lifetime, no
	// overall limit), not a browser's cookie.
	App bool `json:"app,omitempty"`
	// Parent is the ID of the app session this one was opened from: a web
	// view's (CreateChild) or another app's handed off (CreateAppChild,
	// Hearth Talk signed in by Hearth). It lives only while that one does.
	// Empty for every other session.
	Parent string `json:"parent,omitempty"`
	// Client names the app of a session handed off ("talk") or allowed on
	// the web page ("hearth", "talk": internal/auth appsignin.go); empty for every
	// other session.
	Client string `json:"client,omitempty"`
	// Device is the device's name such a session was asked for with.
	Device string `json:"device,omitempty"`
	// Due: signed in inside a two-factor policy's grace period.
	Due *Due `json:"due,omitempty"`
	// Limits are the person's policy limits, as of PolicyV.
	Limits
	PolicyV int64 `json:"pv,omitempty"`
	// SID is the identity provider's session id for a sign-in through it
	// (SigninSSO): its back-channel logout names it.
	SID string `json:"sid,omitempty"`
}

// ViaSSO says whether this session signed in through the identity
// provider.
func (s *Session) ViaSSO() bool { return s.Method == SigninSSO || s.Method == SigninSSOMFA }

// ViaKerberos says whether this session signed in with a Kerberos
// ticket, alone or before its second step.
func (s *Session) ViaKerberos() bool {
	return s.Method == SigninKerberos || strings.HasPrefix(s.Method, SigninKerberos+"+")
}

// WithSecond names the sign-in that a pending one becomes once a second
// step (totp, backup_code, passkey or email_code) is passed: after the
// password, after a member's emailed code, or after a Kerberos ticket.
func (s *Session) WithSecond(second string) string {
	if s != nil && (s.Method == SigninEmailCode || s.Method == SigninKerberos) {
		return s.Method + "+" + second
	}
	return SigninPassword + "+" + second
}

// SecondFactor reports whether this sign-in went past the password: a
// TOTP code, a backup code, or a passkey (one that verified the person
// when it stood alone). A session signed in with the password alone stays
// so, even after the account gains a second factor: what counts is what
// this sign-in proved (Passwords' "Require two-factor" reads it).
func (s *Session) SecondFactor() bool {
	switch s.Method {
	case SigninPasswordTOTP, SigninPasswordBackupCode, SigninPasswordPasskey, SigninPasskey, SigninSSOMFA,
		SigninEmailCodeTOTP, SigninEmailCodeBackupCode, SigninEmailCodePasskey,
		SigninKerberosStrong, SigninKerberos + "+totp", SigninKerberos + "+backup_code", SigninKerberos + "+passkey":
		return true
	}
	return false
}

// Store reads and writes sessions.
type Store struct {
	kv   valkey.Client
	idle time.Duration
	max  time.Duration
	// appIdle: an app session unused this long ends; used, it never does.
	appIdle time.Duration
	now     func() time.Time
	// limiter reads a person's limits again when a policy changed
	// (SetLimiter); nil: sessions keep what they were stamped with.
	limiter Limiter
	// pv is the policy version as last read, at pvAt (cachedPolicy).
	pvMu sync.Mutex
	pv   int64
	pvAt time.Time
}

// SetLimiter wires in the reading of policy limits (internal/auth).
// Called at start-up only.
func (s *Store) SetLimiter(l Limiter) { s.limiter = l }

// policyKey holds the policy version: raised by every saved policy
// (BumpPolicy), so each session takes its new limits on its next use.
var policyKey = kv.Prefix + "policy-v"

// PolicyVersion is the policy version now (0 before any change).
func (s *Store) PolicyVersion(ctx context.Context) (int64, error) {
	v, err := s.kv.Do(ctx, s.kv.B().Get().Key(policyKey).Build()).AsInt64()
	if valkey.IsValkeyNil(err) {
		return 0, nil
	}
	return v, err
}

// BumpPolicy says a policy changed: every session reads its limits again
// on its next request.
func (s *Store) BumpPolicy(ctx context.Context) error {
	v, err := s.kv.Do(ctx, s.kv.B().Incr().Key(policyKey).Build()).AsInt64()
	if err != nil {
		return err
	}
	// This process knows at once; the others within policyEvery.
	s.pvMu.Lock()
	s.pv, s.pvAt = v, s.now()
	s.pvMu.Unlock()
	return nil
}

// NewStore makes a Store with the configured lifetimes: browsers' idle and
// overall limits, and the app sessions' idle limit.
func NewStore(c valkey.Client, idle, max, appIdle time.Duration) *Store {
	return &Store{kv: c, idle: idle, max: max, appIdle: appIdle, now: time.Now}
}

// indexTTL is how long the per-person index of sessions is kept after a
// session is saved: as long as the longest-lived kind can last, so it never
// forgets a session that is still alive.
func (s *Store) indexTTL() time.Duration { return max(s.max, s.appIdle) }

func key(id string) string { return kv.Prefix + "sess:" + id }

// ActiveKey is the sorted set of accounts by their sessions' last use (a
// Unix time), written with each session; internal/sysinfo counts and
// trims it.
const ActiveKey = kv.Prefix + "active"

func userKey(uid int64) string { return kv.Prefix + "usess:" + strconv.FormatInt(uid, 10) }
func idOf(token string) string { s := sha256.Sum256([]byte(token)); return hex.EncodeToString(s[:]) }
func random(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// ttl is how long the session may still live: the idle time, cut short by
// the overall limit (pending sessions: PendingTTL).
func (s *Store) ttl(sess *Session) time.Duration {
	switch sess.State {
	case Pending:
		return PendingTTL - s.now().Sub(sess.CreatedAt)
	case Setup:
		return SetupTTL - s.now().Sub(sess.CreatedAt)
	}
	if sess.App {
		// No overall limit: in use, an app stays signed in (a policy's
		// idle limit locks the app instead, O3).
		return sess.LastSeen.Add(s.appIdle).Sub(s.now())
	}
	idle, maxAge := s.idle, s.max
	if sess.Parent == "" {
		if sess.IdleMinutes > 0 {
			idle = min(idle, time.Duration(sess.IdleMinutes)*time.Minute)
		}
		if sess.MaxHours > 0 {
			maxAge = min(maxAge, time.Duration(sess.MaxHours)*time.Hour)
		}
	}
	// Unused for idle since it was last seen, or past its longest life.
	return min(sess.LastSeen.Add(idle).Sub(s.now()), sess.CreatedAt.Add(maxAge).Sub(s.now()))
}

// Create starts a session for userID and returns its token (the browser's
// cookie, or the app's Bearer token when app is set).
func (s *Store) Create(ctx context.Context, userID int64, state, method, ip, ua string, app bool) (string, *Session, error) {
	return s.CreateWith(ctx, userID, state, method, ip, ua, app, Extra{})
}

// CreateWith is Create with what the sign-in adds (Extra).
func (s *Store) CreateWith(ctx context.Context, userID int64, state, method, ip, ua string, app bool, x Extra) (string, *Session, error) {
	token := random(32)
	now := s.now().UTC()
	sess := &Session{ID: idOf(token), UserID: userID, State: state, CSRF: random(32), CreatedAt: now, LastSeen: now,
		Method: method, IP: ip, UserAgent: truncate(ua, 256), App: app, Due: x.Due, Limits: x.Limits, PolicyV: x.PolicyV, SID: truncate(x.SID, 255),
		Client: x.Client, Device: x.Device}
	if state == Full {
		sess.ConfirmedAt = now
		if !x.ConfirmedAt.IsZero() {
			sess.ConfirmedAt = x.ConfirmedAt
		}
	}
	if err := s.save(ctx, sess, true); err != nil {
		return "", nil, err
	}
	return token, sess, nil
}

// CreateChild starts a web view's browser session for an app session
// (parent): the same person, signed in the same way (Method, so what the
// sign-in proved carries over), with a cookie's lifetimes and a CSRF
// token of its own. It is not confirmed: security changes in the web
// view ask for the password, as in a browser signed in long ago. Get
// ends it as soon as its parent has ended.
func (s *Store) CreateChild(ctx context.Context, parent *Session, ip, ua string) (string, *Session, error) {
	token := random(32)
	now := s.now().UTC()
	sess := &Session{ID: idOf(token), UserID: parent.UserID, State: Full, CSRF: random(32), CreatedAt: now, LastSeen: now,
		Method: parent.Method, IP: ip, UserAgent: truncate(ua, 256), Parent: parent.ID}
	if err := s.save(ctx, sess, true); err != nil {
		return "", nil, err
	}
	return token, sess, nil
}

// CreateAppChild starts another app's session handed off by an app
// session (parent): Hearth Talk signed in by the Hearth app on the same
// device (internal/auth handoff.go). The same person, signed in the same
// way (Method, the two-factor grace and the policy limits carry over), an
// app session with its own token and its own row in the person's
// sessions, never confirmed. It ends when its parent ends (Get, Alive);
// ending it leaves the parent alone.
func (s *Store) CreateAppChild(ctx context.Context, parent *Session, client, device, ip, ua string) (string, *Session, error) {
	token := random(32)
	now := s.now().UTC()
	sess := &Session{ID: idOf(token), UserID: parent.UserID, State: Full, CSRF: random(32), CreatedAt: now, LastSeen: now,
		Method: parent.Method, IP: ip, UserAgent: truncate(ua, 256), App: true, Parent: parent.ID, Client: client,
		Device: truncate(device, 100), Due: parent.Due, Limits: parent.Limits, PolicyV: parent.PolicyV}
	if err := s.save(ctx, sess, true); err != nil {
		return "", nil, err
	}
	return token, sess, nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// errEnded: the session a save was for has ended since it was read.
var errEnded = errors.New("session: ended")

// save writes a session: a new one, or a change to one read before. A
// change is written only while the session is still there (SET's XX), or
// a request that read it just before "sign out everywhere" would bring
// it back; it answers errEnded then.
func (s *Store) save(ctx context.Context, sess *Session, isNew bool) error {
	ttl := s.ttl(sess)
	if ttl <= 0 {
		return s.Delete(ctx, sess)
	}
	b, err := json.Marshal(sess)
	if err != nil {
		return err
	}
	set := s.kv.B().Set().Key(key(sess.ID)).Value(string(b))
	var cmds valkey.Commands
	if !isNew {
		cmds = append(cmds, set.Xx().Px(ttl).Build())
	} else {
		cmds = append(cmds, set.Px(ttl).Build())
		// The per-user index lets "sign out everywhere" find every session;
		// entries whose session expired are dropped when it is read.
		cmds = append(cmds, s.kv.B().Sadd().Key(userKey(sess.UserID)).Member(sess.ID).Build())
	}
	if sess.State == Full {
		// Who was here lately, for Administration, System's active
		// people (internal/sysinfo): one entry per account, its score the
		// last write of any of its sessions. It rides in this write,
		// which a session makes at most once a minute (touchEvery).
		cmds = append(cmds, s.kv.B().Zadd().Key(ActiveKey).ScoreMember().ScoreMember(float64(sess.LastSeen.Unix()), strconv.FormatInt(sess.UserID, 10)).Build())
	}
	if isNew || sess.App {
		// A browser session outlives no one's indexTTL from its start, and
		// an app session lives at most indexTTL past its last use, which is
		// now; so the index, renewed here, outlives every session in it.
		cmds = append(cmds, s.kv.B().Pexpire().Key(userKey(sess.UserID)).Milliseconds(s.indexTTL().Milliseconds()).Build())
	}
	for i, r := range s.kv.DoMulti(ctx, cmds...) {
		err := r.Error()
		if i == 0 && !isNew && valkey.IsValkeyNil(err) {
			return errEnded
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Get returns the session for token, or nil when there is none (unknown,
// ended or expired). It notes the visit, at most once a minute.
func (s *Store) Get(ctx context.Context, token string) (*Session, error) {
	if token == "" || len(token) > 128 {
		return nil, nil
	}
	return s.GetByID(ctx, idOf(token))
}

// GetByID is Get for a session named by its ID (the token's SHA-256),
// for what keeps a reference to a session without its token (the mail
// console's gate, internal/mailconsole): the same expiry, policy and
// parent checks, so it ends exactly when the session does.
func (s *Store) GetByID(ctx context.Context, id string) (*Session, error) {
	if len(id) != sha256.Size*2 {
		return nil, nil
	}
	sess, pv, err := s.withPolicy(ctx, id)
	if err != nil || sess == nil {
		return nil, err
	}
	if s.ttl(sess) <= 0 {
		return nil, s.Delete(ctx, sess)
	}
	if sess.State == Full && pv > sess.PolicyV && s.limiter != nil {
		// An admin saved a policy since this session was stamped: its
		// limits now, once per change and session.
		lim, err := s.limiter(ctx, sess.UserID)
		if err != nil {
			return nil, err
		}
		sess.Limits, sess.PolicyV = lim, pv
		if s.ttl(sess) <= 0 {
			return nil, s.Delete(ctx, sess)
		}
		if err := s.save(ctx, sess, false); err != nil {
			return nil, unlessEnded(err)
		}
	}
	if sess.Parent != "" {
		// A web view's session lives only while its app session does: one
		// more read, for these sessions only.
		alive, err := s.Alive(ctx, sess.Parent)
		if err != nil {
			return nil, err
		}
		if !alive {
			return nil, s.Delete(ctx, sess)
		}
	}
	if now := s.now(); now.Sub(sess.LastSeen) > touchEvery {
		sess.LastSeen = now.UTC()
		if err := s.save(ctx, sess, false); err != nil {
			return nil, unlessEnded(err)
		}
	}
	return sess, nil
}

// unlessEnded leaves out errEnded, which to a reader is no session.
func unlessEnded(err error) error {
	if errors.Is(err, errEnded) {
		return nil
	}
	return err
}

// GetBrowser is Get for a browser's cookie: an app's token found there is
// treated as no session at all.
func (s *Store) GetBrowser(ctx context.Context, token string) (*Session, error) {
	return s.getKind(ctx, token, false)
}

// GetApp is Get for the phone app's Bearer token: a browser's token sent
// that way is no session at all. Keeping each kind to its own channel means
// a cookie value never works without its CSRF token, and an app token never
// rides along on a browser's ambient requests.
func (s *Store) GetApp(ctx context.Context, token string) (*Session, error) {
	return s.getKind(ctx, token, true)
}

func (s *Store) getKind(ctx context.Context, token string, app bool) (*Session, error) {
	sess, err := s.Get(ctx, token)
	if err != nil || sess == nil || sess.App != app {
		return nil, err
	}
	return sess, nil
}

// withPolicy reads a session and the policy version (0 without a
// limiter). The version is read from Valkey at most every policyEvery
// and kept in memory between (a per-process value bounded by a short
// time, AGENTS.md "Background work"), so a request's read stays the one
// GET it always was, and a saved policy reaches every session within
// seconds.
func (s *Store) withPolicy(ctx context.Context, id string) (*Session, int64, error) {
	sess, err := s.byID(ctx, id)
	if err != nil || sess == nil || s.limiter == nil {
		return sess, 0, err
	}
	pv, err := s.cachedPolicy(ctx)
	return sess, pv, err
}

// CachedPolicyVersion is the policy version as this process keeps it (at
// most policyEvery old): other parts that follow the policies (the mail
// policy, internal/mailapp) read it without a request of their own.
func (s *Store) CachedPolicyVersion(ctx context.Context) (int64, error) { return s.cachedPolicy(ctx) }

// policyEvery is how long the policy version is kept in memory.
const policyEvery = 5 * time.Second

// cachedPolicy is the policy version, read again once policyEvery has
// passed since the last read.
func (s *Store) cachedPolicy(ctx context.Context) (int64, error) {
	now := s.now()
	s.pvMu.Lock()
	defer s.pvMu.Unlock()
	if now.Sub(s.pvAt) < policyEvery && !s.pvAt.IsZero() {
		return s.pv, nil
	}
	v, err := s.PolicyVersion(ctx)
	if err != nil {
		return 0, err
	}
	s.pv, s.pvAt = v, now
	return v, nil
}

func (s *Store) byID(ctx context.Context, id string) (*Session, error) {
	return decode(id, s.kv.Do(ctx, s.kv.B().Get().Key(key(id)).Build()))
}

// decode is a session read from Valkey, or nil when there is none.
func decode(id string, r valkey.ValkeyResult) (*Session, error) {
	raw, err := r.AsBytes()
	if valkey.IsValkeyNil(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sess Session
	if err := json.Unmarshal(raw, &sess); err != nil {
		return nil, err
	}
	sess.ID = id
	return &sess, nil
}

// Alive reports whether the session with this ID (not token) still
// lives: push notifications go only to phones whose sign-in has not ended
// (internal/push). A child session (a web view's, a handed-off app's)
// lives only while its parent does.
func (s *Store) Alive(ctx context.Context, id string) (bool, error) {
	sess, err := s.byID(ctx, id)
	if err != nil || sess == nil || s.ttl(sess) <= 0 {
		return false, err
	}
	if sess.Parent != "" {
		return s.Alive(ctx, sess.Parent)
	}
	return true, nil
}

// Confirm records that the person just gave their password again. A
// session that ended meanwhile is refused (fault.Unauthorized).
func (s *Store) Confirm(ctx context.Context, sess *Session) error {
	sess.ConfirmedAt = s.now().UTC()
	if err := s.save(ctx, sess, false); !errors.Is(err, errEnded) {
		return err
	}
	return fault.Unauthorized
}

// Delete ends one session.
func (s *Store) Delete(ctx context.Context, sess *Session) error {
	for _, r := range s.kv.DoMulti(ctx, s.kv.B().Del().Key(key(sess.ID)).Build(),
		s.kv.B().Srem().Key(userKey(sess.UserID)).Member(sess.ID).Build()) {
		if err := r.Error(); err != nil {
			return err
		}
	}
	return nil
}

// List returns a person's live sessions, newest first.
func (s *Store) List(ctx context.Context, userID int64) ([]*Session, error) {
	ids, err := s.kv.Do(ctx, s.kv.B().Smembers().Key(userKey(userID)).Build()).AsStrSlice()
	if err != nil {
		return nil, err
	}
	out := make([]*Session, 0, len(ids))
	var gone []string
	for _, id := range ids {
		sess, err := s.byID(ctx, id)
		if err != nil {
			return nil, err
		}
		if sess == nil || sess.UserID != userID {
			gone = append(gone, id)
			continue
		}
		out = append(out, sess)
	}
	// A web view's session whose app session is gone has ended too
	// (Get would end it on its next use): it is removed here rather
	// than listed. Its parent is always the same person's, so it is in
	// this list when alive.
	live := make(map[string]bool, len(out))
	for _, x := range out {
		// Alive by its own lifetime, not only still in Valkey (whose
		// expiry may lag by a moment).
		live[x.ID] = s.ttl(x) > 0
	}
	kept := out[:0]
	for _, x := range out {
		if x.Parent != "" && !live[x.Parent] {
			if err := s.Delete(ctx, x); err != nil {
				return nil, err
			}
			continue
		}
		kept = append(kept, x)
	}
	out = kept
	if len(gone) > 0 {
		_ = s.kv.Do(ctx, s.kv.B().Srem().Key(userKey(userID)).Member(gone...).Build()).Error()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// Find returns one of a person's sessions by ID, or nil.
func (s *Store) Find(ctx context.Context, userID int64, id string) (*Session, error) {
	sess, err := s.byID(ctx, id)
	if err != nil || sess == nil || sess.UserID != userID {
		return nil, err
	}
	return sess, nil
}

// EndAll ends every session of a person except the one with ID except
// ("" for none) and returns the IDs it ended. When except was opened from
// an app's session (a web view's, a handed-off app's), that one is kept
// too, and the one it came from: "sign out everywhere else" means every
// other device, and except would end with any of them.
func (s *Store) EndAll(ctx context.Context, userID int64, except string) ([]string, error) {
	all, err := s.List(ctx, userID)
	if err != nil {
		return nil, err
	}
	keep := map[string]bool{except: except != ""}
	parent := make(map[string]string, len(all))
	for _, sess := range all {
		parent[sess.ID] = sess.Parent
	}
	for id := parent[except]; id != "" && !keep[id]; id = parent[id] {
		keep[id] = true
	}
	var ended []string
	for _, sess := range all {
		if keep[sess.ID] {
			continue
		}
		if err := s.Delete(ctx, sess); err != nil {
			return ended, err
		}
		ended = append(ended, sess.ID)
	}
	return ended, nil
}

// Remote wipe (docs/plans/organisations.md, O9): the app sessions of a
// device an admin (or its owner) wiped are remembered by their ids, so
// when the app comes back with its old token it is told to delete
// Hearth's data on the device (device_wiped), not merely signed out.
// Kept longer than an app session can live unused.

const wipedKeep = 2 * 366 * 24 * time.Hour

func wipedKey(id string) string { return kv.Prefix + "wiped:" + id }

// MarkWiped remembers sessions as wiped (before they are ended).
func (s *Store) MarkWiped(ctx context.Context, ids []string) error {
	for _, id := range ids {
		if err := s.kv.Do(ctx, s.kv.B().Set().Key(wipedKey(id)).Value("1").Ex(wipedKeep).Build()).Error(); err != nil {
			return err
		}
	}
	return nil
}

// Wiped says whether an app's token belonged to a wiped session: asked
// only for a token that found no session (one Valkey read, never on a
// working request's path).
func (s *Store) Wiped(ctx context.Context, token string) (bool, error) {
	if token == "" || len(token) > 128 {
		return false, nil
	}
	n, err := s.kv.Do(ctx, s.kv.B().Exists().Key(wipedKey(idOf(token))).Build()).AsInt64()
	return n > 0, err
}
