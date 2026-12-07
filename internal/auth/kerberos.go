package auth

import (
	"context"

	"hearth/internal/audit"
	"hearth/internal/auth/session"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Kerberos sign-in (internal/kerbsignin; docs/decisions.md, "Kerberos
// sign-in"). internal/kerbsignin checks the browser's Negotiate token with
// the realm's keytab and finds the account; the session is made here by
// the same steps as a password's, so smart lockout's counts, SSO-only
// policies, two-factor policies, session limits and the audit hold alike.
//
// What a ticket counts as (decided 2026-12-07): it proves the person
// signed in to a computer of the realm, which is the password step, not a
// second factor. So the account's own second step (an authenticator app,
// a passkey, emailed codes) is still asked after it, and a two-factor
// policy still wants a way set up, unless the admins mark Kerberos as
// strong (their realm signs in with smart cards or Windows Hello for
// Business): then the ticket stands for both factors, as a passkey alone
// does.

// errKerberosGuest: guests sign in with mailed codes only (AGENTS.md,
// Sharing); a ticket never opens a guest's account.
var errKerberosGuest = fault.New(403, "kerberos_no_account", "There is no account for this computer's sign-in")

// SignInKerberos signs in the account a verified ticket was matched to:
// strong when the admins count Kerberos as both factors. It answers as a
// right password does: a pending session when a second step is due, a
// setup session when a two-factor policy's grace is over, else signed in.
func (s *Service) SignInKerberos(ctx context.Context, c Client, userID int64, strong bool) (Result, error) {
	row, err := s.user(ctx, userID)
	if err != nil {
		return Result{}, err
	}
	if row.Kind == "guest" {
		return Result{}, errKerberosGuest
	}
	if row.DisabledAt != nil {
		return Result{}, errDisabled
	}
	q := store.New(s.pool)
	if err := s.ssoRequired(ctx, q, row, session.SigninKerberos); err != nil {
		return Result{}, err
	}
	if strong {
		return s.signIn(ctx, c, row, session.SigninKerberosStrong, nil)
	}
	return s.afterFirst(ctx, c, q, row, session.SigninKerberos)
}

// ConfirmKerberos records that a signed-in person's browser presented a
// fresh Kerberos ticket of the same account: security changes open as
// after a password confirmation (an account made by its first Kerberos
// sign-in has no password to type). internal/kerbsignin checked the
// ticket is this session's account.
func (s *Service) ConfirmKerberos(ctx context.Context, sess *session.Session) error {
	row, err := s.user(ctx, sess.UserID)
	if err != nil {
		return err
	}
	if err := s.sessions.Confirm(ctx, sess); err != nil {
		return err
	}
	return s.record(ctx, actorOf(row), audit.PasswordConfirmed, target(row), map[string]any{"method": session.SigninKerberos})
}
