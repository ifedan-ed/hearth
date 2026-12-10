package pdfops

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/pdfdetect"
	"hearth/internal/pdfengine"
)

// authorForm is web/e2e/fixtures/author-form.json: where each line to
// write on of the made-up author declaration is (author-form.py), as
// [x0, top, x1, baseline] in points from the page's top-left.
type authorForm struct {
	Rows  int                   `json:"rows"`
	Lines map[string][4]float64 `json:"lines"`
}

// TestDetectAuthorForm runs the analysis on the author declaration the
// signing tests use (a consent signature, a table of 13 authors with
// "Title and name / Highest degree / Signature / Date" on each row, a
// corresponding author's signature), flat and with AcroForm signature
// fields, through the real engine. Each suggestion lies on a line to
// write on of its own kind (a signature on a signature line, a date on
// a date line, a name on a name line), none covers another or a
// signature field, and each row of the table is one row of one table.
func TestDetectAuthorForm(t *testing.T) {
	path := os.Getenv("TEST_PDF_ENGINE")
	if path == "" {
		t.Skip("TEST_PDF_ENGINE not set (scripts/build-pdf-engine.sh)")
	}
	raw, err := os.ReadFile("../../web/e2e/fixtures/author-form.json")
	if err != nil {
		t.Fatal(err)
	}
	var form authorForm
	if err := json.Unmarshal(raw, &form); err != nil {
		t.Fatal(err)
	}
	e, err := pdfengine.New(pdfengine.Config{Path: path, Limiter: jailtest.Program(t), Workers: 2, Timeout: 5 * time.Minute, MemoryMB: 1536, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		file   string
		fields bool
	}{{"author-form.pdf", false}, {"author-form-fields.pdf", true}} {
		t.Run(c.file, func(t *testing.T) {
			data, err := os.ReadFile("../../web/e2e/fixtures/" + c.file)
			if err != nil {
				t.Fatal(err)
			}
			res := analyseBytes(t, e, data)
			for _, s := range res.Suggestions {
				t.Logf("%s %v %q role=%q block=%d table=%d row=%d", s.Kind, s.Box, s.Label, s.Role, s.Block, s.Table, s.Row)
			}
			for _, s := range res.Signatures {
				t.Logf("field %q %v table=%d row=%d", s.Field, s.Box, s.Table, s.Row)
			}
			checkAuthorForm(t, form, res, c.fields)
		})
	}
}

// checkAuthorForm holds the analysis of the author form to its lines.
func checkAuthorForm(t *testing.T, form authorForm, res pdfdetect.Result, fields bool) {
	t.Helper()
	// lineOf names the line to write on a box stands on: the one whose
	// run it covers most of, within a few points of its baseline.
	lineOf := func(b pdfdetect.Rect) string {
		best, most := "", 0.0
		for name, l := range form.Lines {
			if b[3] < l[3]-6 || b[3] > l[3]+6 {
				continue
			}
			over := min(b[2], l[2]) - max(b[0], l[0])
			if over > most {
				best, most = name, over
			}
		}
		return best
	}
	kindOf := func(name string) string {
		for _, k := range []string{"signature", "date", "name", "degree"} {
			if len(name) >= len(k) && name[:len(k)] == k {
				return k
			}
		}
		if name == "consent" || name == "corresponding" {
			return "signature"
		}
		return ""
	}
	type key struct{ kind, line string }
	seen := map[key]bool{}
	for _, s := range res.Suggestions {
		line := lineOf(s.Box)
		if line == "" || kindOf(line) != s.Kind {
			t.Errorf("%s at %v is on %q, not on a %s line", s.Kind, s.Box, line, s.Kind)
		}
		l := form.Lines[line]
		if s.Box[0] < l[0]-4 || s.Box[2] > l[2]+4 {
			t.Errorf("%s at %v reaches past its line %v (printed text beside it)", s.Kind, s.Box, l)
		}
		seen[key{s.Kind, line}] = true
	}
	for i, a := range res.Suggestions {
		for _, b := range res.Suggestions[i+1:] {
			if a.Page == b.Page && sharesRoom(a.Box, b.Box) {
				t.Errorf("%s %v and %s %v overlap", a.Kind, a.Box, b.Kind, b.Box)
			}
		}
		for _, f := range res.Signatures {
			if a.Page == f.Page && sharesRoom(a.Box, f.Box) {
				t.Errorf("%s %v covers the field %q", a.Kind, a.Box, f.Field)
			}
		}
	}
	// Every line of the three kinds the analysis knows has its place,
	// from a suggestion or, with fields, the signature field.
	for name := range form.Lines {
		k := kindOf(name)
		if k == "degree" {
			continue
		}
		if fields && k == "signature" {
			continue
		}
		if !seen[key{k, name}] {
			t.Errorf("no %s place on %s", k, name)
		}
	}
	if fields && len(res.Signatures) != form.Rows+2 {
		t.Errorf("%d signature fields, want %d", len(res.Signatures), form.Rows+2)
	}
	// The table: each row's places (and signature field) share its row
	// number, rows 1 to 13 top to bottom; the consent's and the
	// corresponding author's signatures are in no table.
	rowOf := func(line string) int {
		for r := 1; r <= form.Rows; r++ {
			for _, k := range []string{"name", "date", "signature"} {
				if line == k+strconv.Itoa(r) {
					return r
				}
			}
		}
		return 0
	}
	for _, s := range res.Suggestions {
		want := rowOf(lineOf(s.Box))
		if s.Row != want || (want > 0) != (s.Table > 0) {
			t.Errorf("%s at %v: table %d row %d, want row %d", s.Kind, s.Box, s.Table, s.Row, want)
		}
		// A row's places are the row's alone: the consent's party
		// ("Patient") above the table is not theirs.
		if s.Table > 0 && s.Role != "" {
			t.Errorf("%s in row %d has the role %q", s.Kind, s.Row, s.Role)
		}
	}
	for _, f := range res.Signatures {
		want := rowOf(lineOf(f.Box))
		if f.Row != want || (want > 0) != (f.Table > 0) {
			t.Errorf("field %q: table %d row %d, want row %d", f.Field, f.Table, f.Row, want)
		}
	}
}

// sharesRoom says whether two boxes share more than half a point.
func sharesRoom(a, b pdfdetect.Rect) bool {
	return min(a[2], b[2])-max(a[0], b[0]) > 0.5 && min(a[3], b[3])-max(a[1], b[1]) > 0.5
}
