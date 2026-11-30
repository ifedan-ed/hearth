package preview

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/testpdf"
)

// TestPDFBook: a 1,000-page PDF's outline (each chapter's first page)
// and a range of its pages are read streaming from the file, and how
// long each takes is printed (the book tools call them per question).
func TestPDFBook(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	src := BytesSource(testpdf.Book(1000, 100, map[int]string{777: "The zebrafish swims past the old lighthouse."}))
	if _, err := g.PDFText(ctx, testpdf.Book(1, 1, nil), 1); err != nil { // the pool, started
		t.Fatal(err)
	}
	t0 := time.Now()
	pages, outline, err := g.PDFOutline(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("outline of %d pages in %v", pages, time.Since(t0))
	if pages != 1000 || len(outline) != 10 || outline[7].Title != "Chapter 8" || outline[7].Page != 701 {
		t.Fatalf("pages %d, outline %+v", pages, outline)
	}
	t0 = time.Now()
	texts, total, err := g.PDFPageText(ctx, src, 776, 778)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("3 pages in %v", time.Since(t0))
	if total != 1000 || len(texts) != 3 || !strings.Contains(texts[1], "page 777") || !strings.Contains(texts[1], "zebrafish") {
		t.Fatalf("texts %q", texts)
	}
	if texts, _, _ := g.PDFPageText(ctx, src, 999, 1200); len(texts) != 2 {
		t.Fatalf("past the end: %d pages", len(texts))
	}
	t0 = time.Now()
	if texts, _, _ := g.PDFPageText(ctx, src, 1, 1000); len(texts) != 1000 {
		t.Fatalf("all: %d", len(texts))
	}
	t.Logf("1000 pages in %v", time.Since(t0))
}

// countingSource counts the reads after each Seek: one per jump.
type countingSource struct {
	BytesSource
	jumps *int
}

func (c countingSource) Open(ctx context.Context) (io.ReadSeekCloser, error) {
	r, err := c.BytesSource.Open(ctx)
	return countingReader{r, c.jumps}, err
}

type countingReader struct {
	io.ReadSeekCloser
	jumps *int
}

func (c countingReader) Seek(o int64, w int) (int64, error) {
	*c.jumps++
	return c.ReadSeekCloser.Seek(o, w)
}

// TestBlocks: PDFium reading a book through Blocks reads each block of
// the file once, however it jumps about, and gets the same text.
func TestBlocks(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	data := testpdf.Book(300, 50, nil)
	direct, plain := 0, 0
	want, _, err := g.PDFPageText(ctx, countingSource{BytesSource(data), &direct}, 1, 300)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := g.PDFPageText(ctx, Blocks(countingSource{BytesSource(data), &plain}, 16<<10, 8), 1, 300)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("through blocks: %v", err)
	}
	blocks := (len(data) + 16<<10 - 1) / (16 << 10)
	t.Logf("%d bytes: %d jumps straight, %d block reads through Blocks (%d blocks)", len(data), direct, plain, blocks)
	if plain > 2*blocks || plain >= direct {
		t.Fatalf("%d block reads for %d blocks (%d jumps straight)", plain, blocks, direct)
	}
}

// TestPDFPageAlone: one page of a book cut out as a PDF of its own holds
// that page's words and nothing else of the book, and the book's page
// count comes with it (text recognition's input for a large scan).
func TestPDFPageAlone(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	book := testpdf.Book(300, 100, map[int]string{217: "The okapi hides here."})
	alone, pages, err := g.PDFPageAlone(ctx, BytesSource(book), 217)
	if err != nil || pages != 300 {
		t.Fatalf("pages %d, %v", pages, err)
	}
	if len(alone) >= len(book)/10 {
		t.Fatalf("one page is %d bytes of the book's %d", len(alone), len(book))
	}
	texts, n, err := g.PDFPageText(ctx, BytesSource(alone), 1, 5)
	if err != nil || n != 1 || !strings.Contains(texts[0], "page 217") || !strings.Contains(texts[0], "okapi") {
		t.Fatalf("the page alone: %d pages %q %v", n, texts, err)
	}
	if _, _, err := g.PDFPageAlone(ctx, BytesSource(book), 301); err == nil {
		t.Fatal("a page past the end was cut out")
	}
}
