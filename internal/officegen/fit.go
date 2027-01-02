package officegen

import (
	"strconv"
	"strings"
)

// Fitting a slide's text to its box. A presentation made from Markdown
// has no one to look at it before it is shown: a body that runs past the
// bottom of the slide is cut off in some engines and only shrunk by
// others, so the deck looks broken where the text is long. The text is
// therefore measured here, as the blank presentation's master lays it
// out (Arial, its sizes, indents, line spacing and space before each
// level), and a slide that would not fit is shrunk a step, or split over
// further slides of the same title when shrinking more would make it
// hard to read. The measure is an estimate (Arial's advance widths, word
// wrapping as the engines do it) with a margin, so it errs towards
// space left over.

// The content placeholder of "Title and Content" in the blank (EMU less
// its insets, in points).
const (
	bodyW = (10515600 - 2*91440) / 12700.0 // 813.6 pt
	bodyH = (4351338 - 2*45720) / 12700.0  // 335.4 pt
	// margin: what the estimate leaves for engines that wrap a little
	// earlier (font substitution, kerning).
	margin = 0.94
	// lineGap is Arial's line height (ascent and descent, 1.117 em) at
	// the master's line spacing (90 %).
	lineGap = 1.117 * 0.9
)

// level is a body level's size, left margin and space before (points),
// from the master's body style.
type level struct{ size, marL, before float64 }

var levels = []level{{28, 18, 10}, {24, 54, 5}, {20, 90, 5}, {18, 126, 5}, {18, 162, 5}}

func levelOf(l int) level { return levels[min(max(l, 0), len(levels)-1)] }

// scales are the font scales a body may be shrunk to (normAutofit's
// fontScale, in thousandths of a percent, PowerPoint's own steps). A
// body that needs more than the last is split instead, so no slide's
// text gets small.
var scales = []int{100000, 92500, 85000}

// Arial's advance widths (Helvetica's metrics, which Liberation Sans
// shares) for the printable ASCII characters, space to tilde, in
// thousandths of an em; other characters take avgWidth, wide scripts a
// whole em.
var advRegular, advBold = widths(
	"278 278 355 556 556 889 667 191 333 333 389 584 278 333 278 278 556 556 556 556 556 556 556 556 556 556 278 278 584 584 584 556 " +
		"1015 667 667 722 722 667 611 778 722 278 500 667 556 833 722 778 667 778 722 667 611 722 667 944 667 667 611 278 278 278 469 556 " +
		"333 556 556 500 556 556 278 556 556 222 222 500 222 833 556 556 556 556 333 500 278 556 500 722 500 500 500 334 260 334 584"),
	widths(
		"278 333 474 556 556 889 722 238 333 333 389 584 278 333 278 278 556 556 556 556 556 556 556 556 556 556 333 333 584 584 584 611 " +
			"975 722 722 722 722 667 611 778 722 278 556 722 611 833 722 778 667 778 722 667 611 722 667 944 667 667 611 333 278 333 584 556 " +
			"333 556 611 556 611 556 333 611 611 278 278 556 278 889 611 611 611 611 389 556 333 611 556 778 556 556 500 389 280 389 584")

const avgWidth = 556

func widths(s string) []int {
	var out []int
	for _, f := range strings.Fields(s) {
		n, _ := strconv.Atoi(f)
		out = append(out, n)
	}
	return out
}

// widthOf is a character's advance in thousandths of an em.
func widthOf(r rune, bold bool) int {
	if r >= 32 && r <= 126 {
		if bold {
			return advBold[r-32]
		}
		return advRegular[r-32]
	}
	switch {
	case r == '—' || r == '…':
		return 1000
	case r == '–' || r == '•':
		return 556
	case r == '‘' || r == '’':
		return 222
	case r == '“' || r == '”':
		return 333
	case r >= 0x1100 && r <= 0x115F, r >= 0x2E80 && r <= 0xA4CF, r >= 0xAC00 && r <= 0xD7A3, r >= 0xF900 && r <= 0xFAFF, r >= 0xFF00 && r <= 0xFF60:
		return 1000 // CJK and other wide scripts
	}
	return avgWidth
}

// word is a piece of a paragraph between spaces, measured in em
// thousandths, with the space after it; br is a line break.
type word struct {
	w, space int
	br       bool
}

// words breaks a paragraph's runs into measured words (bold wider, code
// monospaced at 600).
func words(ss []span) []word {
	var out []word
	cur, open := word{}, false
	flush := func() {
		if open {
			out = append(out, cur)
		}
		cur, open = word{}, false
	}
	for _, s := range ss {
		if s.br {
			flush()
			out = append(out, word{br: true})
			continue
		}
		for _, r := range s.text {
			w := widthOf(r, s.bold)
			if s.code {
				w = 600
			}
			if r == ' ' || r == '\t' || r == '\n' {
				if open {
					cur.space = w
					flush()
				}
				continue
			}
			cur.w += w
			open = true
		}
	}
	flush()
	return out
}

