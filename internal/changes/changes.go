// Package changes is the reading half of the sync feed: what Hearth's own
// sync engine asks the server through /api/v1/sync (docs/sync-api.md
// sections 4 to 6). It answers, for one person, which mounts their tree is
// made of, what changed in a mount since a cursor, the whole tree of a
// mount in pages, where one entry is, and waits for changes; it seals the
// cursors it hands out, keeps the restore epochs, and drops old markers.
//
// The writing half is in internal/files (feed.go, cache.go): every change
// of the file cache takes its storage's next number in the same statement
// or transaction, and an entry that leaves a place leaves a marker with
// the folders it left. This package never writes the cache; it reads it in
// one snapshot per page, so a page never shows half of a transaction.
//
// The HTTP layer (internal/httpapi/sync*.go, built after this) turns these
// calls into the contract's requests and answers; the types here carry the
// contract's JSON names so it can send them as they are. Nothing here is
// reachable from outside until that layer exists.
package changes

import (
	"crypto/hkdf"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/storage"
)

// Limits of the feed (docs/sync-api.md section 2, "limits").
const (
	// PageMax is the most changes or entries one page holds (a page of
	// changes may hold a few more, never ending between two changes with
	// the same number).
	PageMax = 1000
	// WaitMax is the longest a wait stays open, in seconds.
	WaitMax = 55
	// pageTTL is how long a listing's page token is good for.
	pageTTL = time.Hour
)

// Refusals (docs/sync-api.md section 14.3). A cursor that is too old, or
// from before a restore, is an *ExpiredError instead.
var (
	ErrCursorInvalid = fault.New(400, "cursor_invalid", "Not a cursor of this mount")
	ErrPageInvalid   = fault.New(400, "page_invalid", "The listing's page is not valid any more; start it again")
	ErrNotFound      = fault.New(404, "not_found", "Not found")
	ErrNotFolder     = fault.Conflict("not_folder", "That is not a folder")
)

// Expiry reasons (docs/sync-api.md 6.8).
const (
	ReasonRetention = "retention" // older than the oldest kept marker; same epoch
	ReasonEpoch     = "epoch"     // the storage's epoch changed: the database was restored
	ReasonAhead     = "ahead"     // the cursor is past the storage's head: the server went back in time
)

// ExpiredError is 410 cursor_expired: the client lists the mount again.
// Reason says what it may conclude from what the new listing lacks
// (docs/sync-api.md 6.8); Epoch is the storage's present epoch. The HTTP
// layer sends both as the error's details.
type ExpiredError struct {
	Reason string
	Epoch  string
}

func (e *ExpiredError) Error() string { return "cursor expired: " + e.Reason }

// Fault is the refusal the HTTP layer answers with (details: Reason and
// Epoch).
func (e *ExpiredError) Fault() *fault.Error {
	return fault.New(410, "cursor_expired", "The cursor has expired; list the mount again")
}

// Deps is what the feed is built from.
type Deps struct {
	Pool  *pgxpool.Pool
	Files *files.Service
	// Store is the primary store, from which the restore guard removes the
	// restore mark it replaced (lineage.go).
	Store storage.Backend
	// Hub wakes waits when files change (internal/events); nil: waits
	// notice changes by looking every second only.
	Hub *events.Hub
	// MasterKey seals cursors and page tokens (a key derived from it).
	MasterKey []byte
	// GoneDays is how long removal markers are kept (SYNC_GONE_DAYS).
	GoneDays int
	// Outside is the restore guard's place apart from the database and
	// the primary store (SYNC_RESTORE_GUARD; outside.go, lineage.go).
	Outside Outside
	Log     *slog.Logger
}

// Feed reads the sync feed.
type Feed struct {
	d   Deps
	key []byte // seals cursors and page tokens

	// markGone: the withdrawn restore mark is no longer in the primary
	// store (lineage.go; checked by one goroutine at a time, under the
	// guard's lock).
	markGone bool
	// alarmed and alarmedOn: new epochs were made for the database's
	// lineage value alarmedOn and its renewal is not finished yet: it
	// alarms no second time (lineage.go). Under the guard's lock.
	alarmed   bool
	alarmedOn string

	// lineageStop, when set (tests only), is asked at each point between
	// the writes of a renewal and ends it there when it answers true: a
	// process killed at that point (G-crash).
	lineageStop func(point string) bool
}

// sealInfo names the key derived from the master key for sealing cursors;
// a different master key makes every cursor invalid (the client resyncs).
const sealInfo = "hearth sync cursor v1"

// New makes the feed.
func New(d Deps) (*Feed, error) {
	if len(d.MasterKey) == 0 {
		return nil, fmt.Errorf("changes: no master key")
	}
	if d.GoneDays <= 0 {
		return nil, fmt.Errorf("changes: SYNC_GONE_DAYS must be at least 1")
	}
	k, err := hkdf.Key(sha256.New, d.MasterKey, nil, sealInfo, 32)
	if err != nil {
		return nil, err
	}
	if d.Outside == nil {
		return nil, fmt.Errorf("changes: no place for the restore guard's outside value (SYNC_RESTORE_GUARD, outside.go)")
	}
	return &Feed{d: d, key: k}, nil
}
