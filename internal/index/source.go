package index

import (
	"context"
	"errors"
	"io"
	"time"

	"hearth/internal/files"
)

// A Source is one kind of thing the index holds (files and Notes pages
// now; calendar, contacts, tasks and spaces' pages are step S2c's). It is
// the only part that knows its module: where its documents live, who may
// read them and how to read them. The index core only stores, ranks and
// filters. Adding a kind is one Source and one AddSource line
// (internal/app); nothing in the core changes.
//
// The rules a source keeps:
//   - Load reads as the server, for the indexer only, through the
//     module's own reading path (files: OpenEntry), and never returns what may not be indexed
//     (end-to-end encrypted folders).
//   - Areas and Check are as the person, through the module's own rules:
//     Areas narrows the query before anything is ranked, Check is the
//     last word before anything is shown. Neither is ever answered from
//     what the index stored.
//   - Its change wiring (Register) tells the index what changed, as soon
//     as it can, through Queue and Forget.
type Source interface {
	// Kinds are the document kinds it owns ("file", "note").
	Kinds() []string
	// Register wires the source's changes to the index (its hooks, its
	// own job kinds). Called once, at start-up.
	Register(x *Service)
	// Load is one document as it is now, for indexing. ErrGone: it no
	// longer exists, or may not be indexed (its row is forgotten).
	Load(ctx context.Context, kind, ref string) (Loaded, error)
	// Areas are what the person may read now, as places the index's
	// filter understands.
	Areas(ctx context.Context, v Viewer) ([]Area, error)
	// Within is the area of one of the person's folders (the search's
	// folder filter), checked as the person.
	Within(ctx context.Context, v Viewer, folder string) (Area, error)
	// Check keeps the documents the person may see now, with how they
	// see them (their path, the link that opens it).
	Check(ctx context.Context, v Viewer, docs []Candidate) (map[int64]Shown, error)
	// Backfill queues what the source has not indexed yet (the first
	// pass, or catching up after a restart); fromStart reads everything
	// again (an admin's "read every file again"; unchanged content keeps
	// its text).
	Backfill(ctx context.Context, fromStart bool) error
	// Reconcile finds what the change wiring may have missed: documents
	// whose thing is gone, or changed without a word.
	Reconcile(ctx context.Context) error
}

// OwnRefs is a source whose kinds each number their documents for
// themselves: a space's page 57 and a table's row 57 are two things, and
// the one gone says nothing of the other.
type OwnRefs interface{ OwnRefs() }

// ErrGone is a source's Load answer for a document that no longer
// exists or may not be indexed.
var ErrGone = errors.New("index: the document no longer exists")

// Viewer is the person searching, with their identity in each source's
// module. A source added later (calendar, spaces) adds its field here.
type Viewer struct {
	ID    int64
	Files files.User
}

// Area is a place a person may read, as the filter matches it: a whole
// scope (a storage), the documents under one folder of it (Dir), or one
// document (Ref).
type Area struct {
	Scope string
	Dir   int64
	// Kind and Ref name one document (a single shared file).
	Kind, Ref string
}

// Doc is where a document is and what it is, as its source describes it;
// the index stores it beside the text.
type Doc struct {
	Kind, Ref string
	Scope     string
	Dirs      []int64
	Title     string
	Path      string
	Mime      string
	People    []string
	Date      time.Time
	Size      int64
	Etag      string
}

// Loaded is a document read for indexing.
type Loaded struct {
	Doc Doc
	// Name is the file name (the reader picks its parser by it).
	Name string
	// Hash is the content's SHA-256 when the source knows it without
	// reading (nil: unknown; the index then reads and hashes the bytes).
	Hash []byte
	// Open reads the bytes; called only when the text is not known yet.
	Open func(ctx context.Context) (io.ReadCloser, error)
	// Text, when not nil, is the document's text as its source wrote it
	// (a message, an event, a contact, a row: there is no file to read).
	// The index cuts and stores it like any text it read itself, shared
	// by its hash; Name, Hash, Open and Picture are then not used.
	Text *string
	// First, when set, is called once when the document is first written
	// to the index (not when it is read again): a source's place to count
	// something once per document (the mail source counts whom the
	// person wrote to). It must not block.
	First func()
	// Seek reads the bytes in place, anywhere in the file, for a format
	// the Reader Streams (a PDF, page by page, with no bound on its
	// size); nil: the bytes are read whole through Open, up to MaxRead.
	Seek Seekable
	// Skip, when set, is why the document is not indexed (too large).
	Skip string
	// Picture: an image, whose words only recognition can read.
	Picture bool
	// Fetch: a picture whose hash nothing will work out by itself (an
	// attachment on a mail server): the index fetches and hashes it, but
	// only while recognition is on for its kind; until then it waits.
	Fetch bool
	// With are documents that come with this one (a message's
	// attachments), queued once its row is written.
	With []Ref
}

// Candidate is a document the filter and the ranking chose, before the
// source's check.
type Candidate struct {
	ID        int64
	Kind, Ref string
}

// Shown is a document as the person sees it.
type Shown struct {
	Title string
	// Path is where it is in the person's own tree ("/Projects/a.pdf").
	// (For what is not a file: where it is, then its title, in the same
	// form: "/Inbox/Quarterly figures", "/Personal/Board meeting".)
	Path string
	Link string
	// Cite is the document's reference as its module's own Copilot tools
	// cite it (a message as "account:id", an event as "calendar/uri/"),
	// so one thing is one numbered source whichever tool found it; empty:
	// the index's ref.
	Cite  string
	Owner string
	Date  time.Time
	Size  int64
	Mime  string
	// Shared: shared with the person but not in their own tree (a file
	// share not added to their files): marked "Shared with you".
	Shared bool
}
