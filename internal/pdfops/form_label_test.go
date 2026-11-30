package pdfops

import (
	"testing"

	"hearth/internal/pdfdetect"
)

// TestLabelFor: the words printed nearest a field, as a form's reader
// takes them for its question.
func TestLabelFor(t *testing.T) {
	line := func(text string, x0, y0, x1, y1 float64) pdfdetect.Line {
		return pdfdetect.Line{Text: text, Rect: pdfdetect.Rect{x0, y0, x1, y1}}
	}
	lines := []pdfdetect.Line{
		line("Applicant details", 72, 60, 200, 72),
		// One line, two blanks: 26 characters over 260 points (10 each).
		line("Name: ______ City: ______", 72, 100, 322, 112),
		line("Phone", 72, 140, 110, 152),
		line("Signature", 72, 200, 140, 212),
	}
	for _, c := range []struct {
		name string
		f    pdfdetect.Rect
		want string
	}{
		{"on the first blank of its line", pdfdetect.Rect{130, 98, 190, 114}, "Name:"},
		{"on the second blank of its line", pdfdetect.Rect{262, 98, 322, 114}, "City:"},
		{"right of a line ending before it", pdfdetect.Rect{120, 138, 300, 154}, "Phone"},
		{"under a line", pdfdetect.Rect{72, 214, 250, 240}, "Signature"},
		{"far from any text", pdfdetect.Rect{400, 400, 500, 420}, ""},
	} {
		if got := labelFor(c.f, lines); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	for in, want := range map[string]string{
		"Date of birth (dd/mm/yyyy):": "Date of birth",
		"City:":                       "City",
		"1. Name __________":          "1 Name",
		"Signature of U.S. person *":  "Signature of U S person",
	} {
		if got := FieldName(in); got != want {
			t.Errorf("FieldName(%q) = %q, want %q", in, got, want)
		}
	}
}
