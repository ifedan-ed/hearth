package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/audit"
	"hearth/internal/auth/session"
	"hearth/internal/auth/tries"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	hmail "hearth/internal/mail"
)

// A person's own change of address (docs/identity.md, section 8,
// "Takeover by address"). An account's address is an identity: a share
// "with an address" lands in the account that holds it, calendar
// invitations and the directory's users are matched by it, and Hearth's
// signing authority writes it into a certificate. So it is never taken on
// trust: the new address gets a six-digit code (ten minutes, once, bound
// to the session that asked, counted as every mailed code is), and only
// the code writes it. The address it replaces is told, and so is the
// person under the bell. Guests cannot change theirs at all, and a server
// that sends no mail changes none this way (an admin still can).

var (
	errGuestAddress   = fault.New(403, "guest_address", "A guest's address cannot be changed")
	errAddressNoMail  = fault.Invalid("email_unreachable", "Not an address that can receive mail")
	errAddressTaken   = fault.Conflict("email_taken", "Email already in use")
	errNoEmailPending = fault.New(401, "wrong_code", "Wrong or expired code")
)

func emailChangeKey(uid int64) string { return "auth:email-change:" + strconv.FormatInt(uid, 10) }

// emailChangeSent holds back a second mail to the same address from the
// same session. Another address is another key: a mistyped address
// corrected at once still gets its code.
func emailChangeSent(sessID, address string) string {
	return "auth:email-change-sent:" + sessID + ":" + hashCode(strings.ToLower(address))
}

// mailedCode is a new six-digit code, as every mailed code is.
func mailedCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// BeginEmailChange mails the code that proves next to next. The caller
// has cleaned next and seen that no other account holds it
// (users.OwnAddressEdit). Asking again replaces the last code, also one
// for another address: one change waits at a time.
func (s *Service) BeginEmailChange(ctx context.Context, sess *session.Session, next string) error {
	row, err := s.user(ctx, sess.UserID)
	if err != nil {
		return err
	}
	switch {
	case row.Kind == "guest":
		return errGuestAddress
	case hmail.Placeholder(next):
		return errAddressNoMail
	case s.guestMail == nil || !s.guestMail.Enabled():
		return errGuestMailOff
	}
	switch err := s.kv.Do(ctx, s.kv.B().Set().Key(emailChangeSent(sess.ID, next)).Value("1").Nx().Px(mailCodeResend).Build()).Error(); {
	case valkey.IsValkeyNil(err):
		return nil // one went moments ago
	case err != nil:
		return err
	}
	code, err := mailedCode()
	if err != nil {
		return err
	}
	key := emailChangeKey(row.ID)
	// Written with its end in one round trip, and removed if any part
	// failed: a code never outlives its ten minutes.
	for _, r := range s.kv.DoMulti(ctx,
		s.kv.B().Del().Key(key).Build(),
		s.kv.B().Hset().Key(key).FieldValue().FieldValue("hash", hashCode(code)).FieldValue("sess", sess.ID).FieldValue("email", next).Build(),
		s.kv.B().Pexpire().Key(key).Milliseconds(mailCodeTTL.Milliseconds()).Build()) {
		if err := r.Error(); err != nil {
			_ = s.kv.Do(ctx, s.kv.B().Del().Key(key).Build()).Error()
			return err
		}
	}
	msg := hmail.Message{To: next, Subject: code + " is your Hearth code",
		Text: "Your code is " + code + ".\n\nIt makes this the address of the Hearth account " + row.Username +
			". It works once, for ten minutes. If you did not ask for it, do nothing: the address is not used without the code.\n"}
	if err := s.guestMail.Send(ctx, msg); err != nil {
		s.log.ErrorContext(ctx, "address code not sent", "user", row.ID, "err", err)
		return fault.New(502, "mail_failed", "The mail could not be sent")
	}
	return nil
}

// ConfirmEmailChange takes the code mailed by BeginEmailChange for this
// session and makes the address the account's. A wrong code is a counted
// try (tries.EmailCode). The address is checked against other accounts
// again by the write itself (the unique index): the ten minutes are long
// enough for an admin or the directory to have given it to someone.
func (s *Service) ConfirmEmailChange(ctx context.Context, c Client, sess *session.Session, code string) error {
	row, err := s.user(ctx, sess.UserID)
	if err != nil {
		return err
	}
	if row.Kind == "guest" {
		return errGuestAddress
	}
	try, err := s.accountTry(ctx, c, tries.EmailCode, row)
	if err != nil {
		return err
	}
	key := emailChangeKey(row.ID)
	held, err := s.kv.Do(ctx, s.kv.B().Hgetall().Key(key).Build()).AsStrMap()
	if err != nil {
		try.Void(ctx)
		return err
	}
	code = strings.TrimSpace(code)
	if held["hash"] == "" || held["email"] == "" || len(code) != 6 || held["sess"] != sess.ID ||
		subtle.ConstantTimeCompare([]byte(held["hash"]), []byte(hashCode(code))) != 1 {
		return try.Wrong(ctx, errNoEmailPending)
	}
	gone, err := s.kv.Do(ctx, s.kv.B().Del().Key(key).Build()).AsInt64()
	if err != nil {
		try.Void(ctx)
		return err
	}
	if gone != 1 { // used by a request beside this one
		return try.Wrong(ctx, errNoEmailPending)
	}
	try.Right(ctx)
	next := held["email"]
	err = s.inTx(ctx, func(q *store.Queries) error {
		n, err := q.SetConfirmedEmail(ctx, store.SetConfirmedEmailParams{ID: row.ID, Email: next})
		if err != nil {
			return err
		}
		if n == 0 {
			return fault.Unauthorized
		}
		// The addresses are in the audit log masked, as the screens show
		// them: enough to follow a change, not a list of mailboxes.
		details := map[string]any{"to": maskAddress(next)}
		if row.Email != nil {
			details["from"] = maskAddress(*row.Email)
		}
		return audit.Record(ctx, q, actorOf(row), audit.EmailChanged, target(row), details)
	})
	if db.IsUniqueViolation(err) {
		return errAddressTaken
	}
	if err != nil {
		return err
	}
	// The address it replaces is told: if it was not its owner, they
	// learn of it where the changer cannot delete the mail.
	if row.Email != nil && !hmail.Placeholder(*row.Email) {
		msg := hmail.Message{To: *row.Email, Subject: "The address of your Hearth account was changed",
			Text: "The address of the Hearth account " + row.Username + " is now " + maskAddress(next) +
				". Mail from Hearth no longer comes here.\n\nIf you did not change it, sign in, change your password and set your address again, or ask your administrator.\n"}
		if err := s.guestMail.Send(ctx, msg); err != nil {
			s.log.ErrorContext(ctx, "address change notice not sent", "user", row.ID, "err", err)
		}
	}
	s.NotifySecurity(ctx, row.ID, "Your email address was changed")
	// What follows the address elsewhere is told, as for an address an
	// admin or the directory writes (users' OnProfile): the person's
	// Hearth Mail mailbox may be linked by it (internal/mailprov).
	for _, f := range s.emailChanged {
		f(context.WithoutCancel(ctx), []int64{row.ID})
	}
	return nil
}

// OnEmailChanged adds a listener of people whose own address change was
// just confirmed (ConfirmEmailChange). It runs after the write is saved
// and must not fail. Called at start-up only.
func (s *Service) OnEmailChanged(f func(ctx context.Context, users []int64)) {
	s.emailChanged = append(s.emailChanged, f)
}
