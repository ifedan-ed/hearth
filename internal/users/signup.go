package users

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	hmail "hearth/internal/mail"
	"hearth/internal/notifications"
	"hearth/internal/plaintext"
	"hearth/internal/signinways"
	"hearth/internal/signup"
)

// Accounts people create themselves (docs/decisions.md, 2026-12-06,
// "Self-service sign-in"), when the admins allow it (Administration,
// Sign-in; internal/signinways): off unless they switch it on, for any
// address or only their domains', at once or after an admin's approval.
//
// The person gives a name, a username, an address and a password (or
// chooses a passkey instead) on the sign-in page. That makes no account:
// it waits (signups) for the link
// mailed to the address (/invite/confirm#<token>: 256 random bits after
// the #, kept as their SHA-256, SignupLifetime, once). The link makes
// the account, a member with no admin rights, no groups and the default
// quota, and signs in, when it is opened in the browser that asked (which
// kept a second token), or with the password chosen at the start:
// somebody who types another person's address gets no account that the
// address's owner can be led into by pressing a link, since the owner
// does not know the password. A sign-up that chose a passkey has no
// password: its passkey is made by whoever opens the link (passkey.go
// in internal/auth), so the account is theirs, as an invitation's is.
// Where the admins approve each account the link leaves it waiting,
// confirmed; the admins are told under the bell, on their phones and by
// mail, approve or decline it in Administration, Users, and an approved
// person is told by mail. Until then the sign-in page tells the person,
// once their password or passkey is right, that the account waits
// (internal/auth signin.go).
//
// Every account made here joins the admins' default groups
// (signinways.Ways.SignupGroupIDs) and goes through the server's
// sign-up hook (internal/signup): BeforeCreate when it is asked for,
// AfterApprove once it exists.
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
	// ErrSignupNeedsPasskey: the sign-up chose a passkey, which is made at
	// the link before the account (internal/auth signup.go).
	ErrSignupNeedsPasskey = fault.New(401, "passkey_required", "Create your passkey")
	errSignupOff          = fault.New(403, "signup_off", "Creating accounts is switched off")
	errSignupDomain       = fault.Invalid("email_domain", "This address cannot create an account here")
	errUsername           = fault.Invalid("username_invalid", "Use letters, digits, dots, dashes and underscores")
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

// SetSignupHook sets the server's sign-up hook (internal/signup; the
// server passes signup.Registered()). Called at start-up only; without
// it the hook is signup.Nop.
func (s *Service) SetSignupHook(h signup.Hook) { s.hook = h }

// signupHook is the hook, Nop where none was set.
func (s *Service) signupHook() signup.Hook {
	if s.hook == nil {
		return signup.Nop{}
	}
	return s.hook
}

// signupSettings are the settings, off where none are wired in.
func (s *Service) signupSettings(ctx context.Context) (signinways.Ways, error) {
	if s.ways == nil {
		return signinways.Defaults(), nil
	}
	return s.ways(ctx)
}

