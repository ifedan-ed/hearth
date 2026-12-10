package extract

import (
	"context"
	"io"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Reading a PDF page by page from a file that is never held in memory:
// how the content index reads PDFs of any size (decisions.md,
// 2026-11-28, "PDFs of any size, page by page"). Read above holds the
// whole file, which is right for a question's attachment but put a
// 40 MB bound on what the index could read; here PDFium reads the file
// where it lives, a block at a time, and only the text is kept.

// Source is a file read anywhere, as often as needed: files'
// PreviewSource and preview.Source have the same two methods.
type Source interface {
	Open(ctx context.Context) (io.ReadSeekCloser, error)
	Size() int64
}

// PDFStream reads a PDF from a Source a page at a time
// (preview.Paged, over the thumbnails' PDFium pool and slots).
type PDFStream interface {
	// EachPage hands pages from to to (1-based, inclusive) to fn in
	// order until fn says stop, opening the file once; it gives the
	// page count.
	EachPage(ctx context.Context, src Source, from, to int, fn func(page int, text string) bool) (int, error)
	// PageAlone is page n as a PDF of its own (its resources copied,
	// nothing else of the file) and the file's page count: what text
	// recognition hands the engine for one page of a large scan.
	PageAlone(ctx context.Context, src Source, n int) ([]byte, int, error)
}

// WithStream is the same extractor reading PDFs through s as well:
// Streams says yes for PDFs, and ReadPDF and PDFPageAlone work.
func (x *Extractor) WithStream(s PDFStream) *Extractor { c := *x; c.stream = s; return &c }

// Streams says whether a file of this name and type is read page by page
// from its Source (ReadPDF), with no bound on its size: a PDF, when the
// extractor has a PDFStream.
func (x *Extractor) Streams(name, mime string) bool {
	return x.stream != nil && x.kind(name, mime) == "pdf"
}

// A round is one opening of the file: it reads pages until pdfRound has
// passed or pdfRoundBytes of the file have been read, then gives its
// PDFium slot back and the next round opens the file again where it
// stopped.
//   - Time: a thumbnail or a book tool waiting for a slot gets it
//     between rounds, so a 20,000-page book read in the background holds
//     one for at most a second at a time.
//   - Bytes: PDFium keeps every object it parsed (a page's pictures
//     included) until the document is closed, in WebAssembly memory that
//     never shrinks; a 300 MB book read in one opening took the process
//     to 1.2 GB. Closed every 32 MB, it stays near that much.
//
// Reopening costs PDFium a read of the cross-reference table, a few
// milliseconds.
const (
	pdfRound      = time.Second
	pdfRoundBytes = 32 << 20
)

// StreamOptions shape one ReadPDF.
type StreamOptions struct {
	// MaxChars stops the reading once the text holds this much (the
	// index keeps no more of a document); 0 reads every page.
	MaxChars int
	// Between runs between rounds, after the slot is given back: the
	// index waits there while the server is busy (the backlog's rule).
	// An error ends the reading with it. nil: nothing.
	Between func(ctx context.Context) error
	// Page, when set, is handed each page with text (tidied) as it is
	// read, instead of the text being gathered into Doc.Text: a reader
	// that stores a book as it goes holds one part of it at a time,
	// whatever its length. An error ends the reading with it. MaxChars
	// does not apply.
	Page func(page int, text string) error
}

// ReadPDF is a PDF's text, read page by page from src, and its page
// count; pages past the extractor's MaxPages are not read. The text is
// as Read gives it: each page with words under a "--- Page N ---" line.
func (x *Extractor) ReadPDF(ctx context.Context, src Source, o StreamOptions) (Doc, error) {
	if x.stream == nil {
		return Doc{}, ErrUnsupported
	}
	var b strings.Builder
	var pageErr error
	next, total, full := 1, 0, false
	counted := &countedSource{Source: src}
	for {
		until, upTo := time.Now().Add(pdfRound), int64(-1)
		n, err := x.stream.EachPage(ctx, counted, next, x.maxPages, func(p int, text string) bool {
			if upTo < 0 {
				// The round's bytes count from its first page: opening the
				// file again reads the pages' dictionaries up to it,
				// small objects PDFium keeps anyway.
				upTo = counted.read.Load() + pdfRoundBytes
			}
			next = p + 1
			if t := tidy(text); t != "" && o.Page != nil {
				if pageErr = o.Page(p, t); pageErr != nil {
					return false
				}
			} else if t != "" {
				b.WriteString("--- Page " + strconv.Itoa(p) + " ---\n")
				b.WriteString(t)
				b.WriteString("\n\n")
			}
			if o.MaxChars > 0 && b.Len() >= o.MaxChars {
				full = true
				return false
			}
			return time.Now().Before(until) && counted.read.Load() < upTo
		})
		if err == nil {
			err = pageErr
		}
		if err != nil {
			return Doc{}, err
		}
		total = n
		if full || next > min(total, x.maxPages) {
			break
		}
		// The slot is free here: let whoever waits for it in.
		runtime.Gosched()
		if o.Between != nil {
			if err := o.Between(ctx); err != nil {
				return Doc{}, err
			}
		}
	}
	text := strings.TrimSpace(b.String())
	if total == 1 {
		// One page reads as Read gives it: no page line.
		text = strings.TrimSpace(strings.TrimPrefix(text, "--- Page 1 ---\n"))
	}
	return Doc{Text: text, Pages: min(total, x.maxPages)}, nil
}

// PDFPageAlone is page n of a PDF as a file of its own, and the PDF's
// page count (PDFStream.PageAlone).
func (x *Extractor) PDFPageAlone(ctx context.Context, src Source, n int) ([]byte, int, error) {
	if x.stream == nil {
		return nil, 0, ErrUnsupported
	}
	return x.stream.PageAlone(ctx, src, n)
}

// countedSource is a Source counting the bytes read from it, over every
// opening: what a round's byte bound is measured by.
type countedSource struct {
	Source
	read atomic.Int64
}

func (c *countedSource) Open(ctx context.Context) (io.ReadSeekCloser, error) {
	r, err := c.Source.Open(ctx)
	if err != nil {
		return nil, err
	}
	return countedReader{r, &c.read}, nil
}

type countedReader struct {
	io.ReadSeekCloser
	read *atomic.Int64
}

func (r countedReader) Read(p []byte) (int, error) {
	n, err := r.ReadSeekCloser.Read(p)
	r.read.Add(int64(n))
	return n, err
}
