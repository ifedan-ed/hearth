package ncimport

import (
	"context"
	"io"
	"time"
)

// Source is a Nextcloud account to copy from, as per-kind readers. The
// one source today reads Nextcloud through its public protocols as a
// client (davSource); the reader of Nextcloud's database and data folder
// that the roadmap's move needs is another Source with the same readers,
// and a new kind (Deck boards, comments, trash) is one more reader here
// and one more copier, without changing the others. A reader is nil when
// the source cannot give that kind.
type Source interface {
	// ID names the instance and account in the ledger, so two sources
	// never mix their records: "https://cloud.example.org alice".
	ID() string
	Calendars() CollectionReader
	AddressBooks() CollectionReader
	Notes() NoteReader
	Files() FileReader
}

// Collection is a calendar, task list, subscription or address book the
// account owns, with what Hearth keeps of it.
type Collection struct {
	// URI is its address segment in Nextcloud ("personal").
	URI  string
	Name string
	// Color is #rrggbb (Nextcloud's #rrggbbaa is cut to that).
	Color string
	Order int32
	// TimeZone is an IANA zone name, when the calendar names one.
	TimeZone string
	// Components: VEVENT, VTODO, VJOURNAL (calendars only).
	Components []string
	// SourceURL and Refresh (seconds) are a subscription's; empty for
	// everything else.
	SourceURL string
	Refresh   int32
}

// Subscription says whether c is a subscription to a calendar elsewhere.
func (c Collection) Subscription() bool { return c.SourceURL != "" }

// Left is something the source has that is not copied, and why: a
// calendar shared with the account, the generated birthdays calendar, an
// end-to-end encrypted folder.
type Left struct {
	Name   string
	Reason string
}

// ObjectRef is one resource in a collection, as listed: its address in the
// collection, its etag and its size.
type ObjectRef struct {
	Name string
	ETag string
	Size int64
}

// Object is a resource with its text (iCalendar or vCard), byte for byte
// as the source keeps it.
type Object struct {
	ObjectRef
	Data []byte
}

// CollectionReader reads calendars (with subscriptions) or address books.
type CollectionReader interface {
	// Collections lists the account's own collections, and what is left
	// out with the reason.
	Collections(ctx context.Context) ([]Collection, []Left, error)
	// Objects lists a collection's resources (subscriptions have none to
	// copy: Hearth fetches them itself).
	Objects(ctx context.Context, c Collection) ([]ObjectRef, error)
	// Fetch reads the named resources (missing ones are left out).
	Fetch(ctx context.Context, c Collection, names []string) ([]Object, error)
}

// Note is one Nextcloud note.
type Note struct {
	ID       int64
	ETag     string
	Title    string
	Category string
	Content  string
	Favorite bool
	Modified time.Time
	// ReadOnly: a note the account may not change (one shared with it).
	ReadOnly bool
}

// NoteReader reads the account's notes and the files they show.
type NoteReader interface {
	Notes(ctx context.Context) ([]Note, error)
	// Attachment reads a file a note points at, by its address relative
	// to the note (".attachments.12/photo.png").
	Attachment(ctx context.Context, n Note, rel string) ([]byte, error)
}

// Entry is a file or folder.
type Entry struct {
	// Path from the account's root: "/Photos/2024/a.jpg".
	Path  string
	IsDir bool
	// Size: a file's bytes, or everything a folder holds.
	Size  int64
	ETag  string
	MTime time.Time
	// FileID is the source's own id (versions are found by it).
	FileID   string
	Favorite bool
	// Tags are the collaborative (system) tags on it.
	Tags []string
	// Checksums the source knows ("SHA1:ab12..", "MD5:.."), if any.
	Checksums []string
	// Left, when set, says why it is not copied: end-to-end encrypted,
	// shared with the account, a team folder, external storage.
	Left string
}

// Version is an earlier content of a file.
type Version struct {
	ID    string
	Size  int64
	MTime time.Time
}

// FileReader reads files and folders.
type FileReader interface {
	// List reads a folder's children (ErrNotFound when it is not there).
	List(ctx context.Context, dir string) ([]Entry, error)
	// Open streams a file's content; the read fails if the file changes
	// on the source meanwhile.
	Open(ctx context.Context, e Entry) (io.ReadCloser, error)
	// Versions lists a file's earlier contents, oldest first.
	Versions(ctx context.Context, e Entry) ([]Version, error)
	// OpenVersion streams one of them.
	OpenVersion(ctx context.Context, e Entry, v Version) (io.ReadCloser, error)
}
