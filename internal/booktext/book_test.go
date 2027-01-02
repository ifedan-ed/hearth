package booktext

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/preview"
	"hearth/internal/testpdf"
)

// foldPage is a page as it is matched, without its ending.
func foldPage(s string) string {
	f := folder{}
	f.page(s)
	return strings.TrimSuffix(string(f.out), "\n")
}

// TestFold: case, accents, ligatures and white space do not count; a
// word broken at a line's end by a hyphen (PDFium's \x02, a soft hyphen,
// or a hyphen kept before the line break) is one word again; a hyphen
// between letters joins them, a dash or a hyphen between numbers parts
// them.
func TestFold(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Iron-Fortified FORMULA", "ironfortified formula"},
		{"for\x02tified", "fortified"},
		{"for­tified", "fortified"},
		{"for-\r\n   tified", "fortified"},
		{"iron‐fortified", "ironfortified"},
		{"Smith-\nJones", "smith jones"},
		{"well- known", "well known"},
		{"ﬁbrosis and ﬂuid", "fibrosis and fluid"},
		{"Café crème brûlée", "cafe creme brulee"},
		{"café", "cafe"},
		{"0-6 months, 100 kcal/kg/day", "0 6 months 100 kcal kg day"},
		{"pages 3–4", "pages 3 4"},
		{"  a\t\tb \n c ", "a b c"},
		{"m²", "m2"},
	} {
		if got := foldPage(c.in); got != c.want {
			t.Errorf("fold(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	// A word going on after a joined hyphen starts at a soft place.
	b := NewBook(1, []string{"iron\x02fortified cereals"})
	if !b.wordStart(len("iron")) || b.wordStart(len("ir")) {
		t.Fatal("soft places")
	}
}

// pagesOf are the pages of hits.
func pagesOf(hs []Hit) []int {
	out := make([]int, len(hs))
	for i, h := range hs {
		out[i] = h.Page
	}
	return out
}

// TestFind: words and phrases found however a page breaks, spells or
// cases them; numbers and short words whole; the pages holding every
// term first, best first, then those holding most, each saying what it
// lacks; passages around the match, in the page's own words.
func TestFind(t *testing.T) {
	b := NewBook(1, []string{
		"Breast milk and iron\x02fortified cereals for infants.",
		"Infants fed iron-fortified formula need no supplement. Energy needs are about 100 kcal/kg/day; infants infants.",
		"Formula volume 150 mL/kg/day; iron 1 mg/kg/day from 4 months, not 40.",
		"In the ﬁrst weeks iron-\nfortiﬁed FORMULA is preferred.",
		"Nothing here but the environment.",
		"",
	})
	f := b.Find(`"iron-fortified formula"`, 10)
	if f.All != 2 || !slices.Equal(pagesOf(f.Hits), []int{2, 4}) && !slices.Equal(pagesOf(f.Hits), []int{4, 2}) {
		t.Fatalf("phrase: %+v", f)
	}
	if !strings.Contains(f.Hits[0].Text, "fortified formula") && !strings.Contains(f.Hits[0].Text, "FORMULA") {
		t.Fatalf("passage: %q", f.Hits[0].Text)
	}
	// The phrase with a space finds the pages where it is hyphenated.
	if f := b.Find(`"iron fortified"`, 10); f.All != 3 {
		t.Fatalf("spaced phrase: %+v", f)
	}
	// "iron" is not in "environment"; "fortified" is found after a
	// line's end and inside "iron-fortified".
	if f := b.Find("iron", 10); f.All != 4 || slices.Contains(pagesOf(f.Hits), 5) {
		t.Fatalf("iron: %+v", f)
	}
	if f := b.Find("fortified", 10); f.All != 3 {
		t.Fatalf("fortified: %+v", f)
	}
	// Numbers whole: 4 is not 40 or 400.
	if f := b.Find("4 months", 10); f.All != 1 || f.Hits[0].Page != 3 {
		t.Fatalf("4 months: %+v", f)
	}
	if f := b.Find("kcal/kg/day", 10); f.All != 1 || f.Hits[0].Page != 2 {
		t.Fatalf("kcal/kg/day: %+v", f)
	}
	// Best first: the page with both words, then those with one.
	f = b.Find("infants formula", 10)
	if f.All != 1 || f.Hits[0].Page != 2 || len(f.Hits) != 4 || f.Hits[1].Has != 1 || len(f.Hits[1].Missing) != 1 {
		t.Fatalf("ranked: %+v", f)
	}
	// No page holds all: those holding most come first, saying what they
	// lack; stop words do not count, "infants" finds "infant" and
	// "requirements" "requirement".
	f = b.Find("the energy requirements of infants formula", 10)
	if len(f.Terms) != 4 || f.All != 0 || f.Hits[0].Page != 2 || f.Hits[0].Has != 3 || !slices.Equal(f.Hits[0].Missing, []string{"requirements"}) {
		t.Fatalf("most: %+v", f)
	}
	if f := b.Find("zebra", 10); len(f.Hits) != 0 || f.All != 0 {
		t.Fatalf("zebra: %+v", f)
	}
	if f := b.Find(`""  `, 10); len(f.Terms) != 0 {
		t.Fatalf("empty: %+v", f)
	}
	// The passage shows the page's words, the hyphen PDFium took off gone.
	if f := b.Find("cereals", 10); f.Hits[0].Text != "Breast milk and ironfortified cereals for infants." {
		t.Fatalf("passage: %q", f.Hits[0].Text)
	}
}

// A long quotation is one search of the book, not one for each of its
// words; a short one still finds words the page joins.
func TestLongPhraseHasFewForms(t *testing.T) {
	long, _ := makeTerm("", strings.Repeat("word ", 5000), false)
	if len(long.alts) != 1 {
		t.Fatalf("%d forms of a long phrase", len(long.alts))
	}
	short, _ := makeTerm("", "one two three", false)
	if !slices.Equal(short.alts, []string{"one two three", "onetwo three", "one twothree"}) {
		t.Fatalf("forms of a short phrase: %q", short.alts)
	}
}

var ctx = context.Background()

// TestPDFPages: PDFium's text of dense pages made from scratch, as
// find_in_book reads them: words on the first, middle and last pages; a
// phrase broken across a line's end by a hyphen, and a word so broken,
// found; each search's time printed; a run of pages numbered from where
// it starts, and two runs' hits merged.
func TestPDFPages(t *testing.T) {
	const n = 500
	data := testpdf.Dense(n, 100, 40, map[int]string{
		1:   "The okapi grazes at dawn.",
		250: "An okapi in the middle of the book.",
		321: "Infants are given iron-\nfortified formula from birth.",
		400: "A long word broken at the end of a line: supple-\nmentation of vitamin D.",
		n:   "The last okapi.",
	})
	g := preview.New(preview.Config{PDFWorkers: 1, Timeout: 10 * time.Minute})
	defer g.Close()
	src := preview.BytesSource(data)
	if _, _, err := g.PDFOutline(ctx, src); err != nil { // the pool, started
		t.Fatal(err)
	}
	t0 := time.Now()
	pages := make([]string, 0, n)
	total, err := g.PDFEachPage(ctx, src, 1, n, func(_ int, text string) bool {
		pages = append(pages, text)
		return true
	})
	if err != nil || total != n || len(pages) != n {
		t.Fatalf("read: %v %d %d", err, total, len(pages))
	}
	took := time.Since(t0)
	chars := 0
	for _, p := range pages {
		chars += len(p)
	}
	t.Logf("read %d pages (%d MB PDF, %d characters) through PDFium in %v (%.1f ms a page)",
		len(pages), len(data)>>20, chars, took, float64(took.Microseconds())/1000/float64(len(pages)))
	t0 = time.Now()
	b := NewBook(1, pages)
	t.Logf("folded in %v (%d MB in memory)", time.Since(t0), b.Size>>20)
	cases := []struct {
		q     string
		pages []int
	}{
		{"okapi", []int{1, 250, n}},
		{`"iron-fortified formula"`, []int{321}},
		{`"iron fortified formula"`, []int{321}},
		{"supplementation", []int{400}},
		{"infants iron fortified formula birth", []int{321}},
	}
	for _, c := range cases {
		t0 := time.Now()
		f := b.Find(c.q, 12)
		d := time.Since(t0)
		t.Logf("find %s: %d pages hold all, in %v", c.q, f.All, d)
		got := pagesOf(f.Hits[:f.All])
		slices.Sort(got)
		if !slices.Equal(got, c.pages) {
			t.Errorf("find %s: pages %v, want %v", c.q, got, c.pages)
		}
		if !raceOn && d > time.Second {
			t.Errorf("find %s took %v", c.q, d)
		}
	}
	// A run of pages numbered from where it starts: the last 200 pages
	// alone find the word on page 500 by its number.
	tail := NewBook(n-199, pages[n-200:])
	if f := tail.Find("okapi", 12); f.All != 1 || f.Hits[0].Page != n {
		t.Fatalf("tail: %+v", f)
	}
	head := NewBook(1, pages[:n-200])
	f := Merge(head.Find("okapi", 12), tail.Find("okapi", 12))
	if got := pagesOf(f.Hits); f.All != 3 || !slices.Contains(got, 1) || !slices.Contains(got, 250) || !slices.Contains(got, n) {
		t.Fatalf("merged: %+v", f)
	}
}

// TestFindSpeed: a book the size of run 1579's textbook (4,534 pages of
// about 6,000 characters) searched whole, each search's time printed
// and, without the race detector, under a second.
func TestFindSpeed(t *testing.T) {
	words := strings.Fields("infant feeding volume energy requirement iron supplement breast formula protein growth weight " +
		"vitamin calcium month week daily dose milk cow term preterm intake fluid newborn sodium kidney heart lung " +
		"blood cell disease child clinical therapy chronic acute patient study table figure chapter section the of and in to a")
	seed := uint64(88172645463325252)
	next := func() uint64 { seed ^= seed << 13; seed ^= seed >> 7; seed ^= seed << 17; return seed }
	pages := make([]string, 4534)
	for i := range pages {
		var b strings.Builder
		for b.Len() < 6000 {
			b.WriteString(words[next()%uint64(len(words))])
			if next()%12 == 0 {
				b.WriteString(".\n")
			} else {
				b.WriteByte(' ')
			}
		}
		pages[i] = b.String()
	}
	pages[4400] += " Iron-\nfortified formula is given from birth."
	t0 := time.Now()
	b := NewBook(1, pages)
	t.Logf("%d pages, %d MB of text, folded in %v", len(pages), len(b.folded)>>20, time.Since(t0))
	for _, q := range []string{
		"infant feeding volume kcal/kg/day formula energy requirements iron supplementation breastfed infants 4 months",
		`"iron-fortified formula"`,
		"iron supplementation breastfed infants 4 months 1 mg/kg",
		"the",
		"preterm",
	} {
		t0 := time.Now()
		f := b.Find(q, 12)
		d := time.Since(t0)
		t.Logf("find %.60q: %d hits, %d with all, in %v", q, len(f.Hits), f.All, d)
		if !raceOn && d > time.Second {
			t.Errorf("find %q took %v", q, d)
		}
	}
	if f := b.Find(`"iron-fortified formula"`, 12); f.All != 1 || f.Hits[0].Page != 4401 {
		t.Fatalf("phrase: %+v", fmt.Sprint(f.All, pagesOf(f.Hits)))
	}
}
