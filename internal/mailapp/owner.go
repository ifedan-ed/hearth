package mailapp

import (
	"context"

	"hearth/internal/db/store"
	"hearth/internal/pim"
)

// Hearth Mail names a person by their mailbox's address (the channel,
// internal/mailchannel: `account` in a lookup, `login` in a sign-in
// check). Whose mailbox an address is, is decided here and nowhere else.
//
// The rule, in this order:
//
//  1. The member whose native mailbox it is (mail_accounts.native: the
//     mailbox Hearth made for them, or an admin connected with `hearth
//     mail native`). Two members holding one address as native is a
//     mistake in the setup, and then the address is nobody's: the
//     channel never picks one of them.
//  2. Else the member whose account address it is (users.email, which is
//     only ever written confirmed by a mailed code, by an admin or by
//     the organisation's directory): mailboxes made on Hearth Mail
//     before Hearth made any are matched this way.
//
// Disabled accounts and guests own no mailbox here. Aliases are not
// known to Hearth: the channel's contract sends the mailbox's own (first)
// address.
//
// A mail program's sign-in (POST /internal/mail/auth) takes rule 1 only
// (NativeMailboxOwner): an account address is a person's own setting
// within what a code mailed to it confirms, and a shared or older
// mailbox's address (info@, a mailbox made before Hearth made any) can
// be confirmed by whoever reads that mailbox. As an answer to "whose
// contacts are these" rule 2 gives that person their own contacts and
// the directory for mail sent there, which they read anyway; as a
// sign-in it would give them the mailbox itself.

// NativeAddress is the address of a member's native mailbox, in lower
// case; empty when they have none. It is the name their mail programs
// sign in with (rule 1 above, read the other way).
func (s *Service) NativeAddress(ctx context.Context, userID int64) (string, error) {
	boxes, err := store.New(s.pool).NativeMailboxOf(ctx, userID)
	if err != nil || len(boxes) == 0 {
		return "", err
	}
	return boxes[0], nil
}

// MailboxOwner finds the member a mailbox address belongs to, and that
// address folded (pim.FoldAddress: A to Z lower-cased, nothing else). ok is false when it is nobody's.
func (s *Service) MailboxOwner(ctx context.Context, address string) (u User, mailbox string, ok bool, err error) {
	return s.owner(ctx, address, false)
}

// NativeMailboxOwner is MailboxOwner by rule 1 alone: the member whose
// native mailbox the address is. A mail program's sign-in asks this.
func (s *Service) NativeMailboxOwner(ctx context.Context, address string) (u User, mailbox string, ok bool, err error) {
	return s.owner(ctx, address, true)
}

// owner is the two rules, or the first only.
func (s *Service) owner(ctx context.Context, address string, nativeOnly bool) (u User, mailbox string, ok bool, err error) {
	address = pim.FoldAddress(address)
	if !pim.AddressShaped(address) {
		return User{}, "", false, nil
	}
	rows, err := store.New(s.pool).MailboxOwners(ctx, address)
	if err != nil {
		return User{}, "", false, err
	}
	var native, byAddress []store.MailboxOwnersRow
	for _, r := range rows {
		// The database found it without case in Unicode's sense; it is
		// this address only folded A to Z (a lookalike is another one).
		if pim.FoldAddress(r.Stored) != address {
			continue
		}
		if r.Native {
			native = append(native, r)
		} else {
			byAddress = append(byAddress, r)
		}
	}
	pick := byAddress
	if len(native) > 0 || nativeOnly {
		pick = native
	}
	if len(pick) != 1 {
		if len(pick) > 1 {
			s.log.WarnContext(ctx, "mail: one address is the native mailbox of several members; it is treated as nobody's", "members", len(pick))
		}
		return User{}, "", false, nil
	}
	r := pick[0]
	u = User{ID: r.ID, Username: r.Username, Name: r.DisplayName}
	if r.Email != nil {
		u.Email = *r.Email
	}
	if u.Name == "" {
		u.Name = u.Username
	}
	return u, address, true, nil
}
