// Package pdflayout lays out a PDF page's text for a reader that cannot
// see the page: the Copilot's model, reading a book's pages or a PDF
// file. PDFium gives the page's characters in the order the file draws
// them, with a line break wherever it thinks a line ends; a table then
// reads as loose words ("Drug Dose Route Amoxicillin 25 mg/kg oral ..."),
// and a two-column page drawn line by line across both columns reads as
// lines that jump from one column to the other.
//
// Text takes the characters with their boxes and finds, from where the
// words sit, what a reader sees:
//
//   - tables, from columns of words aligned down several lines (a cell's
//     text wrapped onto further lines stays in its cell), written as
//     Markdown tables;
//   - two columns of text side by side, read the left column first, then
//     the right;
//   - a word broken at a line's end with a hyphen (PDFium marks that
//     hyphen as U+0002), joined again.
//
// It is conservative: where the evidence is not clear (too few rows,
// columns that do not line up, a table whose characters the file draws
// mixed with other text) the page's text stays exactly as PDFium gave
// it, only with the broken words joined. Nothing is invented: every word
// in the output is a word of the page, in a cell only when it sits in
// that column.
//
// The package does not call PDFium (internal/preview reads the
// characters), so it is tested and measured on its own.
package pdflayout

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Char is one character of a page as PDFium gives them, in its order:
// the character (0 when PDFium knows none; such characters are left out,
// as PDFium's own page text leaves them out) and its box in points, y
// upwards. Spaces and line breaks PDFium adds itself come with them; their
// boxes are not used.
type Char struct {
	R                        rune
	Left, Bottom, Right, Top float64
}

// Hyphen is how PDFium marks a hyphen that breaks a word at a line's
// end: the hyphen's character becomes U+0002 and the line break after it
// is dropped ("infor\x02mation").
const Hyphen = '\x02'

// Thresholds, as fractions of a line's height (its words' boxes, top of
// the tallest letter to the bottom of the lowest descender: about 0.9 of
// the font's size).
const (
	// segGap: a horizontal gap at least this wide between two words on a
	// line separates two cells (or two columns of text); a space is
	// about 0.3. Justified text stretches spaces, rarely this far, and a
	// table needs the gaps to line up over several lines as well.
	segGap = 0.8
	// rowGap: lines further apart than this (the white space between
	// them) are not rows of one table.
	rowGap = 2.0
	// gutterMin: the narrowest white strip taken as the gap between two
	// columns of text.
	gutterMin = 1.0
	// runGap: lines further apart than this do not continue a two-column
	// stretch.
	runGap = 3.0
)

// Text is a page's text for reading: its tables as Markdown, its columns
// one after the other, its broken words joined. A page with neither
// tables nor columns read across is PDFium's text with only the broken
// words joined (Plain).
func Text(chars []Char) string {
	p := newPage(chars)
	if p == nil {
		return Plain(chars)
	}
	runs := p.columnRuns()
	if len(runs) > 0 && p.readAcross(runs) {
		return JoinHyphens(p.rebuild(runs))
	}
	return JoinHyphens(p.replaceTables(p.allTables(runs)))
}

// Plain is PDFium's text of the characters (what its page text gives),
// with the broken words joined.
func Plain(chars []Char) string {
	var b strings.Builder
	for _, c := range chars {
		if c.R != 0 {
			b.WriteRune(c.R)
		}
	}
	return JoinHyphens(b.String())
}

// JoinHyphens joins words PDFium found broken at a line's end: its
// U+0002 is dropped where a letter follows (a line break between them,
// should one be there, goes too), and is a plain hyphen anywhere else.
func JoinHyphens(s string) string {
	if !strings.ContainsRune(s, Hyphen) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for {
		i := strings.IndexRune(s, Hyphen)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		rest := s[i+1:]
		after := strings.TrimPrefix(strings.TrimPrefix(rest, "\r"), "\n")
		if r, _ := utf8.DecodeRuneInString(after); unicode.IsLetter(r) {
			rest = after
		} else {
			b.WriteByte('-')
		}
		s = rest
	}
}

// word is a run of characters PDFium gives one after another without a
// space, on one line and close together: its box, its characters'
// indices (first and last) and its text.
type word struct {
	x0, y0, x1, y1 float64
	first, last    int
	text           []rune
	// pline is the line of PDFium's text the word starts on (how many
	// line breaks come before it).
	pline int
}

func (w *word) h() float64   { return w.y1 - w.y0 }
func (w *word) mid() float64 { return (w.y0 + w.y1) / 2 }

// line is the words at one height on the page, left to right.
type line struct {
	words          []*word
	x0, y0, x1, y1 float64
	// segs: the words split at wide gaps (segGap).
	segs []seg
}

func (l *line) h() float64 { return l.y1 - l.y0 }

// seg is words on a line with no wide gap between them: a cell of a
// table, or a column's part of the line.
type seg struct {
	x0, x1 float64
	words  []*word
}