// NewSignup is what the Create account form sends: a password, or
// Passkey with none.
type NewSignup struct {
	Username    string
	Email       string
	DisplayName string
	Password    string
	Passkey     bool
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

// SignupHash is the hash a sign-up's link is kept under.
func SignupHash(token string) []byte { return signupHash(token) }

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
	username, name := strings.TrimSpace(n.Username), strings.TrimSpace(plaintext.Typed(n.DisplayName))
	if err := checkSignupNames(username, name); err != nil {
		return "", err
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
	// A password, hashed whether or not the address has an account (the
	// same work); or a passkey, made at the link, and the handle it will
	// name the account by.
	hash, handle := password.None, []byte(nil)
	if n.Passkey {
		if n.Password != "" {
			return "", fault.Invalid("password", "A passkey sign-up has no password")
		}
		if handle, err = randomHandle(); err != nil {
			return "", err
		}
	} else {
		if err := CheckPassword(n.Password); err != nil {
			return "", err
		}
		if hash, err = s.hasher.Hash(n.Password); err != nil {
			return "", err
		}
	}
	token, tokenHash, err := signupToken()
	if err != nil {
		return "", err
	}
	browser, browserHash, err := signupToken()
	if err != nil {
		return "", err
	}
	if err := usernameFree(ctx, store.New(s.pool), username, 0); err != nil {
		return "", err
	}
	plan, err := s.askHook(ctx, signup.Request{Username: username, Email: *email, DisplayName: name, Passkey: n.Passkey})
	if err != nil {
		return "", err
	}
	s.later.Go(ctx, func(ctx context.Context) {
		if !allow(ctx, *email) {
			return
		}
		msg, err := s.signupMail(ctx, store.PutSignupParams{TokenHash: tokenHash, BrowserHash: browserHash, Username: username, Email: *email,
			DisplayName: name, PasswordHash: hash, ExpiresAt: time.Now().Add(SignupLifetime), WebauthnHandle: handle, Plan: plan}, token)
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

// checkSignupNames holds a username and a name somebody chose to the
// rules of the users table.
func checkSignupNames(username, name string) error {
	if !usernameRule.MatchString(username) {
		return errUsername
	}
	if len([]rune(name)) > 128 {
		return fault.Invalid("display_name", "Use at most 128 characters")
	}
	return nil
}

// askHook asks the server's sign-up hook, last, after every check of
// Hearth's own: it may refuse, or choose the plan, which is answered.
func (s *Service) askHook(ctx context.Context, req signup.Request) (string, error) {
	if err := s.signupHook().BeforeCreate(ctx, &req); err != nil {
		return "", err
	}
	plan := strings.TrimSpace(req.Plan)
	if len([]rune(plan)) > signup.MaxPlan {
		return "", fault.Invalid("plan", "The sign-up hook chose a plan longer than 64 characters")
	}
	return plan, nil
}

// signupMail keeps the sign-up and answers the mail for its address: the
// confirmation link (a guest's address too: it makes them a member,
// member.go), or, for an address that has a member's account, that it
// has one. Nothing (nil) for an address whose confirmed sign-up waits
// for an admin, or whose account cannot be mailed.
func (s *Service) signupMail(ctx context.Context, p store.PutSignupParams, token string) (*hmail.Message, error) {
	q := store.New(s.pool)
	have, err := q.FindUserByLogin(ctx, p.Email)
	if err == nil {
		if have.DisabledAt != nil || have.Email == nil || !strings.EqualFold(*have.Email, p.Email) {
			return nil, nil
		}
		if have.Kind != KindGuest {
			msg := hmail.SignupExists(p.Email, s.origin)
			return &msg, nil
		}
	} else if !db.NotFound(err) {
		return nil, err
	}
	if err := q.DropExpiredSignups(ctx); err != nil {
		return nil, err
	}
	n, err := q.PutSignup(ctx, p)
	if err != nil || n == 0 {
		return nil, err
	}
	msg := hmail.SignupConfirm(p.Email, p.Username, s.origin+SignupPath+"#"+token, SignupLifetime, s.origin)
	return &msg, nil
}

// ConfirmSignup is the link's page sending the link's token with the
// token the asking browser kept, or the password; for a passkey sign-up,
// the passkey made at the link (internal/auth's FinishSignupPasskey:
// the credential as the passkeys table keeps it).
type ConfirmSignup struct {
	Token    string
	Browser  string
	Password string
	Passkey  []byte
}

// PasskeySignup is the sign-up a link names when it chose a passkey, for
// making the passkey: SignupGone for a link that cannot be used or a
// sign-up with a password.
func (s *Service) PasskeySignup(ctx context.Context, token string) (store.Signup, SignupStep, error) {
	ways, err := s.signupSettings(ctx)
	if err != nil {
		return store.Signup{}, SignupDone, err
	}
	row, err := store.New(s.pool).SignupByToken(ctx, signupHash(token))
	if db.NotFound(err) || err == nil && (!ways.SignupOn() || row.WebauthnHandle == nil) {
		return store.Signup{}, SignupGone, nil
	}
	return row, SignupDone, err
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
	case row.WebauthnHandle != nil:
		// A passkey sign-up: confirmed by the passkey made at the link,
		// whichever browser that is.
		if c.Passkey == nil {
			return User{}, false, SignupDone, ErrSignupNeedsPasskey
		}
	case c.Passkey != nil:
		return User{}, false, SignupGone, nil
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
	guest, err := guestAt(ctx, q, row.Email)
	if err != nil {
		return User{}, false, SignupDone, err
	}
	// Where guests may become members by themselves, one who came by the
	// sign-up page waits for nobody either.
	if ways.Signup == signinways.SignupApproval && (guest == 0 || !ways.GuestsJoin) {
		return s.holdSignup(ctx, c.Token, c.Passkey)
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
		row.Passkey = c.Passkey
		if guest, err = guestAt(ctx, q, row.Email); err != nil {
			return err
		}
		id, err = s.accountFrom(ctx, q, audit.Actor{}, row, guest, ways.SignupGroupIDs)
		if errors.Is(err, errGuestDisabled) {
			gone = true
			return ErrSignupGone
		}
		if err != nil {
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
	if guest != 0 {
		if err := s.promoted(ctx, id, ""); err != nil {
			return User{}, false, SignupDone, err
		}
	}
	u, err = s.arrived(ctx, id)
	return u, false, SignupDone, err
}

// accountFrom makes the account a sign-up asked for, through q (the
// transaction that takes the sign-up): a member with its password or its
// passkey, the plan the hook chose, and the default groups that still
// exist. guest is the guest whose account it becomes (member.go); 0 for
// a new one.
func (s *Service) accountFrom(ctx context.Context, q *store.Queries, actor audit.Actor, row store.Signup, guest int64, groups []int64) (int64, error) {
	groups, err := q.ExistingGroups(ctx, groups)
	if err != nil {
		return 0, err
	}
	id, err := s.memberIn(ctx, q, actor, NewUser{Guest: guest, Username: row.Username, Email: row.Email, DisplayName: row.DisplayName, Kind: KindUser,
		GroupIDs: groups, Plan: row.Plan, WebauthnHandle: row.WebauthnHandle}, row.PasswordHash)
	if err != nil || row.Passkey == nil {
		return id, err
	}
	var cred struct {
		ID []byte `json:"id"`
	}
	if err := json.Unmarshal(row.Passkey, &cred); err != nil || len(cred.ID) == 0 {
		return 0, fault.Invalid("passkey", "The passkey could not be read")
	}
	if _, err := q.CreatePasskey(ctx, store.CreatePasskeyParams{UserID: id, CredentialID: cred.ID, Name: "Passkey", Data: row.Passkey}); err != nil {
		if db.IsUniqueViolation(err) {
			return 0, fault.Conflict("passkey_exists", "This passkey is already registered")
		}
		return 0, err
	}
	return id, nil
}

// arrived is what follows a new account's commit: its listeners (the
// default groups' joiners, Hearth Mail's mailbox), then the sign-up
// hook's AfterApprove, whose error is logged and leaves the account as
// it is.
func (s *Service) arrived(ctx context.Context, id int64) (User, error) {
	u, err := s.Get(ctx, id)
	if err != nil {
		return User{}, err
	}
	if len(u.Groups) > 0 {
		s.tellJoinedGroups(ctx, []int64{id})
	}
	s.tellMade(ctx, id)
	s.tellNewMember(ctx, id)
	a := signup.Account{ID: u.ID, Username: u.Username, Email: u.Email, DisplayName: u.DisplayName, Plan: u.Plan}
	if err := s.signupHook().AfterApprove(context.WithoutCancel(ctx), a); err != nil {
		slog.ErrorContext(ctx, "sign-up hook: after approve", "user", id, "err", err)
	}
	return u, nil
}

// randomHandle is a new account's WebAuthn user handle, as createIn
// makes one.
func randomHandle() ([]byte, error) {
	b := make([]byte, 32)
	_, err := rand.Read(b)
	return b, err
}

// holdSignup marks a sign-up confirmed, with the passkey made at its
// link when it chose one, to wait for an admin, and tells the admins:
// under the bell, which their phones are pushed too, and by mail.
func (s *Service) holdSignup(ctx context.Context, token string, passkey []byte) (User, bool, SignupStep, error) {
	gone := false
	var announce []func()
	var admins []int64
	var subject string
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		row, err := q.ConfirmSignup(ctx, store.ConfirmSignupParams{TokenHash: signupHash(token), ExpiresAt: time.Now().Add(SignupWaits), Passkey: passkey})
		if db.NotFound(err) {
			gone = true
			return ErrSignupGone
		}
		if err != nil {
			return err
		}
		if admins, err = q.ActiveAdminIDs(ctx); err != nil {
			return err
		}
		subject = row.Username + " asks for an account"
		for _, id := range admins {
			a, err := s.notes.Notify(ctx, q, id, notifications.KindServer, subject, "/admin/users")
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
	for _, id := range admins {
		s.notes.MailTo(ctx, id, subject, "/admin/users", "You got this as an admin of Hearth Suite while new accounts need approval.")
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
	// Passkey: the person signs in with a passkey, not a password.
	Passkey bool `json:"passkey"`
	// Plan: what the sign-up hook chose (internal/signup); "" for none.
	Plan string `json:"plan,omitempty"`
}

// WaitingSignups lists them, the longest waiting first.
func (s *Service) WaitingSignups(ctx context.Context) ([]WaitingSignup, error) {
	rows, err := store.New(s.pool).WaitingSignups(ctx)
	if err != nil {
		return nil, err
	}
	out := []WaitingSignup{}
	for _, r := range rows {
		out = append(out, WaitingSignup{ID: r.ID, Username: r.Username, Email: r.Email, DisplayName: r.DisplayName, ConfirmedAt: *r.ConfirmedAt,
			Passkey: r.WebauthnHandle != nil, Plan: r.Plan})
	}
	return out, nil
}

// ApproveSignup makes a waiting account and tells its person by mail. A
// username or address taken meanwhile is the admin's to see: the sign-up
// stays, to be declined.
func (s *Service) ApproveSignup(ctx context.Context, actor audit.Actor, id int64) (User, error) {
	ways, err := s.signupSettings(ctx)
	if err != nil {
		return User{}, err
	}
	var uid, guest int64
	var row store.Signup
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		var err error
		if row, err = q.TakeWaitingSignup(ctx, id); db.NotFound(err) {
			return fault.NotFound
		} else if err != nil {
			return err
		}
		if guest, err = guestAt(ctx, q, row.Email); err != nil {
			return err
		}
		if uid, err = s.accountFrom(ctx, q, actor, row, guest, ways.SignupGroupIDs); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.SignupApproved, audit.UserTarget(uid, row.Username), nil)
	})
	if err != nil {
		return User{}, err
	}
	if guest != 0 {
		if err := s.promoted(ctx, uid, ""); err != nil {
			return User{}, err
		}
	}
	u, err := s.arrived(ctx, uid)
	if err != nil {
		return User{}, err
	}
	if s.mailer != nil && s.mailer.Enabled() {
		msg := hmail.SignupApproved(row.Email, row.Username, s.origin)
		if err := s.mailer.Send(ctx, msg); err != nil {
			slog.ErrorContext(ctx, "approval mail not sent", "user", uid, "err", err)
		}
	}
	return u, nil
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

// SetPlan sets an account's plan: for an admin (Administration's API)
// and for a sign-up hook that learns of a change later (a payment
// provider's webhook in the server's own code; actor zero). "" clears it.
func (s *Service) SetPlan(ctx context.Context, actor audit.Actor, id int64, plan string) error {
	plan = strings.TrimSpace(plan)
	if len([]rune(plan)) > signup.MaxPlan {
		return fault.Invalid("plan", "Use at most 64 characters")
	}
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		row, err := load(ctx, q, id)
		if err != nil {
			return err
		}
		if err := q.SetUserPlan(ctx, store.SetUserPlanParams{ID: id, Plan: plan}); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.UserPlanChanged, audit.UserTarget(id, row.Username), map[string]any{"plan": plan})
	})
}

// Wait returns once the mail of answered requests (StartSignup) is out:
// for a shutdown, and the tests.
func (s *Service) Wait() { s.later.Wait() }
