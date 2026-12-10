package preview

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/testpdf"
)

// Pages for the layout tests, drawn from scratch in Helvetica at 12
// points (testpdf.Layout), each in the order a real file draws such a
// page.

// dosingPage: a title, a line of text, a table of four columns with a
// header (drawn row by row, cell by cell) and a note under it.
func dosingPage() []testpdf.Run {
	runs := []testpdf.Run{
		{X: 72, Y: 720, S: "Table 2. Oral antibiotic doses for children"},
		{X: 72, Y: 702, S: "Doses are for children over one month of age."},
	}
	rows := [][]string{
		{"Drug", "Dose", "Frequency", "Maximum"},
		{"Amoxicillin", "25 mg/kg", "twice a day", "500 mg"},
		{"Azithromycin", "10 mg/kg", "once a day", "500 mg"},
		{"Cefalexin", "12.5 mg/kg", "four times a day", "1 g"},
	}
	for i, row := range rows {
		for c, s := range row {
			runs = append(runs, testpdf.Run{X: []float64{72, 190, 290, 430}[c], Y: 672 - float64(i)*18, S: s})
		}
	}
	return append(runs, testpdf.Run{X: 72, Y: 586, S: "Give with food if the stomach is upset."})
}

// wrappedPage: a table whose last column's cells run over two or three
// lines, one of them broken with a hyphen.
func wrappedPage() []testpdf.Run {
	cell := func(x, y float64, s string) testpdf.Run { return testpdf.Run{X: x, Y: y, S: s} }
	return []testpdf.Run{
		cell(72, 720, "Drug"), cell(180, 720, "Dose"), cell(290, 720, "Notes"),
		cell(72, 702, "Gentamicin"), cell(180, 702, "7 mg/kg"), cell(290, 702, "Check levels before the"),
		cell(290, 688, "third dose and watch the"),
		cell(290, 674, "kidneys."),
		cell(72, 656, "Vancomycin"), cell(180, 656, "15 mg/kg"), cell(290, 656, "Infuse over one hour."),
		cell(72, 638, "Ceftriaxone"), cell(180, 638, "50 mg/kg"), cell(290, 638, "Not with calcium in neo-"),
		cell(290, 624, "nates."),
	}
}

// twoColumnPage: a title across the page, then two columns of text
// drawn line by line across both columns (as some typesetters do), then
// a footer across the page.
func twoColumnPage() []testpdf.Run {
	left := []string{
		"Fever is one of the most common reasons",
		"that parents bring a young child to see",
		"a doctor, and most fevers are caused by",
		"viral infections that settle by themselves",
		"within a few days without any treatment.",
	}
	right := []string{
		"A child who is drowsy, will not feed or",
		"has a rash that does not fade under glass",
		"needs to be seen the same day, whatever",
		"the height of the temperature on the",
		"thermometer at home.",
	}
	runs := []testpdf.Run{{X: 160, Y: 740, S: "Fever in Young Children"}}
	for i := range left {
		y := 710 - float64(i)*14
		runs = append(runs, testpdf.Run{X: 72, Y: y, S: left[i]}, testpdf.Run{X: 320, Y: y, S: right[i]})
	}
	return append(runs, testpdf.Run{X: 72, Y: 560, S: "Journal of Child Health, volume 12, page 3"})
}

// proseRuns: two paragraphs of running text, the first with an indented
// first line and a word broken with a hyphen at a line's end.
func proseRuns() []testpdf.Run {
	return []testpdf.Run{
		{X: 90, Y: 720, S: "The ward keeps a printed list of every child admitted overnight,"},
		{X: 72, Y: 706, S: "with the time of arrival, the reason for admission and the infor-"},
		{X: 72, Y: 692, S: "mation given to the family before the morning round begins."},
		{X: 90, Y: 664, S: "Nurses check the list against the board at each change of shift."},
	}
}

