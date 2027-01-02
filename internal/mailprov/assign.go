package mailprov

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/mailapp"
)

// Several mailboxes for one person (docs/mail-integration.md, "Several
// mailboxes for one person"; migration 00203).
//
// A mailbox of the organisation's mail server belongs to one Hearth
// person or to nobody. An admin (Administration, Mailboxes; `hearth mail
// move`) assigns a mailbox to a person, moves it to another, or leaves it
// unassigned. No password of the mailbox is asked for any of it. What an
// assignment is:
//
//   - Hearth's row for the mailbox names the person (mail_provisioned;
//     any number of rows per person). That row is how Hearth knows the
//     owner everywhere: the mail sign-in (mailapp.SigninOwner), the phone
//     profile, the contacts lookup.
//   - The account on the mail server carries the person's mark
//     (externalId, MarkOf), so the reconcile, the password export and a
//     second Hearth all see whose it is.
//   - The mailbox is connected in the person's web Mail by Hearth itself
//     (webaccess.go), and offered in their phone profile.
//   - The password the mailbox had on the mail server is kept as a Mail
//     app password bound to it (passwordimport.go), so the mail programs
//     already signed in to it notice nothing; it follows the mailbox when
//     it moves. The owner's own Mail app passwords open it too.
//
// A move takes all of that from the old owner in the same act: their
// connection, the passwords they made for that mailbox, their profiles'
// passwords for it. Deleting the old owner afterwards keeps only what is
// still theirs (Retain), never a mailbox moved away first.
//
// Everything runs under the reconcile's lock, so a run never sees a
// mailbox half moved, and is safe to repeat: assigning a mailbox to the
// person who has it only connects it again if it is not.

// Assignment is what assigning a mailbox came to.
type Assignment struct {
	Address string `json:"address"`
	// Person is the owner's username now; From the person it was moved
	// from ("" when it was nobody's).
	Person string `json:"person"`
	From   string `json:"from,omitempty"`
	// Connected: it is in the owner's web Mail. False when Hearth could
	// not sign in to it yet (Note says why); the assignment stands and
	// the next check connects it.
	Connected bool   `json:"connected"`
	Note      string `json:"note,omitempty"`
}

var (
	errNoMailbox    = fault.New(404, "not_found", "Not on the mail server")
	errNotAMailbox  = fault.Conflict("mail_not_user", "Only a person's mailbox can be assigned, not a group's")
	errKeysAccount  = fault.Conflict("mail_hearth_key", "Hearth signs in to the mail server with this account")
	errKeptMailbox  = fault.Conflict("mail_hearth_kept", "Kept for a deleted member: it is deleted when its time is up")
	errOtherHearth  = fault.Conflict("mail_other_hearth", "This mailbox belongs to another Hearth")
	errGuestMailbox = fault.Invalid("userId", "Guests have no mailboxes")
	errNoOwner      = fault.Conflict("mail_unassigned", "This mailbox has no Hearth account")
	// errKeyRole is the mail server refusing Hearth's key a change to an
	// account: the account holds a role (the administrators') the key's
	// own account does not, and the server lets nobody change an account
	// that may do more than they may. The remedy is the key's role, not
	// the mailbox's (docs/manual/admin/configuration.md, MAIL_PROVISION_TOKEN_FILE).
	errKeyRole = fault.Conflict("mail_key_role", "The mail server refused Hearth's key for this mailbox. Give the key's account the administrators' role on the mail server")
)

// refusedByKey turns the mail server's refusal of a change to one account
// into what the admin is told.
func (s *Service) refusedByKey(ctx context.Context, address string, se *SetError) error {
	s.d.Log.WarnContext(ctx, "mailprov: the mail server refused a change to a mailbox", "address", address, "err", se)
	if se.Type == "forbidden" {
		return errKeyRole
	}
	if se.Type == "notFound" {
		return errNoMailbox
	}
	return fault.New(502, "mail_error", "Hearth Mail refused the request")
}

// Assign gives the mailbox with id remoteID on the mail server to the
// person userID: a mailbox that was nobody's becomes theirs, one that was
// someone else's is moved. It is theirs at once, connected in their Mail,
// with no password asked.
func (s *Service) Assign(ctx context.Context, actor audit.Actor, remoteID string, userID int64) (Assignment, error) {
	if s.d.Client == nil {
		return Assignment{}, errNotConnected
	}
	var out Assignment
	err := s.withLock(ctx, func() error {
		var err error
		out, err = s.assign(ctx, actor, remoteID, userID)
		return err
	})
	return out, err
}

