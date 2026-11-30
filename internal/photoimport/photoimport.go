// Package photoimport copies a photo library into one Hearth account's
// Photos: `hearth import immich` now (the reader is
// internal/photoimport/immich), and Google Takeout, Apple's archives and
// plain folders later (docs/photos.md section 9), which are more Sources
// on the same engine.
//
// The shape is the Nextcloud importer's (internal/ncimport), on the same
// shared pieces (internal/importkit):
//
//   - A Source lists the library's assets with what it says of each
//     (dates with their zones, places, descriptions, ratings, favourites,
//     archive, stacks, Live Photo pairs, people) and streams originals.
//     It decides what is never copied and why (the trash, someone else's
//     photos, an external library, the locked folder).
//   - plan.go decides each asset through importkit.Decide and the ledger
//     (kind "asset", keyed by the source's id): a rerun copies nothing
//     twice and downloads nothing it has; an interrupted run is finished
//     by the next; a photo the person deleted is not brought back; one
//     already in the account (by hash) is not copied again, and what the
//     source says of it is applied to the file that is there.
//   - copy.go streams each original into the account's Photos folder
//     through Files' one Write (so quotas, the change feed, the content
//     hash and Photos' own indexing apply as to any upload), at the place
//     internal/photos/place decides, and checks it: the size, Immich's
//     SHA-1, and the SHA-256 Files stored against the bytes read.
//   - details.go keeps what the source says of each file
//     (photo_import_assets), which Photos lays over what the file says;
//     favourites and archive are set once and then left to the person: a
//     change made in Hearth since is kept and reported, a change made at
//     the source is followed.
//   - albums.go and people.go keep albums, people and face boxes as rows
//     that Photos' albums (step 4) and people (step 7) will read; neither
//     exists yet, so nothing is built from them here.
//   - A Report says what happened to each kind, and why anything was
//     skipped or failed; names stay in the report, out of the logs.
//
// It only adds. Nothing in Hearth is deleted or overwritten that the
// import did not make, and the source is never changed (the Immich reader
// cannot send a writing request).
package photoimport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/files"
	"hearth/internal/importkit"
	"hearth/internal/photos"
)

// Asset is one photo or video as a source has it.
type Asset struct {
	// ID is the source's own id: the ledger's key.
	ID   string
	Name string
	// Video: a video (a Live Photo's moving half too).
	Video bool
	Size  int64
	// SHA1 is the source's checksum of the original (Immich keeps SHA-1),
	// nil if it has none: the copy is checked against it, and a photo
	// the account already has is found by it without a download.
	SHA1 []byte
	// HasDate: the source knows when it was taken. Taken is that
	// instant, Local the wall clock where it was taken, Offset the
	// minutes between them when the source knows the zone.
	HasDate bool
	Taken   time.Time
	Local   time.Time
	Offset  *int16
	// FileTime is the time the copy's file gets: the taken instant, or
	// the source's file date when it knows no taken date.
	FileTime time.Time
	// Placed is the local time the copy is placed by (its month folder).
	Placed      time.Time
	Lat, Lon    *float64
	Description string
	Rating      int
	Favourite   bool
	Archived    bool
	// LiveVideo is the source's id of this still's Live Photo video.
	LiveVideo string
	// Stack is the source's stack, StackPrimary its cover.
	Stack        string
	StackPrimary bool
	// People are the ids of the people on it, sorted (nil: not asked).
	People []string
}

// Person is someone named in the source.
type Person struct {
	ID, Name  string
	Birth     *time.Time
	Hidden    bool
	Favourite bool
	Updated   time.Time
}

// Face is one face box, in the pixels of the picture as the source
// measured it (W x H).
type Face struct {
	ID, Person string
	// P is the person as the face names them (a hidden person is on no
	// photo's list, only on its faces).
	P              Person
	X1, Y1, X2, Y2 int
	W, H           int
}

// Album is an album of the account's.
type Album struct {
	ID, Name, Description string
	// Order is "asc" or "desc" (by date).
	Order string
	// Cover is the source's id of its cover asset ("" none).
	Cover            string
	Created, Updated time.Time
	// Tag changes when the album or its members do.
	Tag string
	// SharedWith names who the album is shared with at the source (for
	// the report: sharing in Hearth is set up by hand).
	SharedWith []string
}

// Listing is what a source lists.
type Listing struct {
	// Assets are the account's own photos and videos to consider.
	Assets []Asset
	// Left is what is never copied, one item each, with the reason.
	Left []importkit.Item
	// Counted is the source's own count of the account's photos and
	// videos (-1 unknown), Listed how many of those the listing holds, so
	// a gap is seen.
	Counted, Listed int
	// Notes are facts about the source for the report (the locked folder,
	// partner shares).
	Notes []string
}

