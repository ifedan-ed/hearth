package pdfdetect

import (
	"fmt"
	"testing"
)

// An author statement's table of signatures (found on live 2026-12-08:
// a journal's author form): ten rows of "Title and name:" and its text
// field, "Highest degree:" and its text field, "Signature:" with a typed
// run of dots, and "Date:" with its text field. The engine reads each
// row as four runs; the last holds the signature's label, its dots and
// the date's label. Coordinates are as the engine gives them.
const (
	rowTop   = 509.8 // the first row's text
	rowStep  = 23.7
	dotsFrom = 385.0 // where the dots are printed
	dotsTo   = 483.0
)

// authorRows builds the page: rows of text, the text fields (and, with
// sigs, a signature field over each row's dots), and, with drawn, the
// dotted runs as the page's picture shows them.
func authorRows(sigs, drawn bool) (Page, []DetectedField) {
	p := Page{Number: 2, Width: 595, Height: 842}
	var fields []DetectedField
	for r := 0; r < 10; r++ {
		y := rowTop + float64(r)*rowStep
		p.Lines = append(p.Lines,
			Line{"Title and name: ", Rect{42.5, y, 103.8, y + 12.2}},
			Line{"\t", Rect{215.5, y, 217.4, y + 12.2}},
			Line{"Highest degree:  ", Rect{226.5, y, 290, y + 12.2}},
			Line{"\t Signature: ............................................. \t Date: ", Rect{334.5, y, 515.3, y + 12.2}})
		fy := y - 4.8
		fields = append(fields,
			DetectedField{Name: fmt.Sprintf("Name %d", r+1), Type: "text", Page: 2, Box: Rect{104.1, fy, 227.5, fy + 21.7}},
			DetectedField{Name: fmt.Sprintf("Deg %d", r+1), Type: "text", Page: 2, Box: Rect{287.4, fy, 342.9, fy + 21.7}},
			DetectedField{Name: fmt.Sprintf("Date %d", r+1), Type: "text", Page: 2, Box: Rect{514.5, fy, 567.7, fy + 21.7}})
		if sigs {
			fields = append(fields, DetectedField{Name: fmt.Sprintf("Signature %d", r+1), Type: "signature", Page: 2, Box: Rect{384.9, fy, 483.6, fy + 21.4}})
		}
		if drawn {
			p.Rules = append(p.Rules, Rect{dotsFrom, y + 10.6, dotsTo, y + 11.4})
		}
	}
	return p, fields
}

// analyse runs the whole analysis over the page and its fields, as the
// engine's job hands them over.
func analyse(p Page, fields []DetectedField) Result {
	in := Input{Pages: 2, Fields: fields, Analysed: []Page{p}}
	for _, f := range fields {
		if f.Type == "signature" {
			in.Signatures = append(in.Signatures, DetectedSignature{Field: f.Name, Page: f.Page, Box: f.Box})
		}
	}
	return Analyse(in)
}

// TestRowsWithoutSignatureFields: the form's own fields are its counts;
// each row's place to sign is suggested on its dots, between the
// degree's field and the date's, never over a field, and the fields
// beside the labels are no places to sign.
func TestRowsWithoutSignatureFields(t *testing.T) {
	for _, drawn := range []bool{false, true} {
		t.Run(fmt.Sprintf("dots drawn %v", drawn), func(t *testing.T) {
			p, fields := authorRows(false, drawn)
			res := analyse(p, fields)
			if c := res.Counts(); c.Fill != 30 || c.Sign != 0 {
				t.Errorf("counts %+v: the thirty text fields, nothing to sign", c)
			}
			sigs := 0
			for _, s := range res.Suggestions {
				for _, f := range fields {
					if s.Box.overlapOf(f.Box) > 0 || f.Box.overlapOf(s.Box) > 0 {
						t.Errorf("%s place %v covers the field %s %v", s.Kind, s.Box, f.Name, f.Box)
					}
				}
				if s.Kind != KindSignature {
					t.Errorf("only the signatures have no field: %+v", s)
					continue
				}
				sigs++
				// On the dots: starting at them (within the estimate's
				// error when they are not drawn), ending before the date.
				slack := 4.0
				if drawn {
					slack = 0.5
				}
				if s.Box[0] < dotsFrom-slack || s.Box[2] > dotsTo+slack || s.Box[2]-s.Box[0] < 0.8*(dotsTo-dotsFrom) {
					t.Errorf("signature place %v is not on the dots %v to %v", s.Box, dotsFrom, dotsTo)
				}
			}
			if sigs != 10 {
				t.Errorf("%d signature places, want one a row: %+v", sigs, res.Suggestions)
			}
		})
	}
}

// TestRowsWithSignatureFields: the form as it is, with a signature field
// over each row's dots: ten to sign, thirty to fill, and nothing
// suggested (every place is a field already).
func TestRowsWithSignatureFields(t *testing.T) {
	p, fields := authorRows(true, true)
	res := analyse(p, fields)
	if c := res.Counts(); c.Fill != 30 || c.Sign != 10 {
		t.Errorf("counts %+v", c)
	}
	if len(res.Suggestions) != 0 {
		t.Errorf("suggested over the form's own fields: %+v", res.Suggestions)
	}
}

