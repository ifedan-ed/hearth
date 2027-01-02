package mailprov

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
	"hearth/internal/notifications"
)

// The reconcile (docs/mail-integration.md, step 2) makes Hearth Mail's
// directory match Hearth's people: every night, and a few seconds after
// each change that can move it (a person renamed or given another
// address, added to the group, the settings saved). It runs only when
// an admin turned on its own switch (ProvisioningSettings.Reconcile);
// "a mailbox for each new member" alone never starts it. One run:
//
//   - reads the whole directory of the domain in pages (Client.Directory)
//     and Hearth's people in one statement, and compares them in memory,
//     so a run with nothing to change makes no request per person;
//   - links a mailbox made before provisioning to its person, by exact
//     address only, never by a name that looks alike: first the address
//     of the person's native mailbox, then their Hearth email; an email
//     that is another person's native address, or that two people have,
//     links nobody and is a problem on the report;
//   - makes the mailboxes that are missing, keeps the description at the
//     person's name and the quota at the settings' (or the person's own,
//     set by an admin);
//   - keeps (locks at once, deletes after the retention days but never
//     sooner than minKeepDays) the mailbox of a person the audit log
//     shows deleted;
//   - counts the mailboxes it would offer to rename (the person's name
//     changed): renaming is an admin's act, never automatic, because the
//     address would otherwise be the person's to choose by renaming
//     themselves;
//   - keeps the mailboxes an admin assigned to people (assign.go) theirs:
//     the owner's mark on the account, Hearth's record following a
//     changed address, the mailbox connected in the owner's Mail if it is
//     not; their names and quotas are the admin's and are left alone, and
//     nobody who has one assigned is made another;
//   - never touches an account Hearth neither made nor can link; those
//     are counted as not linked (they have no Hearth account, and an
//     admin may assign them). An account marked by another Hearth
//     (another instance in its mark), or with an old mark
//     ("hearth:<id>") that this Hearth has no record of, is never
//     adopted, linked, locked or deleted: it is a problem on the report;
//   - compares only the mailboxes on the settings' domain: after the
//     domain changed, those on the old one stay as they are.
//
// It decides everything before it writes anything, and it refuses to
// write when the comparison looks wrong: a listing that does not hold
// together (ErrIncomplete), a mailbox "missing" from the listing that
// the server still has when asked by id, or more mailboxes missing or
// orphaned than suspectFloor and suspectShare allow. A refusal changes
// nothing, is shown on Administration, Mailboxes, and is told to the
// admins once.

const (
	kindReconcile = "mail.reconcile"
	// changeKey is the key of the run a change asks for: several changes
	// in a row move the one waiting job, they do not queue one each.
	changeKey = "change"
	// changeDelay lets a burst of changes (a directory sync renaming
	// twenty people) settle into one run.
	changeDelay = 3 * time.Second
	// reconcileLock is the advisory lock one run holds, so the nightly
	// run and a change's run never work at once.
	reconcileLock int64 = 0x6d61696c7265636f // "mailreco"

	// A difference is suspicious when it is more than suspectFloor
	// mailboxes and more than suspectShare percent of the mailboxes it is
	// measured against (missing ones against those Hearth recorded,
	// orphaned ones against those the server lists as Hearth's). One or
	// two mailboxes removed in the mail server's console are remade; half
	// a directory gone is a fault to look at, not to act on.
	suspectFloor = 2
	suspectShare = 10

	// minKeepDays: a mailbox the reconcile finds gone (its person's
	// account deleted, the deletion's own keeping not recorded) is kept,
	// locked, at least this long whatever the retention setting, even 0:
	// it was found by a comparison, not by the deletion itself, and an
	// admin has a week to see it on the page and stop it.
	minKeepDays = 7
)

// Refusals a ReconcileReport names.
const (
	RefusedListing     = "listing"
	RefusedMissing     = "missing"
	RefusedGone        = "gone"
	RefusedDomain      = "domain"
	RefusedUnavailable = "unavailable"
)

// ReconcileReport is one reconcile: when, what it changed, and what it could not
// do. The last one is kept for Administration, Mailboxes.
type ReconcileReport struct {
	At       time.Time `json:"at"`
	TookMS   int64     `json:"tookMs"`
	Requests int64     `json:"requests"`
	// Mailboxes: members' mailboxes on the domain after the run.
	Mailboxes int `json:"mailboxes"`
	Made      int `json:"made"`
	Linked    int `json:"linked"`
	// Names and Quotas: descriptions and quotas brought back in step;
	// Addresses: Hearth's records following an address changed on the
	// mail server.
	Names     int `json:"names"`
	Quotas    int `json:"quotas"`
	Addresses int `json:"addresses"`
	// Kept: mailboxes of people who are gone, kept from this run.
	Kept int `json:"kept"`
	// Renames: mailboxes whose person's name changed, for an admin to
	// rename.
	Renames int `json:"renames"`
	// NotLinked: accounts on the domain that are not Hearth's.
	NotLinked int `json:"notLinked"`
	// Refused: why the run changed nothing ("" when it ran).
	Refused  string             `json:"refused,omitempty" enum:"listing,missing,gone,domain,unavailable"`
	Problems []ReconcileProblem `json:"problems"`
	// Links: each mailbox this run linked to a person or took back as
	// theirs (Linked and the part of Made that was adopted), by address,
	// each also one audit row.
	Links []ReconcileLink `json:"links"`
}

