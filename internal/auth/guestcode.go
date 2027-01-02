package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/audit"
	"hearth/internal/auth/session"
	"hearth/internal/auth/tries"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	hmail "hearth/internal/mail"
	"hearth/internal/signinways"
)

// Signing in with a code mailed to the account's address.
//
// Guests (docs/plans/sharing-and-sites.md, section 3, "A guest") are
// invited by address when something is shared with them and never get a
// password to remember: the code is their only way in. Members may use
// one in place of their password when the admins allow it
// (signinways.Ways.EmailCodes, on unless switched off;
// docs/decisions.md, 2026-12-06): they type their username or address,
// the code goes to the account's address, and an authenticator app or a
// passkey is still asked after it (afterMail). An account whose only
// way in is the organisation's provider gets none.
//
// A code is six digits, lives ten minutes in Valkey as its SHA-256 (the
// code itself is never stored) and works once; wrong ones are counted
// like every other secret (internal/auth/tries: one free, then waits). A
// new code may be asked for every 30 seconds, and the mail one stranger
// can cause is held back (sendlimit.go). Asking answers the same whether
// the name is a guest's, a member's or nobody's, so the form tells
// nobody which it is.

const (
	guestCodeTTL    = 10 * time.Minute
	guestCodeResend = 30 * time.Second
	// guestMailWait is how long the page waits for the mail server.
	guestMailWait = 10 * time.Second
)

// The sign-in link's paths: the app's (in the association files, so it
// opens the app) and the web's (excluded from them, so it stays in the
// browser). internal/nativeapp names the same two.
const (
	AppSigninLinkPath = "/app/signin/code"
	WebSigninLinkPath = "/signin/code"
)

// GuestMailer sends the code (internal/mail; nil: mail is not set up, and
// guests cannot sign in).
type GuestMailer interface {
	Enabled() bool
	Send(ctx context.Context, msg hmail.Message) error
	// SignIn says whether the mail server takes Hearth's sign-in, sending
	// nothing.
	SignIn(ctx context.Context) error
}

// SetGuestMailer wires mail in (internal/app).
func (s *Service) SetGuestMailer(m GuestMailer) { s.guestMail = m }

var (
	errGuestCode    = fault.New(401, "wrong_code", "Wrong or expired code")
	errGuestMailOff = fault.New(503, "mail_off", "Sending mail is not set up on this server")
)

func guestCodeKey(uid int64) string  { return "auth:guestcode:" + strconv.FormatInt(uid, 10) }
func guestCodeSent(uid int64) string { return "auth:guestcode-sent:" + strconv.FormatInt(uid, 10) }

// guestStateKey keeps the state answered to an address for the resend
// wait, whoever's the address is: asking twice within it answers the same
// state for a guest (whose mailed link carries it) and for anyone else,
// so the answers never tell which addresses are guests'.
func guestStateKey(address string) string { return "auth:guestcode-state:" + hashCode(address) }

// hashCode is how a code is kept.
func hashCode(code string) string {
	h := sha256.Sum256([]byte(code))
	return hex.EncodeToString(h[:])
}

// codeAccount finds the enabled account a code may be mailed for, or
// reports none (found false) without saying why: a guest named by their
// address, or a member named by username or address when the admins
// allow members' codes and the provider is not their only way in. The
// account must have an address that can receive mail.
func (s *Service) codeAccount(ctx context.Context, login string) (store.User, bool, error) {
	q := store.New(s.pool)
	row, err := q.FindUserByLogin(ctx, login)
	if db.NotFound(err) {
		return row, false, nil
	}
	if err != nil {
		return row, false, err
	}
	if row.DisabledAt != nil || row.Email == nil || hmail.Placeholder(*row.Email) {
		return row, false, nil
	}
	if row.Kind == "guest" {
		return row, strings.EqualFold(*row.Email, login), nil
	}
	ways, err := s.settings(ctx)
	if err != nil || !ways.EmailCodes {
		return row, false, err
	}
	only, err := s.ssoOnly(ctx, q, row)
	return row, !only, err
}