// TestFlatRows: the same rows with no fields at all (a printed form):
// the signature's place is the dots' own box, never the degree's column.
func TestFlatRows(t *testing.T) {
	p, _ := authorRows(false, true)
	res := analyse(p, nil)
	if c := res.Counts(); c.Fill != 0 || c.Sign != 0 {
		t.Errorf("a flat form asks nothing of its own: %+v", c)
	}
	sigs := 0
	for _, s := range res.Suggestions {
		if s.Kind != KindSignature {
			continue
		}
		sigs++
		if s.Box[0] < dotsFrom-0.5 || s.Box[2] > dotsTo+0.5 {
			t.Errorf("signature place %v is off the dots", s.Box)
		}
	}
	if sigs != 10 {
		t.Errorf("%d signature places: %+v", sigs, res.Suggestions)
	}
}

func TestFillerRun(t *testing.T) {
	text := "\t Signature: ..... \t Date: "
	a, b, ok := fillerRun(text, 11, 21)
	if !ok || a != 13 || b != 18 {
		t.Fatalf("run %d..%d %v", a, b, ok)
	}
	if _, _, ok := fillerRun("Signature of the applicant", 9, 26); ok {
		t.Fatal("words are no run")
	}
}

// TestDotsBeforeDate: "Signature: <dots> Date:" is two labels whatever
// the number of dots (normalise takes a leader in pairs, so an odd one
// leaves a dot before "Date", which read it as a date of something).
func TestDotsBeforeDate(t *testing.T) {
	for _, dots := range []string{"....................", "....................."} {
		got := findLabels("\t Signature: " + dots + " \t Date: ")
		if len(got) != 2 || got[0].kind != KindSignature || got[1].kind != KindDate {
			t.Errorf("%d dots: %+v", len(dots), got)
		}
	}
}

// TestRowsAreATable: the rows of the author statement are one table,
// numbered top to bottom, with each row's places in a block of its own
// (one signature, one date, one name a block), and its signature fields
// numbered the same way.
func TestRowsAreATable(t *testing.T) {
	p, _ := authorRows(false, true)
	res := analyse(p, nil)
	blocks := map[int]map[string]int{}
	for _, s := range res.Suggestions {
		want := int((s.Box[3]-rowTop)/rowStep) + 1
		if s.Table != 1 || s.Row != want {
			t.Errorf("%s at %v: table %d row %d, want 1 and %d", s.Kind, s.Box, s.Table, s.Row, want)
		}
		if blocks[s.Block] == nil {
			blocks[s.Block] = map[string]int{}
		}
		blocks[s.Block][s.Kind]++
	}
	for b, kinds := range blocks {
		for k, n := range kinds {
			if n > 1 {
				t.Errorf("block %d has %d places of kind %s", b, n, k)
			}
		}
	}
	p, fields := authorRows(true, true)
	res = analyse(p, fields)
	for _, s := range res.Signatures {
		if s.Table != 1 || s.Row < 1 || s.Row > 10 {
			t.Errorf("field %s: table %d row %d", s.Field, s.Table, s.Row)
		}
	}
}

// TestTwoPartiesAreNoTable: two signature blocks, one under the other
// (a tenant's and a landlord's), are no table: too few rows.
func TestTwoPartiesAreNoTable(t *testing.T) {
	ss := []DetectedSuggestion{
		{Kind: KindSignature, Page: 1, Box: Rect{50, 600, 250, 630}},
		{Kind: KindSignature, Page: 1, Box: Rect{50, 680, 250, 710}},
	}
	numberRows(ss, nil)
	for _, s := range ss {
		if s.Table != 0 || s.Row != 0 {
			t.Errorf("%+v is in a table", s)
		}
	}
}

// TestPlacesNeverOverlap: a place reaching into the one above is cut
// clear of it; one beside another ends before it; one left too small is
// dropped.
func TestPlacesNeverOverlap(t *testing.T) {
	got := dedupe([]DetectedSuggestion{
		{Kind: KindDate, Confidence: 0.9, Box: Rect{300, 100, 400, 116}},
		{Kind: KindSignature, Confidence: 0.8, Box: Rect{300, 112, 500, 140}},
		{Kind: KindName, Confidence: 0.7, Box: Rect{390, 150, 560, 166}},
		{Kind: KindName, Confidence: 0.65, Box: Rect{100, 150, 395, 166}},
	})
	for i, a := range got {
		for _, b := range got[i+1:] {
			if in := a.Box.inter(b.Box); in.W() > 0 && in.H() > 0 {
				t.Errorf("%v and %v overlap", a.Box, b.Box)
			}
		}
	}
	if len(got) != 4 {
		t.Fatalf("kept %d: %+v", len(got), got)
	}
}

// TestRowPlacesKeepToTheirRow: a table row's suggested places are no
// taller than the rows' step, the first row's too (nothing above it cut
// it down, and on the request screen it stood over the line above).
func TestRowPlacesKeepToTheirRow(t *testing.T) {
	p, fields := authorRows(false, true)
	res := analyse(p, fields)
	rows := 0
	for _, s := range res.Suggestions {
		if s.Row == 0 {
			continue
		}
		rows++
		if h := s.Box.H(); h > rowStep {
			t.Errorf("row %d %s is %.1f points tall, the rows' step is %.1f", s.Row, s.Kind, h, rowStep)
		}
	}
	if rows == 0 {
		t.Fatal("no place was given a row")
	}
}
