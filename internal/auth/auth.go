// Package auth is signing in and everything that guards an account: the
// password step, the second factor (TOTP, passkey, backup code), passkey
// sign-in without a password, app passwords for devices, password
// confirmation before security changes, and the list of one's sessions.
//
// Its parts live in subpackages with one job each (password, totp,
// tries, session); this package puts them together and records each
// step in the audit log. Which request may do what is decided in one place,
// internal/httpapi's access check, never here per handler.
package auth

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"log/slog"
	"net/netip"
	"strconv"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/auth/session"
	"hearth/internal/auth/tries"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	hmail "hearth/internal/mail"
	"hearth/internal/nativeapp"
	"hearth/internal/notifications"
	"hearth/internal/secretbox"
	"hearth/internal/signinways"
)

// now is the clock, replaceable in tests.
var now = time.Now

// Issuer names Hearth in authenticator apps and passkey prompts.
const Issuer = "Hearth"

// Second-factor methods, as the sign-in screen offers them.
const (
	MethodTOTP       = "totp"
	MethodPasskey    = "passkey"
	MethodBackupCode = "backup_code"
)

// Service signs people in and guards their accounts.
type Service struct {
	// clock is the time the token rotation's window is judged by
	// (syncdevices.go); tests set it (SetClock).
	clock    func() time.Time
	pool     *pgxpool.Pool
	kv       valkey.Client
	hasher   *password.Hasher
	sessions *session.Store
	tries    *tries.Counter
	// knownKey signs known devices' tokens (known.go).
	knownKey []byte
	// backupKey keys backup codes' hashes (security.go).
	backupKey []byte
	box       *secretbox.Box
	webauthn  *webauthn.WebAuthn
	hub       *events.Hub
	notes     *notifications.Service
	log       *slog.Logger
	// confirm is how long a password confirmation stays good.
	confirm time.Duration
	// syncIdleDays: a sync device unused this long ends
	// (SYNC_TOKEN_IDLE_DAYS; 0: never).
	syncIdleDays int
	// guestMail sends guests' sign-in codes (guestcode.go).
	guestMail GuestMailer
	// origin is the public origin, for the links in sign-in mails.
	origin string
	// ways reads the admins' sign-in settings (SetSigninSettings; nil:
	// the defaults); mails holds back the mail strangers can cause
	// (sendlimit.go); later sends a reset's or a code's mail after its
	// answer.
	ways  func(ctx context.Context) (signinways.Ways, error)
	mails *mailGate
	// appStarts, passkeyStarts, grantStarts and flowStarts bound what a
	// signed-out stranger may begin (startlimit.go).
	appStarts, passkeyStarts, grantStarts, flowStarts *startGate
	later                                             hmail.Later
	// ssoOn says whether the organisation's identity provider is on now
	// (SetSSO; sso.go).
	ssoOn func(ctx context.Context) bool
	// emailChanged hear of a person whose own address change was
	// confirmed (OnEmailChanged; emailchange.go).
	emailChanged []func(ctx context.Context, users []int64)
	// mailEnded hear of a person whose mail programs must sign in again
	// at once (OnMailSigninsEnd; syncdevices.go).
	mailEnded []func(ctx context.Context, userID int64)
	// dummyHash is verified against when no account matches, so a wrong
	// username takes as long as a wrong password and the timing does not
	// tell which accounts exist.
	dummyHash string
	// lookBack: this is a copy of an earlier night (lookback.go).
	lookBack bool
}

// Deps is what the Service is built from.
type Deps struct {
	Pool     *pgxpool.Pool
	KV       valkey.Client
	Hasher   *password.Hasher
	Sessions *session.Store
	Tries    *tries.Counter
	// MasterKey is the instance's master key, which known devices' token
	// key is derived from.
	MasterKey []byte
	Box       *secretbox.Box
	Hub       *events.Hub
	Notes     *notifications.Service
	Log       *slog.Logger
	// Origin is the public origin (https://hearth.example.com) and RPID its
	// host name: the passkeys' relying party.
	Origin  string
	RPID    string
	Confirm time.Duration
	// SyncIdleDays is SYNC_TOKEN_IDLE_DAYS (syncdevices.go).
	SyncIdleDays int
}

