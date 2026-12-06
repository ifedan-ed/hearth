package mailprov

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"hearth/internal/auth"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/mailapp"
)

// How Hearth itself signs in to a mailbox a person owns, so it shows in
// their web Mail with no password asked (docs/mail-integration.md,
// "Several mailboxes for one person").
//
// One stated rule, by how this Hearth is set up:
//
//   - With the mail channel configured (Deps.Channel: Hearth Mail asks
//     Hearth about passwords it does not hold), Hearth signs in with a
//     Mail app password of its own, bound to that mailbox and marked as
//     Hearth's (auth.MailboxWebPassword): never listed, never anyone's to
//     revoke. The mail server asks Hearth, and Hearth knows the owner
//     from the mailbox's row, which is written before the sign-in. So a
//     mailbox is connected whether or not its domain takes Hearth app
//     passwords only, and the switch never has to go off for it.
//   - Without the channel the mail server checks every password itself:
//     a mailbox Hearth just made signs in with the random password Hearth
//     gave it, and any other with an app password made on the mail
//     server for Hearth (the management key's).
//
// Nothing of the mailbox's own password is ever typed, read or changed
// for a mailbox that was there before.

// mailboxRef is a mailbox Hearth records, as connecting it needs it.
type mailboxRef struct {
	// ID is its row (mail_provisioned.id); RemoteID its account on the
	// mail server.
	ID       int64
	RemoteID string
	Address  string
}

func refOf(m store.MailProvisioned) mailboxRef {
	return mailboxRef{ID: m.ID, RemoteID: m.RemoteID, Address: m.Address}
}

// errUnconnected marks a mailbox that could not be connected for a reason
// of that mailbox (the server would not make its app password, or the
// mail app could not sign in with it), as against the server or the
// database being away.
type errUnconnected struct{ err error }

func (e errUnconnected) Error() string { return e.err.Error() }
func (e errUnconnected) Unwrap() error { return e.err }

// connectMailbox connects mailbox m in its owner u's web Mail by the rule
// above. password is the mailbox's own password when Hearth has just set
// it (a mailbox Hearth made), else "". Safe to run again: the same
// connection is renewed. A sign-in that did not work leaves nothing
// behind.
func (s *Service) connectMailbox(ctx context.Context, u mailapp.User, m mailboxRef, password string) error {
	address := strings.ToLower(m.Address)
	if s.d.Channel {
		var id int64
		var secret string
		err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
			var err error
			id, secret, err = auth.MailboxWebPassword(ctx, q, u.ID, m.ID)
			return err
		})
		if err != nil {
			return err
		}
		q := store.New(s.d.Pool)
		if _, err := s.d.Mail.SetOwned(ctx, u, s.d.URL, address, secret); err != nil {
			// The new sign-in goes; one an earlier connection still uses
			// stays.
			_ = q.DeleteAppPasswordByID(context.WithoutCancel(ctx), id)
			return unconnected(ctx, address, err)
		}
		// The connection holds the new one: older ones are of no use.
		return q.DeleteMailboxWebPasswords(ctx, store.DeleteMailboxWebPasswordsParams{MailboxID: &m.ID, Keep: id})
	}
	if password != "" {
		if _, err := s.d.Mail.SetOwned(ctx, u, s.d.URL, address, password); err != nil {
			return unconnected(ctx, address, err)
		}
		return nil
	}
	ap, err := s.d.Client.CreateAppPassword(ctx, m.RemoteID, "Hearth")
	if errors.Is(err, ErrUnavailable) || ctx.Err() != nil {
		return err
	}
	if err != nil {
		// Refused for this account (a key whose role may not make app
		// passwords, a server rule): the mailbox's, not the run's.
		return errUnconnected{fmt.Errorf("mailprov: no app password for %s: %w", address, err)}
	}
	if _, err := s.d.Mail.SetOwned(ctx, u, s.d.URL, address, ap.Secret); err != nil {
		_ = s.d.Client.RevokeAppPassword(context.WithoutCancel(ctx), m.RemoteID, ap.ID)
		return unconnected(ctx, address, err)
	}
	return nil
}

// unconnected sorts a failed connection: a refusal that is the mailbox's
// own (the sign-in not accepted, the address refused) is errUnconnected;
// the request cut short or Hearth's own failure stays as it is.
func unconnected(ctx context.Context, address string, err error) error {
	if ctx.Err() != nil {
		return err
	}
	if f, ok := fault.As(err); ok && f.Status >= 500 && f.Status != 502 {
		return err
	}
	return errUnconnected{fmt.Errorf("mailprov: the mailbox %s did not connect: %w", address, err)}
}

// disconnectMailbox takes mailbox m out of u's Mail and ends what they
// held for it: Hearth's own sign-in, the Mail passwords they made for
// that one mailbox, and the mailbox passwords their phone profiles
// carry. The mailbox was moved to someone else or unassigned. The
// imported password is the mailbox's and is not touched here.
func (s *Service) disconnectMailbox(ctx context.Context, u mailapp.User, m mailboxRef) error {
	q := store.New(s.d.Pool)
	if err := q.DeleteMailboxOwnPasswords(ctx, &m.ID); err != nil {
		return err
	}
	if err := s.d.Mail.RemoveOwned(ctx, u, m.Address); err != nil {
		return err
	}
	return s.revokeDevicePasswords(ctx, m.Address)
}

// revokeDevicePasswords revokes, on the mail server, every password a
// phone profile carries for the mailbox at address, and forgets them.
func (s *Service) revokeDevicePasswords(ctx context.Context, address string) error {
	q := store.New(s.d.Pool)
	rows, err := q.MailDevicePasswordsAt(ctx, strings.ToLower(address))
	if err != nil {
		return err
	}
	for _, r := range rows {
		if s.d.Client != nil {
			if err := s.d.Client.RevokeAppPassword(ctx, r.RemoteAccount, r.CredentialID); err != nil {
				return err
			}
		}
		if err := q.DeleteMailDevicePassword(ctx, r.ID); err != nil {
			return err
		}
	}
	return nil
}
