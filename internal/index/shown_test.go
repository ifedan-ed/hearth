package index_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hearth/internal/index"
	"hearth/internal/pdfpage"
	"hearth/internal/testpdf"
)

// A page's text in the index is the text the page shows
// (internal/pdfpage): a book whose pages each draw their whole chapter
// and show a slice of it (testpdf.Sliced, the shape of two textbooks
// that held their text ten times over) is indexed as the ordinary book
// it is, and a text an older reader stored multiplied is read again,
// once, by the backfill.

// stored is what the index holds of a document.
type stored struct {
	chars, parts, distinct, reader, readMs int
	readAt                                 string
}

func storedOf(t *testing.T, s *index.Service, ref string) stored {
	t.Helper()
	var st stored
	if err := s.Pool.QueryRow(context.Background(), `
		SELECT t.chars, t.reader, t.read_ms, t.read_at::text,
		       (SELECT count(*) FROM index_parts p WHERE p.hash = d.hash),
		       (SELECT count(DISTINCT md5(p.body)) FROM index_parts p WHERE p.hash = d.hash)
		FROM index_docs d JOIN index_texts t ON t.hash = d.hash WHERE d.ref = $1`, ref).
		Scan(&st.chars, &st.reader, &st.readMs, &st.readAt, &st.parts, &st.distinct); err != nil {
		t.Fatalf("%s: %v", ref, err)
	}
	return st
}

// put writes a PDF to dir and names it to the source.
func put(t *testing.T, src *diskFiles, dir, name string, data []byte) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	src.mu.Lock()
	src.paths[name] = p
	src.mu.Unlock()
}

// TestSlicedBookIndexesOnePageAPage: 200 pages in chapters of 20, each
// page drawing its chapter's 780 lines and showing 39. The index holds
// each page's own text (a word is found on its page and on no other),
// every page, no part twice, in the size and about the time of an
// ordinary book of the same pages and lines.
func TestSlicedBookIndexesOnePageAPage(t *testing.T) {
	s, src, _ := streamEnv(t)
	dir := t.TempDir()
	const pages, per, lines = 200, 20, 40
	words := map[int]string{137: "The zebrafish swims past the old lighthouse.", 2: "A capybara naps beside the warm spring."}
	put(t, src, dir, "sliced.pdf", testpdf.Sliced(pages, per, lines, words))
	put(t, src, dir, "plain.pdf", testpdf.Dense(pages, per, lines-6, nil))
	indexAndFind(t, s, "plain.pdf", pages, nil)
	indexAndFind(t, s, "sliced.pdf", pages, words)
	sliced, plain := storedOf(t, s, "sliced.pdf"), storedOf(t, s, "plain.pdf")
	t.Logf("sliced: %d characters in %d parts (%d distinct), read in %d ms; an ordinary book of the same pages: %d characters in %d parts, %d ms",
		sliced.chars, sliced.parts, sliced.distinct, sliced.readMs, plain.chars, plain.parts, plain.readMs)
	if sliced.reader != pdfpage.Version || plain.reader != pdfpage.Version {
		t.Errorf("stored as readers %d and %d, want %d", sliced.reader, plain.reader, pdfpage.Version)
	}
	if sliced.chars < pages*2500 || sliced.chars > plain.chars*3/2 {
		t.Errorf("the sliced book holds %d characters: an ordinary one of its pages holds %d, and its chapters drawn whole on every page would be %d",
			sliced.chars, plain.chars, sliced.chars*per)
	}
	if sliced.distinct != sliced.parts {
		t.Errorf("%d parts, %d distinct: a part is stored twice", sliced.parts, sliced.distinct)
	}
	if !index.RaceOn && sliced.readMs > 10*plain.readMs+3000 {
		t.Errorf("read in %d ms, an ordinary book in %d ms", sliced.readMs, plain.readMs)
	}
	ctx := context.Background()
	for page, w := range map[int]string{137: "zebrafish", 2: "capybara"} {
		in, err := s.Within(ctx, index.Viewer{}, "file", "sliced.pdf", w, 50)
		if err != nil || len(in.Passages) != 1 || in.Passages[0].Page != page {
			t.Errorf("%q: want one passage, on page %d: %+v (%v)", w, page, in.Passages, err)
		}
	}
	// The index's own page text: page 80 holds its lines and not page 79's.
	got, err := s.Pages(ctx, index.Viewer{}, "file", "sliced.pdf", 80, 80)
	if err != nil || len(got.Pages) != 1 {
		t.Fatalf("page 80 from the index: %+v (%v)", got, err)
	}
	if text := got.Pages[0].Text; !contains(text, "Sliced page 80 line 39:", "Note for page 80.", "Folio 80") || contains(text, "Sliced page 79 ") || contains(text, "Sliced page 81 ") {
		t.Errorf("page 80 from the index: %q", text)
	}
}