// ReconcileProblem is one mailbox the run could not bring in step.
// ambiguous: an address that is another person's native mailbox, or
// that two people have, linked nobody; foreign: marked by another
// Hearth; unrecorded: an old mark this Hearth has no record of.
type ReconcileProblem struct {
	Address string `json:"address"`
	Reason  string `json:"reason" enum:"taken,refused,missing,gone,unconnected,ambiguous,foreign,unrecorded"`
}

// ReconcileLink is one mailbox linked to a person (or adopted: made for
// them by a run that stopped before recording it).
type ReconcileLink struct {
	Address string `json:"address"`
	Person  string `json:"person"`
}

// changed says whether the run wrote anything.
func (r ReconcileReport) changed() bool {
	return r.Made+r.Linked+r.Names+r.Quotas+r.Addresses+r.Kept > 0
}

// registerReconcile gives the scheduler the nightly run (aligned to
// 00:00 UTC) and the run a change asks for.
func (s *Service) registerReconcile(r *jobs.Runner) {
	r.Register(jobs.Kind{Name: kindReconcile, Every: 24 * time.Hour, MaxAttempts: 3, Timeout: 30 * time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		_, err := s.Reconcile(ctx)
		return err
	}})
}

// Changed asks for a reconcile shortly: something that can move the
// directory changed (a name, a group's members, the settings). It never
// fails the change that called it.
func (s *Service) Changed(ctx context.Context) {
	row, ok, err := s.settings(ctx)
	if err != nil || !ok || !on(row) || s.d.Client == nil || s.d.Jobs == nil {
		return
	}
	if _, err := s.d.Jobs.Enqueue(ctx, kindReconcile, changeKey, nil, time.Now().Add(changeDelay)); err != nil {
		s.d.Log.ErrorContext(ctx, "mailprov: reconcile not queued", "err", err)
	}
}

// PeopleChanged is Changed for the listeners that carry the people it
// was about (users' OnRenamed and OnJoinedGroups).
func (s *Service) PeopleChanged(ctx context.Context, _ []int64) { s.Changed(ctx) }

// on says whether the reconcile is switched on: its own switch, which
// the settings allow only beside new members' mailboxes.
func on(row store.MailProvisioning) bool { return row.Enabled && row.Reconcile }

var errReconcileOff = fault.New(409, "mail_reconcile_off", "Bringing existing members in is off")

// CheckNow queues a reconcile at once (the admin's button).
func (s *Service) CheckNow(ctx context.Context) error {
	row, ok, err := s.settings(ctx)
	if err != nil {
		return err
	}
	if !ok || !on(row) || s.d.Client == nil {
		return errReconcileOff
	}
	_, err = s.d.Jobs.Enqueue(ctx, kindReconcile, changeKey, nil, time.Now())
	return err
}

