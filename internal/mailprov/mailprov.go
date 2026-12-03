// Package mailprov makes each new member's Hearth Mail mailbox
// (docs/plans/organisations.md, "Order after O3", step 2;
// docs/mail-integration.md, "Mailboxes from Hearth"): when an
// invitation is accepted or someone signs in through the organisation's
// provider for the first time, Hearth makes their account on Hearth Mail
// through its management API (x:Account/set, with externalId
// "hearth:<user id>"), on the domain, address pattern and quota an admin
// set, and connects it as their native mailbox, as `hearth mail native
// set` does. When the account is deleted, the mailbox is locked and kept
// for the admin's retention period, then deleted.
//
// The work runs as jobs (mail.provision, mail.retained): a slow or absent
// mail server never holds up a sign-in or a deletion, and a run that
// failed halfway is safe to repeat (the account is found again by its
// externalId). Off until an admin saves the settings with Hearth Mail's
// address and key set (MAIL_PROVISION_URL, MAIL_PROVISION_TOKEN_FILE).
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
	Enabled bool   `json:"enabled"`
	Domain  string `json:"domain" maxLength:"253"`
	Pattern string `json:"pattern" enum:"first.last,firstlast,flast,first,username"`
	// QuotaMB: each mailbox's disk quota in MB; 0: the server's own.
	QuotaMB int `json:"quotaMb" minimum:"0" maximum:"10485760"`
	// RetentionDays: how long a deleted member's mail is kept (locked)
	// before it is deleted; 0: deleted with the account.
	RetentionDays int `json:"retentionDays" minimum:"0" maximum:"3650"`
	// MailInProfile: the phone profile offers the person's Hearth Mail
	// mailboxes as Exchange ActiveSync accounts (profilemail.go).
	MailInProfile bool      `json:"mailInProfile,omitempty" required:"false"`
	UpdatedAt     time.Time `json:"updatedAt,omitzero" readOnly:"true"`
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
	Log *slog.Logger
	// Person reads a Hearth account as the mail app sees it.
	Person func(ctx context.Context, userID int64) (mailapp.User, error)
}

// Service makes and retires mailboxes.
type Service struct{ d Deps }

// New makes the Service.
func New(d Deps) *Service { return &Service{d: d} }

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
	s.registerHoldJobs(r)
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
		return ProvisioningSettings{Pattern: PatternFirstLast, RetentionDays: 30}, st, nil
	}
	return ProvisioningSettings{Enabled: row.Enabled, Domain: row.Domain, Pattern: row.Pattern, QuotaMB: int(row.QuotaMb),
		RetentionDays: int(row.RetentionDays), MailInProfile: row.MailInProfile, UpdatedAt: row.UpdatedAt}, st, nil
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
		if _, err := q.SaveMailProvisioning(ctx, store.SaveMailProvisioningParams{Enabled: in.Enabled, Domain: in.Domain, Pattern: in.Pattern,
			QuotaMb: int32(in.QuotaMB), RetentionDays: int32(in.RetentionDays)}); err != nil {
			if db.IsCheckViolation(err) {
				return fault.Invalid("domain", "Not a domain name")
			}
			return err
		}
		if err := q.SetMailInProfile(ctx, in.MailInProfile); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.MailProvisioningChanged, audit.Target{Type: "mail", Name: in.Domain},
			map[string]any{"enabled": in.Enabled, "pattern": in.Pattern, "quotaMb": in.QuotaMB, "retentionDays": in.RetentionDays,
				"mailInProfile": in.MailInProfile})
	})
	if err != nil {
		return ProvisioningSettings{}, err
	}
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

// externalID ties a mailbox to its Hearth account.
func externalID(userID int64) string { return "hearth:" + strconv.FormatInt(userID, 10) }

// Provision makes a member's mailbox and connects it as their native
// mailbox. Safe to run again: a mailbox already made for them is found by
// its externalId (and its password renewed, since Hearth keeps it only
// sealed in the mailbox's row); someone who already has a native mailbox
// is left as they are.
func (s *Service) Provision(ctx context.Context, userID int64) error {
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
	address := ""
	if prev, err := q.ProvisionedOf(ctx, &userID); err == nil {
		// Made in an earlier run that failed before it connected.
		address = prev.Address
		if err := s.d.Client.SetPassword(ctx, prev.RemoteID, pw); err != nil {
			return err
		}
	} else if !db.NotFound(err) {
		return err
	} else {
		if address, err = s.create(ctx, q, row, domainID, u, pw); err != nil {
			return err
		}
	}
	if _, err := s.d.Mail.SetNative(ctx, u, s.d.URL, address, pw); err != nil {
		return fmt.Errorf("mailprov: the new mailbox did not connect: %w", err)
	}
	return nil
}

// create makes the account on Hearth Mail under the first free address
// the pattern gives (ada.lovelace, ada.lovelace2, ...) and records it.
func (s *Service) create(ctx context.Context, q *store.Queries, row store.MailProvisioning, domainID string, u mailapp.User, pw string) (string, error) {
	ext := externalID(u.ID)
	id, err := s.d.Client.ByExternalID(ctx, ext)
	if err != nil {
		return "", err
	}
	base := LocalPart(row.Pattern, u.Name, u.Username)
	var name string
	if id != "" {
		// Made by a run that failed before it was recorded: kept as it
		// is (its name read back), with a new password.
		if name, err = s.d.Client.Name(ctx, id); err != nil {
			return "", err
		}
		if err := s.d.Client.SetPassword(ctx, id, pw); err != nil {
			return "", err
		}
	} else {
		for i := 1; ; i++ {
			name = base
			if i > 1 {
				name = base + strconv.Itoa(i)
			}
			id, err = s.d.Client.Create(ctx, Account{Name: name, DomainID: domainID, Password: pw, QuotaBytes: int64(row.QuotaMb) << 20,
				ExternalID: ext, Description: u.Name})
			var se *SetError
			if errors.As(err, &se) && i < 20 {
				continue // the address is taken: the next one
			}
			if err != nil {
				return "", err
			}
			break
		}
	}
	address := name + "@" + row.Domain
	if _, err := q.AddProvisioned(ctx, store.AddProvisionedParams{UserID: &u.ID, Address: address, RemoteID: id}); err != nil {
		return "", err
	}
	return address, nil
}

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
		out = out[:48]
	}
	return out
}

// Retain keeps a member's mailbox when their account is being deleted
// (users.OnDelete): locked by the hourly round and deleted after the
// retention period. The mail server is not asked here, so a deletion
// never waits on it or fails for it.
func (s *Service) Retain(ctx context.Context, userID int64) error {
	row, ok, err := s.settings(ctx)
	if err != nil {
		return err
	}
	days := 30
	if ok {
		days = int(row.RetentionDays)
	}
	_, err = store.New(s.d.Pool).RetainProvisioned(ctx, store.RetainProvisionedParams{UserID: &userID,
		DeleteAt: ptr(time.Now().Add(time.Duration(days) * 24 * time.Hour))})
	if db.NotFound(err) {
		return nil
	}
	if err == nil && s.d.Jobs != nil {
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
		if errors.As(err, &se) {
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
		if errors.As(err, &se) {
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
