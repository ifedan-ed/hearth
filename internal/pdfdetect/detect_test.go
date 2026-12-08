package pdfdetect

import (
	"image"
	"image/color"
	"image/draw"
	"slices"
	"testing"
)

// page builds a Letter page with the given lines and rules.
func page(lines []Line, rules ...Rect) Page {
	return Page{Number: 1, Width: 612, Height: 792, Lines: lines, Shapes: Shapes{Rules: rules}}
}

func kinds(ss []DetectedSuggestion) []string {
	var out []string
	for _, s := range ss {
		out = append(out, s.Kind)
	}
	return out
}

func TestLabelWithRule(t *testing.T) {
	// "Signature" and "Date" on one line, each followed by a drawn rule.
	p := page([]Line{{"Signature: Date:", Rect{72, 700, 330, 712}}},
		Rect{130, 711, 300, 712}, Rect{336, 711, 500, 712})
	got := suggest(p, nil, nil)
	if len(got) != 2 || !((got[0].Kind == KindSignature && got[1].Kind == KindDate) || (got[1].Kind == KindSignature && got[0].Kind == KindDate)) {
		t.Fatalf("want a signature and a date, got %+v", got)
	}
	for _, s := range got {
		if s.Box[3] != 711 || s.Confidence < MinConfidence {
			t.Errorf("place %+v should sit on its rule", s)
		}
	}
}

func TestCaptionUnderLine(t *testing.T) {
	// A contract's signature line: the rule, its caption under it.
	p := page([]Line{{"Tenant's signature", Rect{72, 704, 160, 714}}}, Rect{72, 700, 280, 701})
	got := suggest(p, nil, nil)
	if len(got) != 1 || got[0].Kind != KindSignature || got[0].Role != "Tenant" || got[0].Box[3] != 700 {
		t.Fatalf("got %+v", got)
	}
}

func TestNotPlaces(t *testing.T) {
	for _, l := range []Line{
		// A sentence that mentions a signature.
		{"By signing below the borrower agrees that the signature binds them to every term", Rect{72, 400, 540, 410}},
		// A heading.
		{"Section I: Signature", Rect{72, 100, 300, 124}},
		// A date that is an answer of its own, and a table's column.
		{"Date of birth:", Rect{72, 500, 140, 510}},
		{"Date Rented", Rect{300, 500, 360, 510}},
		// A name's middle initial.
		{"Name (First, Middle Initial, Last)", Rect{72, 600, 240, 610}},
		// A question about one's name (the W-4's, its line cut short as
		// text recognition read it from a scan).
		{"Does your name match the", Rect{474, 94, 576, 107}},
	} {
		p := page([]Line{l}, Rect{l.Rect[2] + 4, l.Rect[3] - 1, l.Rect[2] + 200, l.Rect[3]})
		if got := suggest(p, nil, nil); len(got) != 0 {
			t.Errorf("%q: got %+v", l.Text, got)
		}
	}
	// A label with no place beside it is not suggested either.
	if got := suggest(page([]Line{{"Signature", Rect{72, 300, 120, 310}}, {"Lorem ipsum dolor sit amet", Rect{72, 312, 300, 322}}}), []DetectedField{{}}, nil); len(got) != 0 {
		t.Errorf("a bare label: %+v", got)
	}
}

