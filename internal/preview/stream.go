package preview

import (
	"context"

	"hearth/internal/extract"
)

// Paged is the Generator as internal/extract's PDFStream: how the content
// index reads PDFs of any size page by page (extract.ReadPDF), and hands
// text recognition one page of a large scan at a time. The index cannot
// name this package (it is below it), so the reading is handed to it
// through extract's interface.
type Paged struct{ G *Generator }

// EachPage implements extract.PDFStream.
func (p Paged) EachPage(ctx context.Context, src extract.Source, from, to int, fn func(page int, text string) bool) (int, error) {
	return p.G.PDFEachPage(ctx, src, from, to, fn)
}

// PageAlone implements extract.PDFStream.
func (p Paged) PageAlone(ctx context.Context, src extract.Source, n int) ([]byte, int, error) {
	return p.G.PDFPageAlone(ctx, src, n)
}
