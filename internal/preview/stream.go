package preview

import (
	"context"

	"hearth/internal/extract"
)

// Paged is the Generator as internal/extract's PDFStream: how the content
// index reads PDFs of any size page by page (extract.ReadPDF), and hands
// text recognition one page of a large scan at a time. The index cannot
// name this package (it is below it), so the reading is handed to it
// through extract's interface; the file is read through Blocks, as the
// Copilot's book tools read it.
type Paged struct{ G *Generator }

// Reading a file for the index: blocks of pagedBlock, the latest
// pagedKept of them kept (16 MB), whatever the file's size. Small
// blocks, as each round opens the file again (extract.ReadPDF) and
// PDFium then reads every page's dictionary up to where it stopped: a
// few hundred bytes each, scattered through the file between the pages'
// pictures, so a 256 KB block for each was most of a 300 MB file read
// again per round. A picture is still one read (Blocks).
const (
	pagedBlock = 16 << 10
	pagedKept  = 1024
)

// EachPage implements extract.PDFStream. Nobody waits for the index, and
// what it reads comes from anyone: on the engine that can be stopped.
func (p Paged) EachPage(ctx context.Context, src extract.Source, from, to int, fn func(page int, text string) bool) (int, error) {
	return p.G.eachPage(ctx, &p.G.pdf, Blocks(src, pagedBlock, pagedKept), from, to, plainPage, fn)
}

// PageAlone implements extract.PDFStream.
func (p Paged) PageAlone(ctx context.Context, src extract.Source, n int) ([]byte, int, error) {
	return p.G.PDFPageAlone(ctx, Blocks(src, pagedBlock, pagedKept), n)
}
