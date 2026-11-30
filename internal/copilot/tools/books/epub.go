package books

import (
	"strings"
	"unicode/utf16"

	"golang.org/x/net/html"

	"hearth/internal/reader"
)

// An EPUB's chapters as the book's own table of contents names them. A
// book's files (its sections, the spine) need not be its chapters: a
// Project Gutenberg EPUB puts a dozen chapters in one file, each opened
// by an anchor its table of contents points to. So a place found in a
// book is named by the contents entry it falls under, and a chapter is
// read from its anchor to the next one, not as the whole file around it.

// entry is one line of a book's contents, numbered in order from 1 (the
// number read_pages takes).
type entry struct {
	N        int
	Title    string
	Section  int // the spine index it opens
	Fragment string
	Depth    int
}

// entries are a book's contents in order.
func entries(o reader.Opened) []entry {
	var out []entry
	var walk func(es []reader.TOCEntry, depth int)
	walk = func(es []reader.TOCEntry, depth int) {
		for _, e := range es {
			out = append(out, entry{N: len(out) + 1, Title: e.Title, Section: e.Chapter, Fragment: e.Fragment, Depth: depth})
			walk(e.Children, depth+1)
		}
	}
	walk(o.TOC, 0)
	return out
}

// sectionText is one section's text for reading, with where each element
// id starts in it: by the byte in the text, and by the UTF-16 unit in the
// section's text as the reader counts it (its text nodes run together,
// internal/reader find.go), so a place the reader found can be put under
// its contents entry.
type sectionText struct {
	text string
	// at and raw: where each id starts.
	at, raw map[string]int
}

// readSectionText reads a section's cleaned HTML: its text nodes, white space
// tidied, a new line where a block (paragraph, heading, item) ends.
func readSectionText(h string) sectionText {
	st := sectionText{at: map[string]int{}, raw: map[string]int{}}
	var b strings.Builder
	units := 0
	z := html.NewTokenizer(strings.NewReader(h))
	for {
		switch z.Next() {
		case html.ErrorToken:
			st.text = b.String()
			return st
		case html.TextToken:
			t := string(z.Text())
			units += len(utf16.Encode([]rune(t)))
			if w := strings.Join(strings.Fields(t), " "); w != "" {
				if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") && (t[0] == ' ' || t[0] == '\n' || t[0] == '\t') {
					b.WriteByte(' ')
				}
				b.WriteString(w)
				if last := t[len(t)-1]; last == ' ' || last == '\n' || last == '\t' {
					b.WriteByte(' ')
				}
			}
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			name, more := z.TagName()
			for more {
				var k, v []byte
				k, v, more = z.TagAttr()
				if string(k) == "id" {
					st.at[string(v)], st.raw[string(v)] = b.Len(), units
				}
			}
			if blockTags[string(name)] {
				s := strings.TrimRight(b.String(), " ")
				if s != "" && !strings.HasSuffix(s, "\n") {
					b.Reset()
					b.WriteString(s + "\n")
				}
			}
		}
	}
}

// blockTags end a line of the text read.
var blockTags = map[string]bool{"p": true, "div": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"li": true, "br": true, "blockquote": true, "tr": true, "dt": true, "dd": true, "section": true, "pre": true, "hr": true}

// start is where an entry starts in its section, as an index into the
// text and in the reader's units (0 for an entry without an anchor, or
// one whose anchor is not there).
func (st sectionText) start(e entry) (at, raw int) {
	if e.Fragment == "" {
		return 0, 0
	}
	a, ok := st.at[e.Fragment]
	if !ok {
		return 0, 0
	}
	return a, st.raw[e.Fragment]
}

// under is the contents entry a place in a section falls under (its
// offset in the reader's units): the last entry of that section starting
// at or before it; ok false when none does.
func under(es []entry, st sectionText, section, offset int) (entry, bool) {
	var best entry
	found := false
	bestAt := -1
	for _, e := range es {
		if e.Section != section {
			continue
		}
		_, raw := st.start(e)
		if raw <= offset && raw >= bestAt {
			best, bestAt, found = e, raw, true
		}
	}
	return best, found
}

// span is an entry's text: from its start to the start of the next entry
// of its section that starts later, or the section's end.
func span(es []entry, st sectionText, e entry) string {
	from, _ := st.start(e)
	to := len(st.text)
	for _, o := range es {
		if o.Section != e.Section || o.N == e.N {
			continue
		}
		if a, _ := st.start(o); a > from && a < to {
			to = a
		}
	}
	return strings.TrimSpace(st.text[from:to])
}