// assign is Assign with the lock held.
func (s *Service) assign(ctx context.Context, actor audit.Actor, remoteID string, userID int64) (Assignment, error) {
	c := s.d.Client
	a, ok, err := c.Account(ctx, remoteID)
	if err != nil {
		return Assignment{}, s.unavailable(ctx, err)
	}
	if !ok {
		return Assignment{}, errNoMailbox
	}
	if a.Type != "User" {
		return Assignment{}, errNotAMailbox
	}
	if key, err := c.KeyAccount(ctx); err != nil {
		return Assignment{}, s.unavailable(ctx, err)
	} else if key == a.ID {
		return Assignment{}, errKeysAccount
	}
	inst, err := s.instance(ctx)
	if err != nil {
		return Assignment{}, err
	}
	if kind, _ := readMark(a.ExternalID, inst); kind == markForeign {
		return Assignment{}, errOtherHearth
	}
	to, err := s.d.Person(ctx, userID)
	if err != nil {
		return Assignment{}, err
	}
	if to.Guest {
		return Assignment{}, errGuestMailbox
	}
	address := strings.ToLower(a.Address)
	q := store.New(s.d.Pool)
	row, err := q.ProvisionedByRemoteID(ctx, remoteID)
	have := err == nil
	if err != nil && !db.NotFound(err) {
		return Assignment{}, err
	}
	if have && (row.DeleteAt != nil || row.UserID == nil) {
		return Assignment{}, errKeptMailbox
	}
	out := Assignment{Address: address, Person: to.Username}
	var from *mailapp.User
	if have && *row.UserID != userID {
		u, err := s.d.Person(ctx, *row.UserID)
		if err != nil && !errors.Is(err, fault.NotFound) {
			return Assignment{}, err
		}
		if err == nil {
			from, out.From = &u, u.Username
		}
	}
	// The mail server first: the mark says whose the mailbox is to
	// everything that reads the directory, and a refusal (a key that may
	// not change this account) must stop the assignment before Hearth
	// records it.
	mark := MarkOf(inst, userID)
	if strOf(a.ExternalID) != mark {
		refused, err := c.Update(ctx, map[string]map[string]any{a.ID: {"externalId": mark}})
		if err != nil {
			return Assignment{}, s.unavailable(ctx, err)
		}
		if se := refused[a.ID]; se != nil {
			return Assignment{}, s.refusedByKey(ctx, address, se)
		}
	}
	moved := have && *row.UserID != userID
	if !have || moved {
		// Shut while its last owner was disabled (access.go): open to the
		// one who gets it, and shut to a disabled one until they are enabled.
		p, err := q.GetUser(ctx, userID)
		if err != nil {
			return Assignment{}, err
		}
		open := p.DisabledAt == nil
		hearth := false
		if !open {
			if hearth, err = s.hearthChecked(ctx, address); err != nil {
				return Assignment{}, s.unavailable(ctx, err)
			}
		}
		if !hearth {
			err := c.SetSignIn(ctx, a.ID, open)
			var se *SetError
			switch {
			case err == nil:
			case !open && (errors.As(err, &se) || errors.Is(err, ErrUnknownMethod)):
				s.d.Log.WarnContext(ctx, "mailprov: a mailbox assigned to a disabled person could not be shut", "address", address, "err", err)
			case errors.As(err, &se):
				return Assignment{}, s.refusedByKey(ctx, address, se)
			default:
				return Assignment{}, s.unavailable(ctx, err)
			}
		}
		// Once the directory records the new owner, finish the transfer
		// even if the administrator closes the tab. A later assignment
		// to the same person cannot identify the former owner.
		var finish context.CancelFunc
		ctx, finish = context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer finish()
		err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
			details := map[string]any{"address": address, "how": "assigned"}
			if moved {
				n, err := q.MoveProvisioned(ctx, store.MoveProvisionedParams{ToUser: &userID, ID: row.ID, FromUser: row.UserID})
				if err != nil {
					return err
				}
				if n == 0 {
					return fault.Conflict("mail_changed", "The mailbox changed meanwhile. Try again")
				}
				// Hearth's own sign-in for the old owner ends here; the
				// imported password is the mailbox's and goes with it.
				if err := q.DeleteMailboxOwnPasswords(ctx, &row.ID); err != nil {
					return err
				}
				if _, err := q.MoveMailboxPasswords(ctx, store.MoveMailboxPasswordsParams{MailboxID: &row.ID, UserID: userID, Name: importedName(address)}); err != nil {
					return err
				}
				details["how"], details["from"] = "moved", out.From
			} else {
				// Recorded with the quota it has as its own: Hearth did
				// not set it, so the settings' quota is not put on it.
				own := int32(a.QuotaMB())
				if row, err = q.AddProvisioned(ctx, store.AddProvisionedParams{UserID: &userID, Address: address, RemoteID: a.ID,
					QuotaMb: &own, Assigned: true, PasswordImport: "waiting"}); err != nil {
					if db.IsUniqueViolation(err) {
						return fault.Conflict("mail_changed", "The mailbox changed meanwhile. Try again")
					}
					return err
				}
			}
			return audit.Record(ctx, q, actor, audit.MailLinked, audit.Target{Type: "user", ID: userID, Name: to.Name}, details)
		})
		if err != nil {
			return Assignment{}, err
		}
		row.UserID = &userID
		// Invalidate only after the new owner and the password removals
		// commit. A device can reconnect as soon as the server is told.
		s.endOwnershipSignins(ctx, address)
	}
	ref := refOf(row)
	if from != nil {
		if err := s.d.Mail.RemoveOwned(ctx, *from, ref.Address); err != nil {
			return Assignment{}, err
		}
	}
	// Anyone else who had it connected by hand (before it was anyone's
	// in Hearth's records) loses that connection: the mailbox is its
	// owner's alone, and a connection left behind would go on signing in
	// with a password Hearth now refuses.
	others, err := s.d.Mail.ConnectedBy(ctx, address, userID)
	if err != nil {
		return Assignment{}, err
	}
	for _, id := range others {
		if from != nil && id == from.ID {
			continue
		}
		u, err := s.d.Person(ctx, id)
		if errors.Is(err, fault.NotFound) {
			continue
		}
		if err != nil {
			return Assignment{}, err
		}
		if err := s.d.Mail.RemoveOwned(ctx, u, address); err != nil {
			return Assignment{}, err
		}
	}
	// Remove the connections first, so a phone still being set up can
	// no longer attach a password after this cleanup.
	if !have || moved || len(others) != 0 {
		if err := s.detachDevicePasswords(ctx, ref.Address, userID); err != nil {
			return Assignment{}, err
		}
	}
	// Its own password, if it has one Hearth has not kept yet: asked for
	// now, so the mail programs signed in to it are not refused between
	// the assignment and the import's next run. The run is queued as
	// well, for a mail server that did not answer.
	if row.PasswordImport == "waiting" {
		if _, err := s.importOne(ctx, q, row); err != nil {
			s.d.Log.WarnContext(ctx, "mailprov: an assigned mailbox's password was not imported at once", "address", address, "err", err)
		}
	}
	s.queueImport(ctx)
	if has, err := q.MailConnectionOf(ctx, store.MailConnectionOfParams{UserID: userID, Address: address}); err != nil {
		return Assignment{}, err
	} else if has.AccountID != 0 && !moved && have {
		// Theirs already and connected: nothing to renew.
		out.Connected = true
		return out, nil
	}
	err = s.connectMailbox(ctx, to, ref, "")
	var un errUnconnected
	switch {
	case errors.As(err, &un):
		s.d.Log.WarnContext(ctx, "mailprov: an assigned mailbox did not connect", "address", address, "err", err)
		out.Note = "Hearth could not sign in to this mailbox yet. It is tried again at the next check"
	case err != nil:
		return Assignment{}, err
	default:
		out.Connected = true
	}
	return out, nil
}

