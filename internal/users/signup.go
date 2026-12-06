package users

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	hmail "hearth/internal/mail"
	"hearth/internal/notifications"
	"hearth/internal/signinways"
)

// Accounts people create themselves (docs/decisions.md, 2026-12-06,
// "Self-service sign-in"), when the admins allow it (Administration,
// Sign-in; internal/signinways): off unless they switch it on, for any
// address or only their domains', at once or after an admin's approval.
//
// The person gives a name, a username, an address and a password on the
// sign-in page. That makes no account: it waits (signups) for the link
// mailed to the address (/invite/confirm#<token>: 256 random bits after
// the #, kept as their SHA-256, SignupLifetime, once). The link makes
// the account, a member with no admin rights, no groups and the default
// quota, and signs in, when it is opened in the browser that asked (which
// kept a second token), or with the password chosen at the start:
// somebody who types another person's address gets no account that the
// address's owner can be led into by pressing a link, since the owner
// does not know the password. Where the admins approve each account the
// link leaves it waiting, confirmed; the admins are told under the
// bell, approve or decline it in Administration, Users, and an approved
// person is told by mail.
//
// Nothing here says whether an address has an account: the answer to
// asking is the same, and an address that has one gets a mail saying so.
// A taken username is said, as any sign-up must. The link and the
// password typed with it are counted by internal/auth (signup.go
// there); the mail a stranger can cause is held back by its limiter.

const (
	// SignupPath is where the confirmation link opens: under the
	// invitation's path, which the web app already looks for on its
	// first page (web/src/App.tsx).
	SignupPath = "/invite/confirm"
	// SignupLifetime: how long the confirmation link works.
	SignupLifetime = 24 * time.Hour
	// SignupWaits: how long a confirmed account waits for an admin
	// before it is dropped.
	SignupWaits = 30 * 24 * time.Hour
)

var (
	// ErrSignupGone answers every confirmation link that cannot be used.
	ErrSignupGone = fault.New(404, "signup_gone", "This link can no longer be used")
	// ErrSignupPassword: the password typed with a link is not the one
	// chosen at the start.
	ErrSignupPassword = fault.New(401, "wrong_password", "Wrong password")
	// ErrSignupNeedsPassword asks for it: the link was opened in a
	// browser that did not ask for the account.
	ErrSignupNeedsPassword = fault.New(401, "password_required", "Enter the password you chose")
	errSignupOff           = fault.New(403, "signup_off", "Creating accounts is switched off")
	errSignupDomain        = fault.Invalid("email_domain", "This address cannot create an account here")
	errUsername            = fault.Invalid("username_invalid", "Use letters, digits, dots, dashes and underscores")
)

