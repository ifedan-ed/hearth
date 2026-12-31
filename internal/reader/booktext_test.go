package reader

import (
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
	files := map[string]string{"META-INF/container.xml": containerXML}
	var items, spine strings.Builder
	long := "<html><body><p>" + strings.Repeat("a", 15<<20) + "</p></body></html>"
	for i := range 8 {
		n := strconv.Itoa(i)
		files["OEBPS/c"+n+".xhtml"] = long
		items.WriteString(`<item id="c` + n + `" href="c` + n + `.xhtml" media-type="application/xhtml+xml"/>`)
		spine.WriteString(`<itemref idref="c` + n + `"/>`)
	}
	files["OEBPS/content.opf"] = `<package xmlns="http://www.idpf.org/2007/opf" version="3.0"><manifest>` + items.String() + `</manifest><spine>` + spine.String() + `</spine></package>`
	text, err := BookText(makeEPUB(t, files))
	if err != nil || len(text) == 0 || len(text) > 80<<20 {
		t.Errorf("%d bytes, %v", len(text), err)
	}
}