// New makes the Service.
func New(d Deps) (*Service, error) {
	// The native apps ask for passkeys too: on Apple's systems with the
	// web's own origin (the webcredentials association), on Android with
	// the apps' signing keys as their origins (nativeapp.AndroidOrigins).
	wa, err := webauthn.New(&webauthn.Config{RPID: d.RPID, RPDisplayName: Issuer, RPOrigins: []string{d.Origin},
		RPOpaqueOrigins: nativeapp.AndroidOrigins()})
	if err != nil {
		return nil, err
	}
	dummy, err := d.Hasher.Hash("no account has this password")
	if err != nil {
		return nil, err
	}
	knownKey, err := hkdf.Key(sha256.New, d.MasterKey, nil, "hearth known device", 32)
	if err != nil {
		return nil, err
	}
	// Backup codes' hashes are keyed (security.go).
	backupKey, err := hkdf.Key(sha256.New, d.MasterKey, nil, "hearth backup codes", 32)
	if err != nil {
		return nil, err
	}
	s := &Service{clock: time.Now, pool: d.Pool, kv: d.KV, hasher: d.Hasher, sessions: d.Sessions, tries: d.Tries, knownKey: knownKey, backupKey: backupKey, box: d.Box,
		webauthn: wa, hub: d.Hub, notes: d.Notes, log: d.Log, confirm: d.Confirm, syncIdleDays: d.SyncIdleDays, dummyHash: dummy, origin: d.Origin,
		mails:         newMailGate(d.KV),
		appStarts:     newStartGate(d.KV, "app-signin", appSigninsPerNetwork, appSigninsOverall),
		passkeyStarts: newStartGate(d.KV, "passkey-signin", passkeyStartsPerNetwork, passkeyStartsOverall),
		grantStarts:   newStartGate(d.KV, "sync-grant", grantStartsPerNetwork, grantStartsOverall),
		flowStarts:    newStartGate(d.KV, "login-flow", flowStartsPerNetwork, flowStartsOverall)}
	// Sessions take an organisation's limits again after a policy changes
	// (docs/plans/organisations.md, O3; policy.go).
	if d.Sessions != nil { // tests of the passkey settings make none
		d.Sessions.SetLimiter(s.limitsFor)
	}
	return s, nil
}

// Sessions is the session store, for the HTTP layer's cookie lookups.
func (s *Service) Sessions() *session.Store { return s.sessions }

// Client is who is asking: their address and browser, for counting wrong
// tries and the audit log.
type Client struct {
	IP        netip.Addr
	UserAgent string
	// App: the request came from Hearth's phone app (X-Hearth-Client: app),
	// so a sign-in it starts makes an app session.
	App bool
	// Known is the known-device token the browser's cookie or the app's
	// X-Hearth-Known header brought ("" for none); known.go.
	Known string
}

func (c Client) ip() string {
	if !c.IP.IsValid() {
		return ""
	}
	return c.IP.String()
}

// actorOf is a user as an audit actor.
func actorOf(u store.User) audit.Actor { return audit.Actor{ID: u.ID, Name: u.Username} }

func target(u store.User) audit.Target { return audit.UserTarget(u.ID, u.Username) }

// waUser is an account as the WebAuthn library sees it.
type waUser struct {
	row   store.User
	creds []webauthn.Credential
}

func (u *waUser) WebAuthnID() []byte                         { return u.row.WebauthnHandle }
func (u *waUser) WebAuthnName() string                       { return u.row.Username }
func (u *waUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }
func (u *waUser) WebAuthnDisplayName() string {
	if u.row.DisplayName != "" {
		return u.row.DisplayName
	}
	return u.row.Username
}