// usernameRule is the users table's own rule, checked before the mail.
var usernameRule = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$`)

// SignupStep is what a confirmation was (auth.SignupLink counts it).
type SignupStep int

const (
	// SignupDone: the link and what came with it were right.
	SignupDone SignupStep = iota
	// SignupGone: the link cannot be used.
	SignupGone
	// SignupWrongPassword: the link is good, the password typed is not.
	SignupWrongPassword
)

// SetSigninSettings wires in the admins' sign-in settings. Called at
// start-up only.
func (s *Service) SetSigninSettings(get func(ctx context.Context) (signinways.Ways, error)) {
	s.ways = get
}

// signupSettings are the settings, off where none are wired in.
func (s *Service) signupSettings(ctx context.Context) (signinways.Ways, error) {
	if s.ways == nil {
		return signinways.Defaults(), nil
	}
	return s.ways(ctx)
}

// NewSignup is what the Create account form sends.
type NewSignup struct {
	Username    string
	Email       string
	DisplayName string
	Password    string
}

// signupToken is a random token and the hash kept of it.
func signupToken() (string, []byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	t := base64.RawURLEncoding.EncodeToString(b)
	return t, signupHash(t), nil
}

func signupHash(token string) []byte {
	h := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return h[:]
}

// StartSignup takes what the form sent and mails the confirmation link.
// It answers the token the asking browser keeps (to confirm without the
// password), alike whether or not the address has an account. allow
// says whether one more mail may go to the address (internal/auth's
// limiter; asked after the answer, with the context that outlives the
// request); the mail is sent after the answer.
func (s *Service) StartSignup(ctx context.Context, n NewSignup, allow func(ctx context.Context, address string) bool) (string, error) {
	ways, err := s.signupSettings(ctx)
	if err != nil {
		return "", err
	}
	if !ways.SignupOn() {
		return "", errSignupOff
	}
	if s.mailer == nil || !s.mailer.Enabled() {
		return "", errMailOff
	}
	username := strings.TrimSpace(n.Username)
	if !usernameRule.MatchString(username) {
		return "", errUsername
	}
	name := strings.TrimSpace(n.DisplayName)
	if len([]rune(name)) > 128 {
		return "", fault.Invalid("display_name", "Use at most 128 characters")
	}
	email, err := cleanEmail(strings.ToLower(n.Email))
	if err != nil || email == nil {
		return "", fault.Invalid("email_invalid", "Not an email address")
	}
	if hmail.Placeholder(*email) {
		return "", ErrPlaceholder
	}
	if !ways.DomainAllowed(*email) {
		return "", errSignupDomain
	}
	if err := CheckPassword(n.Password); err != nil {
		return "", err
	}
	// Hashed whether or not the address has an account: the same work.
	hash, err := s.hasher.Hash(n.Password)
	if err != nil {
		return "", err
	}
	token, tokenHash, err := signupToken()
	if err != nil {
		return "", err
	}
	browser, browserHash, err := signupToken()
	if err != nil {
		return "", err
	}
	q := store.New(s.pool)
	if _, err := q.FindUserByLogin(ctx, username); err == nil {
		return "", fault.Conflict("username_taken", "Username taken")
	} else if !db.NotFound(err) {
		return "", err
	}
	s.later.Go(ctx, func(ctx context.Context) {
		if !allow(ctx, *email) {
			return
		}
		msg, err := s.signupMail(ctx, store.PutSignupParams{TokenHash: tokenHash, BrowserHash: browserHash, Username: username, Email: *email,
			DisplayName: name, PasswordHash: hash, ExpiresAt: time.Now().Add(SignupLifetime)}, token)
		if err != nil {
			slog.ErrorContext(ctx, "sign-up not kept", "err", err)
			return
		}
		if msg == nil {
			return
		}
		if err := s.mailer.Send(ctx, *msg); err != nil {
			slog.ErrorContext(ctx, "sign-up mail not sent", "err", err)
		}
	})
	return browser, nil
}

// signupMail keeps the sign-up and answers the mail for its address: the
// confirmation link, or, for an address that has an account, that it
// has one. Nothing (nil) for an address whose confirmed sign-up waits
// for an admin, or whose account cannot be mailed.
func (s *Service) signupMail(ctx context.Context, p store.PutSignupParams, token string) (*hmail.Message, error) {
	q := store.New(s.pool)
	have, err := q.FindUserByLogin(ctx, p.Email)
	if err == nil {
		if have.DisabledAt != nil || have.Email == nil || !strings.EqualFold(*have.Email, p.Email) {
			return nil, nil
		}
		way := "If you forgot your password, choose Forgot password there."
		if have.Kind == KindGuest {
			way = "Type this address there and choose Email me a code."
		}
		return &hmail.Message{To: p.Email, Subject: "You already have a Hearth account",
			Text: "Someone asked to create a Hearth account with this address, which already has one.\n\nSign in at " + s.origin + ". " + way +
				"\nIf it was not you, ignore this mail.\n"}, nil
	}
	if !db.NotFound(err) {
		return nil, err
	}
	if err := q.DropExpiredSignups(ctx); err != nil {
		return nil, err
	}
	n, err := q.PutSignup(ctx, p)
	if err != nil || n == 0 {
		return nil, err
	}
	return &hmail.Message{To: p.Email, Subject: "Confirm your Hearth account",
		Text: "Confirm this address to create the Hearth account " + p.Username + ":\n" + s.origin + SignupPath + "#" + token +
			"\n\nThe link works once, for 24 hours. If you did not ask for it, ignore this mail: no account is made.\n"}, nil
}

// ConfirmSignup is the link's page sending the link's token with the
// token the asking browser kept, or the password.
type ConfirmSignup struct {
	Token    string
	Browser  string
	Password string
}

// ConfirmSignup judges a confirmation and, when it is right, makes the
// account (waiting false) or leaves it confirmed for an admin (waiting
// true; the zero User). ErrSignupNeedsPassword when neither the
// browser's token nor a password came with the link.
func (s *Service) ConfirmSignup(ctx context.Context, c ConfirmSignup) (u User, waiting bool, step SignupStep, err error) {
	ways, err := s.signupSettings(ctx)
	if err != nil {
		return User{}, false, SignupDone, err
	}
	q := store.New(s.pool)
	row, err := q.SignupByToken(ctx, signupHash(c.Token))
	if db.NotFound(err) || err == nil && !ways.SignupOn() {
		return User{}, false, SignupGone, nil
	}
	if err != nil {
		return User{}, false, SignupDone, err
	}
	switch {
	case c.Browser != "" && bytes.Equal(signupHash(c.Browser), row.BrowserHash):
	case c.Password == "":
		return User{}, false, SignupDone, ErrSignupNeedsPassword
	default:
		ok, _, err := s.hasher.Verify(c.Password, row.PasswordHash)
		if err != nil {
			return User{}, false, SignupDone, err
		}
		if !ok {
			return User{}, false, SignupWrongPassword, nil
		}
	}
	if ways.Signup == signinways.SignupApproval {
		return s.holdSignup(ctx, c.Token)
	}
	var id int64
	gone := false
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		row, err := q.ClaimSignup(ctx, signupHash(c.Token))
		if db.NotFound(err) {
			gone = true
			return ErrSignupGone
		}
		if err != nil {
			return err
		}
		if id, err = createIn(ctx, q, audit.Actor{}, NewUser{Username: row.Username, Email: row.Email, DisplayName: row.DisplayName, Kind: KindUser}, &row.Email, row.PasswordHash); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Actor{ID: id, Name: row.Username}, audit.SignupConfirmed, audit.UserTarget(id, row.Username), nil)
	})
	if gone {
		return User{}, false, SignupGone, nil
	}
	if err != nil {
		return User{}, false, SignupDone, err
	}
	s.tellNewMember(ctx, id)
	u, err = s.Get(ctx, id)
	return u, false, SignupDone, err
}

// holdSignup marks a sign-up confirmed, to wait for an admin, and tells
// the admins under the bell.
func (s *Service) holdSignup(ctx context.Context, token string) (User, bool, SignupStep, error) {
	gone := false
	var announce []func()
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		row, err := q.ConfirmSignup(ctx, store.ConfirmSignupParams{TokenHash: signupHash(token), ExpiresAt: time.Now().Add(SignupWaits)})
		if db.NotFound(err) {
			gone = true
			return ErrSignupGone
		}
		if err != nil {
			return err
		}
		admins, err := q.ActiveAdminIDs(ctx)
		if err != nil {
			return err
		}
		for _, id := range admins {
			a, err := s.notes.Notify(ctx, q, id, notifications.KindServer, row.Username+" asks for an account", "/admin/users")
			if err != nil {
				return err
			}
			announce = append(announce, a)
		}
		return audit.Record(ctx, q, audit.Actor{Name: row.Username}, audit.SignupWaiting, audit.Target{Type: "signup", ID: row.ID, Name: row.Email}, nil)
	})
	if gone {
		return User{}, false, SignupGone, nil
	}
	if err != nil {
		return User{}, false, SignupDone, err
	}
	for _, a := range announce {
		a()
	}
	return User{}, true, SignupDone, nil
}

// WaitingSignup is an account that confirmed its address and waits for
// an admin, as Administration, Users lists it.
type WaitingSignup struct {
	ID          int64     `json:"id"`
	Username    string    `json:"username"`
	Email       string    `json:"email"`
	DisplayName string    `json:"displayName"`
	ConfirmedAt time.Time `json:"confirmedAt"`
}

// WaitingSignups lists them, the longest waiting first.
func (s *Service) WaitingSignups(ctx context.Context) ([]WaitingSignup, error) {
	rows, err := store.New(s.pool).WaitingSignups(ctx)
	if err != nil {
		return nil, err
	}
	out := []WaitingSignup{}
	for _, r := range rows {
		out = append(out, WaitingSignup{ID: r.ID, Username: r.Username, Email: r.Email, DisplayName: r.DisplayName, ConfirmedAt: *r.ConfirmedAt})
	}
	return out, nil
}

// ApproveSignup makes a waiting account and tells its person by mail. A
// username or address taken meanwhile is the admin's to see: the sign-up
// stays, to be declined.
func (s *Service) ApproveSignup(ctx context.Context, actor audit.Actor, id int64) (User, error) {
	var uid int64
	var row store.Signup
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		var err error
		if row, err = q.TakeWaitingSignup(ctx, id); db.NotFound(err) {
			return fault.NotFound
		} else if err != nil {
			return err
		}
		if uid, err = createIn(ctx, q, actor, NewUser{Username: row.Username, Email: row.Email, DisplayName: row.DisplayName, Kind: KindUser}, &row.Email, row.PasswordHash); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.SignupApproved, audit.UserTarget(uid, row.Username), nil)
	})
	if err != nil {
		return User{}, err
	}
	s.tellNewMember(ctx, uid)
	if s.mailer != nil && s.mailer.Enabled() {
		msg := hmail.Message{To: row.Email, Subject: "Your Hearth account is ready",
			Text: "Your Hearth account " + row.Username + " was approved.\n\nSign in at " + s.origin + " with the password you chose.\n"}
		if err := s.mailer.Send(ctx, msg); err != nil {
			slog.ErrorContext(ctx, "approval mail not sent", "user", uid, "err", err)
		}
	}
	return s.Get(ctx, uid)
}

// DeclineSignup drops a waiting account; nothing is mailed.
func (s *Service) DeclineSignup(ctx context.Context, actor audit.Actor, id int64) error {
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		row, err := q.TakeWaitingSignup(ctx, id)
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.SignupDeclined, audit.Target{Type: "signup", ID: row.ID, Name: row.Email}, nil)
	})
}

// Wait returns once the mail of answered requests (StartSignup) is out:
// for a shutdown, and the tests.
func (s *Service) Wait() { s.later.Wait() }
