package auth

import (
	"context"
	"crypto/subtle"
	"strconv"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/audit"
	"hearth/internal/auth/session"
	"hearth/internal/auth/tries"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	hmail "hearth/internal/mail"
	"hearth/internal/orgpolicy"
)

// Two-factor policies (docs/plans/organisations.md, O2). Every completed
// sign-in passes through gate (from signIn, so the password, the second
// step, a passkey alone and an invitation are judged alike): a member a
// policy covers who has none of the allowed ways set up is signed in
// during the grace period (the session notes how much is left), and once
// it is over gets a setup session instead, which opens nothing but
// setting up a way (the Setup access). Setting one up there signs in.
//
// Emailed codes are the third way a policy may count: chosen at the
// setup step by proving the address with a code, then asked for after
// the password at every sign-in. They prove the mailbox only, so they
// never count as a second factor for Passwords and Talk
// (session.SecondFactor).

// MethodEmailCode: a code mailed to the account's proven address.
const MethodEmailCode = "email_code"

const (
	mailCodeTTL    = 10 * time.Minute
	mailCodeResend = 30 * time.Second
)

var (
	errNoAddress  = fault.New(409, "no_address", "This account has no address that can receive mail")
	errMailCode   = fault.New(401, "wrong_code", "Wrong or expired code")
	errNotAllowed = fault.Invalid("method_not_allowed", "Not one of the ways allowed here")
)

func mailCodeKey(uid int64) string { return "auth:2fa-mail:" + strconv.FormatInt(uid, 10) }

// mailCodeSent holds back a second mail for the same sign-in (a new
// sign-in may ask at once: its code replaces the last one).
func mailCodeSent(sessID string) string { return "auth:2fa-mail-sent:" + sessID }

// gate is the policy's word on a sign-in that passed every step the
// account has: Setup (the grace period is over: a setup session), a Due
// (inside the grace period), or neither (no policy, or a way is set up).
// Guests are not covered. One statement when no policy covers the
// person.
//
// method is how this sign-in went: one through the organisation's
// provider is refused nothing by an SSO-only policy, and its second step
// there counts as a way set up when the admins chose to trust it
// (session.SigninSSOMFA). Any other way is refused under an SSO-only
// policy (ssoRequired).
func (s *Service) gate(ctx context.Context, q *store.Queries, row store.User, method string) (setup bool, due *session.Due, eff orgpolicy.Effective, err error) {
	return s.gateFor(ctx, q, row, method, graceCount)
}

// graceUse is what a pass through the gate does to a grace period.
type graceUse int

const (
	// graceCount: this is a sign-in, and is counted.
	graceCount graceUse = iota
	// graceLook: nothing is counted; the answer is what counting would give
	// (the page that allows an app in, appsignin.go).
	graceLook
	// graceCounted: a sign-in the grace period has already counted, carried
	// on (an app let in by a browser that signed in only for that). It is
	// judged as it was then; one from before the policy is counted now.
	graceCounted
)

// gateFor is gate with what it does to the grace period.
func (s *Service) gateFor(ctx context.Context, q *store.Queries, row store.User, method string, use graceUse) (setup bool, due *session.Due, eff orgpolicy.Effective, err error) {
	if row.Kind == "guest" {
		return false, nil, eff, nil
	}
	eff, err = orgpolicy.For(ctx, q, row.ID)
	if err != nil {
		return false, nil, eff, err
	}
	if err := s.refuseUnderSSO(ctx, row, method, eff); err != nil {
		return false, nil, eff, err
	}
	if s.lookBack {
		// Nothing can be set up in a copy: a way that is set up was asked
		// for, and no grace period is counted.
		return false, nil, eff, nil
	}
	if !eff.TwoFactor {
		return false, nil, eff, nil
	}
	met, err := s.policyMet(ctx, q, row, eff)
	met = met || method == session.SigninSSOMFA || method == session.SigninKerberosStrong
	if err != nil {
		return false, nil, eff, err
	}
	if met {
		if use == graceLook {
			return false, nil, eff, nil
		}
		return false, nil, eff, q.EndGrace(ctx, row.ID)
	}
	g, err := s.graceOf(ctx, q, row.ID, use)
	if err != nil {
		return false, nil, eff, err
	}
	if eff.GraceOver(g.FirstAt, int(g.Signins), now()) {
		return true, nil, eff, nil
	}
	return false, &session.Due{Signins: eff.GraceSignins - int(g.Signins),
		Until: g.FirstAt.Add(time.Duration(eff.GraceDays) * 24 * time.Hour)}, eff, nil
}

