package index

import (
	"strings"
	"testing"
	"unicode/utf16"
)

// TestInBook: a book's passage names the chapter of its first match and
// that chapter's title, without the index's chapter lines in its words.
func TestInBook(t *testing.T) {
	at := func(text, word string) [][2]int {
		i := len(utf16.Encode([]rune(text[:strings.Index(text, word)])))
		return [][2]int{{i, i + len(utf16.Encode([]rune(word)))}}
	}
	for name, c := range map[string]struct {
		heading, text, word, opening string
		chapter                      int
		title, shown                 string
	}{
		"deep in a chapter": {"Chapter 12", "the whale turned", "whale", "--- Chapter 12 ---\nThe Storm\nIt blew.\n", 12, "The Storm", "the whale turned"},
		"a numbered head":   {"Chapter 3", "the whale", "whale", "--- Chapter 3 ---\n169\nCHAPTER III.\nThe Calm\nText.\n", 3, "CHAPTER III. The Calm", "the whale"},
		"opens with text":   {"Chapter 3", "the whale", "whale", "--- Chapter 3 ---\n" + strings.Repeat("long ", 30) + "\nText.\n", 3, "", "the whale"},
		"across a chapter":  {"Chapter 1", "it ended.\n\n--- Chapter 2 ---\nLandfall\nThe 😀 whale rose", "whale", "--- Chapter 1 ---\nThe Storm\n", 2, "Landfall", "it ended. Landfall\nThe 😀 whale rose"},
	} {
		p := Passage{Heading: c.heading, Text: c.text, Marks: at(c.text, c.word)}
		p.inBook(c.opening)
		if p.Chapter != c.chapter || p.Title != c.title || p.Text != c.shown {
			t.Errorf("%s: %d %q %q", name, p.Chapter, p.Title, p.Text)
		}
		u := utf16.Encode([]rune(p.Text))
		if got := string(utf16.Decode(u[p.Marks[0][0]:p.Marks[0][1]])); got != c.word {
			t.Errorf("%s: mark picks %q", name, got)
		}
	}
}
