package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math/big"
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
)

// Guests sign in with a code mailed to their address
// (docs/plans/sharing-and-sites.md, section 3, "A guest"): people outside
// are invited by address when something is shared with them, and never
// get a password to remember. The code proves control of the mailbox
// now; it is offered to guests only, since members have their own
// password and second factor.
//
// A code is six digits, lives ten minutes in Valkey as its SHA-256 (the
// code itself is never stored) and works once; wrong ones are counted
// like every other secret (internal/auth/tries: two free, then waits). A new
// code may be asked for every 30 seconds. Asking answers the same whether
// or not the address is a guest's, so the form tells nobody who is one.

const (
	guestCodeTTL    = 10 * time.Minute
	guestCodeResend = 30 * time.Second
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

// guestByAddress finds the enabled guest with this address, or reports
// none (found false) without saying why.
func (s *Service) guestByAddress(ctx context.Context, address string) (store.User, bool, error) {
	row, err := store.New(s.pool).FindUserByLogin(ctx, address)
	if db.NotFound(err) {
		return row, false, nil
	}
	if err != nil {
		return row, false, err
	}
	ok := row.Kind == "guest" && row.DisabledAt == nil && row.Email != nil && strings.EqualFold(*row.Email, address)
	return row, ok, nil
}

// GuestCodeStart mails a sign-in code to a guest's address and answers
// the sign-in's state (see above). It answers alike, with a state, for an
// address that is no guest's.
func (s *Service) GuestCodeStart(ctx context.Context, c Client, address string) (string, error) {
	address = strings.ToLower(strings.TrimSpace(address))
	if address == "" || len(address) > 254 {
		return "", fault.Invalid("email_invalid", "Not an email address")
	}
	if s.guestMail == nil || !s.guestMail.Enabled() {
		return "", errGuestMailOff
	}
	state, err := s.guestState(ctx, address)
	if err != nil {
		return "", err
	}
	row, ok, err := s.guestByAddress(ctx, address)
	if err != nil {
		return "", err
	}
	if !ok || hmail.Placeholder(address) {
		return state, nil
	}
	// One code per 30 seconds, whoever asks.
	switch err := s.kv.Do(ctx, s.kv.B().Set().Key(guestCodeSent(row.ID)).Value("1").Nx().Px(guestCodeResend).Build()).Error(); {
	case valkey.IsValkeyNil(err):
		return state, nil // one was sent moments ago, with this state
	case err != nil:
		return "", err
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	code := fmt.Sprintf("%06d", n.Int64())
	// The state is kept beside the code's hash, so a link's completion can
	// be held to the sign-in it came from (GuestCodeFinish).
	if err := s.kv.Do(ctx, s.kv.B().Hset().Key(guestCodeKey(row.ID)).FieldValue().FieldValue("hash", hashCode(code)).FieldValue("state", state).Build()).Error(); err != nil {
		return "", err
	}
	if err := s.kv.Do(ctx, s.kv.B().Pexpire().Key(guestCodeKey(row.ID)).Milliseconds(guestCodeTTL.Milliseconds()).Build()).Error(); err != nil {
		return "", err
	}
	link := s.SigninLink(c.App, address, code, state)
	msg := hmail.Message{To: *row.Email, Subject: code + " is your Hearth sign-in code",
		Text: "Your sign-in code is " + code + ".\n\nOr open this link where you asked for it:\n" + link +
			"\n\nIt works once, for ten minutes. If you did not ask for it, ignore this mail.\n"}
	if err := s.guestMail.Send(ctx, msg); err != nil {
		s.log.ErrorContext(ctx, "guest code not sent", "user", row.ID, "err", err)
		return "", fault.New(502, "mail_failed", "The mail could not be sent")
	}
	return state, nil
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

// GuestCodeFinish signs a guest in with the code from their mail. state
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
	row, ok, err := s.guestByAddress(ctx, address)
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
	return s.signIn(ctx, c, row, session.SigninEmailCode, nil)
}

// guestTry begins a try at a guest's emailed code (internal/auth/tries),
// counted under the account when the address is a guest's and under the
// address otherwise, so both are answered alike.
func (s *Service) guestTry(ctx context.Context, c Client, address string, row store.User, ok bool) (*tries.Try, error) {
	if ok {
		return s.accountTry(ctx, c, tries.EmailCode, row)
	}
	return s.begin(ctx, c, tries.EmailCode, tries.Unknown(address), "", address)
}
