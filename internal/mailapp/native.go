package mailapp

import (
	"context"
	"errors"
	"slices"
	"strings"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// The native mailbox is a person's own address on Hearth Mail, as
// opposed to the additional mailboxes (Gmail, Microsoft, any IMAP or
// JMAP server) they add themselves. It is listed first, sends new mail
// by default, and the person cannot remove it from Mail: only an admin
// sets or removes it, through `hearth mail native` (cmd/hearth/mail.go).
// Hearth makes it by itself where an admin switched that on
// (internal/mailprov); elsewhere an admin connects it.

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

// The mailboxes of the organisation's mail server a person owns (their
// own and those an admin assigned to them, internal/mailprov assign.go)
// are connected in their Mail by Hearth itself, with a sign-in Hearth
// holds: no password is asked, and the person cannot remove them, only
// hide them. One of them is the native mailbox (the first, unless the
// person already has one).

// SetOwned connects the mailbox at address for u with this login and
// password and marks it as one Hearth keeps for them. It becomes their
// native mailbox when they have none. Running it again for the same
// login renews the sign-in and changes nothing else.
func (s *Service) SetOwned(ctx context.Context, u User, address, login, password string) (MailAccount, error) {
	a, err := s.addWithSecret(ctx, u, address, login, password, AuthPassword, true)
	if err != nil {
		return MailAccount{}, err
	}
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if err := q.SetMailOwned(ctx, store.SetMailOwnedParams{ID: a.ID, UserID: u.ID}); err != nil {
			return err
		}
		has, err := q.MailConnectionOf(ctx, store.MailConnectionOfParams{UserID: u.ID, Address: strings.ToLower(a.Username)})
		if err != nil {
			return err
		}
		if !has.HasNative {
			a.Native = true
			return q.SetMailNative(ctx, store.SetMailNativeParams{ID: a.ID, UserID: u.ID})
		}
		return nil
	})
	if err != nil {
		return MailAccount{}, err
	}
	a.Owned = true
	s.announceAccounts(ctx, u.ID)
	return a, nil
}

// RemoveOwned disconnects the mailbox at this address from u's Mail: an
// admin moved it to someone else or unassigned it. Nothing on the mail
// server is touched. A mailbox u had not connected is nothing to remove.
// When it was their native mailbox, the next mailbox Hearth keeps for
// them takes its place, so their Mail always has a first mailbox and a
// default sender while they own one.
func (s *Service) RemoveOwned(ctx context.Context, u User, address string) error {
	list, err := s.Accounts(ctx, u)
	if err != nil {
		return err
	}
	wasNative := false
	for _, a := range list {
		if a.Kind != KindJMAP || !strings.EqualFold(a.Username, address) {
			continue
		}
		a.Owned = true // Hearth's to remove, whatever its row says
		wasNative = wasNative || a.Native
		if err := s.remove(ctx, u, a); err != nil && !errors.Is(err, ErrNoAccount) {
			return err
		}
	}
	if !wasNative {
		return nil
	}
	for _, a := range list {
		if a.Owned && !a.Native && !strings.EqualFold(a.Username, address) {
			if err := store.New(s.pool).SetMailNative(ctx, store.SetMailNativeParams{ID: a.ID, UserID: u.ID}); err != nil {
				return err
			}
			s.announceAccounts(ctx, u.ID)
			break
		}
	}
	return nil
}

// ConnectedBy lists the people, other than except, who have the mailbox
// at this address connected in their Mail (a connection made by hand,
// with `hearth mail native set` or in Mail, before the mailbox was
// assigned to anyone).
func (s *Service) ConnectedBy(ctx context.Context, address string, except int64) ([]int64, error) {
	rows, err := store.New(s.pool).MailAccountsByUsername(ctx, []string{strings.ToLower(address)})
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, r := range rows {
		if r.UserID != except && !slices.Contains(out, r.UserID) {
			out = append(out, r.UserID)
		}
	}
	return out, nil
}

// SetHidden takes one of u's mailboxes out of their Mail's lists, or
// puts it back; it stays connected either way. The native mailbox is
// never hidden: it is where new mail is sent from.
func (s *Service) SetHidden(ctx context.Context, u User, id int64, hidden bool) error {
	a, err := s.Account(ctx, u, id)
	if err != nil {
		return err
	}
	if a.Native && hidden {
		return ErrNativeMailbox
	}
	if _, err := store.New(s.pool).SetMailHidden(ctx, store.SetMailHiddenParams{ID: id, UserID: u.ID, Hidden: hidden}); err != nil {
		return err
	}
	s.announceAccounts(ctx, u.ID)
	return nil
}

// Reorder puts u's mailboxes in the order of ids (the native one stays
// first whatever its place). Every one of their mailboxes must be named
// once, so two tabs reordering at once cannot leave two in one place.
func (s *Service) Reorder(ctx context.Context, u User, ids []int64) error {
	list, err := s.Accounts(ctx, u)
	if err != nil {
		return err
	}
	have := make(map[int64]bool, len(list))
	for _, a := range list {
		have[a.ID] = true
	}
	seen := map[int64]bool{}
	for _, id := range ids {
		if !have[id] || seen[id] {
			return fault.New(400, "bad_order", "Name each of your mailboxes once")
		}
		seen[id] = true
	}
	if len(seen) != len(have) {
		return fault.New(400, "bad_order", "Name each of your mailboxes once")
	}
	if _, err := store.New(s.pool).SetMailPositions(ctx, store.SetMailPositionsParams{Ids: ids, UserID: u.ID}); err != nil {
		return err
	}
	s.announceAccounts(ctx, u.ID)
	return nil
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

// RenameNative makes the mailbox Hearth keeps connected for u (their
// native one, or one assigned to them) follow its new address on the
// mail server (an admin renamed the mailbox, internal/mailprov): the
// same row, so its colour, signatures, rules and search index stay, and
// the same sealed password, which the server takes under the new
// address. Nothing happens when they have no such mailbox at old. Phone profiles' mailbox passwords are listed under the new
// address too.
func (s *Service) RenameNative(ctx context.Context, userID int64, old, address string) error {
	var changed int64
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		var err error
		if changed, err = q.RenameNativeMailbox(ctx, store.RenameNativeMailboxParams{Address: address, UserID: userID, Old: old}); err != nil {
			return err
		}
		return q.RenameMailDevicePasswords(ctx, store.RenameMailDevicePasswordsParams{Address: address, Old: old})
	})
	if err != nil || changed == 0 {
		return err
	}
	// Its connection signed in as the old address: opened again at the
	// next use.
	if list, err := s.Accounts(ctx, User{ID: userID}); err == nil {
		for _, a := range list {
			if a.Owned && strings.EqualFold(a.Username, address) {
				s.dropConn(a.ID)
			}
		}
	}
	s.announceAccounts(ctx, userID)
	return nil
}