// SetSigninSettings wires in the admins' sign-in settings
// (internal/signinways). Called at start-up only.
func (s *Service) SetSigninSettings(get func(ctx context.Context) (signinways.Ways, error)) {
	s.ways = get
}

// settings are the admins' sign-in settings, or the defaults where none
// are wired in.
func (s *Service) settings(ctx context.Context) (signinways.Ways, error) {
	if s.ways == nil {
		return signinways.Defaults(), nil
	}
	return s.ways(ctx)
}

// GuestCodeStart mails a sign-in code to the account address names (a
// guest's address; a member's username or address) and answers the
// sign-in's state (see above). It answers alike, with a state, for a
// name no code is mailed for, and before anything is looked up or mailed,
// so the answer's time tells nothing either. A mail server that is down is
// asked first and said to everybody; a mail it refuses later is only in
// the log. (The name is the guests':
// theirs was the first code, and the apps call the route by it.)
func (s *Service) GuestCodeStart(ctx context.Context, c Client, address string) (string, error) {
	address = strings.ToLower(strings.TrimSpace(address))
	if address == "" || len(address) > 254 {
		return "", fault.Invalid("login_invalid", "Enter your username or email")
	}
	if s.guestMail == nil || !s.guestMail.Enabled() {
		return "", errGuestMailOff
	}
	if err := s.mails.network(ctx, c); err != nil {
		return "", err
	}
	ask, cancel := context.WithTimeout(ctx, guestMailWait)
	defer cancel()
	if err := s.guestMail.SignIn(ask); err != nil {
		s.log.ErrorContext(ctx, "sign-in code not sent: the mail server does not answer", "err", err)
		return "", fault.New(502, "mail_failed", "The mail could not be sent")
	}
	state, err := s.guestState(ctx, address)
	if err != nil {
		return "", err
	}
	s.later.Go(ctx, func(ctx context.Context) {
		if err := s.mailGuestCode(ctx, c, address, state); err != nil {
			s.log.ErrorContext(ctx, "sign-in code not sent", "err", err)
		}
	})
	return state, nil
}

// mailGuestCode makes the code of the sign-in with this state and mails
// it, when address names an account codes are mailed for.
func (s *Service) mailGuestCode(ctx context.Context, c Client, address, state string) error {
	row, ok, err := s.codeAccount(ctx, address)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	// One code per 30 seconds, whoever asks; asked for sooner, it is no
	// mail and not one of the hour's (sendlimit.go).
	switch err := s.kv.Do(ctx, s.kv.B().Set().Key(guestCodeSent(row.ID)).Value("1").Nx().Px(guestCodeResend).Build()).Error(); {
	case valkey.IsValkeyNil(err):
		return nil // one was sent moments ago, with this state
	case err != nil:
		return err
	}
	if !s.mails.account(ctx, s.log, row.ID) {
		return nil
	}
	code, err := mailedCode()
	if err != nil {
		return err
	}
	// The state is kept beside the code's hash, so a link's completion can
	// be held to the sign-in it came from (GuestCodeFinish).
	if err := s.kv.Do(ctx, s.kv.B().Hset().Key(guestCodeKey(row.ID)).FieldValue().FieldValue("hash", hashCode(code)).FieldValue("state", state).Build()).Error(); err != nil {
		return err
	}
	if err := s.kv.Do(ctx, s.kv.B().Pexpire().Key(guestCodeKey(row.ID)).Milliseconds(guestCodeTTL.Milliseconds()).Build()).Error(); err != nil {
		return err
	}
	link := s.SigninLink(c.App, address, code, state)
	msg := hmail.SignInCode(*row.Email, code, link, guestCodeTTL, s.origin)
	if err := s.guestMail.Send(ctx, msg); err != nil {
		s.forget(ctx, guestCodeSent(row.ID))
		return fmt.Errorf("user %d: %w", row.ID, err)
	}
	return nil
}

