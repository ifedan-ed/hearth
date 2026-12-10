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
//  1. The member the mailbox is assigned to (mail_provisioned: the
//     mailbox Hearth made for them, one the reconcile linked by their
//     address, or one an admin assigned to them in Administration,
//     Mailboxes). A person may own any number. The assignment is the
//     admin's word, so it is known before anyone signs in to the mailbox
//     and whatever else Hearth holds for the address.
//  2. Else the member whose native mailbox it is (mail_accounts.native:
//     a mailbox an admin connected with `hearth mail native` that Hearth
//     has no assignment for). Two members holding one address as native
//     is a mistake in the setup, and then the address is nobody's: the
//     channel never picks one of them.
//  3. Else the member whose account address it is (users.email, which is
//     only ever written confirmed by a mailed code, by an admin or by
//     the organisation's directory): mailboxes made on Hearth Mail
//     before Hearth made any are matched this way.
//
// Disabled accounts and guests own no mailbox here. Aliases are not
// known to Hearth: the channel's contract sends the mailbox's own (first)
// address.
//
// A mail program's sign-in (POST /internal/mail/auth) takes rules 1 and
// 2 only (SigninOwner): an account address is a person's own setting
// within what a code mailed to it confirms, and a shared or older
// mailbox's address (info@, a mailbox made before Hearth made any) can
// be confirmed by whoever reads that mailbox. As an answer to "whose
// contacts are these" rule 3 gives that person their own contacts and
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

// SigninOwner is who may sign in to a mailbox: the member it is assigned
// to or whose native mailbox it is (rules 1 and 2).
type SigninOwner struct {
	// UserID is the owner; 0 when the address is nobody's mailbox.
	UserID int64
	// MailboxID is the mailbox's row when it is an assigned one
	// (mail_provisioned.id); 0 for a native mailbox connected by hand. A
	// password bound to a mailbox opens the one with this id only.
	MailboxID int64
	// Address is the mailbox's address, folded.
	Address string
}

// SigninOwner finds who a mail program signing in to address may be
// (rules 1 and 2 above). The zero UserID: nobody's.
func (s *Service) SigninOwner(ctx context.Context, address string) (SigninOwner, error) {
	r, mailbox, ok, err := s.pick(ctx, address, true)
	if err != nil || !ok {
		return SigninOwner{}, err
	}
	return SigninOwner{UserID: r.ID, MailboxID: r.MailboxID, Address: mailbox}, nil
}

// owner is the three rules, or the first two only, as a User.
func (s *Service) owner(ctx context.Context, address string, signin bool) (u User, mailbox string, ok bool, err error) {
	r, mailbox, ok, err := s.pick(ctx, address, signin)
	if err != nil || !ok {
		return User{}, "", false, err
	}
	u = User{ID: r.ID, Username: r.Username, Name: r.DisplayName}
	if r.Email != nil {
		u.Email = *r.Email
	}
	if u.Name == "" {
		u.Name = u.Username
	}
	return u, mailbox, true, nil
}

// pick applies the rules to the candidates the database found.
func (s *Service) pick(ctx context.Context, address string, signin bool) (store.MailboxOwnersRow, string, bool, error) {
	address = pim.FoldAddress(address)
	if !pim.AddressShaped(address) {
		return store.MailboxOwnersRow{}, "", false, nil
	}
	rows, err := store.New(s.pool).MailboxOwners(ctx, address)
	if err != nil {
		return store.MailboxOwnersRow{}, "", false, err
	}
	by := map[string][]store.MailboxOwnersRow{}
	for _, r := range rows {
		// The database found it without case in Unicode's sense; it is
		// this address only folded A to Z (a lookalike is another one).
		if pim.FoldAddress(r.Stored) != address {
			continue
		}
		by[r.How] = append(by[r.How], r)
	}
	// The first rule that has anyone decides, so a native row or an
	// account address never overrules an assignment.
	pick := by["assigned"]
	if len(pick) == 0 {
		pick = by["native"]
	}
	if len(pick) == 0 && !signin {
		pick = by["email"]
	}
	if len(pick) != 1 {
		if len(pick) > 1 {
			s.log.WarnContext(ctx, "mail: one address is the mailbox of several members; it is treated as nobody's", "members", len(pick))
		}
		return store.MailboxOwnersRow{}, "", false, nil
	}
	return pick[0], address, true, nil
}

// OwnAddresses is every mailbox address that is a member's own, in lower
// case: their native mailbox and the mailboxes assigned to them.
func (s *Service) OwnAddresses(ctx context.Context, userID int64) ([]string, error) {
	return store.New(s.pool).OwnMailboxesOf(ctx, userID)
}