// importedName is the name an imported mail password is listed under
// once its mailbox has moved to a person who may hold several: it says
// which mailbox it opens.
func importedName(address string) string {
	name := "Mail (" + address + ")"
	if r := []rune(name); len(r) > 64 {
		name = string(r[:64])
	}
	return name
}

// unavailable words the mail server being away for an admin's request.
func (s *Service) unavailable(ctx context.Context, err error) error {
	if _, ok := fault.As(err); ok {
		return err
	}
	s.d.Log.WarnContext(ctx, "mailprov: the mail server did not answer", "err", err)
	return fault.New(502, "mail_unavailable", "Hearth Mail did not answer")
}

// Unassign leaves the mailbox with id remoteID without a Hearth account:
// it stays on the mail server with its mail, out of its person's Mail and
// phone profiles. Where the mail server takes Hearth app passwords only
// for its domain, nobody can sign in to it until it is assigned again
// (its own password is asked for again then).
func (s *Service) Unassign(ctx context.Context, actor audit.Actor, remoteID string) error {
	if s.d.Client == nil {
		return errNotConnected
	}
	return s.withLock(ctx, func() error { return s.unassign(ctx, actor, remoteID) })
}

// unassign is Unassign with the lock held.
func (s *Service) unassign(ctx context.Context, actor audit.Actor, remoteID string) error {
	q := store.New(s.d.Pool)
	row, err := q.ProvisionedByRemoteID(ctx, remoteID)
	if db.NotFound(err) {
		return errNoOwner
	}
	if err != nil {
		return err
	}
	if row.DeleteAt != nil || row.UserID == nil {
		return errKeptMailbox
	}
	// The mark goes first: without it the reconcile no longer takes the
	// account for a person's, whatever happens after.
	refused, err := s.d.Client.Update(ctx, map[string]map[string]any{remoteID: {"externalId": nil}})
	if err != nil {
		return s.unavailable(ctx, err)
	}
	if se := refused[remoteID]; se != nil && se.Type != "notFound" {
		return s.refusedByKey(ctx, row.Address, se)
	}
	// The directory already accepted the removal. Finish clearing the
	// profile passwords and the Hearth assignment together.
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer stop()
	owner, err := s.d.Person(ctx, *row.UserID)
	gone := errors.Is(err, fault.NotFound)
	if err != nil && !gone {
		return err
	}
	if !gone {
		if err := s.d.Mail.RemoveOwned(ctx, owner, row.Address); err != nil {
			return err
		}
	}
	if err := s.detachDevicePasswords(ctx, row.Address, 0); err != nil {
		return err
	}
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		// The row goes, and with it every password bound to the mailbox.
		if err := q.DeleteProvisioned(ctx, row.ID); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.MailLinked, audit.Target{Type: "user", ID: *row.UserID, Name: owner.Name},
			map[string]any{"address": row.Address, "how": "unassigned"})
	})
	if err == nil {
		s.endOwnershipSignins(ctx, row.Address)
	}
	return err
}

