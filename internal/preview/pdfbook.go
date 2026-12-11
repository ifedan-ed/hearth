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

// maxOutline bounds the outline lines read: a hostile file can claim a
// tree of millions.
const maxOutline = 5000

// withPDF opens a PDF from src on one of the pool's instances and calls
// fn with it; the slot and the document are given back after.
func (g *Generator) withPDF(ctx context.Context, src Source, fn func(pdfium.Pdfium, *responses.OpenDocument) error) error {
	if err := g.startPDF(); err != nil {
		return fmt.Errorf("preview: pdfium: %w", err)
	}
	select {
	case g.pdfSlots <- struct{}{}:
		defer func() { <-g.pdfSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	inst, err := g.pdfPool.GetInstanceWithContext(ctx)
	if err != nil {
		return fmt.Errorf("preview: pdfium: %w", err)
	}
	defer inst.Close()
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
	err = g.withPDF(ctx, src, func(inst pdfium.Pdfium, doc *responses.OpenDocument) error {
		n, err := inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
		if err != nil {
			return fmt.Errorf("preview: pdf pages: %w", err)
		}
		pages = n.PageCount
		b, err := inst.GetBookmarks(&requests.GetBookmarks{Document: doc.Document})
		if err != nil {
			// A broken outline is no outline: the pages still read.
			return nil
		}
		left := maxOutline
		outline = outlineOf(b.Bookmarks, &left)
		return nil
	})
	return pages, outline, err
}

// outlineOf turns PDFium's bookmarks into outline lines, at most *left
// of them in all.
func outlineOf(bs []responses.GetBookmarksBookmark, left *int) []OutlineEntry {
	var out []OutlineEntry
	for _, b := range bs {
		if *left <= 0 {
			break
		}
		*left--
		e := OutlineEntry{Title: strings.Join(strings.Fields(b.Title), " ")}
		switch {
		case b.DestInfo != nil:
			e.Page = b.DestInfo.PageIndex + 1
		case b.ActionInfo != nil && b.ActionInfo.DestInfo != nil:
			e.Page = b.ActionInfo.DestInfo.PageIndex + 1
		}
		e.Children = outlineOf(b.Children, left)
		out = append(out, e)
	}
	return out
}

// PDFPageText is the text of pages from to to (1-based, inclusive; to
// past the end stops at the last page) and how many pages the PDF has,
// laid out for reading (laidPage: tables as Markdown, columns one after
// the other): the Copilot's read_pages gives the model these. A page
// without a text layer comes back empty.
func (g *Generator) PDFPageText(ctx context.Context, src Source, from, to int) (texts []string, pages int, err error) {
	pages, err = g.eachPage(ctx, src, from, to, laidPage, func(_ int, text string) bool {
		texts = append(texts, text)
		return true
	})
	return texts, pages, err
}

// PDFEachPage reads pages from to to of a PDF in order, opening the file
// once, and hands each page's text, as PDFium gives it (plainPage), to fn
// until fn says to stop (false); it gives how many pages the PDF has. A
// search over a whole book reads it this way, stopping when its time is
// up, and so does the content index.
func (g *Generator) PDFEachPage(ctx context.Context, src Source, from, to int, fn func(page int, text string) bool) (pages int, err error) {
	return g.eachPage(ctx, src, from, to, plainPage, fn)
}

// eachPage is PDFEachPage with each page read by read.
func (g *Generator) eachPage(ctx context.Context, src Source, from, to int, read pageReader, fn func(page int, text string) bool) (pages int, err error) {
	next := max(from, 1)
	err = g.readPDF(ctx, src, func(r *pdfpage.Reader, _ pdfium.Pdfium, _ references.FPDF_DOCUMENT, n int) (bool, error) {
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
func (g *Generator) readPDF(ctx context.Context, src Source, fn func(r *pdfpage.Reader, inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, pages int) (more bool, err error)) error {
	for {
		more := false
		err := g.withPDF(ctx, src, func(inst pdfium.Pdfium, doc *responses.OpenDocument) error {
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
	err = g.withPDF(ctx, src, func(inst pdfium.Pdfium, doc *responses.OpenDocument) error {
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
