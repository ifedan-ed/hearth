package mailprov

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"hearth/internal/auth"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
)

// Mail passwords from before (docs/mail-integration.md, "Mail passwords
// from before"; migration 00199; Hearth Mail's
// POST /api/hearth/account-password).
//
// A mailbox the reconcile links was on the mail server before Hearth, and
// its person signs in to their mail programs with its own password. Once
// the domain is switched to Hearth checking, only Hearth's Mail app
// passwords open it. So, when the mailbox is linked, Hearth asks the
// server for that password's Argon2id hash, once, and keeps it as one
// ordinary Mail app password named "Mail" (auth.ImportMailPassword),
// which opens that mailbox only and goes with it when an admin moves it
// to another person: the programs go on working unchanged. Mailboxes Hearth made itself are never
// asked about: their password is Hearth's own random one.
//
// The work list is the mailboxes' own rows (mail_provisioned
// .password_import, per mailbox since a person may own several): a
// mailbox waits from the link (the reconcile's record) or the admin's
// assignment until a run asks the server. Imported is final:
// running again changes nothing, and a revoked "Mail" password does not
// come back. Anything but an Argon2id hash (another algorithm, plain
// text, no password, a password with a second factor or an expiry) is
// not imported; the person is listed on Administration, Mailboxes, and
// asked about again at the next run (their password may have been
// changed since). The hash is never logged or kept anywhere but the app
// password.

// kindPasswordImport is the job that works through the list: queued by
// each link and by the admin's Import now; one at a time (one key).
const kindPasswordImport = "mail.password-import"

// importKey is the one key of its runs: several links in a row move the
// waiting run, they do not queue one each.
const importKey = "run"

// AccountPassword is what Hearth Mail says of an account's own password.
type AccountPassword struct {
	// Format: "argon2id" (Hash set), "unsupported" (Reason says why) or
	// "none" (the account has no password of its own).
	Format string `json:"format"`
	Hash   string `json:"hash"`
	Reason string `json:"reason"`
	// ExpiresAt: when the password stops working there, if it does.
	ExpiresAt string `json:"expiresAt"`
}

// String never prints the hash, so a %v in a log line or a failed test
// cannot leak it.
func (p AccountPassword) String() string {
	return fmt.Sprintf("{format:%s reason:%s}", p.Format, p.Reason)
}

// ErrRefused: Hearth Mail would not answer for this account (it is not
// one Hearth marked as this person's, a group, an alias, gone).
var ErrRefused = errors.New("mailprov: the mail server refused to read this account's password")

// ErrNoExport: the server has no password export (a Hearth Mail without
// the channel to Hearth, or a build from before it).
var ErrNoExport = errors.New("mailprov: the mail server offers no password export")

