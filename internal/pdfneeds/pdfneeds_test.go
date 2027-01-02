package pdfneeds

import (
	"testing"

	"hearth/internal/pdfops"
)

// Pages that could not be read are told, whether others gave text or not.
func TestOCRSubject(t *testing.T) {
	for want, r := range map[string]pdfops.PDFOCRResult{
		"Text recognised in a.pdf: 9 words on 1 page":                            {Words: 9, Pages: 1},
		"Text recognised in a.pdf: 9 words on 2 pages; 1 page could not be read": {Words: 9, Pages: 2, Unread: 1},
		"No text found to add in a.pdf":                                          {Pages: 2},
		"No text found to add in a.pdf; 2 pages could not be read":               {Pages: 1, Unread: 2},
	} {
		if got := ocrSubject("a.pdf", r); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