// AddressesOf are the addresses of the mailboxes assigned to a person,
// their own first.
func (s *Service) AddressesOf(ctx context.Context, userID int64) ([]string, error) {
	rows, err := store.New(s.d.Pool).MailboxesOf(ctx, &userID)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Address
	}
	return out, nil
}

// MovePlan is what moving one mailbox to a person would do, for the
// command's dry run (`hearth mail move`).
type MovePlan struct {
	Address  string
	RemoteID string
	// From is the person who has it now ("" for nobody); To the person
	// it goes to.
	From, To string
	// Already: it is To's already (nothing to move; it is connected
	// again if it is not).
	Already bool
	// Password is the state of the mailbox's own password in Hearth
	// ("imported", "waiting", "unsupported", or "" for none to keep).
	Password string
	// FromLeft is how many mailboxes From keeps after the move.
	FromLeft int
	// Held: for a mailbox with no Hearth account, the people who have it
	// connected by hand in their Mail; they lose that connection.
	Held []string
	// Problem: why it cannot be moved ("" when it can).
	Problem string
}

// PlanMove says what Assign would do with the mailbox at address for the
// person userID, changing nothing.
func (s *Service) PlanMove(ctx context.Context, address string, userID int64) (MovePlan, error) {
	if s.d.Client == nil {
		return MovePlan{}, errNotConnected
	}
	address = strings.ToLower(strings.TrimSpace(address))
	plan := MovePlan{Address: address}
	to, err := s.d.Person(ctx, userID)
	if err != nil {
		return plan, err
	}
	plan.To = to.Username
	local, domain, ok := strings.Cut(address, "@")
	if !ok {
		plan.Problem = "not an address"
		return plan, nil
	}
	q := store.New(s.d.Pool)
	row, err := q.ProvisionedByAddress(ctx, address)
	switch {
	case db.NotFound(err):
		if plan.RemoteID, err = s.d.Client.AccountByAddress(ctx, local, domain); err != nil {
			return plan, err
		}
		if plan.RemoteID == "" {
			plan.Problem = "not on the mail server"
			return plan, nil
		}
		// Nobody's in Hearth's records, yet connected by hand in
		// someone's Mail: named, as that connection goes with the move.
		held, err := s.d.Mail.ConnectedBy(ctx, address, userID)
		if err != nil {
			return plan, err
		}
		for _, id := range held {
			if u, err := s.d.Person(ctx, id); err == nil {
				plan.Held = append(plan.Held, u.Username)
			}
		}
		return plan, nil
	case err != nil:
		return plan, err
	}
	plan.RemoteID, plan.Password = row.RemoteID, row.PasswordImport
	if row.DeleteAt != nil || row.UserID == nil {
		plan.Problem = "kept for a deleted member"
		return plan, nil
	}
	if *row.UserID == userID {
		plan.Already = true
		return plan, nil
	}
	from, err := s.d.Person(ctx, *row.UserID)
	if err != nil {
		return plan, err
	}
	plan.From = from.Username
	left, err := q.MailboxesOf(ctx, &from.ID)
	if err != nil {
		return plan, err
	}
	plan.FromLeft = len(left) - 1
	return plan, nil
}

