package mailapp

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jmap"
	"hearth/internal/pim"
)

// Other contacts (docs/mail-integration.md, section 4): the people a
// person writes to who are neither in their contacts nor in the
// directory, kept as Gmail keeps them. They are:
//
//   - offered as recipients after the directory and the contacts
//     (SearchPeople: the web composer, phones and Outlook alike);
//   - known senders to the spam filter (KnownAddresses);
//   - listed in Contacts, Other contacts, each with "Add to contacts"
//     (which makes a real card and takes the row away, SaveContact) and
//     Delete; the list can be switched off there.
//
// Where they come from: the To, Cc and Bcc of mail that reaches the
// person's Sent folder, read by Hearth's watcher of each mailbox
// (watch.go noteSent), whatever program sent it: Hearth's own composer,
// a phone over ActiveSync, a desktop program over IMAP. Only those three
// headers are read, never a body. A message is counted once
// (sentSeenKey), and only while it is new (sentWindow), so changing a
// flag on old sent mail counts nobody again. An answer from someone kept
// (mail from them arriving in the Inbox) moves them up the suggestions
// (TouchOtherContacts) without counting as written to. Mail sent before
// the watcher saw the mailbox is read once, the same three headers only
// (senthistory.go).
//
// Nothing is kept for mail to oneself (every address of the person's
// Hearth knows), for people already known (a contact or a member: they
// are offered from there), or for an address that is not shaped as one.
// Mailing lists: Hearth cannot tell a list from a person by its address;
// the suite's own lists are its directory's groups, which are known and
// so never kept here.
//
// Switching the list off deletes what was kept, rather than hiding it:
// off says "do not keep a record of who I write to", and a hidden copy
// would be that record still (and would come back unasked if switched on
// again). While off, sent mail adds nothing.

const (
	// maxOtherList bounds the Contacts screen's list: far more than a
	// person writes to, and still one small answer.
	maxOtherList = 10000
	// maxSentRecipients is the most recipients of one message kept; a
	// message to more is a mailing, and its first hundred are plenty.
	maxSentRecipients = 100
	// sentWindow: sent mail older than this (by when it was stored) is
	// not counted when it shows up in Sent, so moving or flagging old
	// mail counts nobody again.
	sentWindow = 7 * 24 * time.Hour
)

// OtherContact is one row of the Contacts screen's Other contacts.
type OtherContact struct {
	Email    string    `json:"email"`
	Name     string    `json:"name"`
	Uses     int32     `json:"uses"`
	LastUsed time.Time `json:"lastUsed"`
}

// Recipient is one address of a sent message as kept: folded, with the
// name the mail gave it ('' for none).
type Recipient struct{ Email, Name string }

// sentRecipients is a sent message's To, Cc and Bcc, folded, each once,
// without what is not shaped as an address, at most maxSentRecipients.
func sentRecipients(e jmap.Email) []Recipient {
	var out []Recipient
	seen := map[string]bool{}
	for _, list := range [][]jmap.Address{e.To, e.Cc, e.Bcc} {
		for _, a := range list {
			addr := pim.FoldAddress(a.Email)
			if !pim.AddressShaped(addr) || seen[addr] || len(out) >= maxSentRecipients {
				continue
			}
			seen[addr] = true
			name := strings.TrimSpace(a.Name)
			if pim.FoldAddress(name) == addr {
				name = "" // a name that is only the address says nothing
			}
			out = append(out, Recipient{Email: addr, Name: name})
		}
	}
	return out
}

// RecordSent keeps the recipients of one sent message that the person
// does not know yet, and counts the ones already kept. A person with the
// list switched off, mail to oneself and people already known add
// nothing; a row left from before someone became known goes.
func (s *Service) RecordSent(ctx context.Context, userID int64, recipients []Recipient) error {
	if len(recipients) == 0 {
		return nil
	}
	emails := make([]string, len(recipients))
	names := map[string]string{}
	for i, r := range recipients {
		emails[i] = pim.FoldAddress(r.Email)
		if _, dup := names[emails[i]]; !dup {
			names[emails[i]] = strings.TrimSpace(r.Name)
		}
	}
	add, drop, err := s.unknownAmong(ctx, userID, emails, maxSentRecipients)
	if err != nil || len(add)+len(drop) == 0 {
		return err
	}
	addNames := make([]string, len(add))
	for i, e := range add {
		addNames[i] = names[e]
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := store.New(tx)
		if err := q.EnsureMailPrefs(ctx, userID); err != nil {
			return err
		}
		// The switch, held until this commits (switching off waits).
		on, err := q.LockOtherContactsSwitch(ctx, userID)
		if err != nil || !on {
			return err
		}
		if len(drop) > 0 {
			if _, err := q.DropOtherContacts(ctx, store.DropOtherContactsParams{UserID: userID, Emails: drop}); err != nil {
				return err
			}
		}
		if len(add) == 0 {
			return nil
		}
		return q.AddOtherContacts(ctx, store.AddOtherContactsParams{UserID: userID, Emails: add, Names: addNames})
	})
}

