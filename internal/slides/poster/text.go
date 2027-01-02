package poster

import (
	"encoding/xml"
	"strconv"
	"strings"
	"unicode"

	"hearth/internal/slides/fonts"
)

// faceOf is the presentations' face for a heading in a serif theme
// (serif) or not, bold or regular.
func faceOf(serif, bold bool) fonts.Face {
	family := fonts.Sans
	if serif {
		family = fonts.Serif
	}
	return family.Style(bold, false)
}

// font is a face at a size, measured with the presentations' own metrics.
type font struct {
	face fonts.Face
	size float64
}

// leading is the space between baselines as a share of a single-spaced
// line: a poster is read at a distance and in blocks, so it is set a
// little looser than a slide's single spacing.
const leading = 1.16

func (f font) width(s string) float64 { return fonts.Width(f.face, s, f.size) }

// lineHeight is the distance from one baseline to the next.
func (f font) lineHeight() float64 {
	line, _ := fonts.Metrics(f.face)
	return line * f.size * leading
}

// ascent is the baseline's distance below a line box's top, with the
// leading's extra split above and below the line.
func (f font) ascent() float64 {
	line, ascent := fonts.Metrics(f.face)
	return ascent*f.size + (leading-1)*line*f.size/2
}

// blockHeight is n lines' height.
func (f font) blockHeight(n int) float64 { return float64(n) * f.lineHeight() }

// wrap breaks text into lines no wider than w, greedily, at spaces, and
// between the characters of a script without them (fonts.BreaksBetween).
// A word wider than w on its own is returned as tooWide (the first such), and the
// lines are then not to be used: a poster never breaks a word, and never
// draws one past its column.
func wrap(text string, f font, w float64) (lines []string, tooWide string) {
	words := strings.Fields(text)
	space := f.width(" ")
	var line strings.Builder
	lineW := 0.0
	parts, opens := make([]string, 0, len(words)), make([]bool, 0, len(words)) // opens: begins a word
	for _, word := range words {
		start, prev := 0, rune(0)
		for i, r := range word {
			if i > 0 && fonts.BreaksBetween(prev, r) {
				parts, opens = append(parts, word[start:i]), append(opens, start == 0)
				start = i
			}
			prev = r
		}
		parts, opens = append(parts, word[start:]), append(opens, start == 0)
	}
	for i, word := range parts {
		ww, space := f.width(word), space
		if !opens[i] {
			space = 0
		}
		if ww > w {
			return nil, word
		}
		switch {
		case line.Len() == 0:
			line.WriteString(word)
			lineW = ww
		case lineW+space+ww <= w:
			if opens[i] {
				line.WriteByte(' ')
			}
			line.WriteString(word)
			lineW += space + ww
		default:
			lines = append(lines, line.String())
			line.Reset()
			line.WriteString(word)
			lineW = ww
		}
	}
	if line.Len() > 0 {
		lines = append(lines, line.String())
	}
	return lines, ""
}

// num writes a coordinate with at most two decimals: shorter SVG, and no
// position finer than a hundredth of a pixel means anything.
func num(v float64) string {
	return strconv.FormatFloat(float64(int64(v*100+sign(v)*0.5))/100, 'f', -1, 64)
}

func sign(v float64) float64 {
	if v < 0 {
		return -1
	}
	return 1
}

// escape is text as SVG character data or an attribute value, without
// what XML cannot hold (Check refuses control characters; this keeps a
// missed one from breaking the document).
func escape(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
