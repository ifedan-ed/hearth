package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strings"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/auth/session"
	"hearth/internal/auth/totp"
	"hearth/internal/auth/tries"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
)

// Result is where a sign-in step left things: a session (full, or pending
// a second factor with the methods to offer).
type Result struct {
	Token   string
	Session *session.Session
	UserID  int64
	Methods []string
	// Known is the device's known-device token after a full sign-in
	// (known.go): a cookie for a browser, Boot.Known for the app.
	Known string
}

// Pending reports whether a second factor is still due.
func (r Result) Pending() bool { return r.Session.State == session.Pending }

var (
	errWrong    = fault.New(401, "wrong_credentials", "Wrong username or password")
	errWrongTwo = fault.New(401, "wrong_code", "Wrong code")
	errDisabled = fault.New(403, "account_disabled", "This account is disabled")
)

// begin counts a try before its secret is judged (internal/auth/tries)
// and records a refusal in the audit log under the name typed or known
// (name; "" when there is none, as for a passkey alone).
func (s *Service) begin(ctx context.Context, c Client, kind, subject, device, name string) (*tries.Try, error) {
	t, err := s.tries.Begin(ctx, kind, subject, device, c.IP)
	if f, ok := fault.As(err); ok && f.Status == 429 {
		_ = s.record(ctx, audit.Actor{}, audit.SigninThrottled, audit.Target{Type: "user", Name: clip(name)}, map[string]any{"kind": kind})
	}
	return t, err
}

// accountTry begins a try at one of an account's own secrets, on the
// device's own count when it is a known device of that account.
func (s *Service) accountTry(ctx context.Context, c Client, kind string, row store.User) (*tries.Try, error) {
	return s.begin(ctx, c, kind, tries.Account(row.ID), s.knownDevice(c.Known, row.ID), row.Username)
}

// clip keeps a typed login short enough to log.
func clip(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 64 {
		return s[:64]
	}
	return s
}

// Password is the first step: username or email, and password. With no
// second factor set up it signs in; otherwise it returns a pending session.
func (s *Service) Password(ctx context.Context, c Client, login, pw string) (Result, error) {
	login = strings.TrimSpace(login)
	if login == "" || pw == "" || len(pw) > 1024 || len(login) > 254 {
		return Result{}, errWrong
	}
	q := store.New(s.pool)
	row, err := q.FindUserByLogin(ctx, login)
	found := err == nil
	if err != nil && !db.NotFound(err) {
		return Result{}, err
	}
	// A login that matches no account is counted under the login itself,
	// by the same ladder, so the answers tell nothing about which exist.
	var try *tries.Try
	hash := s.dummyHash
	if found && row.PasswordHash != password.None {
		// An account without a password (made through the identity
		// provider) is judged against the dummy too: the same time, and
		// always wrong.
		hash = row.PasswordHash
		try, err = s.accountTry(ctx, c, tries.Password, row)
	} else {
		try, err = s.begin(ctx, c, tries.Password, tries.Unknown(login), "", login)
	}
	if err != nil {
		return Result{}, err
	}
	ok, rehash, err := s.hasher.Verify(pw, hash)
	ok = ok && hash != s.dummyHash
	if err != nil {
		// A stored hash nobody can read is the import's fault, not the
		// person's: logged, and answered as a wrong password.
		s.log.ErrorContext(ctx, "unreadable password hash", "user", row.ID, "err", err)
	}
	if !found || !ok {
		t := audit.Target{Type: "user", Name: clip(login)}
		if found {
			t = target(row)
		}
		_ = s.record(ctx, audit.Actor{}, audit.SigninFailed, t, map[string]any{"step": "password"})
		return Result{}, try.Wrong(ctx, errWrong)
	}
	try.Right(ctx)
	// The password was right: only now may the answer say the account is
	// disabled, so it tells nothing to someone guessing.
	if row.DisabledAt != nil {
		return Result{}, errDisabled
	}
	// A policy may make the organisation's provider this person's only
	// way in (O10a): told before any second step is asked.
	if err := s.ssoRequired(ctx, store.New(s.pool), row, session.SigninPassword); err != nil {
		return Result{}, err
	}
	if rehash {
		if h, err := s.hasher.Hash(pw); err == nil {
			_ = q.RehashPassword(ctx, store.RehashPasswordParams{ID: row.ID, PasswordHash: h})
		}
	}
	methods, err := s.methods(ctx, q, row)
	if err != nil {
		return Result{}, err
	}
	if len(methods) > 0 {
		token, sess, err := s.sessions.Create(ctx, row.ID, session.Pending, session.SigninPassword, c.ip(), c.UserAgent, c.App)
		if err != nil {
			return Result{}, err
		}
		return Result{Token: token, Session: sess, UserID: row.ID, Methods: methods}, nil
	}
	return s.signIn(ctx, c, row, session.SigninPassword, nil)
}

