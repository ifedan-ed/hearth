// Package files is Hearth's file system as people see it: one tree per
// person, made of their own files, the team folders they belong to, what
// others share with them and the external storage mounted for them.
//
// The files themselves live in storage backends (internal/storage); this
// package keeps what a file tree cannot hold (stable ids, etags that change
// when anything below changes, sizes per folder) in Postgres (fs_entries),
// and hangs versions, trash, favourites, tags, comments and activity on it.
// The backend is always the truth: listing a folder reconciles the cache
// with what is really there, so files changed outside Hearth are picked up.
//
// Every operation goes through here, whoever asks (the web app, WebDAV, the
// sync apps' endpoints, shares): permissions, quotas, locks,
// versions, the virus scan, the activity feed and live events are applied
// in one place, never per caller.
package files

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"mime"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/unicode/norm"

	"hearth/internal/atrest"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/files/section"
	"hearth/internal/storage"
)

// Perm is what one may do with a file or folder; the bits are the ones
// the sync apps read, so they pass to them unchanged.
type Perm int

const (
	PermRead   Perm = 1
	PermUpdate Perm = 2
	PermCreate Perm = 4
	PermDelete Perm = 8
	PermShare  Perm = 16
	PermAll         = PermRead | PermUpdate | PermCreate | PermDelete | PermShare
)

// Has reports whether p includes every bit of q.
func (p Perm) Has(q Perm) bool { return p&q == q }

// Mount kinds: where a folder at the top of someone's tree comes from.
const (
	MountHome     = "home"
	MountShare    = "share"
	MountExternal = "external"
	// MountRemote: a share from another server (Open Cloud Mesh), read over
	// WebDAV.
	MountRemote = "remote"
)

// Node is a file or folder as one person sees it.
type Node struct {
	ID    int64     `json:"id"`
	Path  string    `json:"path"` // in the person's tree: "/Docs/a.pdf"; "/" is the root
	Name  string    `json:"name"`
	IsDir bool      `json:"isDir"`
	Size  int64     `json:"size"`
	MTime time.Time `json:"mtime"`
	ETag  string    `json:"etag"`
	Mime  string    `json:"mime"`
	Perm  Perm      `json:"permissions"`
	// Mount is set on the top folder (or file) of a mount: share, team or
	// external; empty for everything else.
	Mount string `json:"mount,omitempty"`
	// Owner names whose a shared item is.
	Owner string `json:"owner,omitempty"`
	// Within a share, team folder or external storage (not one's own).
	Foreign bool `json:"foreign,omitempty"`
	// MountKind is the kind of mount the item is in (share, team,
	// external), on every item inside it; empty in one's own files.
	MountKind string `json:"mountKind,omitempty"`
	// Crypt is the folder's encryption (encryption.go): on a listed
	// folder, and on children that are themselves encrypted folders.
	Crypt *Crypt `json:"crypt,omitempty"`
	// Virus: the virus scan found something in the file (findings.go); it
	// stays readable, the mark warns.
	Virus *VirusMark `json:"virus,omitempty"`
	// NotInMyFiles: shared with the person and not added to their files
	// (under PendingRoot): found by search, Recent and the rest, shown as
	// "Shared with you".
	NotInMyFiles bool `json:"notInMyFiles,omitempty"`
}

// User is who is asking.
type User struct {
	ID       int64
	Username string
	Guest    bool
	// scope, when set, is the whole of what this user sees: one share's
	// item, at "/" (a public link's visitor, a federated server reading a
	// share). Made only by ScopedUser.
	scope *mount
	// hide, when set, keeps a part of what the user can reach from them
	// (Hiding, hiding.go).
	hide *hiding
}

// Scoped says whether the user is a link's visitor or another server
// (ScopedUser): acting as the owner, but not the owner reading.
func (u User) Scoped() bool { return u.scope != nil }

// Refusals.
var (
	ErrNotFound  = fault.New(404, "not_found", "Not found")
	ErrExists    = fault.Conflict("exists", "Something with this name is already there")
	ErrForbidden = fault.New(403, "no_permission", "You may not do that here")
	ErrQuota     = fault.New(507, "quota", "Not enough storage space")
	ErrLocked    = fault.New(423, "locked", "The file is locked: it is open in Office or in another program. Try again when it is closed.")
	ErrInvalid   = fault.Invalid("invalid_path", "Not a valid name or path")
	ErrIsDir     = fault.Conflict("is_folder", "That is a folder")
	ErrNotDir    = fault.Conflict("not_folder", "That is not a folder")
	ErrInfected  = fault.New(422, "infected", "The file was refused: it contains a virus")
	// ErrScanUnavailable: the virus scanner gave no verdict within the
	// wait (Options.ScanRetry), so the file was refused, not kept
	// unscanned. 503 tells sync clients to try again later.
	ErrScanUnavailable = fault.New(503, "scan_unavailable", "Virus scan unavailable: try again in a minute")
	ErrPrecondition    = fault.New(412, "precondition", "The file changed meanwhile")
)

