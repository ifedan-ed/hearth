package books

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf16"

	"golang.org/x/net/html"

	"hearth/internal/copilot/tool"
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
	// fresh: at the start of a line. gap: white space was read since the
	// last word, one space if another follows on the line. Nothing written
	// is ever taken back, so a chapter of any length is read once.
	fresh, gap := true, false
	z := html.NewTokenizer(strings.NewReader(h))
	for {
		switch z.Next() {
		case html.ErrorToken:
			st.text = b.String()
			return st
		case html.TextToken:
			t := string(z.Text())
			units += len(utf16.Encode([]rune(t)))
			if t == "" {
				continue
			}
			gap = gap || white(t[0])
			if w := strings.Join(strings.Fields(t), " "); w != "" {
				if gap && !fresh {
					b.WriteByte(' ')
				}
				b.WriteString(w)
				fresh, gap = false, white(t[len(t)-1])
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
				if !fresh {
					b.WriteByte('\n')
				}
				fresh, gap = true, false
			}
		}
	}
}

// white is a space, a line break or a tab.
func white(c byte) bool { return c == ' ' || c == '\n' || c == '\t' }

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

// span is an entry's text in its section: from its start to the start of
// the next entry that starts later there, or the section's end (open: no
// other entry ends it, so it goes on in the next section).
func span(es []entry, st sectionText, e entry) (text string, open bool) {
	from, _ := st.start(e)
	to, open := len(st.text), true
	for _, o := range es {
		if o.Section != e.Section || o.N == e.N {
			continue
		}
		if a, _ := st.start(o); a > from {
			to, open = min(to, a), false
		}
	}
	return strings.TrimSpace(st.text[from:to]), open
}

// maxChapter is the most text (bytes) one contents entry is read for
// through the files after its own; past it the result names the section to
// go on from.
const maxChapter = 1 << 20

// chapter is an entry's whole text: a chapter kept in several files has
// one contents entry, so what follows its own file belongs to it up to
// where the next entry starts.
func (v *epubView) chapter(ctx context.Context, c *tool.Call, e entry) (string, error) {
	st, err := v.text(ctx, c, e.Section)
	if err != nil {
		return "", err
	}
	text, open := span(v.es, st, e)
	parts, size := []string{text}, len(text)
	for i := e.Section + 1; open && i < len(v.o.Chapters); i++ {
		if !v.o.Chapters[i].Linear {
			continue // beside the text: a note's or a picture's own page
		}
		if size > maxChapter {
			parts = append(parts, fmt.Sprintf("(it goes on in section %d)", i+1))
			break
		}
		if st, err = v.text(ctx, c, i); err != nil {
			if ctx.Err() != nil {
				return "", err
			}
			parts = append(parts, fmt.Sprintf("(section %d could not be read)", i+1))
			continue
		}
		to := len(st.text)
		for _, o := range v.es {
			if o.Section == i {
				a, _ := st.start(o)
				to, open = min(to, a), false
			}
		}
		if more := strings.TrimSpace(st.text[:to]); more != "" {
			parts, size = append(parts, more), size+len(more)
		}
	}
	return strings.Join(parts, "\n"), nil
}