// signIn starts a full session after every required step passed, ending
// the pending one (a new token, so a token seen before sign-in is useless
// after it). The session is the app's when the sign-in began in the app:
// the pending session decides once there is one, so a second step cannot
// turn a browser's sign-in into an app's or back. The device is given its
// known-device token for the account (known.go).
func (s *Service) signIn(ctx context.Context, c Client, row store.User, method string, pending *session.Session) (Result, error) {
	return s.signInWith(ctx, c, row, method, pending, "")
}

// signInWith is signIn with the identity provider's session id (sid) of
// a sign-in through it, which its back-channel logout names.
func (s *Service) signInWith(ctx context.Context, c Client, row store.User, method string, pending *session.Session, sid string) (Result, error) {
	app := c.App
	if pending != nil {
		app = pending.App
		if pending.ViaSSO() {
			// A setup step after a sign-in through the provider: still
			// that sign-in, whatever way was set up at the step.
			method, sid = pending.Method, pending.SID
		}
	}
	// The policy version first, then the policy: a change in between
	// raises the version, and the session reads its limits again.
	pv, err := s.sessions.PolicyVersion(ctx)
	if err != nil {
		return Result{}, err
	}
	// A two-factor policy (policy.go) may hold the sign-in at the setup
	// step, or note the grace period left; the session takes the policy's
	// limits (O3).
	setup, due, eff, err := s.gate(ctx, store.New(s.pool), row, method)
	if err != nil {
		return Result{}, err
	}
	if pending != nil {
		if err := s.sessions.Delete(ctx, pending); err != nil {
			return Result{}, err
		}
	}
	state := session.Full
	if setup {
		state = session.Setup
	}
	token, sess, err := s.sessions.CreateWith(ctx, row.ID, state, method, c.ip(), c.UserAgent, app, session.Extra{Due: due, Limits: limitsOf(eff), PolicyV: pv, SID: sid})
	if err != nil {
		return Result{}, err
	}
	if setup {
		err := s.record(ctx, actorOf(row), audit.TwoFactorSetupDue, target(row), map[string]any{"method": method})
		return Result{Token: token, Session: sess, UserID: row.ID, Known: s.knownToken(c, row.ID)}, err
	}
	err = s.inTx(ctx, func(q *store.Queries) error {
		if err := q.TouchLogin(ctx, row.ID); err != nil {
			return err
		}
		return audit.Record(ctx, q, actorOf(row), audit.SigninOK, target(row), map[string]any{"method": method})
	})
	return Result{Token: token, Session: sess, UserID: row.ID, Known: s.knownToken(c, row.ID)}, err
}

// pendingUser is the account behind a pending session, still enabled.
func (s *Service) pendingUser(ctx context.Context, pending *session.Session) (store.User, error) {
	row, err := s.user(ctx, pending.UserID)
	if err != nil {
		return row, err
	}
	if row.DisabledAt != nil {
		_ = s.sessions.Delete(ctx, pending)
		return row, errDisabled
	}
	return row, nil
}

// secondFailed counts and records a wrong second factor.
func (s *Service) secondFailed(ctx context.Context, try *tries.Try, row store.User, method string) error {
	_ = s.record(ctx, audit.Actor{}, audit.SecondFactorFail, target(row), map[string]any{"method": method})
	return try.Wrong(ctx, errWrongTwo)
}

// TOTP completes a pending sign-in with a code from an authenticator app.
// Each code works once.
func (s *Service) TOTP(ctx context.Context, c Client, pending *session.Session, code string) (Result, error) {
	row, err := s.pendingUser(ctx, pending)
	if err != nil {
		return Result{}, err
	}
	if err := s.takeTOTP(ctx, c, row, code); err != nil {
		return Result{}, err
	}
	return s.signIn(ctx, c, row, session.SigninPasswordTOTP, pending)
}

// takeTOTP checks a code from the account's authenticator app, counted
// as every code is; each code works once.
func (s *Service) takeTOTP(ctx context.Context, c Client, row store.User, code string) error {
	if row.TotpSecretEnc == nil {
		return errWrongTwo
	}
	try, err := s.accountTry(ctx, c, tries.TOTP, row)
	if err != nil {
		return err
	}
	secret, err := s.box.Open(row.TotpSecretEnc, totpContext(row.ID))
	if err != nil {
		try.Void(ctx)
		return err
	}
	step, ok := totp.Check(secret, code, now())
	if !ok {
		return s.secondFailed(ctx, try, row, MethodTOTP)
	}
	n, err := store.New(s.pool).UseTOTPStep(ctx, store.UseTOTPStepParams{ID: row.ID, Step: step})
	if err != nil {
		try.Void(ctx)
		return err
	}
	if n == 0 { // that code (or a later one) was used already
		return s.secondFailed(ctx, try, row, MethodTOTP)
	}
	try.Right(ctx)
	return nil
}

