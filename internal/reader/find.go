package reader

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf16"

	"golang.org/x/net/html"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/index"
)

// Searching inside the file one is reading, on the server: the browser
// never fetches a whole book or every page's text to search it.
//
// A book (EPUB) is searched in its own chapters, which the server already
// has (the book cache): every place the words appear, in order, with the
// chapter and the offset in the chapter's text as the reading view counts
// it, so a result opens at the words themselves. A PDF is searched
// through the content index (internal/index Within), which holds each
// page's text: a PDF's text is read there once, in the index lane, never
// on a request; a PDF not indexed yet says so.

// MaxFound is the most places a search lists.
const MaxFound = 500

// Found is one place a search found.
type Found struct {
	// Chapter (a book) or Page (a PDF, 1-based) it is in.
	Chapter int `json:"chapter"`
	Page    int `json:"page,omitempty"`
	// Offset and Length: where the words are in the chapter's text, in
	// UTF-16 code units (as the reading view counts); books only.
	Offset int `json:"offset"`
	Length int `json:"length"`
	// Text is the words around it, and Marks the matched words in Text,
	// as [start, end) in UTF-16 code units.
	Text  string   `json:"text"`
	Marks [][2]int `json:"marks"`
}

// Search is what a search inside a file found.
type Search struct {
	Found []Found `json:"found"`
	// More: there were more than MaxFound.
	More bool `json:"more"`
	// State: "ready", or for a PDF why its text cannot be searched yet
	// ("waiting", "skipped", "failed", "none"; internal/index Inside).
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

var errNoSearch = fault.New(503, "search_off", "Searching inside PDFs needs the content index, which is not set up on this server")

// Find searches a file the person can read for text.
func (s *Service) Find(ctx context.Context, u files.User, id int64, text string) (Search, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Search{}, index.ErrEmptyQuery
	}
	n, kind, err := s.file(ctx, u, id)
	if err != nil {
		return Search{}, err
	}
	if kind == KindAudiobook {
		return Search{}, ErrNotReadable
	}
	if kind == KindPDF {
		if s.content == nil {
			return Search{}, errNoSearch
		}
		in, err := s.content.Within(ctx, index.Viewer{ID: u.ID, Files: u}, "file", strconv.FormatInt(n.ID, 10), text, MaxFound)
		if err != nil {
			return Search{}, err
		}
		out := Search{State: in.State, Reason: in.Reason, More: in.More, Found: make([]Found, 0, len(in.Passages))}
		for _, p := range in.Passages {
			out.Found = append(out.Found, pdfPlace(p))
		}
		return out, nil
	}
	b, err := s.book(ctx, u, n)
	if err != nil {
		return Search{}, err
	}
	return b.find(text)
}

// pageMark is how the index's text of a PDF starts each page
// (internal/extract): "--- Page 3 ---" on a line of its own, perhaps cut
// at the passage's edge.
var pageMark = regexp.MustCompile(`\s*-*\s*Page (\d+)\s*-+\s*|\s*-+\s*Page (\d+)\s*-*\s*`)

// pdfPlace is a passage of a PDF as a place found: on the page of its
// first match (a passage can run across a page's end), with the index's
// page lines taken out of its words.
func pdfPlace(p index.Passage) Found {
	page, text, marks := markedPlace(p, pageMark, p.Page)
	return Found{Page: page, Text: text, Marks: marks}
}

// chapterMark is how the index's text of a book starts each chapter
// (BookText): "--- Chapter 3 ---", perhaps cut at the passage's edge.
var chapterMark = regexp.MustCompile(`\s*-*\s*Chapter (\d+)\s*-+\s*|\s*-+\s*Chapter (\d+)\s*-*\s*`)

// bookPlace is a passage of a book as a place found: in the chapter of
// its first match (a short chapter shares a passage with the next), with
// the chapter lines taken out of its words; -1 when no chapter is named.
func bookPlace(p index.Passage) Found {
	n, text, marks := markedPlace(p, chapterMark, chapterOf(p.Heading)+1)
	return Found{Chapter: n - 1, Text: text, Marks: marks}
}