// text is the segment's words with a space between each.
func (s seg) text() string {
	parts := make([]string, len(s.words))
	for i, w := range s.words {
		parts[i] = string(w.text)
	}
	return strings.Join(parts, " ")
}

// page is one page's characters, words and lines (top to bottom).
type page struct {
	chars  []Char
	words  []*word
	lines  []*line
	x0, x1 float64
}

// newPage groups the characters into words and lines; nil when the page
// is not laid out in horizontal lines of words (no text, or text set
// sideways: words of single characters).
func newPage(chars []Char) *page {
	p := &page{chars: chars}
	p.words = makeWords(chars)
	if len(p.words) == 0 {
		return nil
	}
	letters := 0
	for _, w := range p.words {
		letters += len(w.text)
	}
	if letters < 2*len(p.words) {
		return nil
	}
	p.lines = makeLines(p.words)
	p.x0, p.x1 = p.lines[0].x0, p.lines[0].x1
	for _, l := range p.lines {
		p.x0, p.x1 = min(p.x0, l.x0), max(p.x1, l.x1)
	}
	return p
}

// makeWords splits the characters into words: at PDFium's spaces and
// line breaks, and where the next character is not beside the last (a
// new line, or text further along drawn without a space).
func makeWords(chars []Char) []*word {
	var (
		out   []*word
		cur   *word
		pline int
	)
	for i, c := range chars {
		switch {
		case c.R == 0:
			continue
		case c.R == '\n':
			pline++
			cur = nil
			continue
		case unicode.IsSpace(c.R):
			cur = nil
			continue
		}
		if c.Right <= c.Left || c.Top <= c.Bottom {
			// No box (a mark drawn without width): it belongs to the
			// word it is drawn in.
			if cur != nil {
				cur.text = append(cur.text, c.R)
				cur.last = i
				continue
			}
			c.Right, c.Top = c.Left, c.Bottom
		}
		if cur != nil && beside(cur, c) {
			cur.x0, cur.y0 = min(cur.x0, c.Left), min(cur.y0, c.Bottom)
			cur.x1, cur.y1 = max(cur.x1, c.Right), max(cur.y1, c.Top)
			cur.text = append(cur.text, c.R)
			cur.last = i
			continue
		}
		cur = &word{x0: c.Left, y0: c.Bottom, x1: c.Right, y1: c.Top, first: i, last: i, text: []rune{c.R}, pline: pline}
		out = append(out, cur)
	}
	return out
}

// beside says whether c goes on in word w: on its line (its middle
// within half a height of the word's box, so a comma or a full stop,
// low and small, still counts), not back before it, and not past a gap
// much wider than a space (PDFium adds a space of its own at a gap a
// space wide; glyph boxes are tight, so a gap between them looks wider).
func beside(w *word, c Char) bool {
	h := max(w.h(), c.Top-c.Bottom)
	if mid := (c.Bottom + c.Top) / 2; mid < w.y0-0.5*h || mid > w.y1+0.5*h {
		return false
	}
	return c.Left >= w.x1-0.5*h && c.Left-w.x1 <= 0.8*h
}

// makeLines puts words at one height together, top to bottom, each line
// left to right, and splits each line at its wide gaps.
func makeLines(words []*word) []*line {
	sorted := slices.Clone(words)
	slices.SortStableFunc(sorted, func(a, b *word) int { return cmp.Compare(b.mid(), a.mid()) })
	var lines []*line
	var cur *line
	for _, w := range sorted {
		if cur != nil {
			over := min(cur.y1, w.y1) - max(cur.y0, w.y0)
			if over >= 0.5*min(cur.h(), w.h()) {
				cur.words = append(cur.words, w)
				cur.x0, cur.y0, cur.x1, cur.y1 = min(cur.x0, w.x0), min(cur.y0, w.y0), max(cur.x1, w.x1), max(cur.y1, w.y1)
				continue
			}
		}
		cur = &line{words: []*word{w}, x0: w.x0, y0: w.y0, x1: w.x1, y1: w.y1}
		lines = append(lines, cur)
	}
	for _, l := range lines {
		slices.SortStableFunc(l.words, func(a, b *word) int { return cmp.Compare(a.x0, b.x0) })
		l.segs = split(l.words, segGap*l.h())
	}
	return lines
}

// split cuts words (left to right) where the gap between two is at least
// gap.
func split(words []*word, gap float64) []seg {
	var out []seg
	for i, w := range words {
		if i == 0 || w.x0-out[len(out)-1].x1 >= gap {
			out = append(out, seg{x0: w.x0, x1: w.x1, words: []*word{w}})
			continue
		}
		s := &out[len(out)-1]
		s.words = append(s.words, w)
		s.x1 = max(s.x1, w.x1)
	}
	return out
}

// listMarker is a list's number or bullet: a column of these beside text
// is a list, not a table.
var listMarker = regexp.MustCompile(`^(\(?[0-9A-Za-z]{1,4}[.)]|[•·▪◦‣∙*–—-])$`)
