package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/auth/session"
	"hearth/internal/auth/tries"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	hmail "hearth/internal/mail"
	"hearth/internal/users"
)

// A forgotten password, reset by a link mailed to the account's address
// (docs/decisions.md, 2026-12-06, "Self-service sign-in").
//
// The person types their username or address; the answer is the same for
// every name, and what follows runs after it (hmail.Later), so neither
// its words nor its timing tell whether an account exists. A member's
// enabled account with an address that can receive mail gets the link;
// a guest, a disabled account, one without an address and one whose only
// way in is the organisation's provider get nothing. An account's
// address is never a person's unproven word (emailchange.go), so it is
// the mailbox an admin, the directory, an invitation or a mailed code
// vouched for.
//
// The link (/invite/reset#<token>) is 256 random bits after the #, kept as its
// SHA-256, works once and for ResetLifetime; a new one ends those
// before. Using it sets the password, ends every session of the account
// (and clears its wrong tries, so a closed account opens), keeps app
// passwords and sync devices as a password change does, and signs in as
// a right password does: an authenticator app or a passkey is still
// asked, so mail never replaces a second step. An account made without a
// password (added by address, users.AddByEmail; or by the provider) sets
// its first password the same way.
//
// Held back like every mail a stranger can cause (sendlimit.go); a link
// that cannot be used is a wrong try against the network (tries.Reset).

const (
	// ResetPath is where the link opens: the signed-out pages' reset
	// step, under the invitation's path, which the web app already looks
	// for on its first page (web/src/App.tsx).
	ResetPath = "/invite/reset"
	// ResetLifetime: how long a link asked for on the sign-in page works.
	ResetLifetime = 30 * time.Minute
	// WelcomeLifetime: how long the first link of an account an admin
	// added by address works; after it, Forgot password mails another.
	WelcomeLifetime = 7 * 24 * time.Hour
)

// errResetGone answers every link that cannot be used: unknown, used,
// ended, or its account gone or disabled, alike.
var errResetGone = fault.New(404, "reset_gone", "This link can no longer be used")

// resetHash is how a link's token is kept and looked up.
func resetHash(token string) []byte {
	h := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return h[:]
}

// lifetimeText says a link's lifetime in a mail, from the value itself.
func lifetimeText(d time.Duration) string {
	if d >= 48*time.Hour {
		return fmt.Sprintf("%d days", int(d/(24*time.Hour)))
	}
	if d >= 2*time.Hour {
		return fmt.Sprintf("%d hours", int(d/time.Hour))
	}
	return fmt.Sprintf("%d minutes", int(d/time.Minute))
}

// resetAccount says whether row may reset its password by mail.
func (s *Service) resetAccount(ctx context.Context, q *store.Queries, row store.User) (bool, error) {
	if row.Kind != "user" || row.DisabledAt != nil || row.Email == nil || hmail.Placeholder(*row.Email) {
		return false, nil
	}
	only, err := s.ssoOnly(ctx, q, row)
	return !only, err
}

// ResetStart asks for a reset link for the account login names. It
// answers before anything is looked up: the same for every name.
func (s *Service) ResetStart(ctx context.Context, c Client, login string) error {
	login = strings.TrimSpace(login)
	if login == "" || len(login) > 254 {
		return fault.Invalid("login_invalid", "Enter your username or email")
	}
	if !s.MailOn() {
		return errGuestMailOff
	}
	if err := s.mails.network(ctx, c); err != nil {
		return err
	}
	s.later.Go(ctx, func(ctx context.Context) {
		q := store.New(s.pool)
		row, err := q.FindUserByLogin(ctx, login)
		if db.NotFound(err) {
			return
		}
		ok := err == nil
		if ok {
			ok, err = s.resetAccount(ctx, q, row)
		}
		if err != nil {
			s.log.ErrorContext(ctx, "reset: account not read", "err", err)
			return
		}
		if !ok || !s.mails.account(ctx, s.log, row.ID) {
			return
		}
		if err := s.mailReset(ctx, row, ResetLifetime, ""); err != nil {
			s.log.ErrorContext(ctx, "reset link not sent", "user", row.ID, "err", err)
		}
	})
	return nil
}

// MailSetPassword mails the first link to an account an admin just added
// by address (users.AddByEmail), or again from the account's page: the
// link to set a password, good for WelcomeLifetime. by is the admin's
// name, for the mail.
func (s *Service) MailSetPassword(ctx context.Context, userID int64, by string) error {
	if !s.MailOn() {
		return errGuestMailOff
	}
	q := store.New(s.pool)
	row, err := q.GetUser(ctx, userID)
	if db.NotFound(err) {
		return fault.NotFound
	}
	if err != nil {
		return err
	}
	ok, err := s.resetAccount(ctx, q, row)
	if err != nil {
		return err
	}
	if !ok {
		return errNoAddress
	}
	if err := s.mailReset(ctx, row, WelcomeLifetime, by); err != nil {
		s.log.ErrorContext(ctx, "set-password link not sent", "user", row.ID, "err", err)
		return fault.New(502, "mail_failed", "The mail could not be sent")
	}
	return nil
}

