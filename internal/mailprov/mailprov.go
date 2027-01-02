// Package mailprov makes each new member's Hearth Mail mailbox
// (docs/plans/organisations.md, "Order after O3", step 2;
// docs/mail-integration.md, "Mailboxes from Hearth"): when an
// invitation is accepted or someone signs in through the organisation's
// provider for the first time, Hearth makes their account on Hearth Mail
// through its management API (x:Account/set, with externalId
// "hearth:<instance>:<user id>", MarkOf), on the domain, address pattern
// and quota an admin set, and connects it in their Mail with a sign-in of
// Hearth's own (webaccess.go). An admin may assign a person further
// mailboxes of the mail server, or move one to someone else (assign.go).
// When the account is deleted, the mailboxes it still owns are locked and
// kept for the admin's retention period, then deleted.
//
// The work runs as jobs (mail.provision, mail.retained, mail.reconcile):
// a slow or absent mail server never holds up a sign-in or a deletion,
// and a run that failed halfway is safe to repeat (the account is found
// again by its externalId). With a second switch of its own (Reconcile),
// every night and after each change the reconcile (reconcile.go) also
// brings the members who were there before and the mailboxes already on
// the domain in: it compares Hearth's people with the mail server's
// directory and brings it in step. Both are off until an admin saves the
// settings with Hearth Mail's address and key set (MAIL_PROVISION_URL,
// MAIL_PROVISION_TOKEN_FILE).
package mailprov

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
	"hearth/internal/mailapp"
	"hearth/internal/notifications"
)

// Patterns of the address's local part.
const (
	PatternFirstLast = "first.last"
	PatternJoined    = "firstlast"
	PatternInitial   = "flast"
	PatternFirst     = "first"
	PatternUsername  = "username"
)

// ProvisioningSettings are how new members' mailboxes are made.
type ProvisioningSettings struct {
	// Enabled: a mailbox for each new member (an invitation accepted, a
	// first sign-in through the organisation's provider).
	Enabled bool `json:"enabled"`
	// Reconcile: existing members and the mailboxes already on the domain
	// are brought in too (reconcile.go); only with Enabled. Off by
	// default, so turning on new members' mailboxes, or deploying a
	// Hearth that had them on, changes nothing else on the mail server.
	Reconcile bool   `json:"reconcile,omitempty" required:"false"`
	Domain    string `json:"domain" maxLength:"253"`
	Pattern   string `json:"pattern" enum:"first.last,firstlast,flast,first,username"`
	// QuotaMB: each mailbox's disk quota in MB; 0: the server's own.
	QuotaMB int `json:"quotaMb" minimum:"0" maximum:"10485760"`
	// RetentionDays: how long a deleted member's mail is kept (locked)
	// before it is deleted; 0: deleted with the account.
	RetentionDays int `json:"retentionDays" minimum:"0" maximum:"3650"`
	// MailInProfile: the phone profile offers the person's Hearth Mail
	// mailboxes as Exchange ActiveSync accounts (profilemail.go). On by
	// default (migration 00198). Always answered; a save that leaves it
	// out keeps it as it is, so a client that does not know the switch
	// never turns it off unawares.
	MailInProfile *bool `json:"mailInProfile,omitempty" required:"false"`
	// GroupID: only this group's members get a mailbox; absent: every
	// member. Leaving the group takes no mailbox away.
	GroupID   *int64    `json:"groupId,omitempty" required:"false"`
	UpdatedAt time.Time `json:"updatedAt,omitzero" readOnly:"true"`
}

// ProvisioningStatus is what the admin page shows.
type ProvisioningStatus struct {
	// Connected: Hearth Mail's address and key are set on this server.
	Connected bool  `json:"connected"`
	Active    int64 `json:"active"`
	Kept      int64 `json:"kept"`
}

// Deps is what the Service is built on.
type Deps struct {
	Pool *pgxpool.Pool
	Jobs *jobs.Runner
	Mail *mailapp.Service
	// Client is Hearth Mail's management API; nil: not set up here.
	Client *Client
	// URL is Hearth Mail's address, where the native mailbox signs in.
	URL string
	// Channel: Hearth's mail channel is configured (MAIL_SERVICE_KEY_FILE),
	// so Hearth Mail can ask Hearth about a password. One of the two
	// conditions for a phone profile's native mailbox to carry the
	// profile's Hearth password (profilemail.go).
	Channel bool
	Log     *slog.Logger
	// Notes tells the admins of a reconcile that refused to act; nil:
	// nobody is told.
	Notes *notifications.Service
	// Person reads a Hearth account as the mail app sees it.
	Person func(ctx context.Context, userID int64) (mailapp.User, error)
}

