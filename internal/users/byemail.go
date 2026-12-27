package users

import (
	"context"
	"strings"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	hmail "hearth/internal/mail"
)

// Accounts an admin adds by address alone (Maintainer, 2026-12-06, of the
// people who had accounts on the server before: "just add their emails.
// They can reset their passwords and login"). Each address becomes a
// member's account at once, so things can be shared with it and moved
// into it before the person ever signs in: a username made from the
// address, no password (password.None), no admin rights, the default
// quota. The person sets their password with the link mailed to them
// (internal/auth reset.go, MailSetPassword, sent by the caller), or any
// time later with Forgot password on the sign-in page.
//
// An invitation (invites.go) differs: it makes no account until the
// person accepts, and ends.

// MaxAddByEmail is how many addresses one request may carry.
const MaxAddByEmail = 200

// What became of one address.
const (
	// AddedOK: the account was made (the caller mails its link).
	AddedOK = "added"
	// AddedExists: an account has this address already; nothing changed.
	AddedExists = "exists"
	// AddedInvalid: not an address, or one that cannot receive mail.
	AddedInvalid = "invalid"
	// AddedMailFailed: the account was made, its mail could not be sent
	// (set by the caller).
	AddedMailFailed = "mail_failed"
)

// Added is one address's outcome.
type Added struct {
	Email    string `json:"email"`
	Status   string `json:"status" enum:"added,exists,invalid,mail_failed"`
	ID       int64  `json:"id,omitempty"`
	Username string `json:"username,omitempty"`
}

// AddByEmail makes an account for each address, in groups when given,
// and answers what became of each, in the order sent. An address sent
// twice is added once.
func (s *Service) AddByEmail(ctx context.Context, actor audit.Actor, emails []string, groups []int64) ([]Added, error) {
	if s.mailer == nil || !s.mailer.Enabled() {
		return nil, errMailOff
	}
	if len(emails) == 0 {
		return nil, fault.Invalid("emails", "Enter at least one email address")
	}
	if len(emails) > MaxAddByEmail {
		return nil, fault.Invalid("emails", "Add at most 200 addresses at a time")
	}
	out := []Added{}
	seen := map[string]bool{}
	for _, raw := range emails {
		email, err := cleanEmail(strings.ToLower(raw))
		if err != nil || email == nil || hmail.Placeholder(*email) {
			if strings.TrimSpace(raw) != "" {
				out = append(out, Added{Email: strings.TrimSpace(raw), Status: AddedInvalid})
			}
			continue
		}
		if seen[*email] {
			continue
		}
		seen[*email] = true
		a, err := s.addByEmail(ctx, actor, *email, groups)
		if err != nil {
			return out, err
		}
		out = append(out, a)
	}
	return out, nil
}

// endInviteTo ends an open invitation to an address that has an account
// now.
func endInviteTo(ctx context.Context, q *store.Queries, email string) error {
	old, err := q.OpenInviteFor(ctx, strings.ToLower(email))
	if db.NotFound(err) {
		return nil
	}
	if err == nil {
		_, err = q.RevokeInvite(ctx, old.ID)
	}
	return err
}

// addByEmail makes the one account, ending an open invitation to the
// same address (its link would only fail on the address being taken).
func (s *Service) addByEmail(ctx context.Context, actor audit.Actor, email string, groups []int64) (Added, error) {
	username, err := s.freeUsername(ctx, "", email)
	if err != nil {
		return Added{}, err
	}
	var id int64
	exists := false
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if _, err := q.FindUserByLogin(ctx, email); err == nil {
			exists = true
			return nil
		} else if !db.NotFound(err) {
			return err
		}
		if err := endInviteTo(ctx, q, email); err != nil {
			return err
		}
		if id, err = createIn(ctx, q, actor, NewUser{Username: username, Email: email, Kind: KindUser, GroupIDs: groups}, &email, password.None); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.UserAddedByEmail, audit.UserTarget(id, username), nil)
	})
	if err != nil {
		return Added{}, err
	}
	if exists {
		return Added{Email: email, Status: AddedExists}, nil
	}
	if len(groups) > 0 {
		s.tellJoinedGroups(ctx, []int64{id})
	}
	s.tellProfile(ctx, id)
	s.tellMade(ctx, id)
	return Added{Email: email, Status: AddedOK, ID: id, Username: username}, nil
}