// graceOf is a person's grace period with this sign-in in it.
func (s *Service) graceOf(ctx context.Context, q *store.Queries, uid int64, use graceUse) (store.CountGraceRow, error) {
	if use != graceCount {
		g, err := q.Grace(ctx, uid)
		switch {
		case err == nil && use == graceLook:
			g.Signins++
			return store.CountGraceRow(g), nil
		case err == nil:
			return store.CountGraceRow(g), nil
		case !db.NotFound(err):
			return store.CountGraceRow{}, err
		case use == graceLook:
			return store.CountGraceRow{FirstAt: now(), Signins: 1}, nil
		}
	}
	return q.CountGrace(ctx, uid)
}

// secondStepDue says whether a session signed in by method went past
// fewer steps than the account asks for now: a password alone (or a mailed
// code, or a Kerberos ticket) from before the person set up a second step.
// Nothing that lives on by itself may be made from it (appsignin.go).
func (s *Service) secondStepDue(ctx context.Context, q *store.Queries, row store.User, method string) (bool, error) {
	mail := false
	switch method {
	case session.SigninPassword, session.SigninKerberos:
	case session.SigninEmailCode:
		mail = true
	case session.SigninPasswordEmailCode, session.SigninKerberos + "+" + MethodEmailCode:
		if emailCodeOn(row) {
			return false, nil
		}
	default:
		return false, nil
	}
	methods, err := s.methods(ctx, q, row)
	if mail {
		methods = notMail(methods)
	}
	return len(methods) > 0, err
}

// limitsOf are a policy's session limits as a session keeps them (O3).
func limitsOf(eff orgpolicy.Effective) session.Limits {
	l := session.Limits{IdleMinutes: eff.IdleMinutes, MaxHours: eff.MaxHours, E2EE: eff.E2EE, CopilotOff: eff.AI.CopilotOff}
	if eff.Sharing != (orgpolicy.Sharing{}) {
		sh := eff.Sharing
		l.Sharing = &sh
	}
	return l
}

// limitsFor reads a person's session limits again after a policy
// changed (the session store's Limiter). Guests have none.
func (s *Service) limitsFor(ctx context.Context, userID int64) (session.Limits, error) {
	q := store.New(s.pool)
	row, err := q.GetUser(ctx, userID)
	if db.NotFound(err) {
		return session.Limits{}, nil // a gone account's session ends by its own check
	}
	if err != nil || row.Kind == "guest" {
		return session.Limits{}, err
	}
	eff, err := orgpolicy.For(ctx, q, userID)
	return limitsOf(eff), err
}

// policyMet says whether the account has one of the ways the policy
// counts set up.
func (s *Service) policyMet(ctx context.Context, q *store.Queries, row store.User, eff orgpolicy.Effective) (bool, error) {
	if eff.Allows(orgpolicy.MethodTOTP) && row.TotpEnabledAt != nil {
		return true, nil
	}
	if eff.Allows(orgpolicy.MethodEmailCode) && emailCodeOn(row) {
		return true, nil
	}
	if eff.Allows(orgpolicy.MethodPasskey) {
		keys, err := q.ListPasskeys(ctx, row.ID)
		return len(keys) > 0, err
	}
	return false, nil
}

// emailCodeOn says whether the account chose emailed codes and still
// has an address that can receive them.
func emailCodeOn(row store.User) bool {
	return row.EmailCodeAt != nil && row.Email != nil && !hmail.Placeholder(*row.Email)
}

// SetupInfo is what the setup step offers: the ways the policy counts,
// and the address codes would go to (masked; "" when there is none that
// can receive mail, and emailed codes are then not offered).
type SetupInfo struct {
	Methods []string `json:"methods"`
	Email   string   `json:"email,omitempty"`
}

// Setup is what a setup session's page shows.
func (s *Service) Setup(ctx context.Context, sess *session.Session) (SetupInfo, error) {
	row, err := s.user(ctx, sess.UserID)
	if err != nil {
		return SetupInfo{}, err
	}
	eff, err := orgpolicy.For(ctx, store.New(s.pool), row.ID)
	if err != nil {
		return SetupInfo{}, err
	}
	out := SetupInfo{Methods: []string{}}
	for _, m := range orgpolicy.AllMethods {
		if !eff.Allows(m) {
			continue
		}
		if m == orgpolicy.MethodEmailCode {
			if row.Email == nil || hmail.Placeholder(*row.Email) {
				continue
			}
			out.Email = maskAddress(*row.Email)
		}
		out.Methods = append(out.Methods, m)
	}
	return out, nil
}

// maskAddress shows enough of an address to recognise it: d•••@hospital.org.
func maskAddress(a string) string {
	local, domain, ok := strings.Cut(a, "@")
	if !ok || local == "" {
		return a
	}
	return local[:1] + "•••@" + domain
}

