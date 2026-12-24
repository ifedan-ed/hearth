package index

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Where a passage stands in its document. The text of a paged document or
// a book holds a line at the start of each page or chapter
// ("--- Chapter 3 ---", internal/reader BookText); a passage can run
// across one, so the page or chapter of its first match is read from
// these lines, and they are taken out of what is shown.

const epubMime = "application/epub+zip"

// chapterMark is a book's line, perhaps cut at the passage's edge.
var chapterMark = regexp.MustCompile(`\s*-*\s*Chapter (\d+)\s*-+\s*|\s*-+\s*Chapter (\d+)\s*-*\s*`)

// inBook sets a book's passage to its chapter: the number, 1-based, the
// chapter's title, and the words without the chapter lines. opening is
// the start of the first part under the passage's heading.
func (p *Passage) inBook(opening string) {
	from, _ := strconv.Atoi(strings.TrimPrefix(p.Heading, "Chapter "))
	n, text, marks := Placed(*p, chapterMark, from)
	if n != from {
		// The chapter begins inside the passage itself.
		opening = p.Text
	}
	p.Chapter, p.Title = n, chapterTitle(opening, n)
	p.Text, p.Marks = text, marks
}

// numberLine is a line that only counts: "169", "Chapter IV.", "PART 2".
var numberLine = regexp.MustCompile(`(?i)^(?:(chapter|part|section|book)\s+)?(?:\d+|[ivxlcdm]+)\.?$`)

// titleMax: a longer first line is the chapter's text, not its title.
const titleMax = 80

// chapterTitle is chapter n's title as its text opens with it: its first
// line after the chapter's own mark, with the next one when the first
// only counts ("CHAPTER IV" "The Storm"); "" when it opens with text. The
// book's contents would name it better, but a search never opens a book.
func chapterTitle(text string, n int) string {
	_, text, ok := strings.Cut(text, "--- Chapter "+strconv.Itoa(n)+" ---\n")
	if !ok {
		return ""
	}
	title := ""
	for {
		line, rest, whole := strings.Cut(text, "\n")
		line = strings.TrimSpace(line)
		// The last line may be cut short.
		if !whole || line == "" || utf8.RuneCountInString(line) > titleMax {
			return title
		}
		count := numberLine.FindStringSubmatch(line)
		if count == nil {
			return strings.TrimSpace(title + " " + line)
		}
		// A number alone is a page's, or the chapter's own.
		if count[1] != "" {
			title = strings.TrimSpace(title + " " + line)
		}
		text = rest
	}
}

// Placed reads a passage cut into numbered sections by lines that
// mark matches ("--- Page 3 ---"): the number of the section its first
// match is in (from, when no line comes before it), and its words with
// those lines taken out and the matches moved to stay on their words.
func Placed(p Passage, mark *regexp.Regexp, from int) (int, string, [][2]int) {
	units := utf16.Encode([]rune(p.Text))
	first := len(units)
	if len(p.Marks) > 0 {
		first = p.Marks[0][0]
	}
	n := from
	var text []uint16
	cuts := mark.FindAllStringSubmatchIndex(p.Text, -1)
	removed := [][2]int{}
	at := 0
	for _, c := range cuts {
		a := len(utf16.Encode([]rune(p.Text[:c[0]])))
		b := len(utf16.Encode([]rune(p.Text[:c[1]])))
		num := ""
		if c[2] >= 0 {
			num = p.Text[c[2]:c[3]]
		} else {
			num = p.Text[c[4]:c[5]]
		}
		if b <= first {
			if v, err := strconv.Atoi(num); err == nil {
				n = v
			}
		}
		text = append(text, units[at:a]...)
		if len(text) > 0 && a > 0 && b < len(units) {
			text = append(text, ' ')
			removed = append(removed, [2]int{a, b - 1})
		} else {
			removed = append(removed, [2]int{a, b})
		}
		at = b
	}
	text = append(text, units[at:]...)
	// shift maps an offset in the passage to one in the text kept, less
	// the white space trimmed off its start.
	kept := string(utf16.Decode(text))
	lead := len(utf16.Encode([]rune(kept[:len(kept)-len(strings.TrimLeftFunc(kept, unicode.IsSpace))])))
	shift := func(o int) int {
		d := 0
		for _, r := range removed {
			if o >= r[1] {
				d += r[1] - r[0]
			} else if o > r[0] {
				d += o - r[0]
			}
		}
		return max(0, o-d-lead)
	}
	marks := make([][2]int, 0, len(p.Marks))
	for _, m := range p.Marks {
		marks = append(marks, [2]int{shift(m[0]), shift(m[1])})
	}
	return n, strings.TrimSpace(kept), marks
}
