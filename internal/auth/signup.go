package auth

import (
	"context"

	"hearth/internal/auth/tries"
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