// AccountPassword asks Hearth Mail for the password of the account with
// address account and mark externalID (MarkOf), with the provisioning key.
func (c *Client) AccountPassword(ctx context.Context, account, externalID string) (AccountPassword, error) {
	body, err := json.Marshal(map[string]string{"account": account, "externalId": externalID})
	if err != nil {
		return AccountPassword{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/hearth/account-password", bytes.NewReader(body))
	if err != nil {
		return AccountPassword{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	c.requests.Add(1)
	res, err := c.http.Do(req)
	if err != nil {
		return AccountPassword{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return AccountPassword{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	// The body is never put into an error: on success it holds the hash.
	switch {
	case res.StatusCode == http.StatusOK:
	case res.StatusCode == http.StatusForbidden:
		return AccountPassword{}, ErrRefused
	case res.StatusCode == http.StatusNotFound:
		return AccountPassword{}, ErrNoExport
	case res.StatusCode == http.StatusUnauthorized:
		return AccountPassword{}, errors.New("mailprov: the mail server refused the provisioning key for the password export")
	default:
		return AccountPassword{}, fmt.Errorf("%w: password export HTTP %d", ErrUnavailable, res.StatusCode)
	}
	var out AccountPassword
	if err := json.Unmarshal(raw, &out); err != nil {
		return AccountPassword{}, errors.New("mailprov: the password export's answer is not JSON")
	}
	return out, nil
}

// ImportOutcome is what one person's import came to, as the list keeps it.
type ImportOutcome struct {
	Imported bool
	// Why names, when not imported: the server's reason ("format",
	// "second_factor", "allowed_ips", "expired", "several"), "none" (no
	// password of its own), "expiry" (a password that ends, which an app
	// password cannot), "refused" (the server would not answer for it).
	Why string
}

// outcomeOf decides what to do with the server's answer. Only an Argon2id
// hash that Hearth's own checker reads is imported; everything else is a
// reason, never a guess at another format.
func outcomeOf(p AccountPassword) ImportOutcome {
	switch p.Format {
	case "argon2id":
		if p.ExpiresAt != "" {
			// Hearth's app passwords do not end; importing one would keep
			// a password working past the end its admin set.
			return ImportOutcome{Why: "expiry"}
		}
		return ImportOutcome{Imported: true}
	case "none":
		return ImportOutcome{Why: "none"}
	case "unsupported":
		return ImportOutcome{Why: clipWhy(p.Reason)}
	}
	return ImportOutcome{Why: clipWhy(p.Format)}
}

// serverReasons are the reasons Hearth Mail gives for a password it does
// not hand over (its "reason"), kept as they are.
var serverReasons = map[string]bool{"format": true, "second_factor": true, "allowed_ips": true, "expired": true, "several": true}

// clipWhy keeps a reason the server named only when it is one of those:
// anything else is "unsupported", so nothing else the server sends ends
// up on the page.
func clipWhy(s string) string {
	if serverReasons[s] {
		return s
	}
	return "unsupported"
}

// queueImport asks for a run shortly; never fails its caller.
func (s *Service) queueImport(ctx context.Context) {
	if s.d.Jobs == nil || s.d.Client == nil {
		return
	}
	if _, err := s.d.Jobs.Enqueue(ctx, kindPasswordImport, importKey, nil, time.Now()); err != nil {
		s.d.Log.ErrorContext(ctx, "mailprov: password import not queued", "err", err)
	}
}

func (s *Service) registerPasswordImport(r *jobs.Runner) {
	r.Register(jobs.Kind{Name: kindPasswordImport, MaxAttempts: 5, Timeout: 10 * time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		_, err := s.ImportPasswords(ctx)
		return err
	}})
}

var errImportOff = fault.New(409, "mail_password_import_off", "Hearth Mail is not connected")

// ImportNow queues a run at once (the admin's Import now): for people
// linked before this release, and to ask again about those not imported.
func (s *Service) ImportNow(ctx context.Context) error {
	if s.d.Client == nil {
		return errImportOff
	}
	_, err := s.d.Jobs.Enqueue(ctx, kindPasswordImport, importKey, nil, time.Now())
	return err
}

// ImportPasswords works through the list once and says how many were
// imported. The server away stops the run (the job tries again); a server
// without the export stops it for good, with the reason in the log.
func (s *Service) ImportPasswords(ctx context.Context) (int, error) {
	if s.d.Client == nil {
		return 0, nil
	}
	q := store.New(s.d.Pool)
	rows, err := q.MailPasswordImportsToDo(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rows {
		got, err := s.importOne(ctx, q, r)
		if errors.Is(err, ErrNoExport) {
			return n, jobs.Permanent(err)
		}
		if err != nil {
			return n, err
		}
		if got {
			n++
		}
	}
	return n, nil
}

// importOne asks the server about one mailbox and records the outcome.
// The password becomes its owner's Mail app password bound to that
// mailbox.
func (s *Service) importOne(ctx context.Context, q *store.Queries, r store.MailProvisioned) (bool, error) {
	mark, err := s.Mark(ctx, *r.UserID)
	if err != nil {
		return false, err
	}
	pw, err := s.d.Client.AccountPassword(ctx, r.Address, mark)
	var out ImportOutcome
	switch {
	case errors.Is(err, ErrRefused):
		out = ImportOutcome{Why: "refused"}
	case err != nil:
		return false, err
	default:
		out = outcomeOf(pw)
	}
	if out.Imported {
		err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
			done, err := q.SetMailPasswordImport(ctx, store.SetMailPasswordImportParams{ID: r.ID, PasswordImport: "imported", PasswordFormat: "argon2id"})
			if err != nil || done == 0 {
				return err // done meanwhile by another run: nothing more
			}
			// Whose it is now: an admin may have moved the mailbox since
			// the list was read.
			now, err := q.ProvisionedByRemoteID(ctx, r.RemoteID)
			if err != nil {
				return err
			}
			if now.UserID == nil || *now.UserID != *r.UserID {
				return errMovedMeanwhile
			}
			return auth.ImportMailPassword(ctx, q, *r.UserID, r.ID, pw.Hash)
		})
		if errors.Is(err, errMovedMeanwhile) {
			return false, nil // still waiting: asked again for its new owner
		}
		if !errors.Is(err, auth.ErrNotArgon2id) {
			if err == nil {
				s.d.Log.InfoContext(ctx, "mailprov: mail password imported", "user", *r.UserID, "address", r.Address)
			}
			return err == nil, err
		}
		// Said to be Argon2id but not one Hearth's checker reads.
		out = ImportOutcome{Why: "format"}
	}
	s.d.Log.WarnContext(ctx, "mailprov: mail password not imported", "user", *r.UserID, "address", r.Address, "why", out.Why)
	_, err = q.SetMailPasswordImport(ctx, store.SetMailPasswordImportParams{ID: r.ID, PasswordImport: "unsupported", PasswordFormat: out.Why})
	return false, err
}

// errMovedMeanwhile: the mailbox went to another person between the
// list's reading and the import; nothing is stored for the old one.
var errMovedMeanwhile = errors.New("mailprov: the mailbox moved meanwhile")

// PasswordImports is the import's state for Administration, Mailboxes.
type PasswordImports struct {
	Imported int64 `json:"imported"`
	Waiting  int64 `json:"waiting"`
	// NotImported: people whose password was not imported, and why
	// (ImportOutcome.Why).
	NotImported []NotImported `json:"notImported"`
}

// NotImported is one person whose mail password was not imported.
type NotImported struct {
	Address string `json:"address"`
	Person  string `json:"person"`
	Why     string `json:"why" enum:"format,second_factor,allowed_ips,expired,several,none,expiry,refused,unsupported"`
}

// PasswordImportState reads the list; nil without Hearth Mail.
func (s *Service) PasswordImportState(ctx context.Context) (*PasswordImports, error) {
	if s.d.Client == nil {
		return nil, nil
	}
	q := store.New(s.d.Pool)
	c, err := q.MailPasswordImportCounts(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := q.MailPasswordsNotImported(ctx)
	if err != nil {
		return nil, err
	}
	out := &PasswordImports{Imported: c.Imported, Waiting: c.Waiting, NotImported: make([]NotImported, len(rows))}
	for i, r := range rows {
		out.NotImported[i] = NotImported{Address: r.Address, Person: r.Username, Why: r.Format}
	}
	return out, nil
}