// Service makes and retires mailboxes.
type Service struct {
	d Deps
	// checked remembers, briefly, which domains Hearth Mail checks with
	// Hearth only (profilemail.go hearthChecked).
	checked domainSwitches
	// inst is this install's id (hearth_instance), read once: the middle
	// of every mark (MarkOf).
	mu   sync.Mutex
	inst string
}

// New makes the Service.
func New(d Deps) *Service {
	return &Service{d: d, checked: domainSwitches{m: map[string]domainSwitch{}}}
}

// Job kinds.
const (
	kindProvision = "mail.provision"
	kindRetained  = "mail.retained"
	// kindDeviceSweep revokes the mailbox passwords of profiles whose
	// Hearth app password is gone (profilemail.go).
	kindDeviceSweep = "mail.device-sweep"
)

// RegisterJobs gives the scheduler the provisioning and the hourly
// round of kept mailboxes (lock those not locked yet, delete those due).
func (s *Service) RegisterJobs(r *jobs.Runner) {
	r.Register(jobs.Kind{Name: kindProvision, MaxAttempts: 8, Timeout: 2 * time.Minute, Handler: func(ctx context.Context, p json.RawMessage) error {
		var in struct {
			UserID int64 `json:"u"`
		}
		if err := json.Unmarshal(p, &in); err != nil {
			return jobs.Permanent(err)
		}
		return s.Provision(ctx, in.UserID)
	}})
	r.Register(jobs.Kind{Name: kindRetained, Every: time.Hour, Timeout: 10 * time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		return s.Retained(ctx)
	}})
	r.Register(jobs.Kind{Name: kindDeviceSweep, Every: 5 * time.Minute, Timeout: 2 * time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		return s.SweepDevicePasswords(ctx)
	}})
	r.Register(jobs.Kind{Name: kindEndSignins, MaxAttempts: 8, Timeout: endSigninsTimeout, Handler: s.retrySignout})
	s.registerAccess(r)
	s.registerHoldJobs(r)
	s.registerReconcile(r)
	s.registerPasswordImport(r)
}

// settings is the saved settings (ok false: none).
func (s *Service) settings(ctx context.Context) (store.MailProvisioning, bool, error) {
	rows, err := store.New(s.d.Pool).MailProvisioning(ctx)
	if err != nil || len(rows) == 0 {
		return store.MailProvisioning{}, false, err
	}
	return rows[0], true, nil
}

// Get is the settings and their state for Administration, Mailboxes.
func (s *Service) Get(ctx context.Context) (ProvisioningSettings, ProvisioningStatus, error) {
	st := ProvisioningStatus{Connected: s.d.Client != nil}
	row, ok, err := s.settings(ctx)
	if err != nil {
		return ProvisioningSettings{}, st, err
	}
	c, err := store.New(s.d.Pool).CountProvisioned(ctx)
	if err != nil {
		return ProvisioningSettings{}, st, err
	}
	st.Active, st.Kept = c.Active, c.Kept
	if !ok {
		// Nothing saved yet: the defaults, mail in profiles on as the
		// column's default makes it at the first save.
		on := true
		return ProvisioningSettings{Pattern: PatternFirstLast, RetentionDays: 30, MailInProfile: &on}, st, nil
	}
	return ProvisioningSettings{Enabled: row.Enabled, Reconcile: row.Reconcile, Domain: row.Domain, Pattern: row.Pattern, QuotaMB: int(row.QuotaMb),
		RetentionDays: int(row.RetentionDays), MailInProfile: &row.MailInProfile, GroupID: row.GroupID, UpdatedAt: row.UpdatedAt}, st, nil
}

var (
	errNotConnected = fault.New(409, "mail_not_connected", "Hearth Mail is not connected to this server")
	errNoDomain     = fault.Invalid("domain", "Hearth Mail does not host this domain")
)

