package books

import (
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/booktext"
	"hearth/internal/preview"
	"hearth/internal/reader"
)

// TestOutlineLines: each outline line carries its pages, to the page
// before the next entry at its level or above; the last runs to the end;
// a line pointing nowhere keeps its title alone.
func TestOutlineLines(t *testing.T) {
	got := OutlineLines([]preview.OutlineEntry{
		{Title: "Part One", Page: 1, Children: []preview.OutlineEntry{{Title: "Chapter 1", Page: 3}, {Title: "Chapter 2", Page: 40}}},
		{Title: "Notes"},
		{Title: "Part Two", Page: 90, Children: []preview.OutlineEntry{{Title: "Chapter 12", Page: 90}}},
	}, 120)
	want := []string{"Part One (pages 1 to 89)", "  Chapter 1 (pages 3 to 39)", "  Chapter 2 (pages 40 to 89)", "Notes",
		"Part Two (pages 90 to 120)", "  Chapter 12 (pages 90 to 120)"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
}

// TestEPUBLines: the table of contents with each entry's section, or the
// book's sections in order when it has none.
func TestEPUBLines(t *testing.T) {
	o := reader.Opened{TOC: []reader.TOCEntry{{Title: "One", Chapter: 0, Children: []reader.TOCEntry{{Title: "One, a", Chapter: 1}}}, {Title: "Two", Chapter: 2}}}
	if got := EPUBLines(o); !slices.Equal(got, []string{"One (entry 1)", "  One, a (entry 2)", "Two (entry 3)"}) {
		t.Fatalf("toc: %q", got)
	}
	o = reader.Opened{Chapters: []reader.Chapter{{Title: "Cover"}, {Title: "Start", Linear: true}, {Linear: true}}}
	if got := EPUBLines(o); !slices.Equal(got, []string{"section 2: Start", "section 3: section 3"}) {
		t.Fatalf("chapters: %q", got)
	}
}

// TestSearched: the pages a search went over, and those it did not,
// said plainly, with no "pages 1 to N" when the index held the start and
// the rest was read from the file.
func TestSearched(t *testing.T) {
	none := booktext.NewBook(1, nil)
	idx := booktext.NewBook(1, make([]string, 1257))
	if got := searched(idx, nil, 1257); got != "Searched: all 1 257 pages." {
		t.Fatal(got)
	}
	got := searched(idx, booktext.NewBook(1258, make([]string, 223)), 4534)
	if !strings.HasPrefix(got, "Searched: pages 1 to 1 257 (indexed) and pages 1 258 to 1 480 (read from the file now). Not searched: pages 1 481 to 4 534.") ||
		!strings.Contains(got, "searching it again reaches no further") {
		t.Fatal(got)
	}
	if got := searched(none, booktext.NewBook(1, make([]string, 40)), 40); got != "Searched: every page: pages 1 to 40 (read from the file now)." {
		t.Fatal(got)
	}
	if got := searched(none, booktext.NewBook(1, make([]string, 230)), 4500); !strings.HasPrefix(got, "Searched: pages 1 to 230 (read from the file now). Not searched: pages 231 to 4 500.") {
		t.Fatal(got)
	}
}

// TestBookLinks: a page opens in the reader, or in the PDF workspace when
// the person reads it there; a section of an EPUB in the reader.
func TestBookLinks(t *testing.T) {
	b := book{kind: reader.KindPDF}
	b.node.ID = 42
	if got := b.pageLink(7); got != "/reader/42?page=7" {
		t.Fatal(got)
	}
	b.in = "pdf"
	if got := b.pageLink(7); got != "/pdf/42?page=7" {
		t.Fatal(got)
	}
	if got := b.sectionLink(3); got != "/reader/42?chapter=3" {
		t.Fatal(got)
	}
	if thousands(2400) != "2 400" || thousands(999) != "999" || thousands(1234567) != "1 234 567" {
		t.Fatal(thousands(1234567))
	}
}

// TestChaptersInOneSection: a book whose file holds several chapters (as
// Project Gutenberg's do) names a place by the chapter it falls under and
// reads a chapter from its anchor to the next one.
func TestChaptersInOneSection(t *testing.T) {
	h := `<html><body><h2 id="r-c1">Chapter 1. Loomings</h2><p>Call me   Ishmael.</p>` +
		`<h2 id="r-c2">Chapter 2. The Carpet-Bag</h2><p>I stuffed a shirt or two.</p><p>More &amp; more.</p></body></html>`
	st := readSectionText(h)
	o := reader.Opened{TOC: []reader.TOCEntry{{Title: "Chapter 1. Loomings", Chapter: 3, Fragment: "r-c1"}, {Title: "Chapter 2. The Carpet-Bag", Chapter: 3, Fragment: "r-c2"}}}
	es := entries(o)
	if got := span(es, st, es[0]); got != "Chapter 1. Loomings\nCall me Ishmael." {
		t.Fatalf("chapter 1: %q", got)
	}
	if got := span(es, st, es[1]); got != "Chapter 2. The Carpet-Bag\nI stuffed a shirt or two.\nMore & more." {
		t.Fatalf("chapter 2: %q", got)
	}
	// "shirt" in the reader's units: the text nodes run together.
	raw := len("Chapter 1. Loomings") + len("Call me   Ishmael.") + len("Chapter 2. The Carpet-Bag") + len("I stuffed a ")
	if e, ok := under(es, st, 3, raw); !ok || e.N != 2 {
		t.Fatalf("under: %+v %v", e, ok)
	}
	if e, ok := under(es, st, 3, 5); !ok || e.N != 1 {
		t.Fatalf("under the first: %+v %v", e, ok)
	}
	if _, ok := under(es, st, 4, 5); ok {
		t.Fatal("a section without entries")
	}
}

// TestScanning: a short book's unindexed pages are read to the end
// however long that takes; a longer one's until the search's time is up,
// and then no further.
func TestScanning(t *testing.T) {
	stop := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	before, after := stop.Add(-time.Millisecond), stop.Add(time.Millisecond)
	if !scanning(smallBook, after, stop) || !scanning(1, after, stop) {
		t.Fatal("a short book's read stopped for the time")
	}
	if !scanning(smallBook+1, before, stop) || !scanning(4500, before, stop) {
		t.Fatal("a long book's read stopped with time left")
	}
	if scanning(smallBook+1, stop, stop) || scanning(4500, after, stop) {
		t.Fatal("a long book's read went on past its time")
	}
}
