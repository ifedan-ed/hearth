package reader

import (
	"bytes"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestBookText: a book's text for the index is every chapter in the
// spine's order, each headed with its number as the reader counts it,
// its blocks on lines of their own, with no markup.
func TestBookText(t *testing.T) {
	data, err := os.ReadFile("../../web/e2e/fixtures/book.epub")
	if err != nil {
		t.Fatal(err)
	}
	text, err := BookText(data)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(strings.NewReader(string(data)), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for i := range b.Chapters {
		if !strings.Contains(text, "--- Chapter "+strconv.Itoa(i+1)+" ---\n") {
			t.Errorf("chapter %d not headed", i+1)
		}
	}
	if strings.Contains(text, "<") || !strings.Contains(text, "Andersen") {
		t.Errorf("text: %.300s", text)
	}
	if _, err := BookText([]byte("not a zip")); err == nil {
		t.Error("not a book: no error")
	}
}

// A small book of many long chapters does not become gigabytes of text.
func TestBookTextEnds(t *testing.T) {
	text, err := BookText(longBook(t))
	if err != nil || len(text) == 0 || len(text) > 80<<20 {
		t.Errorf("%d bytes, %v", len(text), err)
	}
}

// A small book of many long chapters without a word is not unpacked to its
// end, in the index or by a search inside.
func TestMarkupWithoutText(t *testing.T) {
	data := bookOf(t, 20, "<html><body><!--"+strings.Repeat("a", 15<<20)+"--><p>whale</p></body></html>")
	text, err := BookText(data)
	if n := strings.Count(text, "whale"); err != nil || n == 0 || n == 20 {
		t.Errorf("%d chapters read, %v", n, err)
	}
	b, err := Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.find("whale"); !errors.Is(err, errLongBook) {
		t.Errorf("searched: %v", err)
	}
}

// longBook is a small file that unpacks to 120 MB of text.
func longBook(t *testing.T) []byte {
	t.Helper()
	return bookOf(t, 8, "<html><body><p>"+strings.Repeat("a", 15<<20)+"</p></body></html>")
}

// bookOf is a book of n chapters, all the same.
func bookOf(t *testing.T, n int, chapter string) []byte {
	t.Helper()
	files := map[string]string{"META-INF/container.xml": containerXML}
	var items, spine strings.Builder
	for i := range n {
		n := strconv.Itoa(i)
		files["OEBPS/c"+n+".xhtml"] = chapter
		items.WriteString(`<item id="c` + n + `" href="c` + n + `.xhtml" media-type="application/xhtml+xml"/>`)
		spine.WriteString(`<itemref idref="c` + n + `"/>`)
	}
	files["OEBPS/content.opf"] = `<package xmlns="http://www.idpf.org/2007/opf" version="3.0"><manifest>` + items.String() + `</manifest><spine>` + spine.String() + `</spine></package>`
	return makeEPUB(t, files)
}

// A chapter that cannot be unpacked costs the book only itself, in the
// index and in a search inside, and the others keep their numbers.
func TestDamagedChapterLeftOut(t *testing.T) {
	data := makeEPUB(t, map[string]string{
		"META-INF/container.xml": containerXML,
		"OEBPS/content.opf": `<package><manifest><item id="a" href="a.xhtml" media-type="application/xhtml+xml"/><item id="b" href="b.xhtml" media-type="application/xhtml+xml"/></manifest>
<spine><itemref idref="a"/><itemref idref="b"/></spine></package>`,
		"OEBPS/a.xhtml": strings.Repeat(" ", maxPart+1),
		"OEBPS/b.xhtml": `<html><body><p>The white whale.</p></body></html>`,
	})
	text, err := BookText(data)
	if err != nil || text != "--- Chapter 2 ---\nThe white whale.\n\n" {
		t.Errorf("for the index: %q, %v", text, err)
	}
	b, err := Open(strings.NewReader(string(data)), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := b.find("whale"); err != nil || len(got.Found) != 1 || got.Found[0].Chapter != 1 {
		t.Errorf("searched: %+v, %v", got, err)
	}
}
