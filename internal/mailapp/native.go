package mailapp

import (
	"context"

	"hearth/internal/db"
	"hearth/internal/db/store"
)

// The native mailbox is a person's own address on Hearth Mail, as
// opposed to the additional mailboxes (Gmail, Microsoft, any IMAP or
// JMAP server) they add themselves. It is listed first, sends new mail
// by default, and the person cannot remove it from Mail: only an admin
// sets or removes it, through `hearth mail native` (cmd/hearth/mail.go).
// Making it by itself when an account is created belongs to the mail
// integration (docs/todo.md, Mail); until then an admin connects it.

// SetNative connects the mailbox at address (a JMAP server, Hearth Mail)
// for u with this login and password, and makes it u's native mailbox.
// Running it again for the same login renews the sign-in and changes
// nothing else, so it is safe to repeat; for another login it moves the
// mark there (the old mailbox stays, as an additional one).
func (s *Service) SetNative(ctx context.Context, u User, address, login, password string) (MailAccount, error) {
	a, err := s.addWithSecret(ctx, u, address, login, password, AuthPassword, true)
	if err != nil {
		return MailAccount{}, err
	}
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		// Cleared first: the unique index allows one native row per person.
		if err := q.ClearMailNative(ctx, store.ClearMailNativeParams{UserID: u.ID, ID: a.ID}); err != nil {
			return err
		}
		return q.SetMailNative(ctx, store.SetMailNativeParams{ID: a.ID, UserID: u.ID})
	})
	if err != nil {
		return MailAccount{}, err
	}
	s.announceAccounts(ctx, u.ID)
	a.Native = true
	return a, nil
}

// RemoveNative disconnects u's native mailbox, as Remove does an
// additional one (nothing on the mail server is touched). ErrNoAccount
// when u has none.
func (s *Service) RemoveNative(ctx context.Context, u User) (MailAccount, error) {
	list, err := s.Accounts(ctx, u)
	if err != nil {
		return MailAccount{}, err
	}
	for _, a := range list {
		if a.Native {
			return a, s.remove(ctx, u, a)
		}
	}
	return MailAccount{}, ErrNoAccount
}