// mailReset makes row's link (ending those before) and mails it. by: the
// admin who added the account, for the first link; "" for a link the
// person asked for.
func (s *Service) mailReset(ctx context.Context, row store.User, life time.Duration, by string) error {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	token := base64.RawURLEncoding.EncodeToString(b)
	err := s.inTx(ctx, func(q *store.Queries) error {
		if err := q.DropExpiredPasswordResets(ctx); err != nil {
			return err
		}
		if err := q.DropPasswordResets(ctx, row.ID); err != nil {
			return err
		}
		if err := q.CreatePasswordReset(ctx, store.CreatePasswordResetParams{TokenHash: resetHash(token), UserID: row.ID, ExpiresAt: now().Add(life)}); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Actor{Name: by}, audit.ResetSent, target(row), map[string]any{"first": row.PasswordHash == password.None})
	})
	if err != nil {
		return err
	}
	return s.guestMail.Send(ctx, resetMail(row, s.origin, s.origin+ResetPath+"#"+token, life, by))
}

// resetMail is the mail's words: for a link the person asked for (to
// reset, or to set a first password), and for the first link of an
// account an admin added.
func resetMail(row store.User, origin, link string, life time.Duration, by string) hmail.Message {
	works := "The link works once, for " + lifetimeText(life) + "."
	switch {
	case by != "":
		return hmail.Message{To: *row.Email, Subject: by + " added you to Hearth",
			Text: by + " made you a Hearth account: " + row.Username + ".\n\nSet your password here:\n" + link + "\n\n" + works +
				" After that, choose Forgot password at " + origin + " for a new one.\n"}
	case row.PasswordHash == password.None:
		return hmail.Message{To: *row.Email, Subject: "Set your Hearth password",
			Text: "Set a password for the Hearth account " + row.Username + " here:\n" + link + "\n\n" + works +
				" If you did not ask for it, ignore this mail.\n"}
	}
	return hmail.Message{To: *row.Email, Subject: "Reset your Hearth password",
		Text: "Someone asked to reset the password of the Hearth account " + row.Username + ".\n\nChoose a new password here:\n" + link + "\n\n" + works +
			" If you did not ask for it, ignore this mail: your password stays as it is.\n"}
}

// ResetOpened is what a usable link's page shows: whose password it
// sets, and whether it is the account's first.
type ResetOpened struct {
	Username string `json:"username"`
	First    bool   `json:"first"`
}

// ResetOpen reads the account a link is for.
func (s *Service) ResetOpen(ctx context.Context, c Client, token string) (ResetOpened, error) {
	var out ResetOpened
	err := s.Ticket(ctx, c, tries.Reset, errResetGone, func() (bool, error) {
		row, err := store.New(s.pool).PasswordResetAccount(ctx, resetHash(token))
		if db.NotFound(err) {
			return false, nil
		}
		if err != nil {
			return true, err
		}
		out = ResetOpened{Username: row.Username, First: row.PasswordHash == password.None}
		return true, nil
	})
	return out, err
}

// ResetFinish sets the password a link's page sent and signs in (see
// above). A password that is not accepted leaves the link usable.
func (s *Service) ResetFinish(ctx context.Context, c Client, token, pw string) (Result, error) {
	if err := users.CheckPassword(pw); err != nil {
		return Result{}, err
	}
	hash, err := s.hasher.Hash(pw)
	if err != nil {
		return Result{}, err
	}
	var row store.User
	err = s.Ticket(ctx, c, tries.Reset, errResetGone, func() (bool, error) {
		used := true
		err := s.inTx(ctx, func(q *store.Queries) error {
			uid, err := q.ClaimPasswordReset(ctx, resetHash(token))
			if db.NotFound(err) {
				used = false
				return errResetGone
			}
			if err != nil {
				return err
			}
			if row, err = q.GetUserForUpdate(ctx, uid); err != nil {
				return err
			}
			// Disabled, or held to the provider, since the link was mailed.
			if ok, err := s.resetAccount(ctx, q, row); err != nil || !ok {
				used = false
				return errResetGone
			}
			if err := q.SetPassword(ctx, store.SetPasswordParams{ID: uid, PasswordHash: hash}); err != nil {
				return err
			}
			if err := q.DropPasswordResets(ctx, uid); err != nil {
				return err
			}
			return audit.Record(ctx, q, actorOf(row), audit.PasswordResetByMail, target(row), map[string]any{"first": row.PasswordHash == password.None})
		})
		if !used {
			return false, nil
		}
		return true, err
	})
	if err != nil {
		return Result{}, err
	}
	if err := s.EndSessions(ctx, row.ID, ""); err != nil {
		return Result{}, err
	}
	if row.PasswordHash != password.None {
		s.NotifySecurity(ctx, row.ID, "Your password was reset with a link mailed to you")
	}
	row.PasswordHash = hash
	// The link proved the mailbox: a second step that is a mailed code
	// is not asked on top of it (afterMail).
	return s.afterMail(ctx, c, store.New(s.pool), row, session.SigninPassword)
}

// Wait returns once the mail of answered requests (ResetStart) is out:
// for a shutdown, and the tests.
func (s *Service) Wait() { s.later.Wait() }
