package preview

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"

	"hearth/internal/pdfpage"
	"hearth/internal/testpdf"
)

// A page's text is the text it shows (internal/pdfpage): the tests of
// both readers, plain and laid out, on pages that draw more than they
// show, and of what PDFium says of such pages by itself.

// pdfiumHere is PDFium in the test's own process, to ask it what no reader
// of Hearth's asks.
func pdfiumHere(t *testing.T) *pdfEngine {
	t.Helper()
	e, err := onePDFium()
	if err != nil {
		t.Fatal(err)
	}
	return e
}

var onePDFium = sync.OnceValues(func() (*pdfEngine, error) { return newPDFEngine("") })

// rawTexts is what PDFium gives for each page with nothing taken off:
// the text of everything the page draws.
func rawTexts(t *testing.T, src BytesSource) []string {
	t.Helper()
	var out []string
	err := pdfiumHere(t).open(bytes.NewReader(src), src.Size(), func(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, pages int) error {
		for i := 0; i < pages; i++ {
			p, err := inst.GetPageText(&requests.GetPageText{Page: requests.Page{ByIndex: &requests.PageByIndex{Document: doc, Index: i}}})
			if err != nil {
				return err
			}
			out = append(out, p.Text)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// plainTexts and laidTexts are every page as the two readers give it.
func plainTexts(t *testing.T, g *Generator, src Source) []string {
	t.Helper()
	var out []string
	if _, err := g.PDFEachPage(ctx, src, 1, 1<<30, func(_ int, text string) bool {
		out = append(out, text)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func laidTexts(t *testing.T, g *Generator, src Source) []string {
	t.Helper()
	out, _, err := g.PDFPageText(ctx, src, 1, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestSlicedBookReadsOnePageAPage: a book whose chapters are single
// forms, each page showing its part through a clip (testpdf.Sliced, the
// shape of the two textbooks that read ten times over). PDFium by
// itself gives every page its whole chapter; both readers give each page
// its own lines, its header, its note (a form inside the form) and its
// page number, and none of its neighbours' lines, also not those that
// lie under the header and the foot of the page.
func TestSlicedBookReadsOnePageAPage(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	const pages, per, lines = 45, 20, 40
	src := BytesSource(testpdf.Sliced(pages, per, lines, map[int]string{17: "The zebrafish swims past the old lighthouse."}))
	raw := rawTexts(t, src)
	if len(raw) != pages {
		t.Fatalf("%d pages", len(raw))
	}
	// What PDFium says by itself: the whole chapter on each of its pages.
	for _, p := range []int{1, 2, 20, 21, 45} {
		n := strings.Count(raw[p-1], "Sliced page ")
		t.Logf("PDFium alone, page %d: %d characters, %d of the chapter's lines", p, len(raw[p-1]), n)
		in := min(per, pages-(p-1)/per*per)
		if want := in*(lines-1) - b2i((p-1)/per == 0); n != want {
			t.Errorf("PDFium alone, page %d: %d lines, expected the chapter's %d", p, n, want)
		}
	}
	for name, texts := range map[string][]string{"plain": plainTexts(t, g, src), "laid out": laidTexts(t, g, src)} {
		if len(texts) != pages {
			t.Fatalf("%s: %d pages", name, len(texts))
		}
		total := 0
		for i, text := range texts {
			p := i + 1
			total += len(text)
			own := lines - 1
			if p == 17 {
				own--
				if !strings.Contains(text, "The zebrafish swims past the old lighthouse.") {
					t.Errorf("%s, page 17: its sentence is missing", name)
				}
			}
			if n := strings.Count(text, "Sliced page "); n != own || strings.Count(text, fmt.Sprintf("Sliced page %d line ", p)) != own {
				t.Errorf("%s, page %d: %d lines, %d its own, want %d", name, p, n, strings.Count(text, fmt.Sprintf("Sliced page %d line ", p)), own)
			}
			for _, want := range []string{fmt.Sprintf("Sliced page %d line 1:", p), fmt.Sprintf("Sliced page %d line %d:", p, lines-1),
				fmt.Sprintf("Note for page %d.", p), fmt.Sprintf("Folio %d", p), fmt.Sprintf("Chapter %d of the sliced book.", i/per+1)} {
				if strings.Count(text, want) != 1 {
					t.Errorf("%s, page %d: %q %d times, want once", name, p, want, strings.Count(text, want))
				}
			}
			if strings.Count(text, "Note for page ") != 1 {
				t.Errorf("%s, page %d: another page's note", name, p)
			}
		}
		t.Logf("%s: %d characters in all (PDFium alone: %d)", name, total, lens(raw))
	}
}

// TestWindowedPagesReadOnePageAPage: pages that share one content stream
// and show their part through their CropBox (testpdf.Windows).
func TestWindowedPagesReadOnePageAPage(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	const pages, lines = 12, 30
	src := BytesSource(testpdf.Windows(pages, lines))
	raw := rawTexts(t, src)
	for _, p := range []int{1, 7, 12} {
		n := strings.Count(raw[p-1], "Window page ")
		t.Logf("PDFium alone, page %d: %d characters, %d lines", p, len(raw[p-1]), n)
		if n != pages*lines {
			t.Errorf("PDFium alone, page %d: %d lines, expected every page's %d", p, n, pages*lines)
		}
	}
	for name, texts := range map[string][]string{"plain": plainTexts(t, g, src), "laid out": laidTexts(t, g, src)} {
		if len(texts) != pages {
			t.Fatalf("%s: %d pages", name, len(texts))
		}
		for i, text := range texts {
			p := i + 1
			if n, own := strings.Count(text, "Window page "), strings.Count(text, fmt.Sprintf("Window page %d line ", p)); n != lines || own != lines {
				t.Errorf("%s, page %d: %d lines, %d its own, want %d", name, p, n, own, lines)
			}
		}
	}
}

// TestCroppedAndTurnedPages: what a page shows when its CropBox is
// smaller than its MediaBox, when it is turned, and when it draws text
// off its edge (crop marks, bleed).
func TestCroppedAndTurnedPages(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	letter := [4]float64{0, 0, 612, 792}
	src := BytesSource(testpdf.Boxed(
		// 1: cropped and turned a quarter: the boxes are in the page's
		// own unturned space, and so is the text.
		testpdf.BoxedPage{Media: letter, Crop: [4]float64{100, 100, 500, 700}, Rotate: 90, Runs: []testpdf.Run{
			{X: 150, Y: 400, S: "Inside the crop, on a turned page."},
			{X: 150, Y: 50, S: "Under the crop."},
			{X: 510, Y: 300, S: "Right of the crop."},
			{X: 60, Y: 300, S: "Starts left of the crop and runs well into it."},
		}},
		// 2: turned the other way, not cropped: nothing is outside.
		testpdf.BoxedPage{Media: letter, Rotate: 270, Runs: []testpdf.Run{
			{X: 72, Y: 720, S: "Top of a page turned three quarters."},
			{X: 72, Y: 40, S: "Foot of that page."},
		}},
		// 3: text off the page: a printer's slug beside it, a line in
		// the bleed above it, a line of which only a sliver is on it,
		// and one cut in half by the top edge.
		testpdf.BoxedPage{Media: letter, Runs: []testpdf.Run{
			{X: 72, Y: 700, S: "On the page."},
			{X: -300, Y: 400, S: "Slug: job 4411, cyan plate."},
			{X: 72, Y: 810, S: "In the bleed above the page."},
			{X: 72, Y: 794, S: "Only a sliver shows."},
			{X: 300, Y: 786, S: "Half over the top edge."},
		}},
		// 4: a CropBox larger than the MediaBox shows no more than the
		// MediaBox.
		testpdf.BoxedPage{Media: letter, Crop: [4]float64{-100, -100, 800, 900}, Runs: []testpdf.Run{
			{X: 72, Y: 700, S: "Within the media box."},
			{X: -90, Y: 400, S: "Beyond it."},
		}},
		// 5: upside down and cropped to its lower half.
		testpdf.BoxedPage{Media: letter, Crop: [4]float64{0, 0, 612, 396}, Rotate: 180, Runs: []testpdf.Run{
			{X: 72, Y: 600, S: "Upper half, cropped away."},
			{X: 72, Y: 200, S: "Lower half, kept."},
		}},
	))
	want := []struct{ has, not []string }{
		{[]string{"Inside the crop, on a turned page.", "Starts left of the crop and runs well into it."}, []string{"Under the crop.", "Right of the crop."}},
		{[]string{"Top of a page turned three quarters.", "Foot of that page."}, nil},
		{[]string{"On the page.", "Half over the top edge."}, []string{"Slug", "In the bleed", "Only a sliver"}},
		{[]string{"Within the media box."}, []string{"Beyond it."}},
		{[]string{"Lower half, kept."}, []string{"Upper half"}},
	}
	raw := rawTexts(t, src)
	for i, text := range raw {
		t.Logf("PDFium alone, page %d: %q", i+1, text)
	}
	for name, texts := range map[string][]string{"plain": plainTexts(t, g, src), "laid out": laidTexts(t, g, src)} {
		if len(texts) != len(want) {
			t.Fatalf("%s: %d pages", name, len(texts))
		}
		for i, w := range want {
			for _, s := range w.has {
				if !strings.Contains(texts[i], s) {
					t.Errorf("%s, page %d: %q is missing from %q", name, i+1, s, texts[i])
				}
			}
			for _, s := range w.not {
				if strings.Contains(texts[i], s) {
					t.Errorf("%s, page %d: %q does not show and is in %q", name, i+1, s, texts[i])
				}
			}
		}
	}
	// A page with nothing outside its box reads as PDFium gives it.
	if plain := plainTexts(t, g, src); plain[1] != raw[1] {
		t.Errorf("page 2 changed: %q, PDFium alone %q", plain[1], raw[1])
	}
}

// TestOrdinaryPagesReadAsPDFiumGivesThem: books whose pages draw only
// what they show read byte for byte as PDFium's own text, and the two
// readers hold the same characters on every page of every shape.
func TestOrdinaryPagesReadAsPDFiumGivesThem(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	for name, data := range map[string][]byte{
		"book":        testpdf.Book(40, 10, map[int]string{7: "The zebrafish swims past the old lighthouse."}),
		"dense":       testpdf.Dense(20, 10, 60, nil),
		"illustrated": testpdf.Illustrated(),
		"layout":      testpdf.Layout(dosingPage(), wrappedPage(), twoColumnPage(), proseRuns()),
	} {
		src := BytesSource(data)
		raw, plain := rawTexts(t, src), plainTexts(t, g, src)
		if len(raw) != len(plain) {
			t.Fatalf("%s: %d pages, PDFium alone %d", name, len(plain), len(raw))
		}
		for i := range raw {
			if raw[i] != plain[i] {
				t.Errorf("%s, page %d: %q, PDFium alone %q", name, i+1, plain[i], raw[i])
			}
		}
	}
	// The plain text is the characters the laid-out reader is given, one
	// for one, on ordinary and on cut pages alike.
	for name, data := range map[string][]byte{
		"book":    testpdf.Book(5, 5, nil),
		"sliced":  testpdf.Sliced(25, 20, 40, nil),
		"windows": testpdf.Windows(4, 30),
	} {
		err := pdfiumHere(t).open(bytes.NewReader(data), int64(len(data)), func(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, n int) error {
			r := pdfpage.On(inst, doc)
			for i := 0; i < n; i++ {
				text, err := r.Text(i)
				if err != nil {
					return err
				}
				chars, err := r.Chars(i)
				if err != nil {
					return err
				}
				var b strings.Builder
				for _, c := range chars {
					if c.R != 0 {
						b.WriteRune(c.R)
					}
				}
				if b.String() != text {
					t.Errorf("%s, page %d: the two readers differ: %d and %d characters", name, i+1, len(text), b.Len())
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestCutBookReopensWhenHandlesAreSpent: reading a sliced book costs the
// PDFium instance a record for every object looked at; with the budget
// set to a page's worth the readers open the file again between pages
// and still give every page, once, in order.
func TestCutBookReopensWhenHandlesAreSpent(t *testing.T) {
	was := pdfpage.HandleBudget
	pdfpage.HandleBudget = 500
	defer func() { pdfpage.HandleBudget = was }()
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	const pages = 30
	data := testpdf.Sliced(pages, 15, 40, nil)
	opened := 0
	src := openCounter{BytesSource(data), &opened}
	check := func(name string, texts []string) {
		t.Helper()
		if len(texts) != pages {
			t.Fatalf("%s: %d pages, want %d", name, len(texts), pages)
		}
		for i, text := range texts {
			if !strings.Contains(text, fmt.Sprintf("Folio %d", i+1)) || strings.Count(text, "Note for page ") != 1 {
				t.Fatalf("%s: page %d is not page %d alone: %q", name, i+1, i+1, text)
			}
		}
	}
	check("plain", plainTexts(t, g, src))
	if opened < pages/2 {
		t.Errorf("the file was opened %d times for %d pages: the budget did not end an opening", opened, pages)
	}
	check("laid out", laidTexts(t, g, src))
	texts, _, n, err := g.PDFPageTextFigures(ctx, src, 1, pages, func(int) bool { return true })
	if err != nil || n != pages {
		t.Fatalf("text and pictures: %d pages, %v", n, err)
	}
	check("text and pictures", texts)
	whole, err := g.PDFText(ctx, data, pages)
	if err != nil {
		t.Fatal(err)
	}
	check("a file in memory", whole)
	if short, err := g.PDFText(ctx, data, 7); err != nil || len(short) != 7 {
		t.Fatalf("the first 7 pages: %d, %v", len(short), err)
	}
}

// TestPageTextCost prints what reading a page costs, by PDFium alone
// and through the reader: an ordinary dense book (the reader's question
// "is any text outside the page?" is all that is added), a book of pages
// cropped a little inside their text (every page is looked through),
// and a sliced book with chapters the size of the real ones (4,000
// lines a chapter). A budget only for the ordinary book: the question
// may not cost a page more than a fifth again, on a machine that keeps
// time.
func TestPageTextCost(t *testing.T) {
	if testing.Short() {
		t.Skip("timing")
	}
	g := New(Config{PDFWorkers: 1, Timeout: 10 * time.Minute})
	defer g.Close()
	if _, err := g.PDFText(ctx, testpdf.Book(1, 1, nil), 1); err != nil { // the pool, started
		t.Fatal(err)
	}
	timeOf := func(rounds int, fn func()) time.Duration {
		best := time.Duration(0)
		for range rounds {
			t0 := time.Now()
			fn()
			if d := time.Since(t0); best == 0 || d < best {
				best = d
			}
		}
		return best
	}
	// The best of rounds readings each way.
	measure := func(name string, data []byte, pages, rounds int) (alone, read time.Duration) {
		src := BytesSource(data)
		var rawChars, chars int
		alone = timeOf(rounds, func() { rawChars = lens(rawTexts(t, src)) })
		read = timeOf(rounds, func() { chars = lens(plainTexts(t, g, src)) })
		laid := timeOf(rounds, func() { laidTexts(t, g, src) })
		t.Logf("%s: %d pages, %d bytes; PDFium alone %v a page (%d characters); the reader %v a page (%d characters); laid out %v a page",
			name, pages, len(data), (alone / time.Duration(pages)).Round(time.Microsecond), rawChars,
			(read / time.Duration(pages)).Round(time.Microsecond), chars, (laid / time.Duration(pages)).Round(time.Microsecond))
		return alone, read
	}
	dense := testpdf.Dense(300, 100, 60, nil)
	alone, read := measure("ordinary dense book", dense, 300, 5)
	// Where an ordinary page's time goes, and what the other way to ask
	// the question would cost (one text page, its characters asked one
	// by one through the public call).
	each := func(name string, fn func(inst pdfium.Pdfium, page requests.Page) error) {
		d := timeOf(5, func() {
			err := pdfiumHere(t).open(bytes.NewReader(dense), int64(len(dense)), func(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, _ int) error {
				for i := 0; i < 300; i++ {
					if err := fn(inst, requests.Page{ByIndex: &requests.PageByIndex{Document: doc, Index: i}}); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
		t.Logf("ordinary dense book, %s: %v a page", name, (d / 300).Round(time.Microsecond))
	}
	each("the page loaded only", func(inst pdfium.Pdfium, page requests.Page) error {
		_, err := inst.FPDF_GetPageBoundingBox(&requests.FPDF_GetPageBoundingBox{Page: page})
		return err
	})
	each("its text page made and closed", func(inst pdfium.Pdfium, page requests.Page) error {
		tp, err := inst.FPDFText_LoadPage(&requests.FPDFText_LoadPage{Page: page})
		if err != nil {
			return err
		}
		_, err = inst.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: tp.TextPage})
		return err
	})
	each("one text page, each character by the public call", func(inst pdfium.Pdfium, page requests.Page) error {
		tp, err := inst.FPDFText_LoadPage(&requests.FPDFText_LoadPage{Page: page})
		if err != nil {
			return err
		}
		defer inst.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: tp.TextPage})
		n, err := inst.FPDFText_CountChars(&requests.FPDFText_CountChars{TextPage: tp.TextPage})
		if err != nil {
			return err
		}
		runes := make([]rune, 0, n.Count)
		for c := 0; c < n.Count; c++ {
			u, err := inst.FPDFText_GetUnicode(&requests.FPDFText_GetUnicode{TextPage: tp.TextPage, Index: c})
			if err != nil {
				return err
			}
			if u.Unicode != 0 {
				runes = append(runes, rune(u.Unicode))
			}
		}
		_ = string(runes)
		return nil
	})
	if read > alone+alone/5+20*time.Millisecond {
		t.Errorf("an ordinary book reads in %v through the reader, %v by PDFium alone: more than a fifth again", read, alone)
	}
	// Every page cropped 30 points inside its text on the left: each is
	// looked through object by object.
	var cropped []testpdf.BoxedPage
	for p := 0; p < 100; p++ {
		var runs []testpdf.Run
		for j := 0; j < 66; j++ {
			runs = append(runs, testpdf.Run{X: 40, Y: 780 - float64(j)*11, Size: 8, S: fmt.Sprintf("Page %d line %d: %s", p+1, j+1, strings.Repeat("words upon words ", 5))})
		}
		runs = append(runs, testpdf.Run{X: -200, Y: 400, Size: 8, S: "Slug text off the page."})
		cropped = append(cropped, testpdf.BoxedPage{Media: [4]float64{0, 0, 612, 792}, Runs: runs})
	}
	measure("book with a slug off every page", testpdf.Boxed(cropped...), 100, 3)
	measure("sliced book, 4,000 lines a chapter", testpdf.Sliced(50, 25, 160, nil), 50, 1)
}

// openCounter counts how often a source is opened.
type openCounter struct {
	BytesSource
	n *int
}

func (o openCounter) Open(c context.Context) (io.ReadSeekCloser, error) {
	*o.n++
	return o.BytesSource.Open(c)
}

// lens is the length of all the texts together.
func lens(texts []string) int {
	n := 0
	for _, s := range texts {
		n += len(s)
	}
	return n
}

// b2i is 1 for true.
func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