// setupUser is the account of a setup session, still enabled.
func (s *Service) setupUser(ctx context.Context, sess *session.Session) (store.User, error) {
	if sess.State != session.Setup {
		return store.User{}, fault.Unauthorized
	}
	return s.pendingUser(ctx, sess)
}

// allowedHere refuses a way the person's policy does not count.
func (s *Service) allowedHere(ctx context.Context, row store.User, method string) error {
	eff, err := orgpolicy.For(ctx, store.New(s.pool), row.ID)
	if err != nil {
		return err
	}
	if !eff.Allows(method) {
		return errNotAllowed
	}
	return nil
}

// SetupTOTP starts an authenticator app at the setup step.
func (s *Service) SetupTOTP(ctx context.Context, sess *session.Session) (TOTPSetup, error) {
	row, err := s.setupUser(ctx, sess)
	if err != nil {
		return TOTPSetup{}, err
	}
	if err := s.allowedHere(ctx, row, orgpolicy.MethodTOTP); err != nil {
		return TOTPSetup{}, err
	}
	return s.BeginTOTP(ctx, row.ID)
}

// SetupConfirmTOTP turns the app on with its first code and signs in;
// the backup codes made with it come back to be shown once.
func (s *Service) SetupConfirmTOTP(ctx context.Context, c Client, sess *session.Session, code string) (Result, []string, error) {
	row, err := s.setupUser(ctx, sess)
	if err != nil {
		return Result{}, nil, err
	}
	codes, err := s.ConfirmTOTP(ctx, row.ID, code)
	if err != nil {
		return Result{}, nil, err
	}
	row, err = s.user(ctx, row.ID)
	if err != nil {
		return Result{}, nil, err
	}
	res, err := s.signIn(ctx, c, row, sess.WithSecond(MethodTOTP), sess)
	return res, codes, err
}

// SetupPasskey starts adding a passkey at the setup step.
func (s *Service) SetupPasskey(ctx context.Context, sess *session.Session) (*protocol.CredentialCreation, error) {
	row, err := s.setupUser(ctx, sess)
	if err != nil {
		return nil, err
	}
	if err := s.allowedHere(ctx, row, orgpolicy.MethodPasskey); err != nil {
		return nil, err
	}
	return s.BeginPasskeyRegistration(ctx, sess)
}

// SetupFinishPasskey stores the passkey and signs in; backup codes are
// made with a first second factor, as an authenticator app's are.
func (s *Service) SetupFinishPasskey(ctx context.Context, c Client, sess *session.Session, name string, body []byte) (Result, []string, error) {
	row, err := s.setupUser(ctx, sess)
	if err != nil {
		return Result{}, nil, err
	}
	if _, err := s.FinishPasskeyRegistration(ctx, sess, name, body); err != nil {
		return Result{}, nil, err
	}
	var codes []string
	if err := s.inTx(ctx, func(q *store.Queries) error {
		codes, err = s.ensureBackupCodes(ctx, q, row.ID)
		return err
	}); err != nil {
		return Result{}, nil, err
	}
	res, err := s.signIn(ctx, c, row, sess.WithSecond(MethodPasskey), sess)
	return res, codes, err
}

// SendMailCode mails a six-digit code to the account's address: the
// second step of a pending sign-in whose account chose emailed codes, or
// the proof of the address at the setup step. One a 30 seconds; it lives
// ten minutes and works once.
func (s *Service) SendMailCode(ctx context.Context, sess *session.Session) error {
	row, err := s.pendingUser(ctx, sess)
	if err != nil {
		return err
	}
	switch {
	case sess.State == session.Pending && (!emailCodeOn(row) || sess.Method == session.SigninEmailCode):
		// Also after a first step that was a mailed code already
		// (secondAfter): a second one proves nothing more.
		return errNotAllowed
	case sess.State == session.Setup:
		if err := s.allowedHere(ctx, row, orgpolicy.MethodEmailCode); err != nil {
			return err
		}
	case sess.State != session.Pending:
		return fault.Unauthorized
	}
	if row.Email == nil || hmail.Placeholder(*row.Email) {
		return errNoAddress
	}
	if s.guestMail == nil || !s.guestMail.Enabled() {
		return errGuestMailOff
	}
	switch err := s.kv.Do(ctx, s.kv.B().Set().Key(mailCodeSent(sess.ID)).Value("1").Nx().Px(mailCodeResend).Build()).Error(); {
	case valkey.IsValkeyNil(err):
		return nil // one went moments ago
	case err != nil:
		return err
	}
	code, err := mailedCode()
	if err != nil {
		return err
	}
	// Bound to the session that asked: a code mailed for one sign-in
	// never completes another.
	if err := s.kv.Do(ctx, s.kv.B().Hset().Key(mailCodeKey(row.ID)).FieldValue().FieldValue("hash", hashCode(code)).FieldValue("sess", sess.ID).Build()).Error(); err != nil {
		return err
	}
	if err := s.kv.Do(ctx, s.kv.B().Pexpire().Key(mailCodeKey(row.ID)).Milliseconds(mailCodeTTL.Milliseconds()).Build()).Error(); err != nil {
		return err
	}
	msg := hmail.SecondStepCode(*row.Email, code, mailCodeTTL, s.origin)
	if err := s.guestMail.Send(ctx, msg); err != nil {
		s.log.ErrorContext(ctx, "second-step code not sent", "user", row.ID, "err", err)
		s.forget(ctx, mailCodeSent(sess.ID))
		return fault.New(502, "mail_failed", "The mail could not be sent")
	}
	return nil
}

