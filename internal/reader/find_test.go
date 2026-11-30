package reader

import (
	"testing"
	"unicode/utf16"

	"hearth/internal/index"
)

// TestFindInBook: a search inside a book finds every place, in order,
// whatever the case and the line breaks, at offsets that pick the same
// words out of the chapter's text as the reading view counts it (UTF-16,
// so a character outside the BMP before the words counts two).
func TestFindInBook(t *testing.T) {
	b := book3(t, `<html xmlns="http://www.w3.org/1999/xhtml"><body>
<p>The &amp; 😀 white   whale.</p><p>Call me Ishmael. The White
Whale swam.</p></body></html>`)
	got, err := b.find("white whale")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Found) != 2 || got.More {
		t.Fatalf("found %+v", got)
	}
	h, _ := b.Chapter(0, func(string) string { return "" })
	text := chapterText(h).t
	for _, f := range got.Found {
		if f.Chapter != 0 {
			t.Errorf("chapter %d", f.Chapter)
		}
		words := string(utf16.Decode(text[f.Offset : f.Offset+f.Length]))
		if words != "white   whale" && words != "White\nWhale" {
			t.Errorf("offset picks %q", words)
		}
		snippet := utf16.Encode([]rune(f.Text))
		if m := string(utf16.Decode(snippet[f.Marks[0][0]:f.Marks[0][1]])); m != "white whale" && m != "White Whale" {
			t.Errorf("mark picks %q in %q", m, f.Text)
		}
	}
	if none, _ := b.find("narwhal"); len(none.Found) != 0 {
		t.Errorf("found %+v", none)
	}
	// The second chapter too.
	if two, _ := b.find("second"); len(two.Found) != 1 || two.Found[0].Chapter != 1 {
		t.Errorf("chapter two: %+v", two)
	}
}

// TestPDFPlace: a passage running across a page's end is placed on the
// page of its first match, without the index's page lines in its words.
func TestPDFPlace(t *testing.T) {
	text := "idle for long stretches.\n\n--- Page 2 ---\nThe white whale."
	at := len(utf16.Encode([]rune("idle for long stretches.\n\n--- Page 2 ---\nThe ")))
	f := pdfPlace(index.Passage{Page: 1, Text: text, Marks: [][2]int{{at, at + 11}}})
	if f.Page != 2 || f.Text != "idle for long stretches. The white whale." {
		t.Fatalf("%+v", f)
	}
	u := utf16.Encode([]rune(f.Text))
	if got := string(utf16.Decode(u[f.Marks[0][0]:f.Marks[0][1]])); got != "white whale" {
		t.Errorf("mark picks %q", got)
	}
	// A match before the page line stays on the first page.
	f = pdfPlace(index.Passage{Page: 1, Text: text, Marks: [][2]int{{0, 4}}})
	if f.Page != 1 {
		t.Errorf("page %d", f.Page)
	}
}
