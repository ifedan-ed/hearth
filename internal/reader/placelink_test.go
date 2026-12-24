package reader

import (
	"net/url"
	"strings"
	"testing"

	"hearth/internal/index"
)

// TestPlaceLink: a link to a passage carries its chapter, the words found
// and the words around the first of them, whole and from one piece of the
// text only; a passage with no chapter or no match has none.
func TestPlaceLink(t *testing.T) {
	text := strings.Repeat("far ", 30) + "the Whale & whales sang … elsewhere"
	i := strings.Index(text, "Whale")
	link := PlaceLink("7", index.Passage{Chapter: 3, Text: text, Marks: [][2]int{{i, i + 5}, {i + 8, i + 14}}})
	u, err := url.Parse(link)
	if err != nil || u.Path != "/reader/7" {
		t.Fatalf("%q %v", link, err)
	}
	q := u.Query()
	near := q.Get("near")
	if q.Get("chapter") != "2" || q.Get("q") != "whale whales" || !strings.HasSuffix(near, "far the Whale & whales sang") || !strings.HasPrefix(near, "far far") || len(near) > 100 {
		t.Errorf("%q", link)
	}
	if PlaceLink("7", index.Passage{Text: "whale", Marks: [][2]int{{0, 5}}}) != "" || PlaceLink("7", index.Passage{Chapter: 1, Text: "whale"}) != "" {
		t.Error("a link to nowhere")
	}
}