// listRuns: a bulleted list and a numbered one, each item's text set
// apart from its marker, one item running onto a second line.
func listRuns() []testpdf.Run {
	return []testpdf.Run{
		{X: 72, Y: 720, S: "Bring to the clinic:"},
		{X: 80, Y: 702, S: "-"}, {X: 96, Y: 702, S: "the child's red book,"},
		{X: 80, Y: 688, S: "-"}, {X: 96, Y: 688, S: "any medicines the child takes, in their boxes,"},
		{X: 96, Y: 674, S: "with the leaflets,"},
		{X: 80, Y: 660, S: "-"}, {X: 96, Y: 660, S: "a list of questions."},
		{X: 72, Y: 630, S: "Then:"},
		{X: 72, Y: 612, S: "1."}, {X: 96, Y: 612, S: "Book in at the desk."},
		{X: 72, Y: 598, S: "2."}, {X: 96, Y: 598, S: "Wait to be called."},
		{X: 72, Y: 584, S: "3."}, {X: 96, Y: 584, S: "See the nurse first."},
	}
}

// columnsInOrder: two columns of text drawn one after the other.
func columnsInOrder() []testpdf.Run {
	var runs []testpdf.Run
	for i, s := range []string{"Left column, the first line of it", "and its second line, also long", "then a third line of the left", "and a last line of that column."} {
		runs = append(runs, testpdf.Run{X: 72, Y: 720 - float64(i)*14, S: s})
	}
	for i, s := range []string{"Right column, the first line too", "and its second line, also long", "then a third line of the right", "and a last line of this column."} {
		runs = append(runs, testpdf.Run{X: 320, Y: 720 - float64(i)*14, S: s})
	}
	return runs
}

// denseRuns: a page of small type, 70 lines of about 110 characters
// (about 7,500 characters), the densest a printed book's page gets.
func denseRuns() []testpdf.Run {
	var runs []testpdf.Run
	for i := range 70 {
		runs = append(runs, testpdf.Run{X: 36, Y: 760 - float64(i)*10, Size: 8,
			S: fmt.Sprintf("Line %02d of a dense reference page, set small, with doses, ranges and the notes that go with them each.", i)})
	}
	return runs
}

// denseTableRuns: a page that is one table of six columns and 60 rows.
func denseTableRuns() []testpdf.Run {
	var runs []testpdf.Run
	for i := range 60 {
		for c, x := range []float64{36, 130, 220, 310, 400, 490} {
			runs = append(runs, testpdf.Run{X: x, Y: 760 - float64(i)*11.5, Size: 8, S: fmt.Sprintf("r%d c%d %s", i, c, []string{"Drug name", "5 mg/kg", "twice daily", "oral", "max 1 g", "see note"}[c])})
		}
	}
	return runs
}

// TestPDFLaidText: each kind of page comes out exactly as a reader
// should get it.
func TestPDFLaidText(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	laid, err := g.PDFLaidText(ctx, testpdf.Layout(dosingPage(), wrappedPage(), twoColumnPage(), proseRuns()), 10)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		// The table, between the text above and the note under it.
		"Table 2. Oral antibiotic doses for children\r\n" +
			"Doses are for children over one month of age.\r\n" +
			"\r\n" +
			"| Drug | Dose | Frequency | Maximum |\r\n" +
			"| --- | --- | --- | --- |\r\n" +
			"| Amoxicillin | 25 mg/kg | twice a day | 500 mg |\r\n" +
			"| Azithromycin | 10 mg/kg | once a day | 500 mg |\r\n" +
			"| Cefalexin | 12.5 mg/kg | four times a day | 1 g |\r\n" +
			"\r\n" +
			"Give with food if the stomach is upset.",
		// Wrapped cells kept in their rows, the broken word joined.
		"| Drug | Dose | Notes |\r\n" +
			"| --- | --- | --- |\r\n" +
			"| Gentamicin | 7 mg/kg | Check levels before the third dose and watch the kidneys. |\r\n" +
			"| Vancomycin | 15 mg/kg | Infuse over one hour. |\r\n" +
			"| Ceftriaxone | 50 mg/kg | Not with calcium in neonates. |",
		// The left column, then the right; title and footer in place.
		"Fever in Young Children\r\n" +
			"Fever is one of the most common reasons\r\n" +
			"that parents bring a young child to see\r\n" +
			"a doctor, and most fevers are caused by\r\n" +
			"viral infections that settle by themselves\r\n" +
			"within a few days without any treatment.\r\n" +
			"A child who is drowsy, will not feed or\r\n" +
			"has a rash that does not fade under glass\r\n" +
			"needs to be seen the same day, whatever\r\n" +
			"the height of the temperature on the\r\n" +
			"thermometer at home.\r\n" +
			"Journal of Child Health, volume 12, page 3",
		// No table: PDFium's text, the broken word joined.
		"The ward keeps a printed list of every child admitted overnight,\r\n" +
			"with the time of arrival, the reason for admission and the information given to the family before the morning round begins.\r\n" +
			"Nurses check the list against the board at each change of shift.",
	}
	if len(laid) != len(want) {
		t.Fatalf("%d pages", len(laid))
	}
	for i := range want {
		if laid[i] != want[i] {
			t.Errorf("page %d:\n%s\nwant:\n%s\n(%q)", i+1, laid[i], want[i], laid[i])
		}
	}
}