// unknownAmong is the one rule for who may be kept as an Other contact,
// for mail sent now (RecordSent) and mail sent in the past
// (RecordSentHistory): of these addresses (folded), each once, without
// the person's own and what is not shaped as an address, the ones they do
// not know yet (unknown) and the ones in their contacts or the directory
// (known, never kept). limit bounds how many are looked at (0: all).
func (s *Service) unknownAmong(ctx context.Context, userID int64, emails []string, limit int) (unknown, known []string, err error) {
	own, err := store.New(s.pool).OwnMailAddresses(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	skip := map[string]bool{}
	for _, a := range own {
		skip[pim.FoldAddress(a)] = true
	}
	var asked []string
	for _, e := range emails {
		if pim.AddressShaped(e) && !skip[e] && (limit == 0 || len(asked) < limit) {
			skip[e] = true
			asked = append(asked, e)
		}
	}
	if len(asked) == 0 {
		return nil, nil, nil
	}
	u, err := s.userByID(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	elsewhere, err := s.knownElsewhere(ctx, u, asked)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range asked {
		if elsewhere[e] {
			known = append(known, e)
		} else {
			unknown = append(unknown, e)
		}
	}
	return unknown, known, nil
}

// userByID is the person a job or the watcher acts for, as this package
// knows people.
func (s *Service) userByID(ctx context.Context, id int64) (User, error) {
	p, err := s.pim.UserByID(ctx, id)
	if err != nil {
		return User{}, err
	}
	name := p.DisplayName
	if name == "" {
		name = p.Username
	}
	return User{ID: p.ID, Username: p.Username, Email: p.Email, Name: name, Guest: p.Guest}, nil
}

// knownElsewhere is the addresses (folded) among these that are in the
// person's contacts or, unless they are a guest, the directory.
func (s *Service) knownElsewhere(ctx context.Context, u User, emails []string) (map[string]bool, error) {
	known := map[string]bool{}
	cards, err := s.pim.CardsWithAddresses(ctx, u.ID, emails)
	if err != nil {
		return nil, err
	}
	for _, c := range cards {
		known[pim.FoldAddress(c.Email)] = true
	}
	if !u.Guest && len(emails) > 0 {
		members, err := store.New(s.pool).DirectoryAddresses(ctx, emails)
		if err != nil {
			return nil, err
		}
		// Candidates by lower(); each counts only as itself folded A to
		// Z, so a member's lookalike address never makes the plain one known.
		for _, m := range members {
			known[pim.FoldAddress(m)] = true
		}
	}
	return known, nil
}

// touchOthers moves the senders of newly arrived mail who are among the
// person's Other contacts up the suggestions (they answered).
func (s *Service) touchOthers(ctx context.Context, userID int64, senders []string) {
	if len(senders) == 0 {
		return
	}
	if err := store.New(s.pool).TouchOtherContacts(ctx, store.TouchOtherContactsParams{UserID: userID, Emails: senders}); err != nil {
		s.log.DebugContext(ctx, "mail: other contacts not touched", "user", userID, "err", err)
	}
}

// OtherContacts lists the person's Other contacts, the most written to
// first, and whether the list is on.
func (s *Service) OtherContacts(ctx context.Context, u User) (bool, []OtherContact, error) {
	p, err := s.Prefs(ctx, u)
	if err != nil {
		return false, nil, err
	}
	rows, err := store.New(s.pool).OtherContacts(ctx, store.OtherContactsParams{UserID: u.ID, Lim: maxOtherList})
	out := make([]OtherContact, len(rows))
	for i, r := range rows {
		out[i] = OtherContact{Email: r.Email, Name: r.Name, Uses: r.Uses, LastUsed: r.LastUsed}
	}
	return p.OtherContacts, out, err
}

// SetOtherContacts switches the person's Other contacts on or off; off
// deletes them (see the note at the top for why not hidden), and with
// them the mark that their mailboxes' sent mail was read, so switching on
// reads it again (senthistory.go).
func (s *Service) SetOtherContacts(ctx context.Context, u User, on bool) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := store.New(tx)
		// The upsert locks the person's row: sent mail being recorded
		// finishes first, any recorded later sees the switch off.
		if err := q.SetMailOtherContacts(ctx, store.SetMailOtherContactsParams{UserID: u.ID, OtherContacts: on}); err != nil {
			return err
		}
		if on {
			return nil
		}
		if err := q.ForgetSentHistory(ctx, u.ID); err != nil {
			return err
		}
		return q.ClearOtherContacts(ctx, u.ID)
	})
	if err != nil || !on {
		return err
	}
	accounts, err := s.Accounts(ctx, u)
	if err != nil {
		return err
	}
	for _, a := range accounts {
		if !a.NeedsSignIn {
			s.queueSentHistory(ctx, a.ID)
		}
	}
	return nil
}

// DeleteOtherContact takes one address out of the person's Other
// contacts. Writing to it again keeps it again, as in Gmail; switching
// the list off is how to keep nobody.
func (s *Service) DeleteOtherContact(ctx context.Context, u User, email string) error {
	n, err := store.New(s.pool).DropOtherContacts(ctx, store.DropOtherContactsParams{UserID: u.ID, Emails: []string{pim.FoldAddress(email)}})
	if err == nil && n == 0 {
		return fault.NotFound
	}
	return err
}

// otherHits is the person's Other contacts holding the words typed (lower
// case), at most limit, as suggested recipients.
func (s *Service) otherHits(ctx context.Context, u User, q string, limit int) ([]PersonHit, error) {
	rows, err := store.New(s.pool).OtherContactsMatching(ctx, store.OtherContactsMatchingParams{UserID: u.ID, Query: q, Lim: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]PersonHit, len(rows))
	for i, r := range rows {
		out[i] = PersonHit{Name: r.Name, Email: r.Email, Kind: KindOther}
	}
	return out, nil
}

// forgetOther takes an address out of the person's Other contacts (it
// became a contact).
func (s *Service) forgetOther(ctx context.Context, u User, email string) error {
	_, err := store.New(s.pool).DropOtherContacts(ctx, store.DropOtherContactsParams{UserID: u.ID, Emails: []string{pim.FoldAddress(email)}})
	return err
}