// LastReconcile is the last run's report; nil when none ran yet.
func (s *Service) LastReconcile(ctx context.Context) (*ReconcileReport, error) {
	rows, err := store.New(s.d.Pool).MailReconcile(ctx)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	var r ReconcileReport
	if err := json.Unmarshal(rows[0].Report, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Reconcile is one run. Off (no settings, its switch off, Hearth Mail
// not connected) it does nothing and reports nothing. The report is saved
// whatever happened; an error (the server away, a listing that did not
// hold together) is also returned, so the job tries again.
func (s *Service) Reconcile(ctx context.Context) (ReconcileReport, error) {
	row, ok, err := s.settings(ctx)
	if err != nil {
		return ReconcileReport{}, err
	}
	if !ok || !on(row) || s.d.Client == nil {
		return ReconcileReport{}, nil
	}
	// One run at a time, and never beside an arrival's Provision.
	var rep ReconcileReport
	err = s.withLock(ctx, func() error {
		var err error
		rep, err = s.run(ctx, row)
		return err
	})
	return rep, err
}

// run is Reconcile with the lock held.
func (s *Service) run(ctx context.Context, row store.MailProvisioning) (ReconcileReport, error) {
	start := time.Now()
	before := s.d.Client.Requests()
	rep := ReconcileReport{At: start.UTC().Truncate(time.Second), Problems: []ReconcileProblem{}, Links: []ReconcileLink{}}
	runErr := s.reconcile(ctx, row, &rep)
	switch {
	case errors.Is(runErr, ErrIncomplete):
		rep.Refused = RefusedListing
	case runErr != nil:
		rep.Refused = RefusedUnavailable
	}
	// In one order, so that the same problems are not news the next night.
	slices.SortFunc(rep.Problems, func(a, b ReconcileProblem) int {
		return cmp.Or(strings.Compare(a.Address, b.Address), strings.Compare(a.Reason, b.Reason))
	})
	rep.TookMS = time.Since(start).Milliseconds()
	rep.Requests = s.d.Client.Requests() - before
	if runErr != nil {
		s.d.Log.WarnContext(ctx, "mailprov: reconcile stopped", "err", runErr)
	}
	// Saved and told without the run's own deadline: what happened is
	// worth keeping most when the run was cut short.
	save := context.WithoutCancel(ctx)
	prev, _ := s.LastReconcile(save)
	raw, err := json.Marshal(rep)
	if err != nil {
		return rep, err
	}
	err = db.InTx(save, s.d.Pool, func(q *store.Queries) error {
		if err := q.SaveMailReconcile(save, store.SaveMailReconcileParams{At: rep.At, Report: raw}); err != nil {
			return err
		}
		if !rep.changed() && (rep.Refused == "" || rep.Refused == RefusedUnavailable) {
			return nil
		}
		return audit.Record(save, q, audit.Actor{Name: "Hearth"}, audit.MailReconciled, audit.Target{Type: "mail", Name: row.Domain},
			map[string]any{"made": rep.Made, "linked": rep.Linked, "names": rep.Names, "quotas": rep.Quotas, "addresses": rep.Addresses,
				"kept": rep.Kept, "refused": rep.Refused, "problems": len(rep.Problems)})
	})
	if err != nil {
		return rep, err
	}
	s.tellAdmins(save, prev, rep)
	return rep, runErr
}

// tellAdmins puts a notification in every active admin's list when the
// run refused to act, left mailboxes undone or found mailboxes that have
// no Hearth account, once: the same refusal, problems and count as the
// run before are not told again each night. The server being away is not
// told (the run is tried again; the page shows it).
func (s *Service) tellAdmins(ctx context.Context, prev *ReconcileReport, rep ReconcileReport) {
	if s.d.Notes == nil || (rep.Refused == "" && len(rep.Problems) == 0 && rep.NotLinked == 0) || rep.Refused == RefusedUnavailable {
		return
	}
	if prev != nil && prev.Refused == rep.Refused && reflect.DeepEqual(prev.Problems, rep.Problems) && prev.NotLinked == rep.NotLinked {
		return
	}
	subject := NoAccountSentence(rep.NotLinked)
	if len(rep.Problems) > 0 {
		subject = fmt.Sprintf("%d mailboxes could not be kept in step with the mail server", len(rep.Problems))
		if len(rep.Problems) == 1 {
			subject = "1 mailbox could not be kept in step with the mail server"
		}
	}
	if rep.Refused != "" {
		subject = "The mailbox check changed nothing (" + rep.Refused + ")"
	}
	ids, err := store.New(s.d.Pool).ActiveAdminIDs(ctx)
	if err != nil {
		s.d.Log.ErrorContext(ctx, "mailprov: admins not found to tell", "err", err)
		return
	}
	for _, id := range ids {
		if announce, err := s.d.Notes.Notify(ctx, nil, id, notifications.KindServer, subject, "/admin/mailboxes"); err == nil {
			announce()
		}
	}
}

// NoAccountSentence says how many mailboxes on the mail server are no
// Hearth person's, as the admins are told it (the page's own sentence is
// the same, web admin/mail/parts.tsx).
func NoAccountSentence(n int) string {
	if n == 1 {
		return "1 mailbox on the mail server has no Hearth account"
	}
	return fmt.Sprintf("%d mailboxes on the mail server have no Hearth account", n)
}

// person is one of Hearth's people as the reconcile compares them.
type person = store.ReconcilePeopleRow

// nameOf is the name a person's mailbox carries.
func nameOf(p person) string {
	if p.DisplayName != "" {
		return p.DisplayName
	}
	return p.Username
}

func strOf(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// sameBase says whether local is the address the pattern gives (base),
// or that address with the number a taken one got (ada.lovelace2).
func sameBase(local, base string) bool {
	rest, ok := strings.CutPrefix(local, base)
	if !ok {
		return false
	}
	for _, r := range rest {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// RenameOffer is the address's local part an admin is offered for a
// member's mailbox, "" for none: the person's name is no longer the one
// the address was made for, and the pattern now gives another address.
func RenameOffer(pattern, local, namedFor, name, username string) string {
	if namedFor == "" || namedFor == name {
		return ""
	}
	base := LocalPart(pattern, name, username)
	if sameBase(local, base) {
		return ""
	}
	return base
}

// quotaPatch is a disk quota as a patch's value: none (null) for 0.
func quotaPatch(mb int64) any {
	if mb <= 0 {
		return nil
	}
	return mb << 20
}

// suspicious applies suspectFloor and suspectShare.
func suspicious(n, of int) bool {
	return n > suspectFloor && n*100 > of*suspectShare
}

// Kinds of mark (externalId) an account on the mail server carries.
const (
	markNone    = iota // no mark, or another system's (not "hearth:")
	markOld            // "hearth:<user id>", from before the instance part
	markOurs           // "hearth:<this instance>:<user id>"
	markForeign        // another Hearth's, or a "hearth:" mark that does not parse
)

// readMark reads an account's mark: its kind and the user id it names.
func readMark(ext *string, instance string) (int, int64) {
	rest, ok := strings.CutPrefix(strOf(ext), "hearth:")
	if !ok {
		return markNone, 0
	}
	if id, err := strconv.ParseInt(rest, 10, 64); err == nil {
		return markOld, id
	}
	in, idText, ok := strings.Cut(rest, ":")
	id, err := strconv.ParseInt(idText, 10, 64)
	if !ok || err != nil || in != instance {
		return markForeign, 0
	}
	return markOurs, id
}

// reconcile compares and then writes; see the top of this file.
func (s *Service) reconcile(ctx context.Context, set store.MailProvisioning, rep *ReconcileReport) error {
	c := s.d.Client
	q := store.New(s.d.Pool)
	inst, err := s.instance(ctx)
	if err != nil {
		return err
	}
	domainID, err := c.DomainID(ctx, set.Domain)
	if err != nil {
		return err
	}
	if domainID == "" {
		rep.Refused = RefusedDomain
		return nil
	}
	dir, err := c.Directory(ctx, domainID)
	if err != nil {
		return err
	}
	key, err := c.KeyAccount(ctx)
	if err != nil {
		return err
	}
	// Hearth's own note of what each address was made for, where a row
	// from before the note has none: no mailbox is changed by it.
	if err := q.FillProvisionedNamedFor(ctx); err != nil {
		return err
	}
	people, err := q.ReconcilePeople(ctx, set.GroupID)
	if err != nil {
		return err
	}
	kept, err := q.KeptProvisioned(ctx)
	if err != nil {
		return err
	}
	// Only the settings' domain is compared: a row on another domain (the
	// domain changed since its mailbox was made) is neither missing here
	// nor anything to change.
	onDomain := func(address string) bool { return strings.HasSuffix(strings.ToLower(address), "@"+set.Domain) }

	// The directory by id, by this Hearth's mark and by address.
	byID := make(map[string]*DirAccount, len(dir))
	ours := map[int64]*DirAccount{}
	byAddr := map[string]*DirAccount{}
	for i := range dir {
		a := &dir[i]
		byID[a.ID] = a
		if a.Type != "User" {
			continue
		}
		byAddr[strings.ToLower(a.Address)] = a
	}
	// Hearth's own: ids its rows name (a member's own mailbox, one
	// assigned to them, a kept one).
	recorded := map[string]bool{}
	for _, k := range kept {
		recorded[k.RemoteID] = true
	}
	assigned, err := q.AssignedMailboxes(ctx)
	if err != nil {
		return err
	}
	// hasAssigned: people an admin gave a mailbox; none is made beside it.
	hasAssigned := map[int64]bool{}
	for _, m := range assigned {
		recorded[m.RemoteID] = true
		hasAssigned[*m.UserID] = true
	}
	userIDs := make(map[int64]bool, len(people))
	// Who has each native mailbox address (guests too: they are not in
	// people, yet a native address of theirs is theirs), and how many
	// people have each Hearth email. A link is made only by an address
	// that is one person's: a native address two people have, or an
	// email that is someone else's native address or two people's,
	// links nobody (review of 2026-12-05: B was given A's mailbox; the
	// re-review: two people with one native address).
	natives, err := q.NativeAddresses(ctx)
	if err != nil {
		return err
	}
	nativeOf := map[string][]int64{}
	for _, n := range natives {
		nativeOf[n.Address] = append(nativeOf[n.Address], n.UserID)
	}
	emails := map[string]int{}
	rows := 0
	for _, p := range people {
		userIDs[p.ID] = true
		if p.ProvID != 0 {
			recorded[p.RemoteID] = true
			if onDomain(p.ProvAddress) {
				rows++
			}
		}
		if p.Email != "" {
			emails[p.Email]++
		}
	}
	// An account with a person's mark that no row records was made for
	// them by a run that stopped before recording it. The mailboxes
	// assigned to them carry the same mark and are recorded.
	for i := range dir {
		a := &dir[i]
		if a.Type != "User" || recorded[a.ID] {
			continue
		}
		if kind, id := readMark(a.ExternalID, inst); kind == markOurs {
			ours[id] = a
		}
	}

	// 1. Decide. Nothing is written until every list is made and the
	// guards have passed.
	type change struct {
		patch         map[string]any
		address       string
		names, quotas bool
		link          *person
	}
	changes := map[string]*change{}
	changeOf := func(a *DirAccount) *change {
		ch := changes[a.ID]
		if ch == nil {
			ch = &change{patch: map[string]any{}, address: a.Address}
			changes[a.ID] = ch
		}
		return ch
	}
	type pair struct {
		p person
		a *DirAccount
	}
	var missing, toMake, settle, unlinked []person
	var adopt, connect, follow []pair
	// Assigned mailboxes to connect in their owner's Mail, and those
	// whose address changed on the mail server.
	type readdressed struct {
		m   store.AssignedMailboxesRow
		now string
	}
	var connectAssigned []store.AssignedMailboxesRow
	var followAssigned []readdressed
	// quotaRead: rows from before quota_mb whose mailbox's quota is now
	// read and kept (their own quota, or nil: the settings').
	type quotaOf struct {
		id  int64
		own *int32
	}
	var quotaRead []quotaOf
	claimed := map[string]bool{}
	problem := func(address, reason string) {
		rep.Problems = append(rep.Problems, ReconcileProblem{Address: strings.ToLower(address), Reason: reason})
	}
	// ownQuota is a mailbox's quota on the server as a person's own: nil
	// when it is the settings' (the person follows them).
	ownQuota := func(a *DirAccount) *int32 {
		if mb := a.QuotaMB(); mb != int64(set.QuotaMb) {
			return ptr(int32(mb))
		}
		return nil
	}
	for i := range assigned {
		m := assigned[i]
		if !onDomain(m.Address) {
			continue
		}
		a, ok := byID[m.RemoteID]
		if !ok {
			// Gone from the listing: reported, never made again (Hearth
			// did not make it, and has nothing to make it from).
			rep.Problems = append(rep.Problems, ReconcileProblem{Address: m.Address, Reason: "missing"})
			continue
		}
		claimed[a.ID] = true
		if kind, _ := readMark(a.ExternalID, inst); kind == markForeign {
			rep.Problems = append(rep.Problems, ReconcileProblem{Address: strings.ToLower(a.Address), Reason: "foreign"})
			continue
		}
		rep.Mailboxes++
		if ext := MarkOf(inst, *m.UserID); strOf(a.ExternalID) != ext {
			changeOf(a).patch["externalId"] = ext
		}
		if !strings.EqualFold(a.Address, m.Address) {
			followAssigned = append(followAssigned, readdressed{m, a.Address})
		}
		if !m.Connected && !m.Inactive {
			connectAssigned = append(connectAssigned, m)
		}
	}
	for _, p := range people {
		ext := MarkOf(inst, p.ID)
		eligible := !p.Disabled && p.InGroup
		if p.ProvID != 0 {
			if !onDomain(p.ProvAddress) {
				continue
			}
			a, ok := byID[p.RemoteID]
			if !ok {
				missing = append(missing, p)
				continue
			}
			claimed[a.ID] = true
			if kind, _ := readMark(a.ExternalID, inst); kind == markForeign {
				// Recorded here, yet another Hearth's now: left to the
				// admins, never changed from here.
				problem(a.Address, "foreign")
				continue
			}
			rep.Mailboxes++
			if strOf(a.ExternalID) != ext {
				// An old mark ("hearth:<id>") on an account Hearth's rows
				// record, or none: this Hearth's mark from now.
				changeOf(a).patch["externalId"] = ext
			}
			if strOf(a.Description) != nameOf(p) {
				ch := changeOf(a)
				ch.patch["description"], ch.names = nameOf(p), true
			}
			want := int64(set.QuotaMb)
			if !p.QuotaRead {
				// A row from before this Hearth kept quotas: the quota the
				// mailbox has is kept (an admin may have set it in the
				// server's console), never reset to the settings'.
				own := ownQuota(a)
				quotaRead = append(quotaRead, quotaOf{p.ProvID, own})
				if own != nil {
					want = int64(*own)
				}
			} else if p.OwnQuotaMb != nil {
				want = int64(*p.OwnQuotaMb)
			}
			if a.Quotas["maxDiskQuota"] != want<<20 {
				ch := changeOf(a)
				ch.patch["quotas/maxDiskQuota"], ch.quotas = quotaPatch(want), true
			}
			if !strings.EqualFold(a.Address, p.ProvAddress) {
				follow = append(follow, pair{p, a})
			}
			if RenameOffer(set.Pattern, a.Name, p.NamedFor, nameOf(p), p.Username) != "" {
				rep.Renames++
			} else if p.NamedFor != nameOf(p) {
				// The name changed and the address is still the one the
				// pattern gives: nothing to offer, now or later.
				settle = append(settle, p)
			}
			// One signed out (its sign-in was refused while the person was
			// disabled, or a remade mailbox did not connect) is connected
			// again, whatever the group rule says: it is theirs.
			signedOut := p.NativeSignedOut && p.NativeAddress == p.ProvAddress && !p.Disabled
			if (p.NativeAddress == "" && eligible) || signedOut {
				connect = append(connect, pair{p, a})
			}
			continue
		}
		if a, ok := ours[p.ID]; ok && !recorded[a.ID] {
			// Made by a run that failed before it was recorded.
			claimed[a.ID] = true
			adopt = append(adopt, pair{p, a})
			continue
		}
		unlinked = append(unlinked, p)
	}
	// A mailbox from before provisioning, linked by its exact address:
	// first every person's native mailbox's address (it is theirs in
	// Hearth already), then Hearth emails, each only when it is nobody
	// else's native address and only one person's email.
	linkable := func(a *DirAccount) bool {
		return a.ExternalID == nil && a.ID != key && !recorded[a.ID] && !claimed[a.ID]
	}
	link := func(p person, a *DirAccount) {
		claimed[a.ID] = true
		pp := p
		ch := changeOf(a)
		ch.patch["externalId"], ch.link = MarkOf(inst, p.ID), &pp
		// Its name is the person's from now, as every member's is.
		if strOf(a.Description) != nameOf(p) {
			ch.patch["description"], ch.names = nameOf(p), true
		}
	}
	// inDoubt reports an address that links nobody, once, and keeps the
	// person from getting a mailbox made beside it: an admin settles it
	// (an address changed), then the next run links.
	doubted := map[string]bool{}
	blocked := map[int64]bool{}
	inDoubt := func(p person, a *DirAccount) {
		if !doubted[a.ID] {
			doubted[a.ID] = true
			problem(a.Address, "ambiguous")
		}
		blocked[p.ID] = true
	}
	done := map[int64]bool{}
	for _, p := range unlinked {
		if !onDomain(p.NativeAddress) {
			continue
		}
		a, ok := byAddr[p.NativeAddress]
		if !ok {
			continue
		}
		if len(nativeOf[p.NativeAddress]) > 1 {
			inDoubt(p, a)
			continue
		}
		if linkable(a) {
			link(p, a)
			done[p.ID] = true
		}
	}
	for _, p := range unlinked {
		if done[p.ID] || blocked[p.ID] || !onDomain(p.Email) {
			continue
		}
		a, ok := byAddr[p.Email]
		if !ok {
			continue
		}
		if owners := nativeOf[p.Email]; len(owners) > 1 || (len(owners) == 1 && owners[0] != p.ID) || emails[p.Email] > 1 {
			// Someone else's mailbox by Hearth's own records, or two
			// people's address: linking would give one of them the
			// other's mail.
			inDoubt(p, a)
			continue
		}
		if linkable(a) {
			link(p, a)
			done[p.ID] = true
		}
	}
	// Accounts of the directory that are no person's: a gone person's
	// (the audit log shows the account deleted), another Hearth's, an
	// old mark nobody recorded, or not linked.
	var orphans []*DirAccount
	var orphanIDs []string
	marked := 0
	oldMarks := map[int64]bool{}
	for i := range dir {
		a := &dir[i]
		if a.Type != "User" || a.ID == key {
			continue
		}
		kind, id := readMark(a.ExternalID, inst)
		if kind == markOurs || (kind == markOld && recorded[a.ID]) {
			marked++
		}
		if claimed[a.ID] {
			continue
		}
		if recorded[a.ID] {
			// A kept mailbox (its person gone). An old mark on it is
			// this Hearth's (its row records this very account), so it
			// is re-marked; another Hearth's is left as it is.
			switch kind {
			case markOld:
				changeOf(a).patch["externalId"] = MarkOf(inst, id)
			case markForeign:
				problem(a.Address, "foreign")
			}
			continue
		}
		switch kind {
		case markForeign:
			problem(a.Address, "foreign")
		case markOld:
			// Possibly this Hearth's from before the instance mark, but
			// nothing here says so: never adopted, locked or deleted.
			problem(a.Address, "unrecorded")
			oldMarks[id] = true
		case markOurs:
			if userIDs[id] {
				rep.NotLinked++ // a second account marked for someone who has one
			} else {
				orphans = append(orphans, a)
				orphanIDs = append(orphanIDs, strconv.FormatInt(id, 10))
			}
		default:
			rep.NotLinked++
		}
	}
	for _, p := range unlinked {
		// No mailbox is made beside an unrecorded old mark for the same
		// person (it may be theirs, made before the instance mark) or for
		// someone whose address is in dispute.
		if done[p.ID] || blocked[p.ID] || oldMarks[p.ID] || hasAssigned[p.ID] {
			continue
		}
		if p.NativeAddress == "" && !p.Disabled && p.InGroup {
			toMake = append(toMake, p)
		}
	}
	var gone []*DirAccount
	if len(orphans) > 0 {
		deleted, err := q.DeletedUserIDs(ctx, orphanIDs)
		if err != nil {
			return err
		}
		proven := map[string]bool{}
		for _, id := range deleted {
			proven[id] = true
		}
		for i, a := range orphans {
			if proven[orphanIDs[i]] {
				gone = append(gone, a)
			} else {
				rep.NotLinked++
			}
		}
	}

	// 2. The guards.
	if len(missing) > 0 {
		ids := make([]string, len(missing))
		for i, p := range missing {
			ids[i] = p.RemoteID
		}
		there, err := c.Exists(ctx, ids)
		if err != nil {
			return err
		}
		// One moved to another domain on the mail server is followed there;
		// any other the listing should have had.
		gone := missing[:0]
		for _, p := range missing {
			a := there[p.RemoteID]
			switch {
			case a == nil:
				gone = append(gone, p)
			case a.DomainID == domainID || a.Address == "":
				return fmt.Errorf("%w: a mailbox the listing left out is on the server", ErrIncomplete)
			default:
				follow = append(follow, pair{p, a})
			}
		}
		missing = gone
		if suspicious(len(missing), rows) {
			rep.Refused = RefusedMissing
			for _, p := range missing {
				problem(p.ProvAddress, "missing")
			}
			return nil
		}
	}
	if suspicious(len(gone), marked) {
		rep.Refused = RefusedGone
		for _, a := range gone {
			problem(a.Address, "gone")
		}
		return nil
	}

	// 3. Write. Every step is safe to repeat: a run cut short is finished
	// by the next one.
	patches := make(map[string]map[string]any, len(changes))
	for id, ch := range changes {
		patches[id] = ch.patch
	}
	refused, err := c.Update(ctx, patches)
	if err != nil {
		return err
	}
	for _, x := range quotaRead {
		if err := q.SetProvisionedQuotaRead(ctx, store.SetProvisionedQuotaReadParams{ID: x.id, QuotaMb: x.own}); err != nil {
			return err
		}
	}
	for id, ch := range changes {
		if se := refused[id]; se != nil {
			s.d.Log.WarnContext(ctx, "mailprov: reconcile: a mailbox was refused", "address", ch.address, "err", se)
			problem(ch.address, reasonOf(se))
			continue
		}
		if ch.names {
			rep.Names++
		}
		if ch.quotas {
			rep.Quotas++
		}
		if ch.link == nil {
			continue
		}
		// Linked: recorded with the quota it has as the person's own
		// (Hearth did not set it, so the settings' quota is not put on
		// it), and connected as their native mailbox if they have none
		// and the rule gives them one.
		a, p := byID[id], *ch.link
		row, err := s.record(ctx, p, a, ownQuota(a), "linked", rep)
		if err != nil {
			return err
		}
		rep.Linked++
		s.queueImport(ctx)
		if p.NativeAddress == "" && !p.Disabled && p.InGroup {
			if err := s.tryConnect(ctx, p.ID, refOf(row), rep); err != nil {
				return err
			}
		}
	}
	for _, x := range adopt {
		// Made by this Hearth for this person (its mark says so) with the
		// quota it was made with, or one an admin set since: kept.
		row, err := s.record(ctx, x.p, x.a, ownQuota(x.a), "adopted", rep)
		if err != nil {
			return err
		}
		rep.Made++
		if x.p.NativeAddress == "" && !x.p.Disabled && x.p.InGroup {
			if err := s.tryConnect(ctx, x.p.ID, refOf(row), rep); err != nil {
				return err
			}
		}
	}
	for _, x := range connect {
		if refused[x.a.ID] != nil {
			continue
		}
		if err := s.tryConnect(ctx, x.p.ID, mailboxRef{ID: x.p.ProvID, RemoteID: x.a.ID, Address: x.a.Address}, rep); err != nil {
			return err
		}
	}
	for _, x := range followAssigned {
		// Its name is not the owner's, so none is noted with the address.
		if err := s.followAddress(ctx, *x.m.UserID, x.m.ID, x.m.Address, x.now, ""); err != nil {
			return err
		}
		rep.Addresses++
	}
	for _, m := range connectAssigned {
		if a := byID[m.RemoteID]; a == nil || refused[a.ID] != nil {
			continue
		}
		if err := s.tryConnect(ctx, *m.UserID, mailboxRef{ID: m.ID, RemoteID: m.RemoteID, Address: m.Address}, rep); err != nil {
			return err
		}
	}
	for _, p := range settle {
		if err := q.SetProvisionedNamedFor(ctx, store.SetProvisionedNamedForParams{ID: p.ProvID, NamedFor: nameOf(p)}); err != nil {
			return err
		}
	}
	for _, x := range follow {
		if err := s.followAddress(ctx, x.p.ID, x.p.ProvID, x.p.ProvAddress, x.a.Address, nameOf(x.p)); err != nil {
			return err
		}
		rep.Addresses++
	}
	// Made, and not connected: a problem of that mailbox, as in tryConnect.
	var un errUnconnected
	for _, p := range toMake {
		err := s.provision(ctx, p.ID)
		var se *SetError
		if errors.As(err, &se) {
			problem(LocalPart(set.Pattern, nameOf(p), p.Username)+"@"+set.Domain, reasonOf(se))
			continue
		}
		if errors.As(err, &un) {
			problem(LocalPart(set.Pattern, nameOf(p), p.Username)+"@"+set.Domain, "unconnected")
		} else if err != nil {
			return err
		}
		rep.Made++
		rep.Mailboxes++
	}
	for _, p := range missing {
		err := s.remake(ctx, q, domainID, p, wantQuotaOf(set, p))
		var se *SetError
		if errors.As(err, &se) {
			problem(p.ProvAddress, reasonOf(se))
			continue
		}
		if errors.As(err, &un) {
			problem(p.ProvAddress, "unconnected")
		} else if err != nil {
			return err
		}
		rep.Made++
		rep.Mailboxes++
	}
	// The gone: locked by the hourly round at once, and deleted when
	// their time is up, never sooner than minKeepDays (SHOULD 8 of the
	// review: with retention 0 they were deleted in the same hour).
	days := max(int(set.RetentionDays), minKeepDays)
	until := time.Now().Add(time.Duration(days) * 24 * time.Hour)
	for _, a := range gone {
		if _, err := q.AddKeptProvisioned(ctx, store.AddKeptProvisionedParams{Address: strings.ToLower(a.Address), RemoteID: a.ID, DeleteAt: &until}); err != nil {
			return err
		}
		rep.Kept++
	}
	// A row whose account went without its keeping recorded.
	n, err := q.KeepOrphanedProvisioned(ctx, &until)
	if err != nil {
		return err
	}
	rep.Kept += int(n)
	if rep.Kept > 0 && s.d.Jobs != nil {
		_, _ = s.d.Jobs.RunNow(ctx, kindRetained, jobs.RecurringKey)
	}
	return nil
}

// wantQuotaOf is the quota a remade mailbox gets: the person's own, or
// the settings'.
func wantQuotaOf(set store.MailProvisioning, p person) int64 {
	if p.OwnQuotaMb != nil {
		return int64(*p.OwnQuotaMb)
	}
	return int64(set.QuotaMb)
}

// record writes Hearth's row for a mailbox linked to a person (how:
// "linked", or "adopted": this Hearth's mark, made by a run that stopped
// before recording it) and returns it, puts it on the report, and writes
// its own audit row: an admin can see whose mailbox each address became.
func (s *Service) record(ctx context.Context, p person, a *DirAccount, own *int32, how string, rep *ReconcileReport) (store.MailProvisioned, error) {
	address := strings.ToLower(a.Address)
	// A mailbox that was there before Hearth: its password, which its
	// person already uses, is to be kept (passwordimport.go). One
	// adopted was made by Hearth, with Hearth's own random password.
	wait := ""
	if how == "linked" {
		wait = "waiting"
	}
	var row store.MailProvisioned
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		var err error
		if row, err = q.AddProvisioned(ctx, store.AddProvisionedParams{UserID: &p.ID, Address: address, RemoteID: a.ID,
			QuotaMb: own, NamedFor: nameOf(p), PasswordImport: wait}); err != nil {
			return err
		}
		rep.Links = append(rep.Links, ReconcileLink{Address: address, Person: nameOf(p)})
		rep.Mailboxes++
		return audit.Record(ctx, q, audit.Actor{Name: "Hearth"}, audit.MailLinked, audit.Target{Type: "user", ID: p.ID, Name: nameOf(p)},
			map[string]any{"address": address, "how": how})
	})
	return row, err
}

// reasonOf is a refused change as a ReconcileProblem names it.
func reasonOf(se *SetError) string {
	if se.Type == "primaryKeyViolation" {
		return "taken"
	}
	return "refused"
}

// tryConnect connects a mailbox in its owner's Mail inside a run
// (webaccess.go): a mailbox that does not connect is one problem on the
// report, and the run goes on with everyone else (it stays its owner's,
// its mail programs sign in, and the next run tries again). Only the
// server or the database being away stops the run, as anywhere else in
// it.
func (s *Service) tryConnect(ctx context.Context, userID int64, m mailboxRef, rep *ReconcileReport) error {
	u, err := s.d.Person(ctx, userID)
	if errors.Is(err, fault.NotFound) {
		return nil // deleted meanwhile
	}
	if err != nil {
		return err
	}
	err = s.connectMailbox(ctx, u, m, "")
	var un errUnconnected
	if !errors.As(err, &un) {
		return err
	}
	s.d.Log.WarnContext(ctx, "mailprov: reconcile: a mailbox did not connect", "address", m.Address, "err", err)
	rep.Problems = append(rep.Problems, ReconcileProblem{Address: strings.ToLower(m.Address), Reason: "unconnected"})
	return nil
}

// remake makes a recorded mailbox again under its address: it is gone
// from the mail server (asked by id, not only missing from a listing).
// The person's native mailbox keeps its row and signs in with the new
// password.
func (s *Service) remake(ctx context.Context, q *store.Queries, domainID string, p person, quotaMB int64) error {
	u, err := s.d.Person(ctx, p.ID)
	if errors.Is(err, fault.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	ext, err := s.Mark(ctx, p.ID)
	if err != nil {
		return err
	}
	local, _, _ := strings.Cut(p.ProvAddress, "@")
	pw := randomPassword()
	id, err := s.d.Client.Create(ctx, Account{Name: local, DomainID: domainID, Password: pw, QuotaBytes: quotaMB << 20,
		ExternalID: ext, Description: nameOf(p)})
	if err != nil {
		return err
	}
	if err := q.SetProvisionedRemote(ctx, store.SetProvisionedRemoteParams{ID: p.ProvID, RemoteID: id}); err != nil {
		return err
	}
	if p.Disabled {
		return nil
	}
	if err := s.connectMailbox(ctx, u, mailboxRef{ID: p.ProvID, RemoteID: id, Address: p.ProvAddress}, pw); err != nil {
		return fmt.Errorf("mailprov: the remade mailbox did not connect: %w", err)
	}
	return nil
}

// followAddress makes Hearth's records name a mailbox by the address it
// has on the mail server now: the row of the mailbox, and its connection
// in the person's Mail when they have it at the old address. The
// connection first: the row's address is what a later run compares, so
// one that stops between the two is done again.
func (s *Service) followAddress(ctx context.Context, userID, provID int64, old, address, name string) error {
	address = strings.ToLower(address)
	if err := s.d.Mail.RenameNative(ctx, userID, old, address); err != nil {
		return err
	}
	return store.New(s.d.Pool).SetProvisionedAddress(ctx, store.SetProvisionedAddressParams{ID: provID, Address: address, NamedFor: name})
}

// Renamed is told by mail administration that a member's mailbox got a
// new address on the mail server (the old one kept as an alias there):
// Hearth's records follow. A mailbox that is not a member's is nothing
// to follow.
func (s *Service) Renamed(ctx context.Context, remoteID, address string) error {
	row, err := store.New(s.d.Pool).ProvisionedByRemoteID(ctx, remoteID)
	if db.NotFound(err) || (err == nil && row.UserID == nil) {
		return nil
	}
	if err != nil {
		return err
	}
	u, err := s.d.Person(ctx, *row.UserID)
	if err != nil {
		return err
	}
	return s.followAddress(ctx, u.ID, row.ID, row.Address, address, u.Name)
}