// takeBackupCode uses up one of the account's backup codes, counted as
// every code is.
func (s *Service) takeBackupCode(ctx context.Context, c Client, row store.User, code string) error {
	try, err := s.accountTry(ctx, c, tries.BackupCode, row)
	if err != nil {
		return err
	}
	used, err := s.useBackupCode(ctx, row.ID, code)
	if err != nil {
		try.Void(ctx)
		return err
	}
	if !used {
		return s.secondFailed(ctx, try, row, MethodBackupCode)
	}
	try.Right(ctx)
	return nil
}

// BackupCode completes a pending sign-in with a one-time backup code.
func (s *Service) BackupCode(ctx context.Context, c Client, pending *session.Session, code string) (Result, error) {
	row, err := s.pendingUser(ctx, pending)
	if err != nil {
		return Result{}, err
	}
	if err := s.takeBackupCode(ctx, c, row, code); err != nil {
		return Result{}, err
	}
	res, err := s.signIn(ctx, c, row, session.SigninPasswordBackupCode, pending)
	if err == nil {
		s.NotifySecurity(ctx, row.ID, "A backup code was used to sign in")
	}
	return res, err
}

// ConfirmPassword records that a signed-in person gave their password
// again, which opens security changes and admin actions for a while.
func (s *Service) ConfirmPassword(ctx context.Context, c Client, sess *session.Session, pw string) error {
	row, err := s.user(ctx, sess.UserID)
	if err != nil {
		return err
	}
	if err := s.checkPassword(ctx, c, row, pw, "confirm", errWrongOwn); err != nil {
		return err
	}
	if err := s.sessions.Confirm(ctx, sess); err != nil {
		return err
	}
	return s.record(ctx, actorOf(row), audit.PasswordConfirmed, target(row), nil)
}

var (
	errWrongOwn     = fault.New(403, "wrong_password", "Wrong password")
	errWrongCurrent = fault.New(403, "wrong_password", "Current password is wrong")
)

// checkPassword checks a signed-in person's own password, counted as a
// password try like signing in (a stolen session must not be a way to
// guess the password unhindered). wrong is the refusal to give.
func (s *Service) checkPassword(ctx context.Context, c Client, row store.User, pw, step string, wrong error) error {
	try, err := s.accountTry(ctx, c, tries.Password, row)
	if err != nil {
		return err
	}
	ok, _, err := s.hasher.Verify(pw, row.PasswordHash)
	if err != nil {
		try.Void(ctx)
		return err
	}
	if !ok {
		_ = s.record(ctx, audit.Actor{}, audit.SigninFailed, target(row), map[string]any{"step": step})
		return try.Wrong(ctx, wrong)
	}
	try.Right(ctx)
	return nil
}

// CheckCurrentPassword checks the current password a person gives to
// change it (users.Service.ChangePassword then sets the new one).
func (s *Service) CheckCurrentPassword(ctx context.Context, c Client, userID int64, pw string) error {
	row, err := s.user(ctx, userID)
	if err != nil {
		return err
	}
	return s.checkPassword(ctx, c, row, pw, "change", errWrongCurrent)
}

// CheckAccountPassword checks an account's own password where the
// person proves the account is theirs outside a session: linking it to
// the organisation's provider the first time (internal/sso). Counted as
// a password try, as signing in is.
func (s *Service) CheckAccountPassword(ctx context.Context, c Client, userID int64, pw string) error {
	row, err := s.user(ctx, userID)
	if err != nil {
		return err
	}
	return s.checkPassword(ctx, c, row, pw, "link", errWrongOwn)
}

// OwnSecondStep says whether an account has a second step of its own
// that a password alone must not get around: an authenticator app or a
// passkey. (Emailed codes prove a mailbox, which is what the provider
// vouched for already.)
func (s *Service) OwnSecondStep(ctx context.Context, userID int64) (bool, error) {
	row, err := s.user(ctx, userID)
	if err != nil {
		return false, err
	}
	if row.TotpEnabledAt != nil {
		return true, nil
	}
	keys, err := store.New(s.pool).ListPasskeys(ctx, row.ID)
	return len(keys) > 0, err
}

