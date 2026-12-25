package pdflayout

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
)

// Tables. A table is lines split at wide gaps into pieces that fall into
// the same columns line after line: the columns are where the pieces of
// the lines with two or more lie (their spans, overlapping ones merged),
// and every piece of every line must fall into exactly one of them, no two
// pieces of a line into the same one. A line with nothing in the first
// column carries on the row above (a cell's text wrapped onto the next
// line); any other line starts a row. The first row is the header.
//
// It takes at least three rows (the header and two), two columns, each
// column filled in two rows or more, and three lines split in two or
// more. Two kinds of lines look like tables and are not taken: a list
// (a column of numbers or bullets beside text) and two columns of text
// side by side (two columns whose pieces hold four words or more on
// average: sentences, not cells).

// table is a table found in a region: its lines (from to to, indices in
// the region), its rows of cells and the words in it.
type table struct {
	from, to int
	rows     [][]string
	words    []*word
}

// maxTableLines is the most lines of a page tried as one table: far past
// what a page of print holds, so that a page made of a hundred thousand
// tiny lines does not cost the square of them.
const maxTableLines = 1000

// findTables are a region's tables, top to bottom. A table starts at a
// line split in two or more and goes on while the lines below are close
// (rowGap) and either split too or start right of the table's left edge
// (a wrapped cell); when what was gathered is not a table as a whole, up
// to two lines at each end are let go (a paragraph's last line above it,
// a note under it) before giving up at that line.
func findTables(reg []rline) []table {
	if len(reg) == 0 {
		return nil
	}
	var out []table
	for i := 0; i < len(reg); {
		if len(reg[i].segs) < 2 {
			i++
			continue
		}
		j, left := i+1, reg[i].segs[0].x0
		for ; j < min(len(reg), i+maxTableLines); j++ {
			prev, cur := reg[j-1].l, reg[j]
			if prev.y0-cur.l.y1 > rowGap*prev.h() {
				break
			}
			if len(cur.segs) >= 2 {
				left = min(left, cur.segs[0].x0)
				continue
			}
			if cur.segs[0].x0 < left+cur.l.h() {
				break
			}
		}
		if t, ok := bestTable(reg[i:j]); ok {
			t.from += i
			t.to += i
			out = append(out, t)
			i = t.to + 1
			continue
		}
		i++
	}
	return out
}

// bestTable is the largest table in block, letting go of up to two lines
// at either end.
func bestTable(block []rline) (table, bool) {
	for cut := 0; cut <= 4; cut++ {
		for a := 0; a <= min(cut, 2); a++ {
			b := cut - a
			if b > 2 || len(block)-a-b < 3 {
				continue
			}
			if t, ok := build(block[a : len(block)-b]); ok {
				t.from, t.to = a, len(block)-b-1
				return t, true
			}
		}
	}
	return table{}, false
}

// build reads lines as one table, if they are one (see the package's
// rules above).
func build(lines []rline) (table, bool) {
	if len(lines[0].segs) < 2 {
		return table{}, false
	}
	var spans [][2]float64
	split := 0
	for _, r := range lines {
		if len(r.segs) < 2 {
			continue
		}
		split++
		for _, s := range r.segs {
			spans = append(spans, [2]float64{s.x0, s.x1})
		}
	}
	if split < 3 {
		return table{}, false
	}
	slices.SortFunc(spans, func(a, b [2]float64) int { return cmp.Compare(a[0], b[0]) })
	cols := [][2]float64{spans[0]}
	for _, s := range spans[1:] {
		if c := &cols[len(cols)-1]; s[0] < c[1] {
			c[1] = max(c[1], s[1])
			continue
		}
		cols = append(cols, s)
	}
	if len(cols) < 2 {
		return table{}, false
	}
	// column is the one column a piece falls into, or -1.
	column := func(s seg) int {
		at := -1
		for c, col := range cols {
			if s.x0 < col[1] && s.x1 > col[0] {
				if at >= 0 {
					return -1
				}
				at = c
			}
		}
		return at
	}
	var (
		rows  [][]string
		words []*word
	)
	for i, r := range lines {
		cells := make([]string, len(cols))
		used := make([]bool, len(cols))
		for _, s := range r.segs {
			c := column(s)
			if c < 0 || used[c] {
				return table{}, false
			}
			used[c], cells[c] = true, s.text()
			words = append(words, s.words...)
		}
		if i == 0 || used[0] {
			rows = append(rows, cells)
			continue
		}
		last := rows[len(rows)-1]
		for c := range cells {
			if used[c] {
				last[c] = joinCell(last[c], cells[c])
			}
		}
	}
	if len(rows) < 3 {
		return table{}, false
	}
	for c := range cols {
		filled := 0
		for _, row := range rows {
			if row[c] != "" {
				filled++
			}
		}
		if filled < 2 {
			return table{}, false
		}
	}
	if len(cols) == 2 {
		if wordy(lines, column, 0) && wordy(lines, column, 1) {
			return table{}, false // two columns of text
		}
		list := true
		for _, row := range rows {
			if row[0] != "" && !listMarker.MatchString(row[0]) {
				list = false
				break
			}
		}
		if list {
			return table{}, false
		}
	}
	return table{rows: rows, words: words}, true
}

