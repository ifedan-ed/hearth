package docx

import (
	"fmt"
	"math"
	"strings"
	"unicode"

	"hearth/internal/reports/spec"
	"hearth/internal/slides/fonts"
)

// The page, in points: A4 with the margins Word's own report templates
// use, so the measures here are the page the file is opened on.
const (
	pageW      = 595.3
	pageH      = 841.9
	marginX    = 65.2 // 1304 twips
	marginY    = 70.9 // 1418 twips
	textW      = pageW - 2*marginX
	textH      = pageH - 2*marginY
	bodySize   = 11.0
	cellSize   = 10.0
	cellPad    = 5.0 // each side (100 twips)
	figureMost = 0.55 * textH
)

// A report's words are measured in the faces it names (Calibri, measured
// in Carlito, its metric twin, as presentations are): what Hearth Office
// and Word lay the text out in.
var (
	bodyFace = fonts.SansRegular
	boldFace = fonts.SansBold
)

// Problem is something of a section that would not sit inside the page,
// worded for the model that wrote it.
type Problem struct {
	Section, Block int
	What           string
}

func (p Problem) String() string {
	return fmt.Sprintf("section %d block %d %s", p.Section, p.Block, p.What)
}

// Fit is every place section n (from 1) of r would not sit inside the
// page: a word wider than its line (a web address in a paragraph, a long
// name in a table's column), or a table whose columns cannot all hold
// their widest word side by side. Nothing is shrunk or cut to make it fit:
// the model is told what to change. Figures and pictures are scaled to
// the page by the writer, so they always fit.
func Fit(s spec.Section, n int) []Problem {
	var out []Problem
	for i, b := range s.Blocks {
		at := func(format string, args ...any) {
			out = append(out, Problem{Section: n, Block: i + 1, What: fmt.Sprintf("("+string(b.Kind)+") "+format, args...)})
		}
		switch b.Kind {
		case spec.KindParagraph, spec.KindQuote:
			if w, word := widest(bodyFace, b.Text, bodySize); w > textW {
				at("has the word %q, %.0f pt wide, and a line is %.0f pt; break it or leave it out", word, w, textW)
			}
		case spec.KindBullets, spec.KindNumbered:
			for j, it := range b.Items {
				if w, word := widest(bodyFace, it, bodySize); w > textW-36 {
					at("item %d has the word %q, %.0f pt wide, and a line is %.0f pt; break it or leave it out", j+1, word, w, textW-36)
				}
			}
		case spec.KindTable:
			if _, bad := columns(b); bad != "" {
				at("%s", bad)
			}
		}
	}
	return out
}

// widest is text's widest word (a run between spaces) at size, and its
// width in points.
func widest(face fonts.Face, text string, size float64) (float64, string) {
	best, word := 0.0, ""
	for _, w := range strings.FieldsFunc(text, unicode.IsSpace) {
		if x := fonts.Width(face, w, size); x > best {
			best, word = x, w
		}
	}
	return best, word
}

// columns are a table's column widths in points, filling the text width:
// each at least its widest word (with the cell's padding), the room left
// shared by how much text each column holds, so a column of long cells
// gets the most. bad says why there are none: the widest words alone
// are wider than the page.
func columns(b spec.Block) ([]float64, string) {
	n := len(b.Header)
	least := make([]float64, n)
	words := make([]string, n)
	want := make([]float64, n)
	for c := range n {
		cells := []string{b.Header[c]}
		for _, r := range b.Rows {
			if c < len(r) {
				cells = append(cells, r[c])
			}
		}
		for k, t := range cells {
			face := bodyFace
			if k == 0 {
				face = boldFace
			}
			w, word := widest(face, t, cellSize)
			// The office programs measure a little wider than the fonts'
			// advances (kerning off, a border's width, rounding to their
			// own units): LibreOffice broke "Colonies" in a column measured
			// to the point. A tenth more and two points keep a word whole.
			if need := w*1.1 + 2 + 2*cellPad; need > least[c] {
				least[c], words[c] = need, word
			}
			want[c] = max(want[c], fonts.Width(face, t, cellSize)+2*cellPad)
		}
	}
	sum := 0.0
	for _, l := range least {
		sum += l
	}
	if sum > textW {
		widest := 0
		for c := range least {
			if least[c] > least[widest] {
				widest = c
			}
		}
		return nil, fmt.Sprintf("is wider than the page: its %d columns' longest words need %.0f pt side by side and the page is %.0f pt; "+
			"column %d's %q is the widest (%.0f pt): use shorter words or an abbreviation there, or fewer columns", n, sum, textW, widest+1, words[widest], least[widest])
	}
	// Share the room left by what each column would take on one line,
	// above its least.
	extra, spare := 0.0, textW-sum
	for c := range n {
		extra += max(want[c]-least[c], 0)
	}
	out := make([]float64, n)
	for c := range n {
		out[c] = least[c]
		if extra > 0 {
			out[c] += spare * max(want[c]-least[c], 0) / extra
		} else {
			out[c] += spare / float64(n)
		}
	}
	return out, ""
}

// placed is a picture's size on the page, in points: its own shape,
// as wide as the text at most and at most figureMost high.
func placed(img spec.Image) (w, h float64) {
	if img.Width <= 0 || img.Height <= 0 {
		return textW, textW * 9 / 16
	}
	w = textW
	h = w * float64(img.Height) / float64(img.Width)
	if h > figureMost {
		h = figureMost
		w = h * float64(img.Width) / float64(img.Height)
	}
	return math.Round(w*10) / 10, math.Round(h*10) / 10
}
