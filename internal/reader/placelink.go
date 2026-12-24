package reader

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"hearth/internal/index"
)

// nearBefore and nearAfter are how much of the passage around its first
// match a link carries, in UTF-16 code units: enough to tell one place in
// a chapter from any other, short enough for an address.
const nearBefore, nearAfter = 60, 100

// PlaceLink opens a book at a passage a search found: its chapter, the
// matched words to mark (q) and the words around them (near), by which
// the reading view finds the very place as it draws the chapter
// (screens/reader/text.ts, passageIn). The index holds no offset, and
// needs none: its text is the reading view's own. "" when the passage has
// no chapter or no match.
func PlaceLink(id string, p index.Passage) string {
	if p.Chapter < 1 || len(p.Marks) == 0 {
		return ""
	}
	units := utf16.Encode([]rune(p.Text))
	first := p.Marks[0]
	from, to := max(0, first[0]-nearBefore), min(len(units), first[1]+nearAfter)
	before, after := units16(units, from, first[0]), units16(units, first[1], to)
	// Only the one piece of text the match is in, on whole words.
	if i := strings.LastIndex(before, "…"); i >= 0 {
		before = before[i+len("…"):]
	} else if from > 0 {
		before = before[max(0, strings.IndexFunc(before, unicode.IsSpace)):]
	}
	if i := strings.Index(after, "…"); i >= 0 {
		after = after[:i]
	} else if to < len(units) {
		after = after[:max(0, strings.LastIndexFunc(after, unicode.IsSpace))]
	}
	var words []string
	for _, m := range p.Marks {
		if w := strings.ToLower(units16(units, m[0], m[1])); !slices.Contains(words, w) {
			words = append(words, w)
		}
	}
	near := strings.Join(strings.Fields(before+units16(units, first[0], first[1])+after), " ")
	return "/reader/" + id + "?chapter=" + strconv.Itoa(p.Chapter-1) + "&q=" + url.QueryEscape(strings.Join(words, " ")) + "&near=" + url.QueryEscape(near)
}

// units16 is a piece of a text by its offsets in UTF-16 code units.
func units16(units []uint16, from, to int) string {
	from = min(max(0, from), len(units))
	return string(utf16.Decode(units[from:min(max(from, to), len(units))]))
}
