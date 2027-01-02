package pdflayout

import (
	"math"
	"strings"
)

// Two columns of text side by side. A stretch of lines is set in two
// columns when a white strip runs down it near the page's middle that no
// word crosses, and each side reads as text: most of its lines one piece
// reaching across most of the column (a table's columns are short pieces
// of uneven width). PDFium reads such a page in the order the file draws
// it; most files draw one column after the other, and their text is
// right as it is. Only when PDFium reads across (a line of its text holds
// words from both sides) is the page written again from where the words
// sit.

// run is a stretch of lines (from to to, indices in page.lines) set in
// two columns, with the white strip between them (g0 to g1).
type run struct {
	from, to int
	g0, g1   float64
}

// mid is the middle of the strip: what is left of it is the left column.
func (r run) mid() float64 { return (r.g0 + r.g1) / 2 }

// columnRuns are the page's stretches of two columns, top to bottom.
func (p *page) columnRuns() []run {
	var out []run
	for i := 0; i < len(p.lines); {
		if r, ok := p.runFrom(i); ok {
			out = append(out, r)
			i = r.to + 1
			continue
		}
		i++
	}
	return out
}

// runFrom is the stretch of two columns starting at line i, if there is
// one: line i's gap nearest the page's middle (within its middle half)
// and the lines below that leave a strip of it free, at least four lines
// in all (and at most maxTableLines, for the same reason as a table),
// both sides reading as text.
func (p *page) runFrom(i int) (run, bool) {
	l := p.lines[i]
	width, centre := p.x1-p.x0, (p.x0+p.x1)/2
	best := -1.0
	r := run{from: i, to: i}
	for k := 1; k < len(l.segs); k++ {
		a, b := l.segs[k-1].x1, l.segs[k].x0
		c := (a + b) / 2
		if c < p.x0+0.25*width || c > p.x0+0.75*width || b-a < gutterMin*l.h() {
			continue
		}
		if d := math.Abs(c - centre); best < 0 || d < best {
			best, r.g0, r.g1 = d, a, b
		}
	}
	if best < 0 {
		return run{}, false
	}
	for j := i + 1; j < min(len(p.lines), i+maxTableLines); j++ {
		prev, next := p.lines[j-1], p.lines[j]
		if prev.y0-next.y1 > runGap*prev.h() {
			break
		}
		g0, g1 := r.g0, r.g1
		for _, w := range next.words {
			if w.x1 <= g0 || w.x0 >= g1 {
				continue
			}
			// A word reaching into the strip narrows it from its side.
			if (w.x0+w.x1)/2 < (g0+g1)/2 {
				g0 = w.x1
			} else {
				g1 = w.x0
			}
		}
		if g1-g0 < gutterMin*next.h() {
			break
		}
		r.to, r.g0, r.g1 = j, g0, g1
	}
	return r, r.to-r.from+1 >= 4 && p.prose(r, true) && p.prose(r, false)
}

// prose says whether one side of a stretch reads as a column of text: at
// least three lines, at least 0.3 of the page's text wide, four lines in
// five one piece, three in five reaching across 0.7 of it, and four
// words a line or more on average (a table's column of short cells can
// fill its width too, but not with sentences).
func (p *page) prose(r run, left bool) bool {
	var sides [][]seg
	x0, x1 := math.Inf(1), math.Inf(-1)
	for j := r.from; j <= r.to; j++ {
		s := side(p.lines[j], r, left)
		if len(s) == 0 {
			continue
		}
		sides = append(sides, s)
		x0, x1 = min(x0, s[0].x0), max(x1, s[len(s)-1].x1)
	}
	if len(sides) < 3 || x1-x0 < 0.3*(p.x1-p.x0) {
		return false
	}
	one, full, words := 0, 0, 0
	for _, s := range sides {
		if len(s) == 1 {
			one++
		}
		for _, g := range s {
			words += len(g.words)
		}
		if s[len(s)-1].x1-s[0].x0 >= 0.7*(x1-x0) {
			full++
		}
	}
	return one*5 >= len(sides)*4 && full*5 >= len(sides)*3 && words >= 4*len(sides)
}

// side is a line's pieces on one side of a stretch's strip.
func side(l *line, r run, left bool) []seg {
	var out []seg
	for _, s := range l.segs {
		if (s.x1 <= r.mid()) == left {
			out = append(out, s)
		}
	}
	return out
}

// readAcross says whether PDFium read any stretch across its columns: a
// line of its text holding words from both sides.
func (p *page) readAcross(runs []run) bool {
	for _, r := range runs {
		for j := r.from; j <= r.to; j++ {
			left := map[int]bool{}
			for _, w := range p.lines[j].words {
				if w.x1 <= r.mid() {
					left[w.pline] = true
				}
			}
			for _, w := range p.lines[j].words {
				if w.x1 > r.mid() && left[w.pline] {
					return true
				}
			}
		}
	}
	return false
}

// rline is a line within a region: the whole line, or its part on one
// side of a stretch of two columns.
type rline struct {
	l    *line
	segs []seg
}

// regions are the page's parts in reading order: lines across the page
// as one region, and each stretch of two columns as its left side, then
// its right.
func (p *page) regions(runs []run) [][]rline {
	var (
		out  [][]rline
		full []rline
	)
	flush := func() {
		if len(full) > 0 {
			out = append(out, full)
			full = nil
		}
	}
	k := 0
	for i := 0; i < len(p.lines); {
		if k < len(runs) && runs[k].from == i {
			flush()
			r := runs[k]
			for _, left := range []bool{true, false} {
				var part []rline
				for j := r.from; j <= r.to; j++ {
					if s := side(p.lines[j], r, left); len(s) > 0 {
						part = append(part, rline{p.lines[j], s})
					}
				}
				out = append(out, part)
			}
			i, k = r.to+1, k+1
			continue
		}
		full = append(full, rline{p.lines[i], p.lines[i].segs})
		i++
	}
	flush()
	return out
}

// rebuild writes the page again from where its words sit, region by
// region in reading order: each line's words with a space between them,
// tables as Markdown with an empty line before and after. Lines end with
// "\r\n", as PDFium's do.
func (p *page) rebuild(runs []run) string {
	var parts []string
	for _, reg := range p.regions(runs) {
		tabs := findTables(reg)
		for i, t := 0, 0; i < len(reg); {
			if t < len(tabs) && tabs[t].from == i {
				parts = append(parts, "", tabs[t].markdown(), "")
				i = tabs[t].to + 1
				t++
				continue
			}
			var words []string
			for _, s := range reg[i].segs {
				words = append(words, s.text())
			}
			parts = append(parts, strings.Join(words, " "))
			i++
		}
	}
	// One empty line at most between parts, none at either end.
	var out []string
	for _, s := range parts {
		if s == "" && (len(out) == 0 || out[len(out)-1] == "") {
			continue
		}
		out = append(out, s)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\r\n")
}
