package tool

import "testing"

// TestDidOf: titles in the imperative become the activity line's past
// tense, with the counted noun's plural where the title has an article.
func TestDidOf(t *testing.T) {
	cases := []struct{ title, one, many string }{
		{"Search PubMed", "searched PubMed", ""},
		{"Read a paper", "read a paper", "read # papers"},
		{"Look up a paper", "looked up a paper", "looked up # papers"},
		{"Add or change a contact", "added or changed a contact", "added or changed # contacts"},
		{"Send a PDF for signing", "sent a PDF for signing", "sent # PDFs for signing"},
		{"Read pages of a book", "read pages of a book", "read pages of # books"},
		{"Fill in a PDF form", "filled in a PDF form", "filled in # PDF forms"},
		{"Invite people to an event", "invited people to an event", "invited people to # events"},
		{"Add or change a list item", "added or changed a list item", "added or changed # list items"},
		{"Search the web", "searched the web", ""},
		{"Read web pages", "read web pages", ""},
		{"Make an infographic", "made an infographic", "made # infographics"},
		{"Figure types", "", ""},
		{"", "", ""},
	}
	for _, c := range cases {
		one, many := didOf(c.title)
		if one != c.one || many != c.many {
			t.Errorf("%q: %q, %q; want %q, %q", c.title, one, many, c.one, c.many)
		}
	}
}

// TestDidDeclared: a tool's own phrases win over its title's, and a quiet
// tool has none.
func TestDidDeclared(t *testing.T) {
	if one, many := (&Tool{Title: "Contents of a book", DidOne: "read a book's contents", DidMany: "read # books' contents"}).Did(); one != "read a book's contents" || many != "read # books' contents" {
		t.Errorf("declared: %q, %q", one, many)
	}
	if one, many := (&Tool{Title: "Load more tools", Quiet: true}).Did(); one != "" || many != "" {
		t.Errorf("quiet: %q, %q", one, many)
	}
}

func TestPluralOf(t *testing.T) {
	for w, want := range map[string]string{"box": "boxes", "match": "matches", "entry": "entries", "day": "days", "PDF": "PDFs", "SVG": "SVGs"} {
		if got := pluralOf(w); got != want {
			t.Errorf("%s: %s, want %s", w, got, want)
		}
	}
}
