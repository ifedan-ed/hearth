// Package ncimport copies one Nextcloud account into one Hearth account:
// calendars and task lists (with subscriptions), address books, notes and
// chosen folders of files. It is the first part of roadmap phase 10.
//
// The shape (docs/decisions.md, "the Nextcloud importer"):
//
//   - A Source reads Nextcloud, one reader per kind (source.go). The one
//     there is reads it through its public protocols as a client with an
//     app password (nextcloud.go), through importkit's client with a
//     policy of reading methods only (client.go): the copy can never
//     change Nextcloud.
//   - For every item, importkit.Decide compares what the source says now,
//     what the ledger says an earlier run copied (importkit's ledger,
//     table import_items) and what Hearth has, and answers create,
//     update, unchanged or skip. A rerun copies only what changed in Nextcloud, nothing twice;
//     it never touches what it did not make, nor a copy changed in Hearth
//     since; an interrupted run is finished by the next.
//   - One copier per kind applies the decisions through Hearth's own
//     services (pim, notes, files), as the account itself, so quotas,
//     versions, virus scanning and live updates apply unchanged. Calendar
//     data goes in as pim.OriginMigration: stored as it came, and no
//     invitation, answer or past reminder goes out.
//   - A Report (importkit's, with Nextcloud's folders) says what happened
//     to each kind, and why anything was skipped or failed.
//
// Copy is the only mode; the move phase 10 describes (and its reader of
// Nextcloud's database and data folder, Deck boards, comments, shares,
// trash) is another Source and more copiers on the same plan and ledger.
package ncimport

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/files"
	"hearth/internal/importkit"
	"hearth/internal/notes"
	"hearth/internal/pim"
)

// Kinds of item, as the ledger and the report name them.
const (
	kindCalendar     = "calendar"
	kindSubscription = "subscription"
	kindEvent        = "event"
	kindAddressBook  = "addressbook"
	kindContact      = "contact"
	kindNotebook     = "notebook"
	kindNote         = "note"
	kindFolder       = "folder"
	kindFile         = "file"
)

// LedgerName names this importer in the shared ledger (import_items).
const LedgerName = "nextcloud"

// Parallel is how many requests the importer sends Nextcloud at once and
// how many files it copies at once: few, because the source is a live
// server in use.
const Parallel = 4

// Deps is what the importer writes into.
type Deps struct {
	Pool  *pgxpool.Pool
	PIM   *pim.Service
	Files *files.Service
	Notes *notes.Service
	Log   *slog.Logger
	// StorageDir is the local file store's folder, whose free space is
	// checked before files are copied; "" when the store is not local.
	StorageDir string
}

// Importer copies Nextcloud accounts into Hearth accounts.
type Importer struct{ d Deps }

// New makes the Importer.
func New(d Deps) *Importer { return &Importer{d: d} }

// Account is the Hearth account copied into.
type Account struct {
	ID          int64
	Username    string
	Email       string
	DisplayName string
}

func (a Account) pim() pim.User {
	return pim.User{ID: a.ID, Username: a.Username, Email: a.Email, DisplayName: a.DisplayName}
}

func (a Account) files() files.User { return files.User{ID: a.ID, Username: a.Username} }

// Options are what one run copies. With nothing chosen, the run only
// lists what could be copied.
type Options struct {
	Calendars bool
	Contacts  bool
	Notes     bool
	// Files are the folders (or files) to copy, by their path in
	// Nextcloud; each lands at the same path in Hearth.
	Files []string
	// MaxBytes stops the files before this many bytes (0: no limit).
	MaxBytes int64
	// DryRun lists what would be copied and writes nothing.
	DryRun bool
}

// Nothing says whether no kind was chosen.
func (o Options) Nothing() bool { return !o.Calendars && !o.Contacts && !o.Notes && len(o.Files) == 0 }

// run is one run's state.
type run struct {
	d    Deps
	src  Source
	acct Account
	opt  Options
	led  *importkit.Ledger
	rep  *Report
}

