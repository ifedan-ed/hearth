package preview

import (
	"context"
	"fmt"
	"strings"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
)

// Reading a long PDF a part at a time, for the Copilot's book tools
// (internal/copilot/tools/books): its outline, and the text of a range of
// pages. Both stream the file (pdfworker.go), so a 2,000-page book is never
// held in memory whole, and both share the thumbnails' slots, so a book
// being read never starves the previews of more than one slot. The methods
// of Generator ask; those of pdfEngine do the work, in the PDF process.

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

// PDFOutline is a PDF's page count and its outline (nil when it has
// none).
func (g *Generator) PDFOutline(ctx context.Context, src Source) (pages int, outline []OutlineEntry, err error) {
	a, err := g.pdf.do(ctx, src, pdfWork{Kind: workOutline}, nil)
	return a.Count, a.Outline, err
}

// outline is a document's outline.
func (e *pdfEngine) outline(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT) []OutlineEntry {
	left := maxOutline
	out, err := outlineUnder(inst, doc, nil, 1, &left)
	if err != nil {
		// A broken outline is no outline: the pages still read.
		return nil
	}
	return out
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
// laid out for reading (tables as Markdown, columns one after
// the other): the Copilot's read_pages gives the model these. A page
// without a text layer comes back empty.
func (g *Generator) PDFPageText(ctx context.Context, src Source, from, to int) (texts []string, pages int, err error) {
	pages, err = g.eachPage(ctx, src, from, to, true, func(_ int, text string) bool {
		texts = append(texts, text)
		return true
	})
	return texts, pages, err
}

// PDFEachPage reads pages from to to of a PDF in order, opening the file
// once, and hands each page's text, as PDFium gives it, to fn
// until fn says to stop (false); it gives how many pages the PDF has. A
// search over a whole book reads it this way, stopping when its time is
// up. (The content index: Paged.)
func (g *Generator) PDFEachPage(ctx context.Context, src Source, from, to int, fn func(page int, text string) bool) (pages int, err error) {
	return g.eachPage(ctx, src, from, to, false, fn)
}

// eachPage is PDFEachPage, plain or laid out.
func (g *Generator) eachPage(ctx context.Context, src Source, from, to int, laid bool, fn func(page int, text string) bool) (pages int, err error) {
	a, err := g.pdf.do(ctx, src, pdfWork{Kind: workPages, From: max(from, 1), To: to, Laid: laid}, func(p pdfPage) pageReply {
		return pageReply{Stop: !fn(p.Page, p.Text)}
	})
	return a.Count, err
}

// PDFPageAlone is page n (1-based) of a PDF as a PDF of its own, and how
// many pages the PDF has. PDFium copies the page with what it draws (its
// pictures, fonts and contents), nothing else of the file, so text
// recognition can hand one page of a 300 MB scan to the engine as a file
// of a few megabytes (internal/index ocr.go).
func (g *Generator) PDFPageAlone(ctx context.Context, src Source, n int) (data []byte, pages int, err error) {
	a, err := g.pdf.do(ctx, src, pdfWork{Kind: workAlone, From: n}, nil)
	return a.Data, a.Count, err
}

// pageAlone is page n of a document of count pages as a PDF of its own.
func (e *pdfEngine) pageAlone(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, n, count int) ([]byte, error) {
	if n < 1 || n > count {
		return nil, fmt.Errorf("preview: no page %d of %d", n, count)
	}
	out, err := inst.FPDF_CreateNewDocument(&requests.FPDF_CreateNewDocument{})
	if err != nil {
		return nil, fmt.Errorf("preview: pdf page alone: %w", err)
	}
	defer inst.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: out.Document})
	if _, err := inst.FPDF_ImportPagesByIndex(&requests.FPDF_ImportPagesByIndex{Source: doc, Destination: out.Document,
		PageIndices: []int{n - 1}, Index: 0}); err != nil {
		return nil, fmt.Errorf("preview: pdf page alone: %w", err)
	}
	saved, err := inst.FPDF_SaveAsCopy(&requests.FPDF_SaveAsCopy{Document: out.Document})
	if err != nil {
		return nil, fmt.Errorf("preview: pdf page alone: %w", err)
	}
	if saved.FileBytes == nil {
		return nil, fmt.Errorf("preview: pdf page alone: nothing saved")
	}
	return *saved.FileBytes, nil
}