// Source is a photo library to copy from. Immich's is
// internal/photoimport/immich.Source; Takeout and the others are more.
type Source interface {
	// ID names the library and account in the ledger
	// ("https://photos.example.org 31fc..."), so two never mix.
	ID() string
	// List lists the assets: every one (since zero), or only those
	// changed since then (an incremental rerun).
	List(ctx context.Context, since time.Time) (Listing, error)
	// Get reads one asset again by id (an interrupted copy's); found is
	// false when the source no longer has it.
	Get(ctx context.Context, id string) (a Asset, found bool, err error)
	// Open streams an asset's original.
	Open(ctx context.Context, a Asset) io.ReadCloser
	// Albums lists the account's albums, and the albums it cannot copy
	// (another account's), with the reason.
	Albums(ctx context.Context) ([]Album, []importkit.Item, error)
	// Members lists an album's assets, in its order.
	Members(ctx context.Context, album Album) ([]string, error)
	// WithPeople lists every asset that has people on it, with them, and
	// the people.
	WithPeople(ctx context.Context) ([]Asset, map[string]Person, error)
	// Faces reads an asset's face boxes.
	Faces(ctx context.Context, asset string) ([]Face, error)
}

// LedgerName names these importers in the shared ledger (import_items).
const LedgerName = "immich"

// Kinds in the ledger.
const (
	kindAsset  = "asset"
	kindAlbum  = "album"
	kindPerson = "person"
	kindCursor = "cursor"
)

// Parallel is how many assets are copied at once (the source's client
// caps its own requests too).
const Parallel = 4

// Deps is what the importer writes into.
type Deps struct {
	Pool   *pgxpool.Pool
	Files  *files.Service
	Photos *photos.Service
	Log    *slog.Logger
	// StorageDir is the local file store's folder, whose free space is
	// checked before anything is copied; "" when the store is not local.
	StorageDir string
}

// Importer copies photo libraries into Hearth accounts.
type Importer struct{ d Deps }

// New makes the Importer.
func New(d Deps) (*Importer, error) {
	if d.Photos == nil {
		return nil, errors.New("Photos is off on this server (PHOTOS=off): there is nothing to import into")
	}
	return &Importer{d: d}, nil
}

// Account is the Hearth account copied into.
type Account struct {
	ID       int64
	Username string
}

func (a Account) files() files.User { return files.User{ID: a.ID, Username: a.Username} }

// home is the storage of the account's own files.
func (a Account) home() string { return fmt.Sprintf("home:%d", a.ID) }

// Options are what one run copies. With nothing chosen, the run only
// lists what could be copied.
type Options struct {
	// Copy copies the photos and videos with what the source says of
	// them (dates, places, descriptions, ratings, favourites, archive,
	// stacks, Live Photo pairs).
	Copy bool
	// Albums keeps the albums (for Photos' albums, step 4).
	Albums bool
	// People keeps the people and their face boxes (for Photos' people,
	// step 7).
	People bool
	// MaxBytes stops the copy before this many bytes (0: no limit).
	MaxBytes int64
	// DryRun says what would be copied and writes nothing.
	DryRun bool
}

// Nothing says whether no kind was chosen.
func (o Options) Nothing() bool { return !o.Copy && !o.Albums && !o.People }

// run is one run's state.
type run struct {
	d    Deps
	src  Source
	acct Account
	opt  Options
	led  *importkit.Ledger
	rep  *Report
	// facts are the source's facts kept so far, by source asset id
	// (details.go), read once.
	facts map[string]factRow
}

// Run copies what opt chooses from src into acct (or, in a dry run, says
// what it would copy), and reports. An error is returned only when the
// run could not go on at all; a failed item is in the report.
func (im *Importer) Run(ctx context.Context, src Source, acct Account, opt Options) (*Report, error) {
	r := &run{d: im.d, src: src, acct: acct, opt: opt, led: importkit.NewLedger(im.d.Pool, LedgerName, acct.ID, src.ID()),
		rep: &Report{Report: importkit.Report{Source: src.ID(), User: acct.Username, Mode: "copy", Start: time.Now()}}}
	switch {
	case opt.Nothing():
		r.rep.Mode = "list"
	case opt.DryRun:
		r.rep.Mode = "dry-run"
	}
	err := r.steps(ctx)
	r.rep.Finish()
	im.d.Log.InfoContext(ctx, "photo import", "mode", r.rep.Mode, "seconds", int(r.rep.Seconds), "failed", r.rep.Failures(),
		"incremental", r.rep.Incremental, "stopped", err != nil)
	return r.rep, err
}

// steps runs the chosen kinds in turn: the assets first (albums and
// people are about files the assets became).
func (r *run) steps(ctx context.Context) error {
	if !r.opt.DryRun && !r.opt.Nothing() {
		// The Photos folder and its source, so what is copied is in the
		// timeline at once.
		if err := r.d.Photos.Open(ctx, r.acct.files()); err != nil {
			return err
		}
	}
	facts, err := r.readFacts(ctx)
	if err != nil {
		return err
	}
	r.facts = facts
	if r.opt.Nothing() || r.opt.Copy {
		if err := r.assets(ctx); err != nil {
			return err
		}
	}
	if r.opt.Albums && !r.opt.Nothing() {
		if err := r.albums(ctx); err != nil {
			return err
		}
	}
	if r.opt.People && !r.opt.Nothing() {
		if err := r.people(ctx); err != nil {
			return err
		}
	}
	return ctx.Err()
}