// ErrViewOnly: another server refused a change to what is mounted from it.
// Only that server knows what one may do there.
var ErrViewOnly = fault.New(403, "no_permission", "You may only view this: the server it is on does not let you change it")

// ExternalOpener builds the backend of an external mount from its stored
// row (kind, params, sealed secrets); set by internal/app.
type ExternalOpener func(ctx context.Context, m ExternalMount) (storage.Backend, error)

// RemoteOpener builds the backend of an accepted federated share (a
// WebDAV folder on the other server) from its remote_shares id.
type RemoteOpener func(ctx context.Context, remoteShareID int64) (storage.Backend, error)

// ExternalMount is an external storage row as the opener needs it.
type ExternalMount struct {
	ID       int64
	Kind     string
	Params   map[string]string
	Secret   []byte // sealed; the opener opens it
	ReadOnly bool
}

// Options are the service's settings.
type Options struct {
	// TrashDays: how long deleted items are kept (default 30).
	TrashDays int
	// MaxVersions caps the versions of one file; the expiry rules thin them
	// first (versions.go).
	MaxVersions int
	// ScanRetry is how long an upload waits for a scanner that does not
	// answer (a signature reload, a restart) before it is refused
	// (CLAMAV_RETRY_SECONDS). Zero refuses at once.
	ScanRetry time.Duration
}

// Service is the file system.
type Service struct {
	pool     *pgxpool.Pool
	primary  storage.Backend
	hub      *events.Hub
	log      *slog.Logger
	scanner  Scanner
	external ExternalOpener
	remote   RemoteOpener
	// leaveRemote drops an accepted federated share (Deps.LeaveRemote).
	leaveRemote func(ctx context.Context, u User, remoteShareID int64) error
	locks       *Locks
	opt         Options
	lookBack    bool
	// previewer makes thumbnails (preview.go); nil: none.
	previewer Previewer
	// policy holds the virus scan's settings (scanning.go); check and
	// detected tie the scan to the scheduler and to notifications.
	policy   scanPolicy
	check    func(ctx context.Context, fileID, size int64)
	detected func(ctx context.Context, d Detection)
	// keyring holds the at-rest owner keys (encryption.go); cryptJobs
	// queues conversions, keyJobs looks for what a key still seals
	// elsewhere. All nil when the primary store is not wrapped.
	keyring   *atrest.Keyring
	cryptJobs func(ctx context.Context, j ConvertJob) error
	keyJobs   func(ctx context.Context, j KeyJob) error

	// mounts caches each person's mount table for a moment: it is read on
	// every request and changes rarely (share, team, mount changes call
	// Invalidate).
	mu     sync.Mutex
	mounts map[int64]cachedMounts
	// extBackends keeps opened external backends (connections) per mount,
	// extRows the settings each was opened with.
	extMu       sync.Mutex
	extBackends map[int64]storage.Backend
	extRows     map[int64]extRow
	// looks are the shares of other servers being looked at for the first
	// time, by storage key (firstlook.go).
	lookMu sync.Mutex
	looks  map[string]*look
	// counting bounds background counts of folders found on disk.
	counting chan struct{}
	// reach answers for libraries outside a person's Files (reach.go).
	reach Reach
	// libraryRights answers for the makers of libraries' shares (standing.go).
	libraryRights LibraryRights
	// usage keeps each storage's use by kind at its version (usage.go).
	usage usageCache

	// store is the primary store with what the operations need of it
	// beyond Backend (hold.go); sections makes their holds.
	store    primaryOps
	sections *section.Sections
	// parts puts an upload's chunks together where they are staged
	// (uploads.go); nil when the primary store cannot (S3).
	parts storage.PartStager
	// clock stands in for time.Now in the tests that need a known instant
	// (the restored name's minute); nil outside them (now).
	clock func() time.Time
	// crashAt is the crash tests' hook between two steps of an operation
	// (hold.go); nil outside them.
	crashAt func(point string)
	// failAt makes an operation's recording transaction fail (hold.go
	// recordTx): the tests of "disk and rows agree after a failure" set
	// it; nil otherwise.
	failAt func(point string) error
	// deadlocks counts the deadlocks met and run again (cache.go
	// retryDeadlock): each means two writers still lock in different
	// orders somewhere.
	deadlocks atomic.Int64
	// sessions are the upload sessions' timing and the finishes running
	// in this process (sessions.go).
	sessions *sessions
	// cuts is the cutting job's state: files that arrived whole get
	// their manifests there (blockcut.go).
	cuts *cuts
	// feedHooks hear of the change numbers committed (feed.go).
	feedHooks []func(storageKey string, seq int64)
	// folderRule is a person's encryption policy for the folders they
	// make at the top of their files (folderpolicy.go; O4); nil: none.
	folderRule func(ctx context.Context, userID int64) (string, error)
	// keepers name the folders of a person's own that stay where they
	// are (kept.go; Notes' default folder, the Copilot's folder); set at
	// start-up, read-only after.
	keepers []Keeper
	// reserved is the top folders' names the keepers keep (Reserved).
	reserved []string

	// Hooks of other modules' storages, by key kind (hooks.go); set at
	// start-up, read-only after.
	guards       map[string]Guard
	observers    map[string]Observer
	mountSources []MountSource
	// watchers hear of every change in every storage (index.go).
	watchers []Observer
}