// Run copies what opt chooses from src into acct (or, in a dry run, says
// what it would copy), and reports. An error is returned only when the
// run could not go on at all; a failed item is in the report.
func (im *Importer) Run(ctx context.Context, src Source, acct Account, opt Options) (*Report, error) {
	r := &run{d: im.d, src: src, acct: acct, opt: opt, led: importkit.NewLedger(im.d.Pool, LedgerName, acct.ID, src.ID()),
		rep: &Report{Report: importkit.Report{Source: src.ID(), User: acct.Username, Mode: "copy", Start: time.Now()}}}
	if opt.DryRun {
		r.rep.Mode = "dry-run"
	}
	if opt.Nothing() {
		r.rep.Mode = "list"
		err := r.list(ctx)
		return r.done(ctx, err)
	}
	steps := []step{
		{opt.Calendars, r.calendars},
		{opt.Contacts, r.contacts},
		{opt.Notes, r.notes},
		{len(opt.Files) > 0, r.files},
	}
	err := r.steps(ctx, steps)
	if err == nil && opt.DryRun {
		err = r.topFolders(ctx)
	}
	return r.done(ctx, err)
}

// done totals the report and logs the run. Counts only: the names of
// what was copied stay in the report, out of the logs.
func (r *run) done(ctx context.Context, err error) (*Report, error) {
	r.rep.Finish()
	r.d.Log.InfoContext(ctx, "nextcloud import", "mode", r.rep.Mode, "seconds", int(r.rep.Seconds),
		"failed", r.rep.Failures(), "stopped", err != nil)
	return r.rep, err
}

// step is one kind's copier, and whether it was chosen.
type step struct {
	on bool
	do func(context.Context) error
}

// steps runs the chosen kinds in turn, stopping at the first that cannot
// go on or when the run is stopped.
func (r *run) steps(ctx context.Context, steps []step) error {
	for _, s := range steps {
		if !s.on {
			continue
		}
		if err := s.do(ctx); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return nil
}

// list fills the report with what could be copied: each calendar and
// address book with how many items it holds, the number of notes, the
// top-level folders with their sizes, and what is never copied.
func (r *run) list(ctx context.Context) error {
	for _, c := range []struct {
		kind string
		rd   CollectionReader
	}{{kindCalendar, r.src.Calendars()}, {kindAddressBook, r.src.AddressBooks()}} {
		colls, left, err := c.rd.Collections(ctx)
		if err != nil {
			return fmt.Errorf("listing %ss: %w", c.kind, err)
		}
		for _, l := range left {
			r.rep.Left = append(r.rep.Left, importkit.Item{Kind: c.kind, Name: l.Name, Reason: l.Reason})
		}
		for _, coll := range colls {
			kind := c.kind
			if coll.Subscription() {
				kind = kindSubscription
			}
			objs, err := c.rd.Objects(ctx, coll)
			if err != nil {
				return fmt.Errorf("listing %s %s: %w", c.kind, coll.Name, err)
			}
			r.rep.Available = append(r.rep.Available, importkit.Listed{Kind: kind, Name: coll.Name, Items: len(objs)})
		}
	}
	// A source without notes or files (the mail server's) lists only its
	// calendars and address books.
	if r.src.Notes() == nil {
		return nil
	}
	ns, err := r.src.Notes().Notes(ctx)
	switch {
	case errors.Is(err, ErrNoNotesApp):
		r.rep.Left = append(r.rep.Left, importkit.Item{Kind: kindNote, Name: "notes", Reason: err.Error()})
	case err != nil:
		return fmt.Errorf("listing notes: %w", err)
	default:
		r.rep.Available = append(r.rep.Available, importkit.Listed{Kind: kindNote, Name: "Notes", Items: len(ns)})
	}
	return r.topFolders(ctx)
}

// topFolders lists the account's top-level folders with their sizes.
// A source without files (the mail server's) has none to list.
func (r *run) topFolders(ctx context.Context) error {
	if r.src.Files() == nil {
		return nil
	}
	es, err := r.src.Files().List(ctx, "/")
	if err != nil {
		return fmt.Errorf("listing the files: %w", err)
	}
	for _, e := range es {
		r.rep.Folders = append(r.rep.Folders, Folder{Path: e.Path, Bytes: e.Size, Left: e.Left})
	}
	sort.Slice(r.rep.Folders, func(i, j int) bool { return r.rep.Folders[i].Path < r.rep.Folders[j].Path })
	return nil
}