// Save stores the settings (an admin, freshly confirmed). Switched on,
// Hearth Mail must be connected and host the domain.
func (s *Service) Save(ctx context.Context, actor audit.Actor, in ProvisioningSettings) (ProvisioningSettings, error) {
	in.Domain = strings.ToLower(strings.TrimSpace(in.Domain))
	if in.Domain == "" || in.QuotaMB < 0 || in.RetentionDays < 0 || in.RetentionDays > 3650 {
		return ProvisioningSettings{}, fault.Invalid("fields", "Fill in the domain")
	}
	switch in.Pattern {
	case PatternFirstLast, PatternJoined, PatternInitial, PatternFirst, PatternUsername:
	default:
		return ProvisioningSettings{}, fault.Invalid("pattern", "Choose an address pattern")
	}
	// Bringing existing members in makes their mailboxes as new members'
	// are made: without that, it would be a second way in with no rule.
	if in.Reconcile && !in.Enabled {
		return ProvisioningSettings{}, fault.Invalid("reconcile", "Turn on mailboxes for new members first")
	}
	if in.Enabled {
		if s.d.Client == nil {
			return ProvisioningSettings{}, errNotConnected
		}
		id, err := s.d.Client.DomainID(ctx, in.Domain)
		if err != nil {
			s.d.Log.WarnContext(ctx, "mailprov: the mail server did not answer", "err", err)
			return ProvisioningSettings{}, fault.New(502, "mail_unavailable", "Hearth Mail did not answer")
		}
		if id == "" {
			return ProvisioningSettings{}, errNoDomain
		}
	}
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if in.GroupID != nil {
			if ok, err := q.GroupExists(ctx, *in.GroupID); err != nil {
				return err
			} else if !ok {
				return fault.Invalid("groupId", "Choose a group")
			}
		}
		if _, err := q.SaveMailProvisioning(ctx, store.SaveMailProvisioningParams{Enabled: in.Enabled, Reconcile: in.Reconcile, Domain: in.Domain, Pattern: in.Pattern,
			QuotaMb: int32(in.QuotaMB), RetentionDays: int32(in.RetentionDays), GroupID: in.GroupID}); err != nil {
			if db.IsCheckViolation(err) {
				return fault.Invalid("domain", "Not a domain name")
			}
			return err
		}
		if in.MailInProfile != nil {
			if err := q.SetMailInProfile(ctx, *in.MailInProfile); err != nil {
				return err
			}
		}
		return audit.Record(ctx, q, actor, audit.MailProvisioningChanged, audit.Target{Type: "mail", Name: in.Domain},
			map[string]any{"enabled": in.Enabled, "reconcile": in.Reconcile, "pattern": in.Pattern, "quotaMb": in.QuotaMB, "retentionDays": in.RetentionDays,
				"mailInProfile": in.MailInProfile, "groupId": in.GroupID})
	})
	if err != nil {
		return ProvisioningSettings{}, err
	}
	// Switched on, a new quota, another group: the directory is brought
	// in step now, not at night (only with Reconcile on: Changed).
	s.Changed(ctx)
	out, _, err := s.Get(ctx)
	return out, err
}

// NewMember is called when a member arrives (an invitation accepted, a
// first sign-in through the organisation's provider): their mailbox is
// made by a job, so the sign-in does not wait on the mail server.
func (s *Service) NewMember(ctx context.Context, userID int64) {
	row, ok, err := s.settings(ctx)
	if err != nil || !ok || !row.Enabled || s.d.Client == nil {
		if err != nil {
			s.d.Log.ErrorContext(ctx, "mailprov: settings not read", "err", err)
		}
		return
	}
	if _, err := s.d.Jobs.Enqueue(ctx, kindProvision, strconv.FormatInt(userID, 10), map[string]int64{"u": userID}, time.Now()); err != nil {
		s.d.Log.ErrorContext(ctx, "mailprov: provisioning not queued", "user", userID, "err", err)
	}
}

// MarkOf is the mark (externalId) that ties a mailbox to its Hearth
// account on this install: "hearth:<instance>:<user id>". The instance
// part keeps two Hearths on one mail server (or a restored test copy
// beside the live one) from taking each other's mailboxes for their own.
// Marks made before it ("hearth:<user id>", arrival provisioning from
// 2026-11-29) are this install's only where mail_provisioned records the
// account; the reconcile re-marks those (reconcile.go, readMark).
// Every mark Hearth writes or asks for is built here (or by Mark): never
// "hearth:" + an id anywhere else (mail integration step 4's grant sends
// it too).
func MarkOf(instance string, userID int64) string {
	return "hearth:" + instance + ":" + strconv.FormatInt(userID, 10)
}