type cachedMounts struct {
	at    time.Time
	list  []*mount
	guest bool // made for a guest, whose own files are read-only
}

// mountTTL bounds how stale a mount table may be on another instance.
const mountTTL = 3 * time.Second

// Deps is what the Service is built from.
type Deps struct {
	Pool     *pgxpool.Pool
	Primary  storage.Backend
	Hub      *events.Hub
	Log      *slog.Logger
	Scanner  Scanner
	External ExternalOpener
	// Remote opens accepted federated shares (internal/shares); nil: none
	// are mounted.
	Remote RemoteOpener
	// LeaveRemote drops one of a person's accepted federated shares (a
	// delete of its top); nil: refused.
	LeaveRemote func(ctx context.Context, u User, remoteShareID int64) error
	Locks       *Locks
	Options     Options
	// Keyring holds the at-rest keys when Primary is wrapped by
	// internal/atrest (encryption.go).
	Keyring *atrest.Keyring
	// LookBack: this is a copy of an earlier night (docs/look-back.md). A
	// listing then shows what the database held that night, and what the
	// store has differently is not recorded.
	LookBack bool
}

// New makes the Service. The primary store must stage, link, replace and
// move (storage/staging.go): local disk and S3 do, also wrapped for
// encryption at rest. Anything else is a fault of the program's wiring
// and stops it at once. So does a store that is not the one the database
// describes (ClaimStore, storemark.go): the program asks that first and
// answers with an error (internal/app); this is the last guard.
func New(d Deps) *Service {
	ops, ok := d.Primary.(primaryOps)
	if !ok || !storage.CanStage(d.Primary) {
		panic("files: the primary store cannot stage, link, replace and move")
	}
	claim, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := ClaimStore(claim, d.Pool, d.Primary); err != nil {
		panic(err.Error())
	}
	// Half the pool at most is ever inside holds: every hold uses one
	// connection, and what an operation reads besides (hold.go) finds the
	// other half. An eighth of the pool of that half is for the holds
	// over another server's storage (section.Set.Remote), which last as
	// long as that server takes: so they can never fill the room the
	// holds of this server's own storage need.
	half := int(d.Pool.Config().MaxConns) / 2
	remoteHolds := max(1, int(d.Pool.Config().MaxConns)/8)
	holds := max(1, half-remoteHolds)
	if d.Options.TrashDays <= 0 {
		d.Options.TrashDays = 30
	}
	if d.Options.MaxVersions <= 0 {
		d.Options.MaxVersions = 50
	}
	parts, _ := d.Primary.(storage.PartStager)
	return &Service{parts: parts, pool: d.Pool, primary: d.Primary, hub: d.Hub, log: d.Log, scanner: d.Scanner, external: d.External, remote: d.Remote, leaveRemote: d.LeaveRemote,
		locks: d.Locks, lookBack: d.LookBack, opt: d.Options, keyring: d.Keyring, mounts: map[int64]cachedMounts{}, extBackends: map[int64]storage.Backend{}, extRows: map[int64]extRow{},
		counting: make(chan struct{}, 2), store: ops, sections: section.New(d.Pool, holds, remoteHolds, d.Log), sessions: newSessions(), cuts: newCuts()}
}

// now is the present instant: time.Now, or the tests' clock.
func (s *Service) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

// Locks is the lock manager (WebDAV LOCK), shared with internal/webdav.
func (s *Service) Locks() *Locks { return s.locks }

// Primary is the primary store, for the packages that keep their own data
// in it (previews, uploads).
func (s *Service) Primary() storage.Backend { return s.primary }