// CheckAccountSecondStep checks the account's own second step outside a
// session, beside CheckAccountPassword: a code from its authenticator
// app (six digits) or one of its backup codes, which is used up. A
// passkey cannot be asked for there, so an account with passkeys only
// gives a backup code. Counted as the same codes are at sign-in.
func (s *Service) CheckAccountSecondStep(ctx context.Context, c Client, userID int64, code string) error {
	row, err := s.user(ctx, userID)
	if err != nil {
		return err
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return errSecondStepNeeded
	}
	if row.TotpEnabledAt != nil && len(code) == 6 && strings.Trim(code, "0123456789") == "" {
		return s.takeTOTP(ctx, c, row, code)
	}
	if err := s.takeBackupCode(ctx, c, row, code); err != nil {
		return err
	}
	s.NotifySecurity(ctx, row.ID, "A backup code was used to link your account")
	return nil
}

// errSecondStepNeeded asks for the code that was left out.
var errSecondStepNeeded = fault.New(401, "second_step_required", "Enter a code from your authenticator app or a backup code")

// Confirmed reports whether sess confirmed the password recently enough.
func (s *Service) Confirmed(sess *session.Session) bool {
	return now().Sub(sess.ConfirmedAt) < s.confirm
}

// SignOut ends this session.
func (s *Service) SignOut(ctx context.Context, sess *session.Session) error {
	if err := s.sessions.Delete(ctx, sess); err != nil {
		return err
	}
	if sess.State != session.Full {
		return nil
	}
	row, err := s.user(ctx, sess.UserID)
	if err != nil {
		return nil // the account is gone; so is the session
	}
	return s.record(ctx, actorOf(row), audit.SignOut, target(row), nil)
}

// EndSessions ends a person's sessions but except ("" for all) and tells
// their tabs, which go back to sign-in. users.Service calls it after a
// password change, a reset, a disable or a delete. A new password also
// clears the account's wrong tries (strangers' counts; tries.Forget), so
// an admin's reset opens a closed account at once.
func (s *Service) EndSessions(ctx context.Context, userID int64, except string) error {
	if err := s.tries.Forget(ctx, tries.Account(userID), tries.Password, tries.TOTP, tries.BackupCode); err != nil {
		return err
	}
	ended, err := s.sessions.EndAll(ctx, userID, except)
	if len(ended) > 0 {
		if perr := s.hub.Publish(ctx, []int64{userID}, ended, events.SessionEnded, nil); perr != nil {
			s.log.ErrorContext(ctx, "announcing ended sessions failed", "err", perr)
		}
	}
	return err
}

// AppPasswordUser checks a username and app password sent by a device
// (HTTP Basic) and returns the account and the app password's id. The
// account's own password is never accepted here: devices get their own,
// which bypass the second factor and can be revoked one by one.
//
// Wrong ones are counted per app password sent (its hash), never per
// account: a forgotten phone or mail client still sending a revoked one
// holds back only itself, never the account's other devices or its web
// sign-in. They count against the network too. An app password is random
// enough that guessing one is hopeless, so a right one is let through
// without counting: every WebDAV request carries one, and it costs no
// round trip to Valkey.
func (s *Service) AppPasswordUser(ctx context.Context, c Client, username, secret string) (store.User, int64, error) {
	q := store.New(s.pool)
	hash := appPasswordHash(secret)
	fail := func() (store.User, int64, error) {
		try, err := s.begin(ctx, c, tries.AppPassword, "s"+hex.EncodeToString(hash[:16]), "", username)
		if err != nil {
			return store.User{}, 0, err
		}
		return store.User{}, 0, try.Wrong(ctx, fault.New(401, "wrong_credentials", "Wrong username or app password"))
	}
	ap, err := q.FindAppPassword(ctx, hash)
	if db.NotFound(err) {
		return fail()
	}
	if err != nil {
		return store.User{}, 0, err
	}
	row, err := q.GetUser(ctx, ap.UserID)
	if err != nil {
		return store.User{}, 0, err
	}
	// The app password must belong to the account named, so a leaked one is
	// no use without knowing whose it is, and logs name the right account.
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(row.Username)), []byte(strings.ToLower(strings.TrimSpace(username)))) != 1 &&
		(row.Email == nil || !strings.EqualFold(*row.Email, strings.TrimSpace(username))) {
		return fail()
	}
	if row.DisabledAt != nil {
		return store.User{}, 0, errDisabled
	}
	_ = q.TouchAppPassword(ctx, store.TouchAppPasswordParams{ID: ap.ID, LastUsedIp: c.ip()})
	return row, ap.ID, nil
}

// appPasswordHash is how an app password is stored.
func appPasswordHash(secret string) []byte {
	sum := sha256.Sum256([]byte(strings.TrimSpace(secret)))
	return sum[:]
}

// PendingMethods lists the second factors a pending sign-in may use.
func (s *Service) PendingMethods(ctx context.Context, pending *session.Session) ([]string, error) {
	row, err := s.pendingUser(ctx, pending)
	if err != nil {
		return nil, err
	}
	return s.methods(ctx, store.New(s.pool), row)
}