// markedPlace reads a passage cut into numbered sections by lines that
// mark matches ("--- Page 3 ---"): the number of the section its first
// match is in (from, when no line comes before it), and its words with
// those lines taken out and the matches moved to stay on their words.
func markedPlace(p index.Passage, mark *regexp.Regexp, from int) (int, string, [][2]int) {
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

// bookText is a chapter's text as the reading view's TextMap counts it:
// the text nodes of the cleaned HTML in order (entities decoded), in
// UTF-16 code units. Worked out once per book and kept with it.
type bookText struct {
	once  sync.Once
	texts []chapterWords
	err   error
}

// chapterWords is one chapter's text, and where its blocks (paragraphs,
// headings, list items) begin: the text runs on across them, as the DOM's
// does, but the words shown around a result are kept apart there.
type chapterWords struct {
	t      []uint16
	breaks []int
}

// find lists the places a book holds text: case and runs of white space
// do not matter, the words must be in that order.
func (b *Book) find(text string) (Search, error) {
	b.text.once.Do(func() {
		b.text.texts = make([]chapterWords, len(b.Chapters))
		for i := range b.Chapters {
			h, err := b.Chapter(i, func(string) string { return "" })
			if err != nil {
				b.text.err = err
				return
			}
			b.text.texts[i] = chapterText(h)
		}
	})
	if b.text.err != nil {
		return Search{}, b.text.err
	}
	want, _ := fold(utf16.Encode([]rune(text)))
	out := Search{State: "ready", Found: []Found{}}
	if len(want) == 0 {
		return out, nil
	}
	for ch, cw := range b.text.texts {
		folded, at := fold(cw.t)
		for from := 0; ; {
			i := indexOf(folded[from:], want)
			if i < 0 {
				break
			}
			i += from
			if len(out.Found) == MaxFound {
				out.More = true
				return out, nil
			}
			start, end := at[i], at[i+len(want)-1]+1
			out.Found = append(out.Found, around(cw, ch, start, end))
			from = i + len(want)
		}
	}
	return out, nil
}

// isBreak says whether a block begins or ends at i.
func (cw chapterWords) isBreak(i int) bool {
	_, ok := slices.BinarySearch(cw.breaks, i)
	return ok
}

// chapterText is the text of a chapter's cleaned HTML: its text nodes in
// order, as the browser's DOM has them, in UTF-16, with where its blocks
// begin and end.
func chapterText(h string) chapterWords {
	var out chapterWords
	z := html.NewTokenizer(strings.NewReader(h))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return out
		case html.TextToken:
			out.t = append(out.t, utf16.Encode([]rune(string(z.Text())))...)
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			if blocks[string(name)] && (len(out.breaks) == 0 || out.breaks[len(out.breaks)-1] != len(out.t)) {
				out.breaks = append(out.breaks, len(out.t))
			}
		}
	}
}

// blocks are the elements whose start or end parts words.
var blocks = map[string]bool{"p": true, "div": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"li": true, "br": true, "blockquote": true, "td": true, "th": true, "tr": true, "dt": true, "dd": true, "section": true,
	"figcaption": true, "pre": true, "hr": true, "img": true}

// fold lowers text and joins each run of white space into one space,
// with where each folded unit came from in t.
func fold(t []uint16) ([]uint16, []int) {
	out := make([]uint16, 0, len(t))
	at := make([]int, 0, len(t))
	space := false
	for i, c := range t {
		r := rune(c)
		if unicode.IsSpace(r) {
			if !space && len(out) > 0 {
				out = append(out, ' ')
				at = append(at, i)
			}
			space = true
			continue
		}
		space = false
		if c < 0xD800 || c > 0xDFFF {
			r = unicode.ToLower(r)
			if r > 0xFFFF {
				r = rune(c)
			}
		}
		out = append(out, uint16(r))
		at = append(at, i)
	}
	if len(out) > 0 && out[len(out)-1] == ' ' {
		out, at = out[:len(out)-1], at[:len(at)-1]
	}
	return out, at
}

// indexOf is the first place of want in s, or -1.
func indexOf(s, want []uint16) int {
	for i := 0; i+len(want) <= len(s); i++ {
		if s[i] != want[0] {
			continue
		}
		j := 1
		for j < len(want) && s[i+j] == want[j] {
			j++
		}
		if j == len(want) {
			return i
		}
	}
	return -1
}

// around is a found place with about forty units of text on each side,
// cut at spaces, white space joined.
func around(cw chapterWords, ch, start, end int) Found {
	t := cw.t
	// span is t[a:b] as shown: a space where a block begins.
	span := func(a, b int) string {
		var s []uint16
		for i := a; i < b; i++ {
			if i > a && cw.isBreak(i) {
				s = append(s, ' ')
			}
			s = append(s, t[i])
		}
		return string(utf16.Decode(s))
	}
	from := max(0, start-40)
	for from > 0 && from < start && t[from-1] != ' ' {
		from--
		if start-from > 60 {
			break
		}
	}
	to := min(len(t), end+40)
	for to < len(t) && t[to] != ' ' && to-end < 60 {
		to++
	}
	before := squash(span(from, start))
	hit := squash(span(start, end))
	after := squash(span(end, to))
	if cw.isBreak(start) && before != "" {
		before += " "
	}
	if cw.isBreak(end) && after != "" {
		after = " " + after
	}
	before, after = squash(before), squash(after)
	text := strings.TrimLeft(before, " ") + hit + strings.TrimRight(after, " ")
	mstart := len(utf16.Encode([]rune(strings.TrimLeft(before, " "))))
	mark := [2]int{mstart, mstart + len(utf16.Encode([]rune(hit)))}
	if from > 0 {
		text = "…" + text
		mark[0]++
		mark[1]++
	}
	if to < len(t) {
		text += "…"
	}
	return Found{Chapter: ch, Offset: start, Length: end - start, Text: text, Marks: [][2]int{mark}}
}

// squash joins runs of white space into one space.
func squash(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}
