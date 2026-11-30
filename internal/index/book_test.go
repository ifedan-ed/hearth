package index

import (
	"reflect"
	"testing"
)

// TestSplitPages: a run of a document's text is cut at its page lines,
// keeping the pages asked for that have text; a one-page PDF (no page
// lines) is page 1.
func TestSplitPages(t *testing.T) {
	text := "tail of 2\n\n--- Page 3 ---\nthree\n\n--- Page 4 ---\n\n--- Page 5 ---\nfive\nmore\n\n--- Page 6 ---\nsix"
	got := splitPages(text, 3, 5)
	want := []PageText{{Page: 3, Text: "three"}, {Page: 5, Text: "five\nmore"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	if got := splitPages("only page", 1, 3); !reflect.DeepEqual(got, []PageText{{Page: 1, Text: "only page"}}) {
		t.Fatalf("one page: %+v", got)
	}
	if got := splitPages("only page", 2, 3); len(got) != 0 {
		t.Fatalf("past the one page: %+v", got)
	}
	if firstPage("", "x\n--- Page 12 ---\ny") != 12 || firstPage("Page 4", "") != 4 || firstPage("Intro", "none") != 0 {
		t.Fatal("firstPage")
	}
}
