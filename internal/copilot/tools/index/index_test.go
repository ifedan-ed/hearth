package index

import (
	"testing"

	indexsvc "hearth/internal/index"
)

// TestPageCite: a passage on a PDF's page is cited as that page, under
// the book tools' ref, opening the reader there with the words searched
// for; anything else is cited by its document.
func TestPageCite(t *testing.T) {
	pdf := indexsvc.Hit{Kind: "file", Cite: "42", Title: "Guide.pdf", Mime: "application/pdf"}
	ref, title, link, ok := pageCite(pdf, indexsvc.Passage{Page: 7}, " dose & route ")
	if !ok || ref != "42#p7" || title != "Page 7 · Guide.pdf" || link != "/reader/42?page=7&q=dose+%26+route" {
		t.Fatalf("pdf page: %q %q %q %v", ref, title, link, ok)
	}
	for name, c := range map[string]struct {
		h indexsvc.Hit
		p indexsvc.Passage
	}{
		"not paged":   {pdf, indexsvc.Passage{Heading: "Intro"}},
		"not a pdf":   {indexsvc.Hit{Kind: "file", Cite: "42", Mime: "text/plain"}, indexsvc.Passage{Page: 2}},
		"mail":        {indexsvc.Hit{Kind: "mail", Cite: "3:abc", Mime: "application/pdf"}, indexsvc.Passage{Page: 2}},
		"odd ref":     {indexsvc.Hit{Kind: "file", Cite: "x/1", Mime: "application/pdf"}, indexsvc.Passage{Page: 2}},
		"missing ref": {indexsvc.Hit{Kind: "file", Mime: "application/pdf"}, indexsvc.Passage{Page: 2}},
	} {
		if _, _, _, ok := pageCite(c.h, c.p, "x"); ok {
			t.Errorf("%s: cited as a page", name)
		}
	}
}