// loadWA is an account with its passkeys, for a WebAuthn ceremony.
func (s *Service) loadWA(ctx context.Context, q *store.Queries, row store.User) (*waUser, []store.Passkey, error) {
	keys, err := q.ListPasskeys(ctx, row.ID)
	if err != nil {
		return nil, nil, err
	}
	u := &waUser{row: row}
	for _, k := range keys {
		var c webauthn.Credential
		if err := json.Unmarshal(k.Data, &c); err != nil {
			return nil, nil, err
		}
		u.creds = append(u.creds, c)
	}
	return u, keys, nil
}

// methods lists the second factors an account has set up. TOTP, a
// passkey or emailed codes (chosen under a two-factor policy, policy.go)
// make a second step required; backup codes alone do not (they are the
// way back in when the others are lost), and are offered only beside
// TOTP or a passkey.
func (s *Service) methods(ctx context.Context, q *store.Queries, row store.User) ([]string, error) {
	var out []string
	if row.TotpEnabledAt != nil {
		out = append(out, MethodTOTP)
	}
	keys, err := q.ListPasskeys(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	if len(keys) > 0 {
		out = append(out, MethodPasskey)
	}
	if len(out) > 0 {
		codes, err := q.CountBackupCodes(ctx, row.ID)
		if err != nil {
			return nil, err
		}
		if codes.Unused > 0 {
			out = append(out, MethodBackupCode)
		}
	}
	if emailCodeOn(row) {
		out = append(out, MethodEmailCode)
	}
	return out, nil
}

// HasSecondFactor reports whether an account has a second factor set up
// (TOTP or a passkey; backup codes alone do not count, as in methods), so
// a sign-in can be asked for one.
func (s *Service) HasSecondFactor(ctx context.Context, userID int64) (bool, error) {
	row, err := s.user(ctx, userID)
	if err != nil {
		return false, err
	}
	m, err := s.methods(ctx, store.New(s.pool), row)
	return len(m) > 0, err
}

// NotifySecurity tells a person, under the bell, that something about
// their account's security changed: if it was not them, they will know.
func (s *Service) NotifySecurity(ctx context.Context, userID int64, subject string) {
	if s.lookBack {
		return // a copy tells nobody anything
	}
	announce, err := s.notes.Notify(ctx, nil, userID, notifications.KindSecurity, subject, "/settings/security")
	if err != nil {
		s.log.ErrorContext(ctx, "security notification failed", "err", err)
		return
	}
	announce()
}

// record writes an audit entry on its own (no change goes with it).
func (s *Service) record(ctx context.Context, actor audit.Actor, action string, t audit.Target, details map[string]any) error {
	return audit.Record(ctx, store.New(s.pool), actor, action, t, details)
}

// inTx is db.InTx on the service's pool.
func (s *Service) inTx(ctx context.Context, fn func(q *store.Queries) error) error {
	return db.InTx(ctx, s.pool, fn)
}

// user loads an account by id.
func (s *Service) user(ctx context.Context, id int64) (store.User, error) {
	row, err := store.New(s.pool).GetUser(ctx, id)
	if db.NotFound(err) {
		return row, fault.Unauthorized
	}
	return row, err
}

// totpContext binds a sealed TOTP secret to its account (secretbox).
func totpContext(userID int64) string { return "totp:" + strconv.FormatInt(userID, 10) }

// SealedColumns are the account columns sealed with the master key: the
// two-factor secret and the one being set up (internal/reseal).
var SealedColumns = []secretbox.Column{
	{Table: "users", Column: "totp_secret_enc", Fields: []string{"id"}, Context: secretbox.ByID(totpContext)},
	{Table: "users", Column: "totp_pending_enc", Fields: []string{"id"}, Context: secretbox.ByID(totpContext)},
}
