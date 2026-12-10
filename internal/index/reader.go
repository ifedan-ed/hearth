package index

import (
	"context"
	"io"

	"hearth/internal/extract"
)

// Reader turns a file's bytes into text: the one step of indexing that
// depends on file formats. It is an interface so the reader can be
// swapped whole (step S2e measures a Rust reader against the Go one,
// internal/extract, and adopts it only if it wins by the plan's margin);
// nothing else in the index knows how a format is read.
type Reader interface {
	// Supported says whether a file of this name and type has text to
	// read.
	Supported(name, mime string) bool
	// Plain says whether the file is plain text, whose beginning can be
	// read alone (a large log is indexed in part; a large PDF cannot be).
	Plain(name, mime string) bool
	// Read is the file's text and, for a paged format, its page count.
	Read(ctx context.Context, name, mime string, data []byte) (Extracted, error)
	// Streams says whether a file of this name and type is read where it
	// lives, a part at a time, with no bound on its size (a PDF, page by
	// page): ReadStream reads it, never Read.
	Streams(name, mime string) bool
	// ReadStream reads a streamed file's pages, every one, handing each
	// page with text to page as it goes (so a book is never held whole),
	// and gives its page count. between runs between its rounds
	// (stream.go); nil is nothing.
	ReadStream(ctx context.Context, name, mime string, src Seekable, between func(context.Context) error, page func(n int, text string) error) (int, error)
	// PageAlone is page n of a streamed paged file as a file of its own,
	// and the page count: one page of a large scan for recognition.
	PageAlone(ctx context.Context, name, mime string, src Seekable, n int) ([]byte, int, error)
}

// Seekable is a file read anywhere, as often as needed, without holding
// it whole: what a streamed read reads (files' PreviewSource).
type Seekable interface {
	Open(ctx context.Context) (io.ReadSeekCloser, error)
	Size() int64
}

// Extracted is what a Reader gives.
type Extracted struct {
	Text string
	// Pages is the page count of a paged format (PDF), 0 otherwise: a
	// PDF with almost no text per page is a scan, left for recognition.
	Pages int
}

// GoReader is the Go reader, internal/extract (Office, OpenDocument,
// PDF through PDFium, HTML, text).
type GoReader struct{ X *extract.Extractor }

// Supported implements Reader.
func (g GoReader) Supported(name, mime string) bool { return g.X.Supported(name, mime) }

// Plain implements Reader.
func (g GoReader) Plain(name, mime string) bool { return g.X.Plain(name, mime) }

// Read implements Reader.
func (g GoReader) Read(ctx context.Context, name, mime string, data []byte) (Extracted, error) {
	d, err := g.X.Read(ctx, name, mime, data)
	return Extracted{Text: d.Text, Pages: d.Pages}, err
}

// Streams implements Reader: PDFs, when the extractor streams them.
func (g GoReader) Streams(name, mime string) bool { return g.X.Streams(name, mime) }

// ReadStream implements Reader: a PDF page by page (extract.ReadPDF),
// every page (up to extract's page bound), each handed on as it is read.
func (g GoReader) ReadStream(ctx context.Context, _, _ string, src Seekable, between func(context.Context) error, page func(int, string) error) (int, error) {
	d, err := g.X.ReadPDF(ctx, src, extract.StreamOptions{Between: between, Page: page})
	return d.Pages, err
}

// PageAlone implements Reader.
func (g GoReader) PageAlone(ctx context.Context, _, _ string, src Seekable, n int) ([]byte, int, error) {
	return g.X.PDFPageAlone(ctx, src, n)
}

// Reading limits.
const (
	// MaxRead is the largest Office document read (the reader holds it
	// whole in memory), and of a PDF whose source cannot be read in
	// place; a larger one is skipped, with the reason. A PDF read in
	// place (Loaded.Seek) has no bound: it is read page by page.
	MaxRead = extract.MaxInput
	// MaxPlain is how much of a plain-text file is read (a log, an
	// export); the rest is left, and the document marked as cut.
	MaxPlain = 8 << 20
	// scanChars: a PDF with fewer characters a page than this has no
	// text layer worth the name, and waits for recognition.
	scanChars = 50
)