// OldMark is the mark arrival provisioning wrote before the instance
// part (2026-11-29 to this change): only ever looked for, never written.
func OldMark(userID int64) string { return "hearth:" + strconv.FormatInt(userID, 10) }

// instance is this install's id (hearth_instance, made with the
// database, kept by a restore), without its dashes.
func (s *Service) instance(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inst == "" {
		id, err := store.New(s.d.Pool).InstanceID(ctx)
		if err != nil {
			return "", err
		}
		s.inst = strings.ReplaceAll(id, "-", "")
	}
	return s.inst, nil
}

// Mark is MarkOf for this install: the mark of a person's mailbox here.
func (s *Service) Mark(ctx context.Context, userID int64) (string, error) {
	inst, err := s.instance(ctx)
	if err != nil {
		return "", err
	}
	return MarkOf(inst, userID), nil
}

// withLock runs f holding the advisory lock that the reconcile holds for
// its whole run, on a connection of its own (the lock is the session's):
// an arrival's mailbox and a reconcile never make the same person's
// mailbox at once, which would make two.
func (s *Service) withLock(ctx context.Context, f func() error) error {
	conn, err := s.d.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", reconcileLock); err != nil {
		return err
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", reconcileLock)
	}()
	return f()
}

// Provision makes a member's mailbox and connects it as their native
// mailbox. Safe to run again: a mailbox already made for them is found by
// its externalId (and its password renewed, since Hearth keeps it only
// sealed in the mailbox's row); someone who already has a native mailbox
// is left as they are. It waits for a reconcile that is running
// (withLock), then sees what that run made.
func (s *Service) Provision(ctx context.Context, userID int64) error {
	return s.withLock(ctx, func() error {
		// A mailbox that was there before, at their email: theirs to be
		// linked by the reconcile, which makes one where it cannot.
		if there, err := s.awaitsLink(ctx, userID); err != nil {
			return err
		} else if there {
			s.Changed(ctx)
			return nil
		}
		return s.provision(ctx, userID)
	})
}

// awaitsLink says whether the reconcile is on and a mailbox no Hearth
// account has is on the mail server at a person's email, who has none yet.
func (s *Service) awaitsLink(ctx context.Context, userID int64) (bool, error) {
	row, ok, err := s.settings(ctx)
	if err != nil || !ok || !on(row) || s.d.Client == nil {
		return false, err
	}
	u, err := s.d.Person(ctx, userID)
	if errors.Is(err, fault.NotFound) || (err == nil && u.Guest) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	local, domain, _ := strings.Cut(strings.ToLower(u.Email), "@")
	if local == "" || !strings.EqualFold(domain, row.Domain) {
		return false, nil
	}
	q := store.New(s.d.Pool)
	if _, err := q.OwnProvisionedOf(ctx, &userID); !db.NotFound(err) {
		return false, err
	}
	id, err := s.d.Client.AccountByAddress(ctx, local, domain)
	if err != nil || id == "" {
		return false, err
	}
	_, err = q.ProvisionedByRemoteID(ctx, id)
	if db.NotFound(err) {
		return true, nil
	}
	return false, err
}