// CleanUserPath turns a path as typed or sent ("/a//b/", "a/b", NFD
// accents) into the canonical form "/a/b" ("/" for the root), or refuses it.
func CleanUserPath(p string) (string, error) {
	p = norm.NFC.String(strings.Trim(p, "/"))
	c, err := storage.CleanPath(p)
	if err != nil {
		return "", ErrInvalid
	}
	for _, part := range strings.Split(c, "/") {
		if len(part) > 250 {
			return "", ErrInvalid
		}
	}
	return "/" + c, nil
}

// ValidName refuses names no client can hold (the names the
// desktop sync app refuses, plus what CleanPath already refuses).
func ValidName(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > 250 || strings.ContainsAny(name, "/\\") {
		return false
	}
	switch strings.ToLower(name) {
	case ".htaccess", ".part", PendingRoot, SpaceRoot:
		return false
	}
	return strings.TrimSpace(name) != ""
}

// newETag is a fresh etag.
func newETag() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// MimeOf is mimeOf for a file that is not in Files (a saved page's).
func MimeOf(name string) string { return mimeOf(name, false) }

// mimeOf is the type by the name's extension (never by sniffing: cheap, and
// what every client expects).
func mimeOf(name string, isDir bool) string {
	if isDir {
		return "httpd/unix-directory"
	}
	ext := strings.ToLower(path.Ext(name))
	if t, ok := extraTypes[ext]; ok {
		return t
	}
	if t := mime.TypeByExtension(ext); t != "" {
		if i := strings.IndexByte(t, ';'); i > 0 {
			t = t[:i]
		}
		return t
	}
	return "application/octet-stream"
}

// TypeOf is the type Files gives a file of this name (by its extension),
// for callers that must know it before the file exists (an importer
// pairing a RAW with its JPEG as Photos will).
func TypeOf(name string) string { return mimeOf(name, false) }

// extraTypes are types the system tables often lack.
var extraTypes = map[string]string{
	".md": "text/markdown", ".heic": "image/heic", ".heif": "image/heif", ".webp": "image/webp",
	".avif": "image/avif", ".tif": "image/tiff", ".tiff": "image/tiff", ".bmp": "image/bmp", ".ico": "image/vnd.microsoft.icon",
	// Camera RAW files: Photos shows their embedded previews.
	".dng": "image/x-adobe-dng", ".cr2": "image/x-canon-cr2", ".cr3": "image/x-canon-cr3", ".nef": "image/x-nikon-nef",
	".arw": "image/x-sony-arw", ".orf": "image/x-olympus-orf", ".rw2": "image/x-panasonic-rw2", ".raf": "image/x-fuji-raf",
	".pef": "image/x-pentax-pef",
	// Videos: the image has no system type table, and Go's own lacks these.
	".mp4": "video/mp4", ".m4v": "video/mp4", ".mov": "video/quicktime", ".3gp": "video/3gpp", ".webm": "video/webm",
	".avi": "video/x-msvideo", ".ogv": "video/ogg", ".mts": "video/mp2t", ".m2ts": "video/mp2t",
	".mkv": "video/x-matroska", ".m4a": "audio/mp4", ".m4b": "audio/mp4", ".flac": "audio/flac", ".opus": "audio/ogg",
	".epub": "application/epub+zip", ".odt": "application/vnd.oasis.opendocument.text",
	".ods": "application/vnd.oasis.opendocument.spreadsheet", ".odp": "application/vnd.oasis.opendocument.presentation",
	".docx":       "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xlsx":       "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".pptx":       "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".excalidraw": "application/vnd.excalidraw+json", ".go": "text/x-go", ".ts": "text/x-typescript",
	".yaml": "text/yaml", ".yml": "text/yaml", ".toml": "text/x-toml", ".log": "text/plain",
	// Typst source is plain text; no system table names it, so it came
	// out as application/octet-stream (internal/extract reads by the
	// extension too, so files stored before this read as text as well).
	".typ": "text/x-typst",
	// Settings files are plain text a person reads and changes, so the
	// viewer shows and edits them (web Viewer.tsx isPlainText); no system
	// table names most of them. A name that is only a dot and a word
	// (.gitignore) is its own extension. Migration 00205 gives files
	// stored before this the same type.
	".ini": "text/plain", ".conf": "text/plain", ".cfg": "text/plain", ".cnf": "text/plain",
	".properties": "text/plain", ".env": "text/plain", ".editorconfig": "text/plain",
	".gitignore": "text/plain", ".gitattributes": "text/plain", ".dockerignore": "text/plain",
}
