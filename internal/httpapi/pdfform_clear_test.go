package httpapi

import (
	"testing"

	"hearth/internal/pdfdetect"
	"hearth/internal/pdfops"
)

// TestClearOf: Find fields never proposes a field over one the document
// has (a text field or a signature field), on the same page; a proposal
// beside one, or over the same spot on another page, stays.
func TestClearOf(t *testing.T) {
	found := []pdfops.PDFFieldProposal{
		{Kind: "text", Page: 1, Rect: [4]float64{287, 505, 343, 527}, Name: "over a text field"},
		{Kind: "signature", Page: 1, Rect: [4]float64{385, 505, 483, 527}, Name: "over a signature field"},
		{Kind: "signature", Page: 1, Rect: [4]float64{343, 505, 384, 527}, Name: "between them"},
		{Kind: "text", Page: 2, Rect: [4]float64{287, 505, 343, 527}, Name: "another page"},
	}
	fields := []pdfdetect.DetectedField{{Name: "Deg", Type: "text", Page: 1, Box: pdfdetect.Rect{287.4, 505, 342.9, 526.7}}}
	sigs := []pdfdetect.DetectedSignature{{Field: "Signature", Page: 1, Box: pdfdetect.Rect{384.9, 504.8, 483.6, 526.2}}}
	got := clearOf(found, fields, sigs)
	if len(got) != 2 || got[0].Name != "between them" || got[1].Name != "another page" {
		t.Fatalf("kept %+v", got)
	}
}
