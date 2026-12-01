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