// forget takes back the mark that a mail went moments ago, when it did
// not: asking again then sends it instead of saying it was sent. Also when
// the asker has left meanwhile.
func (s *Service) forget(ctx context.Context, key string) {
	if err := s.kv.Do(context.WithoutCancel(ctx), s.kv.B().Del().Key(key).Build()).Error(); err != nil {
		s.log.WarnContext(ctx, "a mail's wait not taken back", "err", err)
	}
}

// takeMailCode checks a mailed code against the one sent for sess,
// counted as every code is, and uses it up.
func (s *Service) takeMailCode(ctx context.Context, c Client, sess *session.Session, row store.User, code string) error {
	try, err := s.accountTry(ctx, c, tries.EmailCode, row)
	if err != nil {
		return err
	}
	key := mailCodeKey(row.ID)
	held, err := s.kv.Do(ctx, s.kv.B().Hgetall().Key(key).Build()).AsStrMap()
	if err != nil {
		try.Void(ctx)
		return err
	}
	code = strings.TrimSpace(code)
	if held["hash"] == "" || len(code) != 6 || held["sess"] != sess.ID ||
		subtle.ConstantTimeCompare([]byte(held["hash"]), []byte(hashCode(code))) != 1 {
		return s.secondFailed(ctx, try, row, MethodEmailCode)
	}
	gone, err := s.kv.Do(ctx, s.kv.B().Del().Key(key).Build()).AsInt64()
	if err != nil {
		try.Void(ctx)
		return err
	}
	if gone != 1 {
		return s.secondFailed(ctx, try, row, MethodEmailCode)
	}
	try.Right(ctx)
	return nil
}

// MailCode completes a pending sign-in with the code mailed for it.
func (s *Service) MailCode(ctx context.Context, c Client, pending *session.Session, code string) (Result, error) {
	row, err := s.pendingUser(ctx, pending)
	if err != nil {
		return Result{}, err
	}
	if pending.State != session.Pending || !emailCodeOn(row) || pending.Method == session.SigninEmailCode {
		return Result{}, errMailCode
	}
	if err := s.takeMailCode(ctx, c, pending, row, code); err != nil {
		return Result{}, err
	}
	// "password+email_code", or "kerberos+email_code" after a ticket.
	return s.signIn(ctx, c, row, pending.WithSecond(MethodEmailCode), pending)
}

// SetupMailCode proves the address with the code mailed to it, turns
// emailed codes on for the account, and signs in.
func (s *Service) SetupMailCode(ctx context.Context, c Client, sess *session.Session, code string) (Result, error) {
	row, err := s.setupUser(ctx, sess)
	if err != nil {
		return Result{}, err
	}
	if err := s.takeMailCode(ctx, c, sess, row, code); err != nil {
		return Result{}, err
	}
	err = s.inTx(ctx, func(q *store.Queries) error {
		if err := q.SetEmailCode(ctx, row.ID); err != nil {
			return err
		}
		return audit.Record(ctx, q, actorOf(row), audit.EmailCodeOn, target(row), nil)
	})
	if err != nil {
		return Result{}, err
	}
	s.NotifySecurity(ctx, row.ID, "Emailed codes were turned on as your second step")
	if row, err = s.user(ctx, row.ID); err != nil {
		return Result{}, err
	}
	// Set up after a sign-in that was a mailed code already: that code
	// is the sign-in (secondAfter).
	method := sess.WithSecond(MethodEmailCode)
	if sess.Method == session.SigninEmailCode {
		method = session.SigninEmailCode
	}
	return s.signIn(ctx, c, row, method, sess)
}

// MailOn says whether mail is set up, so codes can be mailed.
func (s *Service) MailOn() bool { return s.guestMail != nil && s.guestMail.Enabled() }
