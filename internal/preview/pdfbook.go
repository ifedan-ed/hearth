package preview

import (
	"context"
	"fmt"
	"strings"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/responses"

	"hearth/internal/pdfpage"
)

// Reading a long PDF a part at a time, for the Copilot's book tools
// (internal/copilot/tools/books): its outline, and the text of a range of
// pages. Both stream the file through PDFium's reader (FileReader), so a
// 2,000-page book is never held in memory whole, and both share the
// thumbnails' pool and slots, so a book being read never starves the
// previews of more than one slot.

// OutlineEntry is one line of a PDF's outline (its bookmarks): a title
// and the page it opens (1-based; 0 when it points nowhere in the file),
// with the lines under it.
type OutlineEntry struct {
	Title    string
	Page     int
	Children []OutlineEntry
}

// maxOutline bounds the outline lines read, and maxOutlineDepth how deep
// they go: a hostile file can claim a tree of millions, one under the
// other, or one that leads back into itself. So the outline is walked here,
// line by line; PDFium's wrapper (GetBookmarks) reads it whole first,
// calling itself for each level, and a stack used up ends the process.
const (
	maxOutline      = 5000
	maxOutlineDepth = 50
)

// withPDF opens a PDF from src on one of e's instances and calls fn with
// it; the slot and the document are given back after. When ctx ends first,
// an engine that stops kills the instance in the middle of what it does: a
// page can take hours to draw, and would keep its slot for as long.
func (g *Generator) withPDF(ctx context.Context, e *pdfEngine, src Source, fn func(pdfium.Pdfium, *responses.OpenDocument) error) (err error) {
	if err := e.start(g.cfg.PDFWorkers); err != nil {
		return fmt.Errorf("preview: pdfium: %w", err)
	}
	select {
	case g.pdfSlots <- struct{}{}:
		defer func() { <-g.pdfSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	inst, err := e.pool.GetInstanceWithContext(ctx)
	if err != nil {
		return fmt.Errorf("preview: pdfium: %w", err)
	}
	defer inst.Close()
	if e.stops {
		killed := make(chan struct{})
		stop := context.AfterFunc(ctx, func() {
			defer close(killed)
			_ = inst.Kill()
		})
		defer func() {
			if !stop() {
				<-killed
				// What came of it is half a reading, whatever fn made of it.
				err = ctx.Err()
			}
		}()
	}
	r, err := src.Open(ctx)
	if err != nil {
		return err
	}
	defer r.Close()
	doc, err := inst.OpenDocument(&requests.OpenDocument{FileReader: r, FileReaderSize: src.Size()})
	if err != nil {
		return ErrUnsupported
	}
	defer inst.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
	return fn(inst, doc)
}

// PDFOutline is a PDF's page count and its outline (nil when it has
// none).
func (g *Generator) PDFOutline(ctx context.Context, src Source) (pages int, outline []OutlineEntry, err error) {
	err = g.withPDF(ctx, &g.pdf, src, func(inst pdfium.Pdfium, doc *responses.OpenDocument) error {
		n, err := inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
		if err != nil {
			return fmt.Errorf("preview: pdf pages: %w", err)
		}
		pages = n.PageCount
		left := maxOutline
		if outline, err = outlineUnder(inst, doc.Document, nil, 1, &left); err != nil {
			// A broken outline is no outline: the pages still read.
			outline = nil
		}
		return nil
	})
	return pages, outline, err
}

// outlineUnder reads the outline lines under parent (nil: the top ones),
// which are at this depth, and what is under each, using up left. A very
// long title counts as many lines: one title may stand in thousands.
func outlineUnder(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, parent *references.FPDF_BOOKMARK, depth int, left *int) ([]OutlineEntry, error) {
	if depth > maxOutlineDepth || *left <= 0 {
		return nil, nil
	}
	first, err := inst.FPDFBookmark_GetFirstChild(&requests.FPDFBookmark_GetFirstChild{Document: doc, Bookmark: parent})
	if err != nil {
		return nil, err
	}
	var out []OutlineEntry
	for b := first.Bookmark; b != nil && *left > 0; {
		title, err := inst.FPDFBookmark_GetTitle(&requests.FPDFBookmark_GetTitle{Bookmark: *b})
		if err != nil {
			return nil, err
		}
		*left -= 1 + len(title.Title)/1000
		e := OutlineEntry{Title: strings.Join(strings.Fields(title.Title), " ")}
		// The line's own place, or its action's.
		dest, err := inst.FPDFBookmark_GetDest(&requests.FPDFBookmark_GetDest{Document: doc, Bookmark: *b})
		if err != nil {
			return nil, err
		}
		if dest.Dest != nil {
			page, err := inst.FPDFDest_GetDestPageIndex(&requests.FPDFDest_GetDestPageIndex{Document: doc, Dest: *dest.Dest})
			if err != nil {
				return nil, err
			}
			e.Page = page.Index + 1
		}
		if e.Children, err = outlineUnder(inst, doc, b, depth+1, left); err != nil {
			return nil, err
		}
		out = append(out, e)
		next, err := inst.FPDFBookmark_GetNextSibling(&requests.FPDFBookmark_GetNextSibling{Document: doc, Bookmark: *b})
		if err != nil {
			return nil, err
		}
		b = next.Bookmark
	}
	return out, nil
}

// PDFPageText is the text of pages from to to (1-based, inclusive; to
// past the end stops at the last page) and how many pages the PDF has,
// laid out for reading (laidPage: tables as Markdown, columns one after
// the other): the Copilot's read_pages gives the model these. A page
// without a text layer comes back empty.
func (g *Generator) PDFPageText(ctx context.Context, src Source, from, to int) (texts []string, pages int, err error) {
	pages, err = g.eachPage(ctx, &g.pdfFast, src, from, to, laidPage, func(_ int, text string) bool {
		texts = append(texts, text)
		return true
	})
	return texts, pages, err
}

// PDFEachPage reads pages from to to of a PDF in order, opening the file
// once, and hands each page's text, as PDFium gives it (plainPage), to fn
// until fn says to stop (false); it gives how many pages the PDF has. A
// search over a whole book reads it this way, stopping when its time is
// up. (The content index: Paged.)
func (g *Generator) PDFEachPage(ctx context.Context, src Source, from, to int, fn func(page int, text string) bool) (pages int, err error) {
	return g.eachPage(ctx, &g.pdfFast, src, from, to, plainPage, fn)
}

// eachPage is PDFEachPage with each page read by read.
func (g *Generator) eachPage(ctx context.Context, e *pdfEngine, src Source, from, to int, read pageReader, fn func(page int, text string) bool) (pages int, err error) {
	next := max(from, 1)
	err = g.readPDF(ctx, e, src, func(r *pdfpage.Reader, _ pdfium.Pdfium, _ references.FPDF_DOCUMENT, n int) (bool, error) {
		pages = n
		for ; next <= min(to, pages); next++ {
			if r.Spent() {
				return true, nil
			}
			if err := ctx.Err(); err != nil {
				return false, err
			}
			t, err := read(r, next-1)
			if err != nil {
				return false, fmt.Errorf("preview: pdf text: %w", err)
			}
			if !fn(next, t) {
				return false, nil
			}
		}
		return false, nil
	})
	return pages, err
}

// readPDF opens a PDF and calls fn with a reader of its pages
// (internal/pdfpage), the instance, the document and its page count. fn
// says whether there is more to do: it stops early when the reader's
// handles are spent (pdfpage.Reader.Spent: pages that draw far more
// than they show cost the instance memory it only gives back when it is
// handed in), and the file is opened again on a fresh instance for fn to
// carry on where it keeps its place. The slot is free between openings.
func (g *Generator) readPDF(ctx context.Context, e *pdfEngine, src Source, fn func(r *pdfpage.Reader, inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, pages int) (more bool, err error)) error {
	for {
		more := false
		err := g.withPDF(ctx, e, src, func(inst pdfium.Pdfium, doc *responses.OpenDocument) error {
			n, err := inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
			if err != nil {
				return fmt.Errorf("preview: pdf pages: %w", err)
			}
			more, err = fn(pdfpage.On(inst, doc.Document), inst, doc.Document, n.PageCount)
			return err
		})
		if err != nil || !more {
			return err
		}
	}
}

// PDFPageAlone is page n (1-based) of a PDF as a PDF of its own, and how
// many pages the PDF has. PDFium copies the page with what it draws (its
// pictures, fonts and contents), nothing else of the file, so text
// recognition can hand one page of a 300 MB scan to the engine as a file
// of a few megabytes (internal/index ocr.go).
func (g *Generator) PDFPageAlone(ctx context.Context, src Source, n int) (data []byte, pages int, err error) {
	err = g.withPDF(ctx, &g.pdf, src, func(inst pdfium.Pdfium, doc *responses.OpenDocument) error {
		c, err := inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
		if err != nil {
			return fmt.Errorf("preview: pdf pages: %w", err)
		}
		pages = c.PageCount
		if n < 1 || n > pages {
			return fmt.Errorf("preview: no page %d of %d", n, pages)
		}
		out, err := inst.FPDF_CreateNewDocument(&requests.FPDF_CreateNewDocument{})
		if err != nil {
			return fmt.Errorf("preview: pdf page alone: %w", err)
		}
		defer inst.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: out.Document})
		if _, err := inst.FPDF_ImportPagesByIndex(&requests.FPDF_ImportPagesByIndex{Source: doc.Document, Destination: out.Document,
			PageIndices: []int{n - 1}, Index: 0}); err != nil {
			return fmt.Errorf("preview: pdf page alone: %w", err)
		}
		saved, err := inst.FPDF_SaveAsCopy(&requests.FPDF_SaveAsCopy{Document: out.Document})
		if err != nil {
			return fmt.Errorf("preview: pdf page alone: %w", err)
		}
		if saved.FileBytes == nil {
			return fmt.Errorf("preview: pdf page alone: nothing saved")
		}
		data = *saved.FileBytes
		return nil
	})
	return data, pages, err
}