// lineCount is how many lines a paragraph's words take in a width (em
// thousandths), wrapped at spaces as the engines do; a word longer than
// a line is broken where the line ends. No line is taken as narrower
// than one wide character: a table of very many columns leaves its cells
// less than their insets, and a width below zero would never be filled.
func lineCount(ws []word, width float64) int {
	width = max(width, 1000)
	n, x := 1, 0.0
	for _, w := range ws {
		if w.br {
			n, x = n+1, 0
			continue
		}
		ww := float64(w.w)
		if x > 0 && x+ww > width {
			n, x = n+1, 0
		}
		for ww > width {
			n++
			ww -= width
		}
		x += ww + float64(w.space)
	}
	return n
}

// marginOf is where a paragraph's text starts (points), as bodyShape
// writes it.
func marginOf(p slidePara) float64 {
	switch {
	case p.cont:
		return levelOf(p.lvl).marL
	case p.bullet && p.num > 0:
		return 36 * float64(p.lvl+1)
	case p.bullet:
		return levelOf(p.lvl).marL
	}
	return 36 * float64(p.lvl)
}

// paraHeight is a body paragraph's height in points at a font scale
// (a fraction), with the space before it.
func paraHeight(p slidePara, scale float64) float64 {
	lv := levelOf(p.lvl)
	size := lv.size * scale
	width := (bodyW*margin - marginOf(p)) / size * 1000
	return lv.before + float64(lineCount(words(p.ss), width))*size*lineGap
}

// bodyHeight is a body's height in points at a font scale.
func bodyHeight(ps []slidePara, scale float64) float64 {
	h := 0.0
	for _, p := range ps {
		h += paraHeight(p, scale)
	}
	return h
}

// fits says whether a body fits its box at a font scale.
func fits(ps []slidePara, scale float64) bool { return bodyHeight(ps, scale) <= bodyH*margin }

// fit lays one slide's body out: as it is when it fits, shrunk a step
// or two when that is enough, else split into the fewest slides that
// each fit at full size, as even as the paragraphs allow. A paragraph
// taller than a slide on its own is cut between words. The slides after
// the first carry the title with "(continued)"; the speaker notes stay
// with the first.
func fit(s slide) []slide {
	if len(s.body) == 0 {
		return []slide{s}
	}
	for _, sc := range scales {
		if fits(s.body, float64(sc)/100000) {
			s.scale = sc
			return []slide{s}
		}
	}
	var paras []slidePara
	for _, p := range s.body {
		paras = append(paras, cutTall(p)...)
	}
	parts := group(paras)
	out := make([]slide, len(parts))
	for i, part := range parts {
		out[i] = slide{title: s.title, body: part, scale: 100000}
		if i == 0 {
			out[i].notes = s.notes
		} else {
			out[i].title = continued(s.title)
		}
	}
	return out
}

// continued is a slide title that goes on from the one before.
func continued(t string) string { return strings.TrimSuffix(t, " (continued)") + " (continued)" }

// group puts paragraphs on the fewest slides that fit at full size,
// then evens them out: each slide is filled to about the average
// height, so a long list does not end with one line alone.
func group(ps []slidePara) [][]slidePara {
	limit := bodyH * margin
	greedy := fill(ps, limit)
	if len(greedy) < 2 {
		return greedy
	}
	even := fill(ps, min(limit, bodyHeight(ps, 1)/float64(len(greedy))*1.12))
	if len(even) == len(greedy) {
		return even
	}
	return greedy
}

// fill fills slides up to a height, in order. A slide does not begin
// with an item's sub-items when the item can go over with them.
func fill(ps []slidePara, limit float64) [][]slidePara {
	var out [][]slidePara
	var cur []slidePara
	h := 0.0
	for _, p := range ps {
		ph := paraHeight(p, 1)
		if len(cur) > 0 && h+ph > limit {
			cut := len(cur)
			if p.lvl > 0 || p.cont {
				// Back to the item these sub-items (or this item's
				// continuation) belong to.
				j := len(cur) - 1
				for j > 0 && (cur[j].lvl > 0 || cur[j].cont) {
					j--
				}
				if j > 0 && bodyHeight(cur[j:], 1)+ph <= limit {
					cut = j
				}
			}
			out = append(out, cur[:cut])
			cur = append([]slidePara(nil), cur[cut:]...)
			h = bodyHeight(cur, 1)
		}
		cur = append(cur, p)
		h += ph
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// cutTall cuts a paragraph too tall for a slide into pieces that fit,
// between words; the pieces after the first go on as text of the same
// item (no second bullet or number).
func cutTall(p slidePara) []slidePara {
	if fits([]slidePara{p}, 1) {
		return []slidePara{p}
	}
	// One span per word, its marks kept, so bold stays bold across a cut.
	var ws []span
	for _, s := range p.ss {
		if s.br {
			ws = append(ws, s)
			continue
		}
		for _, f := range strings.SplitAfter(s.text, " ") {
			if f != "" {
				ws = append(ws, with(s, f))
			}
		}
	}
	var out []slidePara
	cur := p
	cur.ss = nil
	for _, s := range ws {
		try := cur
		try.ss = append(append([]span(nil), cur.ss...), s)
		if len(cur.ss) > 0 && !fits([]slidePara{try}, 1) {
			cur.ss = merged(cur.ss)
			out = append(out, cur)
			cur = slidePara{lvl: p.lvl, cont: p.bullet, ss: []span{s}}
			continue
		}
		cur = try
	}
	cur.ss = merged(cur.ss)
	return append(out, cur)
}