// wordy says whether the pieces of lines in column c hold four words or
// more on average, as a column of sentences does.
func wordy(lines []rline, column func(seg) int, c int) bool {
	pieces, words := 0, 0
	for _, r := range lines {
		for _, s := range r.segs {
			if column(s) == c {
				pieces++
				words += len(s.words)
			}
		}
	}
	return pieces > 0 && words >= 4*pieces
}

// joinCell adds a cell's next line to what it holds: after a space, or
// straight on after a word broken with a hyphen (JoinHyphens then joins
// it, or makes it a plain hyphen).
func joinCell(have, more string) string {
	switch {
	case have == "":
		return more
	case strings.HasSuffix(have, string(Hyphen)):
		return have + more
	}
	return have + " " + more
}

// markdown is the table as a Markdown table, its rows ending in "\r\n"
// as PDFium's lines do (none after the last).
func (t table) markdown() string {
	var b strings.Builder
	for i, row := range t.rows {
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString("|")
		for _, c := range row {
			b.WriteString(" " + strings.ReplaceAll(JoinHyphens(c), "|", `\|`) + " |")
		}
		if i == 0 {
			b.WriteString("\r\n|" + strings.Repeat(" --- |", len(row)))
		}
	}
	return b.String()
}

// replaceTables is PDFium's text with each table put in place of its
// words, with an empty line before and after it. A table is put in only
// where PDFium read its words together, whole lines of them: between its
// first and last character nothing but its words and spaces, and nothing
// else on the lines it starts and ends on. Otherwise the words stay as
// PDFium read them.
func (p *page) replaceTables(tables []table) string {
	type span struct {
		lo, hi int
		md     string
	}
	owner := make([]int32, len(p.chars))
	for ti, t := range tables {
		for _, w := range t.words {
			for c := w.first; c <= w.last; c++ {
				owner[c] = int32(ti + 1)
			}
		}
	}
	var spans []span
	for ti, t := range tables {
		lo, hi := len(p.chars), -1
		for _, w := range t.words {
			lo, hi = min(lo, w.first), max(hi, w.last)
		}
		ok := hi >= 0
		for c := lo; ok && c <= hi; c++ {
			r := p.chars[c].R
			ok = r == 0 || unicode.IsSpace(r) || owner[c] == int32(ti+1)
		}
		// Whole lines: back to a line break (or the start) and on to one
		// (or the end) over spaces only.
		for ok && lo > 0 && (p.chars[lo-1].R == ' ' || p.chars[lo-1].R == 0) {
			lo--
		}
		for ok && hi+1 < len(p.chars) && (p.chars[hi+1].R == ' ' || p.chars[hi+1].R == 0) {
			hi++
		}
		ok = ok && (lo == 0 || p.chars[lo-1].R == '\n')
		ok = ok && (hi+1 == len(p.chars) || p.chars[hi+1].R == '\r' || p.chars[hi+1].R == '\n')
		if ok {
			spans = append(spans, span{lo, hi, t.markdown()})
		}
	}
	slices.SortFunc(spans, func(a, b span) int { return cmp.Compare(a.lo, b.lo) })
	var b strings.Builder
	at := 0
	for _, s := range spans {
		for _, c := range p.chars[at:s.lo] {
			if c.R != 0 {
				b.WriteRune(c.R)
			}
		}
		if s.lo > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString(s.md)
		if s.hi+1 < len(p.chars) {
			b.WriteString("\r\n")
		}
		at = s.hi + 1
	}
	for _, c := range p.chars[at:] {
		if c.R != 0 {
			b.WriteRune(c.R)
		}
	}
	return b.String()
}

// allTables are the tables of every region of the page.
func (p *page) allTables(runs []run) []table {
	var out []table
	for _, reg := range p.regions(runs) {
		out = append(out, findTables(reg)...)
	}
	return out
}
