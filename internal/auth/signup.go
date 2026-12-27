package auth

import (
	"context"
	"encoding/hex"
	"encoding/json"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"hearth/internal/auth/password"
	"hearth/internal/auth/session"
	"hearth/internal/auth/tries"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/users"
)

// The link that confirms an account somebody asked for on the sign-in
// page (internal/users signup.go) is a secret Hearth checks, and on a
// browser that did not ask the password chosen at the start is one too,
// so both go through the one count of wrong tries: a link that cannot be
// used against the network only (256 random bits: tries.Signup), a
// wrong password per link on a password's ladder.

// SignupLink judges a confirmation: judge reports what the link and what
// came with it were (and makes the account when they were right). An
// error that is not about either (a username taken meanwhile, the
// database, the password still to be asked) is given back uncounted.
func (s *Service) SignupLink(ctx context.Context, c Client, token string, judge func() (users.SignupStep, error)) error {
	link, err := s.begin(ctx, c, tries.Signup, "", "", "")
	if err != nil {
		return err
	}
	pw, err := s.begin(ctx, c, tries.Password, "g"+hashCode(token)[:32], "", "")
	if err != nil {
		return err
	}
	step, err := judge()
	switch {
	case err != nil:
		pw.Void(ctx)
		return err
	case step == users.SignupGone:
		pw.Void(ctx)
		return link.Wrong(ctx, users.ErrSignupGone)
	case step == users.SignupWrongPassword:
		return pw.Wrong(ctx, users.ErrSignupPassword)
	}
	pw.Right(ctx)
	return nil
}

// A sign-up that chose a passkey (internal/users signup.go) has its
// passkey made at the mailed link, before the account exists: the
// ceremony names the account by the handle the sign-up was given, so the
// passkey works for the account it becomes. Whoever opens the link makes
// it, so the account is theirs, whichever browser asked. Both calls run
// inside SignupLink's judge, which counts the link.

// signupUser is a sign-up as the WebAuthn library sees the account.
func signupUser(row store.Signup) *waUser {
	return &waUser{row: store.User{Username: row.Username, DisplayName: row.DisplayName, WebauthnHandle: row.WebauthnHandle}}
}

// signupCeremony is where a sign-up's passkey prompt waits, keyed by its
// link (each link one prompt at a time).
func signupCeremony(token string) string {
	return ceremonyKey("signup", hex.EncodeToString(users.SignupHash(token)))
}

// BeginSignupPasskey starts making the passkey of a passkey sign-up, as
// a signed-in person's is made (discoverable, the person verified).
func (s *Service) BeginSignupPasskey(ctx context.Context, token string, row store.Signup) (*protocol.CredentialCreation, error) {
	opts, data, err := s.webauthn.BeginRegistration(signupUser(row),
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey: protocol.ResidentKeyRequirementRequired, RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification: protocol.VerificationPreferred,
		}),
		webauthn.WithExtensions(webauthn.WithExtensionPRFSupport()))
	if err != nil {
		return nil, err
	}
	return opts, s.saveCeremony(ctx, signupCeremony(token), data)
}

// FinishSignupPasskey checks the passkey's answer and returns it as the
// passkeys table keeps it, for the account to be made with.
func (s *Service) FinishSignupPasskey(ctx context.Context, token string, row store.Signup, body []byte) ([]byte, error) {
	data, err := s.takeCeremony(ctx, signupCeremony(token))
	if err != nil {
		return nil, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(body)
	if err != nil {
		return nil, errPasskey
	}
	cred, err := s.webauthn.CreateCredential(signupUser(row), data, parsed)
	if err != nil {
		return nil, errPasskey
	}
	return json.Marshal(cred)
}

// SignInSignedUp signs in the account a sign-up's link just made: as a
// password sign-in (the person chose the password moments before, or
// the browser that asked kept the proof), or, made with a passkey, as a
// passkey sign-in, which stands for both factors.
func (s *Service) SignInSignedUp(ctx context.Context, c Client, userID int64, passkey bool) (Result, error) {
	if !passkey {
		return s.SignInInvited(ctx, c, userID)
	}
	row, err := s.user(ctx, userID)
	if err != nil {
		return Result{}, err
	}
	if err := store.New(s.pool).SpendGrace(ctx, userID); err != nil {
		return Result{}, err
	}
	if row.DisabledAt != nil {
		return Result{}, fault.Forbidden
	}
	return s.signIn(ctx, c, row, session.SigninPasskey, nil)
}

// SignInMember signs in the account of a guest who just became a member
// (internal/users member.go), in place of old, the guest's session that
// asked: a member's sign-in, with the policies a member's has (a
// two-factor policy's setup step). old ends without telling its tab,
// which has this answer; so does the app session a web view's belongs to.
func (s *Service) SignInMember(ctx context.Context, c Client, old *session.Session, passkey bool) (Result, error) {
	res, err := s.SignInSignedUp(ctx, c, old.UserID, passkey)
	if err != nil {
		return Result{}, err
	}
	if old.Parent != "" {
		parent, err := s.sessions.Find(ctx, old.UserID, old.Parent)
		if err != nil {
			return Result{}, err
		}
		if parent != nil {
			if err := s.sessions.Delete(ctx, parent); err != nil {
				return Result{}, err
			}
		}
	}
	return res, s.sessions.Delete(ctx, old)
}

var (
	// errWaiting: the name and password (or passkey) are a sign-up's that
	// waits for an admin's approval.
	errWaiting = fault.New(403, "account_waiting", "Your account is waiting for an administrator's approval")
	// errUnconfirmed: they are a sign-up's whose address is not confirmed.
	errUnconfirmed = fault.New(403, "account_unconfirmed", "Open the link mailed to you to confirm your address")
)

// signupFor is the sign-up a sign-in's name may be when it is no
// account's: the one whose password is judged in the dummy's place (one
// hash either way, so the time tells nothing), or the zero Signup.
func (s *Service) signupFor(ctx context.Context, q *store.Queries, login string) (store.Signup, error) {
	rows, err := q.SignupsByLogin(ctx, login)
	if err != nil {
		return store.Signup{}, err
	}
	for _, r := range rows {
		if r.PasswordHash != password.None {
			return r, nil
		}
	}
	return store.Signup{}, nil
}

// signupRefusal is what a right password for a sign-up answers: waiting
// for approval, or the address still to be confirmed.
func signupRefusal(r store.Signup) error {
	if r.ConfirmedAt != nil {
		return errWaiting
	}
	return errUnconfirmed
}