// String is the plan as one line of the dry run.
func (p MovePlan) String() string {
	switch {
	case p.Problem != "":
		return fmt.Sprintf("%s: cannot move: %s", p.Address, p.Problem)
	case p.Already:
		return fmt.Sprintf("%s: already %s's", p.Address, p.To)
	case p.From == "" && len(p.Held) > 0:
		return fmt.Sprintf("%s: no Hearth account, connected by hand in %s's Mail -> %s; its own password is imported with the move", p.Address, strings.Join(p.Held, "'s and "), p.To)
	case p.From == "":
		return fmt.Sprintf("%s: no Hearth account -> %s; its own password is imported with the move", p.Address, p.To)
	}
	pw := "no password of its own kept"
	switch p.Password {
	case "imported":
		pw = "its imported password moves with it"
	case "waiting":
		pw = "its own password is imported with the move"
	case "unsupported":
		pw = "its own password could not be imported"
	}
	return fmt.Sprintf("%s: %s -> %s; %s; %s keeps %d mailboxes", p.Address, p.From, p.To, pw, p.From, p.FromLeft)
}

// Move is `hearth mail move`: each mailbox named becomes userID's,
// whoever had it. Without apply nothing changes: every mailbox is looked
// up and one line says what would happen to it (the dry run). With apply
// each line is followed by what was done. A mailbox that cannot be moved
// is said so and the others still go; the error then counts them. People
// left without a mailbox are named at the end: they may be deleted, and
// the mailboxes moved away from them stay.
func (s *Service) Move(ctx context.Context, actor audit.Actor, userID int64, addresses []string, apply bool, out io.Writer) error {
	if !apply {
		fmt.Fprintln(out, "Dry run: nothing is changed. Add --apply to move.")
	}
	failed := 0
	var emptied []string
	taken := map[string]int{}
	for _, address := range addresses {
		plan, err := s.PlanMove(ctx, address, userID)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, plan.String())
		if plan.Problem != "" {
			failed++
			continue
		}
		// In a dry run the earlier mailboxes of this list are still with
		// the person they would leave: counted here.
		empties := plan.From != "" && plan.FromLeft-taken[plan.From] == 0
		if !apply {
			taken[plan.From]++
			if empties {
				emptied = append(emptied, plan.From)
			}
			continue
		}
		got, err := s.Assign(ctx, actor, plan.RemoteID, userID)
		if err != nil {
			fmt.Fprintf(out, "  not moved: %v\n", err)
			failed++
			continue
		}
		if empties {
			emptied = append(emptied, plan.From)
		}
		switch {
		case !got.Connected:
			fmt.Fprintf(out, "  theirs; not in %s's Mail yet: %s\n", got.Person, got.Note)
		case !plan.Already:
			fmt.Fprintf(out, "  moved; in %s's Mail\n", got.Person)
		}
	}
	for _, name := range emptied {
		if apply {
			fmt.Fprintf(out, "%s has no mailbox left: `hearth user delete --username %s` removes the account; the moved mailbox stays\n", name, name)
		} else {
			fmt.Fprintf(out, "%s would have no mailbox left\n", name)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d mailboxes not moved", failed, len(addresses))
	}
	return nil
}