// SigninLink is a sign-in mail's link back to where the sign-in began:
// the app's path when the app asked, the web's otherwise, with the
// address, the code and the state in the fragment.
func (s *Service) SigninLink(app bool, address, code, state string) string {
	path := WebSigninLinkPath
	if app {
		path = AppSigninLinkPath
	}
	q := url.Values{"a": {address}, "c": {code}, "s": {state}}
	return s.origin + path + "#" + q.Encode()
}

// guestState is the state answered for an address: the one answered in
// the last resend wait, or a new random one.
func (s *Service) guestState(ctx context.Context, address string) (string, error) {
	b := make([]byte, 16)
	rand.Read(b)
	fresh := base64.RawURLEncoding.EncodeToString(b)
	key := guestStateKey(address)
	switch err := s.kv.Do(ctx, s.kv.B().Set().Key(key).Value(fresh).Nx().Px(guestCodeResend).Build()).Error(); {
	case err == nil:
		return fresh, nil
	case !valkey.IsValkeyNil(err):
		return "", err
	}
	held, err := s.kv.Do(ctx, s.kv.B().Get().Key(key).Build()).ToString()
	if valkey.IsValkeyNil(err) {
		// It ended between the two calls: this one starts a new wait.
		return fresh, s.kv.Do(ctx, s.kv.B().Set().Key(key).Value(fresh).Px(guestCodeResend).Build()).Error()
	}
	return held, err
}

// GuestCodeFinish signs in with the code from the mail: a guest at once,
// a member as after their password (a second step that is not mail is
// still asked: afterMail). state
// is the start's, sent by a device completing from the link; then it
// must be the state the code was mailed with (a mismatch is a wrong
// code). Empty: the code alone, as typed or as "sign in here" on
// another device.
func (s *Service) GuestCodeFinish(ctx context.Context, c Client, address, code, state string) (Result, error) {
	address = strings.ToLower(strings.TrimSpace(address))
	code = strings.TrimSpace(code)
	if address == "" || len(address) > 254 || len(code) != 6 {
		return Result{}, errGuestCode
	}
	row, ok, err := s.codeAccount(ctx, address)
	if err != nil {
		return Result{}, err
	}
	try, err := s.guestTry(ctx, c, address, row, ok)
	if err != nil {
		return Result{}, err
	}
	fail := func() (Result, error) {
		t := audit.Target{Type: "user", Name: clip(address)}
		if ok {
			t = target(row)
		}
		_ = s.record(ctx, audit.Actor{}, audit.SigninFailed, t, map[string]any{"step": "email_code"})
		return Result{}, try.Wrong(ctx, errGuestCode)
	}
	if !ok {
		return fail()
	}
	key := guestCodeKey(row.ID)
	held, err := s.kv.Do(ctx, s.kv.B().Hgetall().Key(key).Build()).AsStrMap()
	if err != nil || held["hash"] == "" {
		return fail()
	}
	if subtle.ConstantTimeCompare([]byte(held["hash"]), []byte(hashCode(code))) != 1 {
		return fail()
	}
	if state != "" && subtle.ConstantTimeCompare([]byte(held["state"]), []byte(state)) != 1 {
		return fail()
	}
	// Once: whoever deletes the key first signs in.
	gone, err := s.kv.Do(ctx, s.kv.B().Del().Key(key).Build()).AsInt64()
	if err != nil {
		try.Void(ctx)
		return Result{}, err
	}
	if gone != 1 {
		return fail()
	}
	try.Right(ctx)
	if row.Kind == "guest" {
		return s.signIn(ctx, c, row, session.SigninEmailCode, nil)
	}
	return s.afterMail(ctx, c, store.New(s.pool), row, session.SigninEmailCode)
}

// guestTry begins a try at an emailed sign-in code (internal/auth/tries),
// counted under the account when a code may be mailed for the name and
// under the name otherwise, so both are answered alike.
func (s *Service) guestTry(ctx context.Context, c Client, address string, row store.User, ok bool) (*tries.Try, error) {
	if ok {
		return s.accountTry(ctx, c, tries.EmailCode, row)
	}
	return s.begin(ctx, c, tries.EmailCode, tries.Unknown(address), "", address)
}
