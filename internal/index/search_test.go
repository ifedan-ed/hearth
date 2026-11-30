package index

import "testing"

func TestUnmark(t *testing.T) {
	text, marks := unmark("  Größe \x02INV-2026\x03 and \x02日本\x03 ")
	if text != "Größe INV-2026 and 日本" || len(marks) != 2 {
		t.Fatalf("%q %v", text, marks)
	}
	u := []rune(text) // these runes are all one UTF-16 unit each
	if string(u[marks[0][0]:marks[0][1]]) != "INV-2026" || string(u[marks[1][0]:marks[1][1]]) != "日本" {
		t.Fatalf("marks %v", marks)
	}
}

func TestFuse(t *testing.T) {
	// b is second by words and first by meaning: it beats a, first by
	// words only, and c, found by its title only.
	words := []rankedPart{{doc: 1, n: 0}, {doc: 2, n: 3}, {doc: 1, n: 2}}
	titles := []rankedPart{{doc: 3, n: -1}}
	meaning := []rankedPart{{doc: 2, n: 4}}
	got := fuse(words, titles, meaning)
	if len(got) != 3 || got[0].doc != 2 || got[0].wordN != 3 || got[0].meaningN != 4 {
		t.Fatalf("%+v", got)
	}
	if got[1].doc != 1 || got[1].wordN != 0 {
		t.Fatalf("a document's best part is its first in the list: %+v", got[1])
	}
}

func TestPageOf(t *testing.T) {
	if pageOf("Page 12") != 12 || pageOf("Pages") != 0 || pageOf("Summary") != 0 {
		t.Fatal("pageOf")
	}
}

// TestPageWithin: a match in a part of several short pages is on the page
// whose line comes last before it, even when the passage shown does not
// reach back to that line.
func TestPageWithin(t *testing.T) {
	part := "--- Page 11 ---\nA short page.\n\n--- Page 12 ---\nThe white whale is here.\n\n--- Page 13 ---\nEnd."
	passage := "The white whale is here."
	if got := pageWithin(part, "Page 11", passage, [][2]int{{4, 9}}); got != 12 {
		t.Errorf("page %d", got)
	}
	if got := pageWithin(part, "Page 11", "A short page.", [][2]int{{2, 7}}); got != 11 {
		t.Errorf("first page %d", got)
	}
}

// A document whose title holds the whole query goes above one that both
// finders rank a little better without it (a message about the same
// place above the report asked for by name); with no such title the
// order is the fused order.
func TestFuseNamed(t *testing.T) {
	report, mail := rankedPart{doc: 1, kind: "file", ref: "1", n: 0}, rankedPart{doc: 2, kind: "mail", ref: "2", n: 0}
	words := []rankedPart{mail, report}
	meaning := []rankedPart{mail, report}
	plain := fuse(words, nil, meaning)
	if plain[0].doc != 2 {
		t.Fatalf("without the name the better-ranked document leads: %+v", plain)
	}
	named := fuse(words, []rankedPart{{doc: 1, n: -1, named: true}}, meaning)
	if named[0].doc != 1 || !named[0].named {
		t.Fatalf("the document asked for by name leads: %+v", named)
	}
}