// TestWrappedDateLabel: "Requested Lease Start" over "Date" (HUD-52517's
// item 3, found on live 2026-12-02) is one label, an answer of its own:
// no date of signing, and so no place taken from the box above it (that
// form's "Name of Public Housing Agency"). A "Date" under a line that is
// a label of its own, or ends with a colon, still stands alone.
func TestWrappedDateLabel(t *testing.T) {
	box := []Rect{{29, 147, 29, 147}}
	p := page([]Line{
		{"1.", Rect{29, 105, 37, 118}},
		{"Name of Public Housing Agency (PHA)", Rect{38, 106, 185, 118}},
		{"3.", Rect{29, 147, 37, 160}},
		{"Requested Lease Start", Rect{38, 148, 127, 160}},
		{"Date", Rect{38, 159, 58, 170}},
	}, box...)
	if got := suggest(p, nil, nil); len(got) != 0 {
		t.Fatalf("a wrapped answer date: %+v", got)
	}
	if got := continued([]Line{{"Signature of tenant", Rect{72, 680, 180, 690}}, {"Date", Rect{72, 691, 92, 701}}}, 1); got != "" {
		t.Errorf("a signature label over Date is not one label: %q", got)
	}
	if got := continued([]Line{{"Lease start:", Rect{72, 680, 140, 690}}, {"Date", Rect{72, 691, 92, 701}}}, 1); got != "" {
		t.Errorf("a line ended by a colon is a label of its own: %q", got)
	}
	for _, above := range []Line{{"Requested Lease Start", Rect{38, 148, 127, 160}}, {"3. Requested Lease Start", Rect{29, 147, 127, 160}}} {
		if got := continued([]Line{above, {"Date", Rect{38, 159, 58, 170}}}, 1); got != above.Text {
			t.Errorf("continued: %q", got)
		}
	}
	// A line far to the left (another column) is not continued.
	if got := continued([]Line{{"Requested Lease Start", Rect{0, 148, 30, 160}}, {"Date", Rect{38, 159, 58, 170}}}, 1); got != "" {
		t.Errorf("another column: %q", got)
	}
}

func TestInitialsBox(t *testing.T) {
	p := page([]Line{{"Initials", Rect{72, 700, 110, 710}}})
	p.Boxes = []Rect{{116, 696, 150, 714}}
	got := suggest(p, nil, nil)
	if len(got) != 1 || got[0].Kind != KindInitials || got[0].Box != (Rect{116, 696, 150, 714}) {
		t.Fatalf("got %+v", got)
	}
}

func TestFieldNamedByLabel(t *testing.T) {
	// "Signature" under a text field names that field: no suggestion is
	// made, and the field stays a text field (the document says what it
	// is, not its label).
	f := DetectedField{Name: "sig", Type: "text", Page: 1, Box: Rect{72, 680, 300, 698}}
	got := suggest(page([]Line{{"Signature", Rect{72, 700, 120, 710}}}), []DetectedField{f}, []Rect{f.Box})
	if len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestCountsAndBlocks(t *testing.T) {
	r := Analyse(Input{Pages: 1,
		Fields: []DetectedField{
			{Name: "a", Type: "text", Page: 1, Box: Rect{0, 0, 10, 10}},
			{Name: "r", Type: "radio", Page: 1, Box: Rect{0, 20, 10, 30}},
			{Name: "r", Type: "radio", Page: 1, Box: Rect{20, 20, 30, 30}},
			{Name: "done", Type: "text", Page: 1, Filled: true, Box: Rect{0, 40, 10, 50}},
		},
		Signatures: []DetectedSignature{{Field: "x", Page: 1, Signed: true, Signer: "Ada"}, {Field: "y", Page: 1}},
		Analysed: []Page{page([]Line{{"Landlord", Rect{72, 600, 120, 610}}, {"Signature", Rect{72, 650, 120, 660}}, {"Date", Rect{300, 650, 330, 660}}},
			Rect{72, 646, 250, 647}, Rect{300, 646, 450, 647})}})
	c := r.Counts()
	// Fill: a and the radio group once; sign: y. The signature and date
	// found on the flat lines are suggestions, never counted.
	if c.Fill != 2 || c.Sign != 1 || len(r.Suggestions) != 2 {
		t.Fatalf("counts %+v (suggestions %+v)", c, r.Suggestions)
	}
	for _, s := range r.Suggestions {
		if s.Block != 1 || s.Role != "Landlord" {
			t.Errorf("%+v: one block, the landlord's", s)
		}
	}
}

func TestFindRules(t *testing.T) {
	// A page at 100 dpi: a rule, a dotted line, a box, and a word's worth
	// of solid ink (which is not a rule).
	img := image.NewGray(image.Rect(0, 0, 850, 1100))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.Gray{255}}, image.Point{}, draw.Src)
	ink := func(x0, y0, x1, y1 int) {
		draw.Draw(img, image.Rect(x0, y0, x1, y1), &image.Uniform{color.Gray{0}}, image.Point{}, draw.Src)
	}
	ink(100, 500, 400, 501)         // a rule, 300 px
	for x := 100; x < 400; x += 4 { // a dotted line
		ink(x, 600, x+2, 601)
	}
	ink(500, 200, 560, 201)
	ink(500, 240, 560, 241)
	ink(500, 200, 501, 241)
	ink(559, 200, 560, 241) // a box
	ink(100, 800, 300, 815) // a bar of ink 15 px high
	sh := FindRules(img, 100, 200)
	if len(sh.Rules) < 3 {
		t.Fatalf("rules %v", sh.Rules)
	}
	for _, r := range sh.Rules {
		if r[1] > 570 && r[1] < 590 {
			t.Errorf("the bar was taken for a rule: %v", r)
		}
	}
	if len(sh.Boxes) != 1 {
		t.Errorf("boxes %v", sh.Boxes)
	}
	if !NewPicture(img, 100, 200).Inked() {
		t.Error("an inked page read as blank")
	}
}

