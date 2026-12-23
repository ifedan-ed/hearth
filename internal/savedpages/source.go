package savedpages

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
)

// Source is a page archive as Hearth reads it. Nothing in it names
// ArchiveBox: an archive that can list and search its pages, hand out a
// page's copies and take a new address can be one.
//
// Its errors: a StatusError for a refusal, ErrUnread for an answer that
// is not the archive's, anything else is an archive that did not answer.
type Source interface {
	// Check asks for the archive's version and tries the key, files
	// included.
	Check(ctx context.Context) (Health, error)
	// Newest lists the pages by when they were saved, the newest first,
	// from a cursor of its own ("" for the start).
	Newest(ctx context.Context, cursor string) (Batch, error)
	// Find lists the pages with words in their title, address or tags, one
	// tag's, or both, from an offset.
	Find(ctx context.Context, words, tag string, offset int) (Batch, error)
	// Inside finds words in the pages' own text too, the best first.
	Inside(ctx context.Context, words string) (Batch, error)
	// Tags are the archive's tags, by name.
	Tags(ctx context.Context) ([]Tag, error)
	// Page is one page with its copies. A StatusError of 404: gone.
	Page(ctx context.Context, id uuid.UUID) (Page, Copies, error)
	// ByAddress is the page saved from an address, if there is one.
	ByAddress(ctx context.Context, address string) (Page, bool, error)
	// Open reads one of a page's files, or the range of it asked for (an
	// HTTP Range header's value; "": all).
	Open(ctx context.Context, id uuid.UUID, path, byteRange string) (*Stream, error)
	// Add asks the archive to save an address, which it does later.
	Add(ctx context.Context, address string) error
	// KeyExpires is when the key ends, as the archive last said.
	KeyExpires() KeyEnd
}

// Opener connects to an archive: its address as people open it, where this
// server reaches it ("": the same), the key, and whether that place may be
// on a private network.
type Opener func(address, server, key string, private bool) (Source, error)

// KeyEnd is what is known of a key's end. Known with a nil At: never.
type KeyEnd struct {
	Known bool
	At    *time.Time
}

// Health is a check's answer.
type Health struct {
	Version string
	Key     KeyEnd
	// Pages is how many pages the archive has.
	Pages int
	// Files: a page's files can be opened too (another way in than the
	// list's, which a proxy in between may not let through).
	Files bool
}

// Page is a page as the archive lists it.
type Page struct {
	ID      uuid.UUID
	URL     string
	Title   string
	Tags    []string
	SavedAt time.Time
	// Pending: not saved yet.
	Pending bool
}

// Batch is a part of a list, with where the next part starts ("" and 0
// at the end) and, for Find, how many there are in all.
type Batch struct {
	Pages  []Page
	Next   string
	Offset int
	Total  int
}

// Tag is a tag and how many pages have it.
type Tag struct {
	Name  string
	Pages int64
}

// File is one file of a page.
type File struct {
	Path string
	Mime string
	Size int64
}

// Text is one way the archive made a page into clean text: its HTML, its
// plain text, or both.
type Text struct {
	HTML, Plain *File
}

// Copies are the ways a page was kept, each nil or empty when it was not.
type Copies struct {
	// Texts are the clean texts, the best first.
	Texts []Text
	// All is every word on the page, menus and comments included.
	All *File
	// Page is the whole page as one file of HTML, PDF and Picture the page
	// as it looked.
	Page, PDF, Picture *File
	// Media are its videos and sounds.
	Media []File
}

// Stream is an open file. The caller closes Body.
type Stream struct {
	Body io.ReadCloser
	// Size is the length of Body, -1 when the archive did not say.
	Size int64
	// Range is the Content-Range of a part ("" for a whole file).
	Range string
}

// StatusError is an archive's answer that is not a success.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("the page archive answered %d", e.Code) }

// ErrUnread is an answer that is not the archive's own form.
var ErrUnread = errors.New("the page archive's answer could not be read")