// provision is Provision with the lock already held (the reconcile's
// run holds it).
func (s *Service) provision(ctx context.Context, userID int64) error {
	row, ok, err := s.settings(ctx)
	if err != nil {
		return err
	}
	if !ok || !row.Enabled || s.d.Client == nil {
		return nil // switched off since it was queued
	}
	u, err := s.d.Person(ctx, userID)
	if errors.Is(err, fault.NotFound) {
		return nil // deleted meanwhile
	}
	if err != nil {
		return err
	}
	if u.Guest {
		return nil
	}
	// The group rule: only its members get a mailbox.
	if in, err := store.New(s.d.Pool).InProvisioningGroup(ctx, store.InProvisioningGroupParams{GroupID: row.GroupID, UserID: userID}); err != nil {
		return err
	} else if !in {
		return nil
	}
	if list, err := s.d.Mail.Accounts(ctx, u); err != nil {
		return err
	} else {
		for _, a := range list {
			if a.Native {
				return nil
			}
		}
	}
	domainID, err := s.d.Client.DomainID(ctx, row.Domain)
	if err != nil {
		return err
	}
	if domainID == "" {
		return jobs.Permanent(fmt.Errorf("mailprov: Hearth Mail no longer hosts %s", row.Domain))
	}
	pw := randomPassword()
	q := store.New(s.d.Pool)
	prev, err := q.OwnProvisionedOf(ctx, &userID)
	if err == nil {
		// Made in an earlier run that failed before it connected; or linked,
		// with a password its person uses, which stays (webaccess.go).
		if prev.PasswordImport != "" {
			pw = ""
		} else if err := s.d.Client.SetPassword(ctx, prev.RemoteID, pw); err != nil {
			return err
		}
	} else if !db.NotFound(err) {
		return err
	} else {
		if prev, err = s.create(ctx, q, row, domainID, u, pw); err != nil {
			return err
		}
	}
	if err := s.connectMailbox(ctx, u, refOf(prev), pw); err != nil {
		return fmt.Errorf("mailprov: the new mailbox did not connect: %w", err)
	}
	return nil
}

// create makes the account on Hearth Mail under the first free address
// the pattern gives (ada.lovelace, ada.lovelace2, ...) and records it.
func (s *Service) create(ctx context.Context, q *store.Queries, row store.MailProvisioning, domainID string, u mailapp.User, pw string) (store.MailProvisioned, error) {
	none := store.MailProvisioned{}
	ext, err := s.Mark(ctx, u.ID)
	if err != nil {
		return none, err
	}
	id, err := s.unrecordedMarked(ctx, q, ext)
	if err != nil {
		return none, err
	}
	if id == "" {
		// An account with the old mark of this id that Hearth has no row
		// for: perhaps this person's, made by an arrival job before the
		// instance mark that failed before recording it (the job is
		// retried across the deploy), perhaps another Hearth's. Neither
		// adopted nor made beside: the job stops with the reason, and the
		// reconcile reports the account ("unrecorded") for an admin.
		old, err := s.d.Client.ByExternalID(ctx, OldMark(u.ID))
		if err != nil {
			return none, err
		}
		if old != "" {
			s.d.Log.WarnContext(ctx, "mailprov: an unrecorded account carries this person's old mark; no mailbox made", "user", u.ID, "account", old)
			return none, jobs.Permanent(fmt.Errorf("%w: %s", ErrUnrecordedOldMark, OldMark(u.ID)))
		}
	}
	base := LocalPart(row.Pattern, u.Name, u.Username)
	var name string
	if id != "" {
		// Made by a run that failed before it was recorded: kept as it
		// is (its name read back), with a new password.
		if name, err = s.d.Client.Name(ctx, id); err != nil {
			return none, err
		}
		if err := s.d.Client.SetPassword(ctx, id, pw); err != nil {
			return none, err
		}
	} else {
		for i := 1; ; i++ {
			name = base
			if i > 1 {
				name = base + strconv.Itoa(i)
			}
			id, err = s.d.Client.Create(ctx, Account{Name: name, DomainID: domainID, Password: pw, QuotaBytes: int64(row.QuotaMb) << 20,
				ExternalID: ext, Description: u.Name})
			// Only an address that is taken moves on to the next one; any
			// other refusal (a property the server will not take) is the
			// same for every address and is returned as it is.
			var se *SetError
			if errors.As(err, &se) && se.Type == "primaryKeyViolation" && i < 20 {
				continue
			}
			if err != nil {
				return none, err
			}
			break
		}
	}
	return q.AddProvisioned(ctx, store.AddProvisionedParams{UserID: &u.ID, Address: name + "@" + row.Domain, RemoteID: id, NamedFor: u.Name})
}

// unrecordedMarked is the account carrying the mark ext that Hearth has
// no row for ("" for none): one made for this person by a run that
// failed before it was recorded. The mailboxes assigned to them carry
// the same mark and are recorded: never taken for it.
func (s *Service) unrecordedMarked(ctx context.Context, q *store.Queries, ext string) (string, error) {
	ids, err := s.d.Client.MarkedAccounts(ctx, ext)
	if err != nil || len(ids) == 0 {
		return "", err
	}
	known, err := q.ProvisionedByRemote(ctx, ids)
	if err != nil {
		return "", err
	}
	recorded := make(map[string]bool, len(known))
	for _, k := range known {
		recorded[k.RemoteID] = true
	}
	for _, id := range ids {
		if !recorded[id] {
			return id, nil
		}
	}
	return "", nil
}

