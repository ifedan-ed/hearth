package auth

import (
	"context"

	"hearth/internal/auth/session"
	"hearth/internal/auth/tries"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Invitations' links (internal/users invites.go; docs/plans/
// organisations.md, O1) are a secret Hearth checks, so they go through
// the one count of wrong tries: as a web ticket, against the network
// only, since 256 random bits cannot be guessed and there is no account
// to count under. A link that cannot be used is one wrong try, whatever
// the reason (unknown, used, revoked, ended).

// Invitation judges a link: judge reports whether it names an open
// invitation (and does what the step does with it). A link that cannot
// be used answers gone, counted; an error that is not about the link (a
// taken username, a short password, the database) is given back
// uncounted.
func (s *Service) Invitation(ctx context.Context, c Client, gone error, judge func() (bool, error)) error {
	return s.Ticket(ctx, c, tries.Invite, gone, judge)
}

// Ticket judges any one-time token of 256 random bits that Hearth hands
// out and checks (an invitation's link; the organisation's sign-in's
// round trip, its link ticket and the app's code, internal/sso), counted
// against the network only under kind: such a token cannot be guessed,
// so there is no account to count under, but a stream of wrong ones is
// still somebody trying.
func (s *Service) Ticket(ctx context.Context, c Client, kind string, gone error, judge func() (bool, error)) error {
	try, err := s.begin(ctx, c, kind, "", "", "")
	if err != nil {
		return err
	}
	ok, err := judge()
	switch {
	case !ok:
		return try.Wrong(ctx, gone)
	case err != nil:
		try.Void(ctx)
		return err
	}
	try.Right(ctx)
	return nil
}

// SignInInvited signs in the account an invitation just made, as a
// password sign-in: the person chose the password a moment ago. A new
// account has no grace period under a two-factor policy: it goes to the
// setup step at once (O2), where a passkey is offered too.
func (s *Service) SignInInvited(ctx context.Context, c Client, userID int64) (Result, error) {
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
	return s.signIn(ctx, c, row, session.SigninPassword, nil)
}
