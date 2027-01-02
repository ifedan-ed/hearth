package auth

import (
	"context"
	"errors"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/auth/tries"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Mail passwords from before Hearth checked them (docs/mail-integration.md,
// "Mail passwords from before"; migration 00199).
//
// A mailbox that was on the mail server before Hearth linked it has a
// password its person already typed into their mail programs. When the
// mail domain is switched to Hearth checking, the server no longer
// accepts it by itself, so Hearth keeps it: the server hands over its
// Argon2id hash once (internal/mailprov passwordimport.go) and it becomes
// one ordinary Mail app password named "Mail", listed and revoked like
// any other. Only its storage differs: Hearth's own app passwords are
// random and kept as a SHA-256 found by its value; this one was chosen by
// a person, so it stays the slow hash it was, and it is checked only for
// the owner of the mailbox signed in to (keptMailPassword), never by a
// lookup over everyone's.

// ImportedMailName is the name an imported mail password is listed under.
const ImportedMailName = "Mail"

// ErrNotArgon2id: the hash handed over is not one Hearth checks; nothing
// is stored, and the person is listed for the admin instead.
var ErrNotArgon2id = errors.New("auth: the mail password's hash is not Argon2id")

// errWrongAppPassword is every refusal of an app password: the same
// words whatever was wrong.
var errWrongAppPassword = fault.New(401, "wrong_credentials", "Wrong username or app password")

// ImportMailPassword stores phc, the mail server's Argon2id hash of the
// password of a person's mailbox (mailboxID, its mail_provisioned row),
// as their Mail app password "Mail", bound to that mailbox, inside the
// caller's transaction (q): the caller records in the same transaction
// that the import is done, so running it again never makes a second one.
// The hash is never logged or written anywhere else; the audit row says
// only that the app password was made, and from where.
func ImportMailPassword(ctx context.Context, q *store.Queries, userID, mailboxID int64, phc string) error {
	if !password.IsArgon2id(phc) {
		return ErrNotArgon2id
	}
	row, err := q.GetUser(ctx, userID)
	if err != nil {
		return err
	}
	if _, err := q.CreateImportedAppPassword(ctx, store.CreateImportedAppPasswordParams{UserID: userID, Name: ImportedMailName, PasswordHash: &phc, MailboxID: &mailboxID}); err != nil {
		return err
	}
	return audit.Record(ctx, q, audit.Actor{Name: "Hearth"}, audit.AppPasswordMade, target(row),
		map[string]any{"name": ImportedMailName, "scope": ScopeMail, "from": "mail server"})
}

// keptMailPassword is appPassword's check of the mailbox owner's imported
// Mail passwords, for a secret that is none of Hearth's own: the password
// imported from the mailbox signed in to (mailboxID), so one mailbox's
// old password never opens another mailbox of the same owner.
//
// It is counted twice, before the check rather than after a wrong one:
//
//   - per secret sent and against the network, as every app password
//     (a phone still sending a revoked one holds back only itself);
//   - on the owner's account, as their own password is at Hearth's sign-in
//     (accountTry: the growing waits of the password ladder, a known
//     device on a count of its own), because this password was chosen by
//     a person and can be guessed: someone trying a new guess each time,
//     from many addresses, is held by the account's count, which no
//     per-secret count or network ceiling would do. It is the app
//     passwords' kind, so a guesser at mail never holds back the person's
//     sign-in to Hearth itself.
//
// Counting first also means a secret, network or account already held
// back costs no Argon2id check (tens of milliseconds and memory; the
// hasher runs a few at once). An owner without imported passwords is
// judged exactly as before: per secret only.
func (s *Service) keptMailPassword(ctx context.Context, c Client, q *store.Queries, name, secret, subject string, ownerID, mailboxID int64,
	mine func(q *store.Queries, row store.User) (bool, error)) (store.User, store.AppPassword, error) {
	try, err := s.begin(ctx, c, tries.AppPassword, subject, "", name)
	if err != nil {
		return store.User{}, store.AppPassword{}, err
	}
	rows, err := q.ImportedAppPasswords(ctx, store.ImportedAppPasswordsParams{UserID: ownerID, Mailbox: mailboxID})
	if err != nil {
		try.Void(ctx)
		return store.User{}, store.AppPassword{}, err
	}
	if len(rows) == 0 {
		return store.User{}, store.AppPassword{}, try.Wrong(ctx, errWrongAppPassword)
	}
	owner, err := q.GetUser(ctx, ownerID)
	if err != nil {
		try.Void(ctx)
		return store.User{}, store.AppPassword{}, err
	}
	acct, err := s.accountTry(ctx, c, tries.AppPassword, owner)
	if err != nil {
		try.Void(ctx)
		return store.User{}, store.AppPassword{}, err
	}
	acct.Also(ctx) // the network has this attempt from the secret's count
	// wrong counts the refusal on both; the account's wait, when it earns
	// one, is the answer (it is the longer hold).
	wrong := func() (store.User, store.AppPassword, error) {
		perSecret := try.Wrong(ctx, errWrongAppPassword)
		if err := acct.Wrong(ctx, errWrongAppPassword); err != errWrongAppPassword {
			return store.User{}, store.AppPassword{}, err
		}
		return store.User{}, store.AppPassword{}, perSecret
	}
	var found *store.AppPassword
	for i := range rows {
		ok, _, verr := s.hasher.Verify(secret, *rows[i].PasswordHash)
		if verr != nil {
			// Checked at the import, so only a damaged row gets here. Named
			// by its id; the hash and the error's text (which may quote
			// it) are not logged.
			s.log.ErrorContext(ctx, "an imported mail password cannot be read", "user", ownerID, "appPassword", rows[i].ID)
			continue
		}
		if ok {
			found = &rows[i]
			break
		}
	}
	if found == nil {
		return wrong()
	}
	ok, err := mine(q, owner)
	if err != nil {
		try.Void(ctx)
		acct.Void(ctx)
		return store.User{}, store.AppPassword{}, err
	}
	if !ok {
		return wrong()
	}
	try.Right(ctx)
	acct.Right(ctx)
	if owner.DisabledAt != nil {
		return store.User{}, store.AppPassword{}, errDisabled
	}
	_ = q.TouchAppPassword(ctx, store.TouchAppPasswordParams{ID: found.ID, LastUsedIp: c.ip()})
	return owner, *found, nil
}

// MailboxWebName is the name of Hearth's own sign-in to a mailbox for web
// Mail (never listed; the audit log does not record it as a device's).
const MailboxWebName = "Hearth Mail on the web"

// MailboxWebPassword makes Hearth's own sign-in to a mailbox assigned to
// userID (mailboxID, its mail_provisioned row), inside the caller's
// transaction, and returns its id and secret: a Mail app password bound to that
// mailbox, which the mail server asks Hearth about like any other
// (MailSignin). It lets web Mail open a mailbox the person owns without a
// password of the mailbox ever being typed or kept: only this random
// secret is, sealed in the mailbox's connection (internal/mailprov
// webaccess.go). It is nobody's device: never listed, never revoked by
// the person, gone with the mailbox's row or when the mailbox moves on.
func MailboxWebPassword(ctx context.Context, q *store.Queries, userID, mailboxID int64) (id int64, secret string, err error) {
	secret = group(randomCode(16)[:25], 5)
	row, err := q.CreateMailboxAppPassword(ctx, store.CreateMailboxAppPasswordParams{UserID: userID, Name: MailboxWebName,
		TokenHash: appPasswordHash(secret), MailboxID: &mailboxID})
	return row.ID, secret, err
}