// TestPDFLaidTextKeepsPlainPages: pages without a table or columns read
// across come out byte for byte as PDFium's text, but for words broken
// at a line's end, which are joined: running text, lists (a column of
// bullets or numbers beside text is not a table), two columns PDFium
// already reads one after the other, two rows beside each other (too
// few for a table), a book's pages.
func TestPDFLaidTextKeepsPlainPages(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	pairs := []testpdf.Run{
		{X: 72, Y: 720, S: "Weight"}, {X: 200, Y: 720, S: "12 kg"},
		{X: 72, Y: 704, S: "Height"}, {X: 200, Y: 704, S: "88 cm"},
		{X: 72, Y: 680, S: "Seen by the registrar on the morning round."},
	}
	headings := []testpdf.Run{
		{X: 72, Y: 740, Size: 18, S: "Chapter 4"},
		{X: 72, Y: 712, Size: 14, S: "Breathing problems in the newborn"},
		{X: 72, Y: 690, S: "Most babies breathe well at birth; a few need help in the first minutes."},
		{X: 300, Y: 60, Size: 9, S: "41"},
	}
	pages := [][]testpdf.Run{proseRuns(), listRuns(), columnsInOrder(), pairs, headings, denseRuns()}
	for _, pdf := range [][]byte{testpdf.Layout(pages...), testpdf.Book(3, 2, map[int]string{2: "A line of its own."})} {
		plain, err := g.PDFText(ctx, pdf, 10)
		if err != nil {
			t.Fatal(err)
		}
		laid, err := g.PDFLaidText(ctx, pdf, 10)
		if err != nil {
			t.Fatal(err)
		}
		for i := range plain {
			if want := strings.ReplaceAll(plain[i], "\x02", ""); laid[i] != want {
				t.Errorf("page %d changed:\n%q\nwas:\n%q", i+1, laid[i], plain[i])
			}
		}
	}
	// The one broken word is the only change on the page of text.
	plain, _ := g.PDFText(ctx, testpdf.Layout(proseRuns()), 1)
	if !strings.Contains(plain[0], "infor\x02mation") {
		t.Fatalf("PDFium no longer marks the broken word: %q", plain[0])
	}
}

// TestPDFLaidTextTime: laying a dense page out costs a few milliseconds
// more than reading its text (printed; the race detector, on in the test
// runs, makes both several times slower).
func TestPDFLaidTextTime(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	const n = 10
	var pages [][]testpdf.Run
	for range n {
		pages = append(pages, denseRuns(), denseTableRuns())
	}
	pdf := testpdf.Layout(pages...)
	if _, err := g.PDFText(ctx, pdf, 1); err != nil { // the pool, started
		t.Fatal(err)
	}
	t0 := time.Now()
	plain, err := g.PDFText(ctx, pdf, 2*n)
	if err != nil {
		t.Fatal(err)
	}
	tPlain := time.Since(t0)
	t0 = time.Now()
	laid, err := g.PDFLaidText(ctx, pdf, 2*n)
	if err != nil {
		t.Fatal(err)
	}
	tLaid := time.Since(t0)
	t.Logf("%d dense pages (%d and %d characters): PDFium's text %v a page, laid out %v a page",
		2*n, len([]rune(plain[0])), len([]rune(plain[1])), tPlain/(2*n), tLaid/(2*n))
	if !strings.HasPrefix(laid[1], "| r0 c0 Drug name | r0 c1 5 mg/kg |") || strings.Count(laid[1], "\r\n") != 60 {
		t.Fatalf("the dense table:\n%.600s", laid[1])
	}
	if tLaid/(2*n) > time.Second {
		t.Fatalf("laying out took %v a page", tLaid/(2*n))
	}
}