func TestLinesFromWords(t *testing.T) {
	ls := LinesFromWords([]Word{{"witness)", Rect{130, 100, 170, 110}}, {"(Signature", Rect{72, 100, 120, 110}}, {"of", Rect{122, 100, 129, 110}}})
	if len(ls) != 1 || ls[0].Text != "(Signature of witness)" {
		t.Fatalf("%+v", ls)
	}
}

func TestWrittenPlaceLeftOut(t *testing.T) {
	// The W-4's kind of line, drawn at 100 dpi; then the same with a
	// signature written on it.
	img := image.NewGray(image.Rect(0, 0, 850, 1100))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.Gray{255}}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(180, 986, 420, 988), &image.Uniform{color.Gray{0}}, image.Point{}, draw.Src)
	lines := []Line{{"Signature", Rect{72, 700, 120, 710}}}
	mk := func() Page {
		pic := NewPicture(img, 100, 200)
		return Page{Number: 1, Width: 612, Height: 792, Lines: lines, Shapes: pic.Shapes(), Picture: pic}
	}
	if got := suggest(mk(), nil, nil); len(got) != 1 {
		t.Fatalf("the empty line: %+v", got)
	}
	draw.Draw(img, image.Rect(200, 960, 380, 984), &image.Uniform{color.Gray{30}}, image.Point{}, draw.Src)
	if got := suggest(mk(), nil, nil); len(got) != 0 {
		t.Fatalf("a signed line is still offered: %+v", got)
	}
}

// TestUnreadOnlyScans: Recognise text is offered for scans not recognised
// yet, never for the pictures of a document of text (unreadPages).
func TestUnreadOnlyScans(t *testing.T) {
	text := []Line{{"Samples were dried at 105 degrees for 24 hours.", Rect{72, 100, 500, 112}}}
	textPage := func(n int) Page { return Page{Number: n, Width: 595, Height: 842, Lines: text} }
	scanPage := func(n int) Page { return Page{Number: n, Width: 595, Height: 842, Scan: true} }
	// A page of only a chart, drawn or pictured over part of it, or of
	// only a logo: no text, and no picture over the page.
	figure := func(n int) Page { return Page{Number: n, Width: 595, Height: 842} }
	for _, c := range []struct {
		name  string
		pages []Page
		want  []int
	}{
		{"a scan", []Page{scanPage(1), scanPage(2), scanPage(3)}, []int{1, 2, 3}},
		{"text with charts", []Page{textPage(1), figure(2), figure(3), textPage(4)}, nil},
		{"text with a logo page", []Page{figure(1), textPage(2), textPage(3)}, nil},
		{"a chart alone", []Page{figure(1)}, nil},
		{"text with a few page-sized pictures", []Page{textPage(1), scanPage(2), textPage(3), textPage(4), scanPage(5)}, nil},
		{"a typed page with scanned pages", []Page{textPage(1), scanPage(2), scanPage(3)}, []int{2, 3}},
		{"scans and typed pages, half each", []Page{scanPage(1), textPage(2), scanPage(3), textPage(4)}, []int{1, 3}},
		{"a recognised scan", []Page{{Number: 1, Scan: true, OCR: true, Lines: text}}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := Analyse(Input{Pages: len(c.pages), Analysed: c.pages}).Unread
			if !slices.Equal(got, c.want) {
				t.Fatalf("unread %v, want %v", got, c.want)
			}
		})
	}
}
