package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/auth/session"
	"hearth/internal/auth/totp"
	"hearth/internal/auth/tries"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/kv"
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
		s.recordThrottled(ctx, c, kind, subject, device, name)
	}
	return t, err
}

// recordThrottled writes a held-back try to the audit log once per
// secret's subject, device and network in the tries' window: a phone or
// mail program still sending a revoked password tries again every few
// minutes all day, and each try while it is held back would otherwise be
// a row. The first says it is happening; the rest add nothing. The
// marker (Valkey, SET NX) stands only once the row is written, so a
// failed write is tried again by the next held-back try.
//
// A network over its ceiling (a stranger's tries only; known devices skip
// it) is one marker for the network, whatever secret it sends: a bot
// trying a new password each time would otherwise still write a row per
// try. The tries held back meanwhile are counted (heldKey) and the count
// goes into the next row for the same marker, so the volume is kept
// without a row each; the count lives a day.
func (s *Service) recordThrottled(ctx context.Context, c Client, kind, subject, device, name string) {
	by := "secret"
	key := kv.Prefix + "throttled-audit:" + kind + ":" + subject + ":" + device + ":" + tries.Network(c.IP)
	if device == "" && s.tries.NetworkClosed(ctx, c.IP) {
		by, key = "network", kv.Prefix+"throttled-audit:net:"+tries.Network(c.IP)
	}
	heldKey := key + ":held"
	err := s.kv.Do(ctx, s.kv.B().Set().Key(key).Value("1").Nx().Ex(s.tries.Window()).Build()).Error()
	if valkey.IsValkeyNil(err) {
		// Already written in this window: counted for the next row.
		_ = s.kv.DoMulti(ctx, s.kv.B().Incr().Key(heldKey).Build(), s.kv.B().Expire().Key(heldKey).Seconds(int64((24 * time.Hour).Seconds())).Build())
		return
	}
	if err != nil {
		// Without Valkey the try itself is refused as unavailable before
		// this; should the marker alone fail, the row is still written.
		s.log.WarnContext(ctx, "a held-back sign-in's audit marker was not set", "err", err)
	}
	held, _ := s.kv.Do(ctx, s.kv.B().Getdel().Key(heldKey).Build()).AsInt64()
	details := map[string]any{"kind": kind, "by": by, "heldBack": held}
	if werr := s.record(ctx, audit.Actor{}, audit.SigninThrottled, audit.Target{Type: "user", Name: clip(name)}, details); werr != nil && err == nil {
		_ = s.kv.Do(ctx, s.kv.B().Del().Key(key).Build()).Error()
		if held > 0 {
			_ = s.kv.Do(ctx, s.kv.B().Incrby().Key(heldKey).Increment(held).Build()).Error()
		}
	}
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
	// A name that is no account's may be a sign-up's still waiting (its
	// address unconfirmed, or an admin's approval): its password is
	// judged in the dummy's place, and only a right one is told so.
	var waiting store.Signup
	if found && row.PasswordHash != password.None {
		// An account without a password (made through the identity
		// provider) is judged against the dummy too: the same time, and
		// always wrong.
		hash = row.PasswordHash
		try, err = s.accountTry(ctx, c, tries.Password, row)
	} else {
		if !found {
			if waiting, err = s.signupFor(ctx, q, login); err != nil {
				return Result{}, err
			}
			if waiting.ID != 0 {
				hash = waiting.PasswordHash
			}
		}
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
	if !found && ok && waiting.ID != 0 {
		try.Right(ctx)
		return Result{}, signupRefusal(waiting)
	}
	once := found && !ok && s.takeOncePassword(ctx, row.ID, pw)
	if !found || (!ok && !once) {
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
	if once {
		// Made by whoever runs the server: mailed codes, which a copy cannot
		// send, are not asked.
		return s.afterMail(ctx, c, q, row, session.SigninPassword)
	}
	if rehash && !s.lookBack {
		if h, err := s.hasher.Hash(pw); err == nil {
			_ = q.RehashPassword(ctx, store.RehashPasswordParams{ID: row.ID, PasswordHash: h})
		}
	}
	return s.afterFirst(ctx, c, q, row, session.SigninPassword)
}

// afterFirst is what follows a right password: a pending session when
// the account has a second step, else signed in.
func (s *Service) afterFirst(ctx context.Context, c Client, q *store.Queries, row store.User, first string) (Result, error) {
	methods, err := s.methods(ctx, q, row)
	if err != nil {
		return Result{}, err
	}
	return s.afterSteps(ctx, c, row, first, methods)
}

// afterMail is afterFirst for a first step that proved the mailbox (a
// member's emailed code, a reset link): the second steps still due are
// the ones that are not mail (an authenticator app, a passkey, and
// backup codes beside them). Another code to the same mailbox would
// prove nothing more, so an account whose only second step is emailed
// codes is signed in (docs/decisions.md, 2026-12-06).
func (s *Service) afterMail(ctx context.Context, c Client, q *store.Queries, row store.User, first string) (Result, error) {
	methods, err := s.methods(ctx, q, row)
	if err != nil {
		return Result{}, err
	}
	return s.afterSteps(ctx, c, row, first, notMail(methods))
}

// afterSteps starts the pending session for the second steps due, or
// signs in when there are none.
func (s *Service) afterSteps(ctx context.Context, c Client, row store.User, first string, methods []string) (Result, error) {
	if len(methods) > 0 {
		token, sess, err := s.sessions.Create(ctx, row.ID, session.Pending, first, c.ip(), c.UserAgent, c.App)
		if err != nil {
			return Result{}, err
		}
		return Result{Token: token, Session: sess, UserID: row.ID, Methods: methods}, nil
	}
	return s.signIn(ctx, c, row, first, nil)
}

// notMail drops the mailed code from a list of second steps.
func notMail(methods []string) []string {
	return slices.DeleteFunc(slices.Clone(methods), func(m string) bool { return m == MethodEmailCode })
}

// secondAfter is the second steps a pending sign-in may still use: after
// a mailed code, the ones that are not mail (afterMail).
func secondAfter(first string, methods []string) []string {
	if first != session.SigninEmailCode {
		return methods
	}
	return notMail(methods)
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
	if s.lookBack && !row.IsAdmin {
		_ = s.record(ctx, actorOf(row), audit.SigninFailed, target(row), map[string]any{"step": "look_back_admins"})
		return Result{}, errAdminsOnly
	}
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
		if !s.lookBack {
			if err := q.TouchLogin(ctx, row.ID); err != nil {
				return err
			}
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
	return s.signIn(ctx, c, row, pending.WithSecond(MethodTOTP), pending)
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
	fresh, err := s.useTOTPStep(ctx, row, step)
	if err != nil {
		try.Void(ctx)
		return err
	}
	if !fresh { // that code (or a later one) was used already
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
	res, err := s.signIn(ctx, c, row, pending.WithSecond(MethodBackupCode), pending)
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
	if err := s.cutAppSignins(ctx, userID); err != nil {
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
// (HTTP Basic) for a use (scope.go: files, or calendars and contacts)
// and returns the account and the app password's id. The account's own
// password is never accepted here: devices get their own, which bypass
// the second factor and can be revoked one by one.
//
// The name is the account's username, its address, or the address of
// one of its own mailboxes (the native one, or one assigned to it): a
// phone's mail account sends the mailbox's address
// with its one password, and Hearth Mail passes both on to Hearth's
// CalDAV and CardDAV.
func (s *Service) AppPasswordUser(ctx context.Context, c Client, username, secret string, use Use) (store.User, int64, error) {
	row, id, _, err := s.AppPasswordSignin(ctx, c, username, secret, use)
	return row, id, err
}

// AppPasswordSignin is AppPasswordUser that also answers the app
// password's scope (ScopeDAV or ScopeMail), for the places that show a
// mail program's account something more than another client's
// (internal/caldav: the phone's notes).
func (s *Service) AppPasswordSignin(ctx context.Context, c Client, username, secret string, use Use) (store.User, int64, string, error) {
	row, ap, err := s.appPassword(ctx, c, username, secret, use, 0, 0, func(q *store.Queries, row store.User) (bool, error) {
		name := strings.ToLower(strings.TrimSpace(username))
		if subtle.ConstantTimeCompare([]byte(strings.ToLower(row.Username)), []byte(name)) == 1 || (row.Email != nil && strings.EqualFold(*row.Email, name)) {
			return true, nil
		}
		// Asked only for a name that is neither: every other request
		// costs no statement more than before.
		boxes, err := q.OwnMailboxesOf(ctx, row.ID)
		return err == nil && slices.Contains(boxes, name), err
	})
	return row, ap.ID, ap.Scope, err
}

// MailProtocols are the ways a mail program signs in, as Hearth Mail
// names them to MailSignin.
var MailProtocols = []string{"imap", "smtp", "pop3", "sieve", "activesync", "jmap", "dav"}

// MailSignin checks the password a mail program sent to Hearth Mail
// (internal/mailchannel, POST /internal/mail/auth): it must be an app
// password of the member who owns the mailbox signed in to (ownerID,
// found by mailapp.SigninOwner; 0 when the login is nobody's mailbox),
// made with the Mail scope. mailboxID is that mailbox's row when it is
// one assigned to its owner (mail_provisioned; 0 for a native mailbox
// connected by hand): a password bound to a mailbox opens that one only.
// login is what the program typed (for the log of a throttled try only)
// and c.IP the program's own address, as Hearth Mail saw it.
//
// It is counted, refused and throttled exactly as AppPasswordUser
// (appPassword below): one refusal for an unknown login, a wrong
// password, the account's own password or a password of another scope.
// A right one is written to the audit log as a sign-in, once a day per
// app password, protocol and address (recordMailSignin).
//
// The owner's imported Mail passwords (the mail server's own password of
// a linked mailbox, kept as its Argon2id hash; ImportMailPassword) are
// checked here too, and only here (keptMailPassword): the one imported
// from this very mailbox, never another mailbox's.
func (s *Service) MailSignin(ctx context.Context, c Client, login string, ownerID, mailboxID int64, secret, protocol string) error {
	// The channel's request comes from Hearth Mail, not from the mail
	// program: every audit entry this sign-in writes (the sign-in, a
	// held-back try) names the program's own address, as Hearth Mail saw
	// it. Without this the held-back rows had no address at all.
	ctx = audit.WithOrigin(ctx, audit.Origin{IP: c.ip(), UserAgent: "Mail program (" + protocol + ")"})
	row, ap, err := s.appPassword(ctx, c, login, secret, UseMail, ownerID, mailboxID, func(_ *store.Queries, row store.User) (bool, error) {
		return ownerID != 0 && row.ID == ownerID, nil
	})
	if err != nil {
		return err
	}
	s.recordMailSignin(ctx, c, row, ap, protocol)
	return nil
}

// mailSigninEvery is how often one mail program's sign-ins are written
// to the audit log: a mail program signs in every few minutes, all day,
// and Hearth Mail asks again whenever its five-minute memory of the
// answer ends. One entry a day per app password, protocol and address
// says who reads this mailbox from where without burying the log; a new
// address or protocol shows at once.
const mailSigninEvery = 24 * time.Hour

// recordMailSignin writes a mail program's sign-in to the audit log,
// with the protocol and the program's address, unless the same app
// password signed in that way from that address within mailSigninEvery
// (a marker in Valkey). The sign-in itself never waits on this: when
// the marker cannot be set the entry is left out and the log says so.
// The entry's address and agent are the audit origin MailSignin set.
func (s *Service) recordMailSignin(ctx context.Context, c Client, row store.User, ap store.AppPassword, protocol string) {
	key := kv.Prefix + "mail-signin:" + strconv.FormatInt(ap.ID, 10) + ":" + protocol + ":" + c.ip()
	err := s.kv.Do(ctx, s.kv.B().Set().Key(key).Value("1").Nx().Ex(mailSigninEvery).Build()).Error()
	if valkey.IsValkeyNil(err) {
		return // already recorded in this period
	}
	if err != nil {
		s.log.WarnContext(ctx, "a mail program's sign-in was not written to the audit log", "err", err)
		return
	}
	if err := s.record(ctx, actorOf(row), audit.SigninOK, target(row), map[string]any{"method": "app_password", "protocol": protocol, "appPassword": ap.Name, "appPasswordId": ap.ID}); err != nil {
		s.log.ErrorContext(ctx, "writing a mail program's sign-in to the audit log failed", "err", err)
		// The marker goes with the failed row, so the next sign-in writes it.
		_ = s.kv.Do(ctx, s.kv.B().Del().Key(key).Build()).Error()
	}
}

// appPassword is the one check of an app password, whoever asks: the
// secret must be a stored app password whose scope reaches the use and
// whose account mine accepts (the name sent with it, or the mailbox it
// signs in to), and the account must not be disabled.
//
// Wrong ones are counted per app password sent (its hash), never per
// account; one of Hearth's own sent where it does not open is refused
// uncounted (notHere: it is no guess): a forgotten phone or mail client still sending a revoked one
// holds back only itself, never the account's other devices or its web
// sign-in. They count against the network too. An app password is random
// enough that guessing one is hopeless, so a right one is let through
// without counting: every WebDAV request carries one, and it costs no
// round trip to Valkey. A revoked one is wrong from the next request on:
// nothing here remembers a right answer.
//
// importedOf is the account whose imported Mail passwords are checked
// when the secret is none of Hearth's own (MailSignin's mailbox owner; 0
// for every other caller, which never reads them). mailboxID is the
// mailbox signed in to (MailSignin's; 0 for every other caller): an app
// password bound to a mailbox (app_passwords.mailbox_id: an imported one,
// or Hearth's own sign-in for web Mail) is right for that mailbox alone
// and wrong everywhere else, DAV included.
func (s *Service) appPassword(ctx context.Context, c Client, name, secret string, use Use, importedOf, mailboxID int64, mine func(q *store.Queries, row store.User) (bool, error)) (store.User, store.AppPassword, error) {
	q := store.New(s.pool)
	hash := appPasswordHash(secret)
	subject := "s" + hex.EncodeToString(hash[:16])
	fail := func() (store.User, store.AppPassword, error) {
		try, err := s.begin(ctx, c, tries.AppPassword, subject, "", name)
		if err != nil {
			return store.User{}, store.AppPassword{}, err
		}
		return store.User{}, store.AppPassword{}, try.Wrong(ctx, errWrongAppPassword)
	}
	ap, err := q.FindAppPassword(ctx, hash)
	if db.NotFound(err) && importedOf != 0 && use == UseMail {
		return s.keptMailPassword(ctx, c, q, name, secret, subject, importedOf, mailboxID, mine)
	}
	if db.NotFound(err) {
		return fail()
	}
	if err != nil {
		return store.User{}, store.AppPassword{}, err
	}
	row, err := q.GetUser(ctx, ap.UserID)
	if err != nil {
		return store.User{}, store.AppPassword{}, err
	}
	// A password used where its scope does not reach is a wrong password,
	// and so is one bound to a mailbox used for anything but that mailbox,
	// and one sent with an account it does not belong to (a leaked one is
	// no use without knowing whose it is, and logs name the right
	// account).
	if !opens(ap.Scope, use) || (ap.MailboxID != nil && *ap.MailboxID != mailboxID) {
		return s.notHere(ctx, c, ap, row, name)
	}
	ok, err := mine(q, row)
	if err != nil {
		return store.User{}, store.AppPassword{}, err
	}
	if !ok {
		return s.notHere(ctx, c, ap, row, name)
	}
	if row.DisabledAt != nil {
		s.noteRefusal(ctx, ap.ID, RefusedDisabled)
		return store.User{}, store.AppPassword{}, errDisabled
	}
	_ = q.TouchAppPassword(ctx, store.TouchAppPasswordParams{ID: ap.ID, LastUsedIp: c.ip()})
	return row, ap, nil
}

// notHere refuses one of Hearth's own app passwords sent where it does
// not open, with the same answer as any wrong password, but without
// counting it: the secret is a stored one, so it is no guess, and a
// count would only put a wait on it. The case that made this rule
// (2026-12-07): a mailbox moved to another owner while the old owner's
// phone profile still signed in to it with the profile's password; each
// refusal counted, the password's wait grew to a day and, with Hearth
// Mail keeping the 429 per login then, the phone's other mailboxes were
// refused with it. Now that mailbox is refused alone, as a wrong
// password (the phone asks for one), and the person's security history
// says which device and mailbox, once a day per password and login
// (a marker in Valkey), so they know to make the profile again.
func (s *Service) notHere(ctx context.Context, c Client, ap store.AppPassword, row store.User, name string) (store.User, store.AppPassword, error) {
	login := strings.ToLower(clip(name))
	key := kv.Prefix + "not-here:" + strconv.FormatInt(ap.ID, 10) + ":" + login
	err := s.kv.Do(ctx, s.kv.B().Set().Key(key).Value("1").Nx().Ex(24*time.Hour).Build()).Error()
	if err == nil {
		if rerr := s.record(ctx, actorOf(row), audit.SigninNotHere, target(row),
			map[string]any{"appPassword": ap.Name, "appPasswordId": ap.ID, "login": login}); rerr != nil {
			s.log.ErrorContext(ctx, "writing a misplaced app password's sign-in to the audit log failed", "err", rerr)
			_ = s.kv.Do(ctx, s.kv.B().Del().Key(key).Build()).Error()
		}
	} else if !valkey.IsValkeyNil(err) {
		s.log.WarnContext(ctx, "a misplaced app password's audit marker was not set", "err", err)
	}
	s.noteRefusal(ctx, ap.ID, RefusedNotHere)
	return store.User{}, store.AppPassword{}, errWrongAppPassword
}

// Why one of the person's own app passwords was last refused
// (Refusal.Reason).
const (
	// RefusedNotHere: sent where it does not open (a mailbox that is not
	// the person's, a use its scope lacks); notHere.
	RefusedNotHere = "not_here"
	// RefusedDisabled: the account is disabled.
	RefusedDisabled = "disabled"
)

// Refusal is the last time one of a person's own app passwords was
// refused, for the native app's Contacts and Calendar screen (native
// dav-accounts/{id}, lastRefusal): a profile that is installed but never
// signs in can say why. Only a stored password's refusals are kept: a
// wrong secret is nobody's, and a right one is never held back by a
// wait (decisions.md, 2026-12-07), so there is no wait to report.
type Refusal struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason" enum:"not_here,disabled" doc:"not_here: sent for a mailbox or a use it does not open (a mailbox moved to someone else); disabled: the account is disabled"`
}

// refusalKey is where an app password's last refusal is kept a day.
func refusalKey(apID int64) string {
	return kv.Prefix + "ap-refused:" + strconv.FormatInt(apID, 10)
}

// noteRefusal keeps the refusal as the password's last; a failure is only
// logged (the refusal itself stands).
func (s *Service) noteRefusal(ctx context.Context, apID int64, reason string) {
	raw, _ := json.Marshal(Refusal{At: s.clock().UTC(), Reason: reason})
	if err := s.kv.Do(ctx, s.kv.B().Set().Key(refusalKey(apID)).Value(string(raw)).Ex(24*time.Hour).Build()).Error(); err != nil {
		s.log.WarnContext(ctx, "an app password's refusal was not kept", "err", err)
	}
}

// LastRefusal is the last refusal of an app password in the last day,
// nil for none. The caller has checked whose it is (GetAppPassword).
func (s *Service) LastRefusal(ctx context.Context, apID int64) (*Refusal, error) {
	raw, err := s.kv.Do(ctx, s.kv.B().Get().Key(refusalKey(apID)).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r Refusal
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	return &r, nil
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
	methods, err := s.methods(ctx, store.New(s.pool), row)
	return secondAfter(pending.Method, methods), err
}

// ClearSigninWaits lifts every wait on a person's sign-in (Administration,
// People, "Clear sign-in waits"): the counts of wrong passwords, codes and
// imported mail passwords on their account, a stranger's and each known
// device's (tries.ForgetAll), so an admin can let someone in again
// without the database. It is audited with the number cleared, also when
// there was none to clear, as every admin action on a person is.
// Nothing else changes: their password, sessions and app passwords stay.
func (s *Service) ClearSigninWaits(ctx context.Context, actor audit.Actor, userID int64) error {
	row, err := store.New(s.pool).GetUser(ctx, userID)
	if db.NotFound(err) {
		return fault.NotFound
	}
	if err != nil {
		return err
	}
	n, err := s.tries.ForgetAll(ctx, tries.Account(userID))
	if err != nil {
		return err
	}
	return s.record(ctx, actor, audit.UserSigninWaitsCleared, target(row), map[string]any{"cleared": n})
}
