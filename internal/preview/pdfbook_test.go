package preview

import (
	"bytes"
	"context"
	"fmt"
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

// outlinedPDF is a one-page PDF with these outline items, objects 5 and on
// (4 is the outline itself, 3 the page).
func outlinedPDF(items ...string) []byte {
	return testObjects(append([]string{"<< /Type /Catalog /Pages 2 0 R /Outlines 4 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] >>", "<< /Type /Outlines /First 5 0 R /Last 5 0 R /Count 1 >>"}, items...)...)
}

// testObjects is a PDF of these objects, the first its catalog.
func testObjects(objs ...string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

// TestPDFOutlineWithoutEnd: an outline that leads back into itself, by what
// is under a line or by what follows it, is read to the bounds and no
// further; one line under another, and a line whose place is its action's,
// are read as they are.
func TestPDFOutlineWithoutEnd(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	var size func(es []OutlineEntry) (lines, depth int)
	size = func(es []OutlineEntry) (lines, depth int) {
		for _, e := range es {
			n, d := size(e.Children)
			lines, depth = lines+1+n, max(depth, 1+d)
		}
		return lines, depth
	}
	for name, items := range map[string][]string{
		"under":   {"<< /Title (A) /First 6 0 R >>", "<< /Title (B) /First 5 0 R >>"},
		"next":    {"<< /Title (A) /Next 6 0 R >>", "<< /Title (B) /Next 5 0 R >>"},
		"both":    {"<< /Title (A) /First 6 0 R /Next 6 0 R >>", "<< /Title (B) /First 5 0 R /Next 5 0 R >>"},
		"a title": {"<< /Title (" + strings.Repeat("A", 100_000) + ") /Next 6 0 R >>", "<< /Title (B) /Next 5 0 R >>"},
	} {
		pages, outline, err := g.PDFOutline(ctx, BytesSource(outlinedPDF(items...)))
		if err != nil || pages != 1 || len(outline) == 0 {
			t.Fatalf("%s: %d pages, %d lines, %v", name, pages, len(outline), err)
		}
		if lines, depth := size(outline); lines > maxOutline || depth > maxOutlineDepth || name == "a title" && lines > 1000 {
			t.Errorf("%s: %d lines, %d deep", name, lines, depth)
		}
	}
	_, outline, err := g.PDFOutline(ctx, BytesSource(outlinedPDF("<< /Title (Part) /First 6 0 R /Last 6 0 R >>",
		"<< /Title (Chapter) /Parent 5 0 R /A << /S /GoTo /D [3 0 R /Fit] >> >>")))
	if err != nil || len(outline) != 1 || outline[0].Title != "Part" || outline[0].Page != 0 ||
		len(outline[0].Children) != 1 || outline[0].Children[0].Title != "Chapter" || outline[0].Children[0].Page != 1 {
		t.Fatalf("a small outline: %+v, %v", outline, err)
	}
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