// ErrUnrecordedOldMark: a person's mailbox was not made because an
// account with their old mark ("hearth:<id>") exists that Hearth has no
// record of (create).
var ErrUnrecordedOldMark = errors.New("mailprov: an unrecorded account carries the old mark")

// randomPassword is a mailbox's password: 192 random bits, kept only
// sealed in the native mailbox's row; the person signs in to mail
// programs with Hearth's app passwords (mail integration step 3), never
// with it.
func randomPassword() string {
	b := make([]byte, 24)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// fold turns a name into the letters an address may hold: accents gone,
// lower case, a to z and digits only.
func fold(s string) string {
	t := transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
	out, _, _ := transform.String(t, strings.ToLower(s))
	var b strings.Builder
	for _, r := range out {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// LocalPart is the address's part before the @ for a person, by the
// pattern: from their name's first and last words, or their username. A
// name that gives nothing (no letters a to z) falls back to the username.
func LocalPart(pattern, name, username string) string {
	words := strings.Fields(name)
	first, last := "", ""
	if len(words) > 0 {
		first = fold(words[0])
	}
	if len(words) > 1 {
		last = fold(words[len(words)-1])
	}
	var out string
	switch pattern {
	case PatternFirstLast:
		out = strings.Trim(first+"."+last, ".")
	case PatternJoined:
		out = first + last
	case PatternInitial:
		if first != "" {
			out = first[:1] + last
		}
		if last == "" {
			out = first
		}
	case PatternFirst:
		out = first
	}
	if out == "" {
		out = strings.ReplaceAll(fold(strings.ReplaceAll(username, ".", "dot0")), "dot0", ".")
		out = strings.Trim(out, ".")
	}
	if out == "" {
		out = "member"
	}
	if len(out) > 48 {
		out = strings.TrimRight(out[:48], ".")
	}
	return out
}

// Retain keeps a member's mailboxes when their account is being deleted
// (users.OnDelete): every mailbox they own at that moment is locked by
// the hourly round and deleted after the retention period. A mailbox an
// admin moved to another person first is that person's and is not
// touched: it stays open, with its mail and its passwords. The mail
// server is not asked here, so a deletion never waits on it or fails for
// it.
func (s *Service) Retain(ctx context.Context, userID int64) error {
	row, ok, err := s.settings(ctx)
	if err != nil {
		return err
	}
	days := 30
	if ok {
		days = int(row.RetentionDays)
	}
	n, err := store.New(s.d.Pool).RetainProvisioned(ctx, store.RetainProvisionedParams{UserID: &userID,
		DeleteAt: ptr(time.Now().Add(time.Duration(days) * 24 * time.Hour))})
	if err == nil && n > 0 && s.d.Jobs != nil {
		// The round now, rather than within the hour: the person who left
		// loses their mailbox's sign-in at once.
		_, _ = s.d.Jobs.RunNow(ctx, kindRetained, jobs.RecurringKey)
	}
	return err
}

func ptr[T any](v T) *T { return &v }

// Retained is the hourly round of kept mailboxes: each one not yet
// locked gets a password nobody knows (its other credentials go with
// it), and each one past its time is deleted with its mail.
func (s *Service) Retained(ctx context.Context) error {
	if s.d.Client == nil {
		return nil
	}
	q := store.New(s.d.Pool)
	open, err := q.UnlockedRetained(ctx)
	if err != nil {
		return err
	}
	var firstErr error
	for _, m := range open {
		err := s.d.Client.SetPassword(ctx, m.RemoteID, randomPassword())
		var se *SetError
		if errors.As(err, &se) && se.Type == "notFound" {
			err = nil // gone on the server already: nothing left to lock
		}
		if err == nil {
			err = q.SetProvisionedLocked(ctx, m.ID)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	due, err := q.DueProvisioned(ctx)
	if err != nil {
		return err
	}
	for _, m := range due {
		err := s.d.Client.Destroy(ctx, m.RemoteID)
		var se *SetError
		if errors.As(err, &se) && se.Type == "notFound" {
			err = nil // already gone
		}
		if err == nil {
			err = q.DeleteProvisioned(ctx, m.ID)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