// TestOldReadingsAreSettledAtTheBackfill: texts stored by the reader
// before (index_texts.reader 1). The one whose parts repeat (as that
// reader left the sliced books: every part many times over) is queued
// and read again, once, and is then this reader's; the ordinary one is
// marked as this reader's without being read; the next backfill finds
// neither.
func TestOldReadingsAreSettledAtTheBackfill(t *testing.T) {
	s, src, _ := streamEnv(t)
	dir := t.TempDir()
	ctx := context.Background()
	put(t, src, dir, "sliced.pdf", testpdf.Sliced(60, 20, 40, map[int]string{41: "The zebrafish swims past the old lighthouse."}))
	put(t, src, dir, "plain.pdf", testpdf.Dense(60, 20, 34, nil))
	for _, ref := range []string{"sliced.pdf", "plain.pdf"} {
		if err := s.IndexNow(ctx, "file", ref); err != nil {
			t.Fatal(err)
		}
	}
	right := storedOf(t, s, "sliced.pdf")
	// As the reader before left them: reader 1, and the sliced book's
	// parts five times over.
	if _, err := s.Pool.Exec(ctx, `
		WITH book AS (SELECT hash FROM index_docs WHERE ref = 'sliced.pdf'), n AS (SELECT count(*) AS n FROM index_parts WHERE hash = (SELECT hash FROM book))
		INSERT INTO index_parts (hash, n, heading, body)
		SELECT p.hash, p.n + k * n.n, p.heading, p.body FROM index_parts p, n, generate_series(1, 4) AS k WHERE p.hash = (SELECT hash FROM book)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE index_texts SET reader = 1, read_at = '2026-01-01'`); err != nil {
		t.Fatal(err)
	}
	if old := storedOf(t, s, "sliced.pdf"); old.parts != 5*right.parts || old.distinct != right.distinct {
		t.Fatalf("the old text was not set up: %+v", old)
	}
	if in, _ := s.Within(ctx, index.Viewer{}, "file", "sliced.pdf", "zebrafish", 50); len(in.Passages) < 2 {
		t.Fatalf("before: the sentence is found %d times, set up five times over", len(in.Passages))
	}
	queued, err := index.QueueOldReads(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 1 || queued[0] != "sliced.pdf" {
		t.Fatalf("queued to read again: %v, want the sliced book alone", queued)
	}
	if plain := storedOf(t, s, "plain.pdf"); plain.reader != pdfpage.Version || plain.readAt[:10] != "2026-01-01" {
		t.Errorf("the ordinary book: reader %d, read at %s: want this reader's without a reading", plain.reader, plain.readAt)
	}
	// The job the backfill queued: the file is unchanged and read again.
	if err := s.IndexNow(ctx, "file", "sliced.pdf"); err != nil {
		t.Fatal(err)
	}
	now := storedOf(t, s, "sliced.pdf")
	if now.reader != pdfpage.Version || now.parts != right.parts || now.distinct != right.parts || now.chars != right.chars || now.readAt[:10] == "2026-01-01" {
		t.Errorf("read again: %+v, want %+v", now, right)
	}
	if in, _ := s.Within(ctx, index.Viewer{}, "file", "sliced.pdf", "zebrafish", 50); len(in.Passages) != 1 || in.Passages[0].Page != 41 {
		t.Errorf("after: %+v", in.Passages)
	}
	if again, err := index.QueueOldReads(ctx, s); err != nil || len(again) != 0 {
		t.Errorf("the next backfill queues %v (%v)", again, err)
	}
	// Unchanged and of this reader: not read again.
	at := storedOf(t, s, "sliced.pdf").readAt
	if err := s.IndexNow(ctx, "file", "sliced.pdf"); err != nil {
		t.Fatal(err)
	}
	if storedOf(t, s, "sliced.pdf").readAt != at {
		t.Error("an unchanged file of this reader was read again")
	}
}

// contains says s holds every one of subs.
func contains(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}
