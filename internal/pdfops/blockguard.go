package pdfops

// The block guard: a last check, after the engine has rewritten an edited
// block and before anything is written back, that the save keeps what
// matters (docs/decisions.md, "The block guard"):
//
//   - nothing outside the block changes: every other line of the page is
//     still there, at the same place with the same text;
//   - the block's text is the text the person sent, letter for letter
//     (spaces, hyphens and the forms a font's ligatures read back as aside):
//     a save never loses or garbles a word;
//   - the block does not spill sideways over other text: a row that
//     reaches past the block's right edge may not cover another line.
//
// How the block itself is laid out (its rows, indents, justification, the
// rows it grows by) is the rewrite's to decide, and the person sees it in
// the draft before saving; text running into what is below it is the
// person's own choice at the block ("Runs into the text below"), so
// neither is refused here (Maintainer, 2026-11-26).
//
// It compares the page's lines as the engine lists them (text_lines:
// pen-position boxes in top-left points) before and after the edit.
//
// Those boxes are on the page as shown, so on a page shown turned (or in
// text set turned on its page) rows do not run left to right and down.
// The guard judges in the block's own reading frame (readingFrame): the
// quarter turn under which the block read in order before the edit. Read
// as upright, a good save of a paragraph on a page turned a quarter was
// refused: its rows, side by side on the page, read back out of order.

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"hearth/internal/fault"
	"hearth/internal/pdfengine"
)

// ErrLayoutChanged refuses a block edit whose rewrite would change text
// outside the block, lose or garble the typed text, or spill over other
// text. Nothing is saved.
var ErrLayoutChanged = fault.Conflict("layout_changed", "This edit could not be saved as typed. Nothing was changed.")

// guardTol is how far (points) a line may stand from where it was and
// still count as the same place: well under a letter's width, well over
// the engine's rounding.
const guardTol = 0.35

// listedLine is one line of text_lines' answer.
type listedLine struct {
	Line int        `json:"line"`
	Rect [4]float64 `json:"rect"`
	Text string     `json:"text"`
}

// rowedParagraph is a paragraph of text_paragraphs' answer with its rows
// (each row the numbers of its lines in text_lines).
type rowedParagraph struct {
	Paragraph int     `json:"paragraph"`
	Rows      [][]int `json:"rows"`
}

// guardSteps are the steps the guard reads around one block edit, by
// their index in the job: the page's lines and paragraphs before, and its
// lines after.
type guardSteps struct {
	linesBefore, parasBefore, linesAfter int
}

// lineList decodes a text_lines answer.
func lineList(rep *pdfengine.Report, i int) ([]listedLine, error) {
	var v struct {
		Lines []listedLine `json:"lines"`
	}
	err := rep.First(i, &v)
	return v.Lines, err
}

// guardBlock checks one block edit (c) in the report.
func guardBlock(rep *pdfengine.Report, c blockCheck) error {
	g := c.guard
	before, err := lineList(rep, g.linesBefore)
	if err != nil {
		return err
	}
	var paras struct {
		Paragraphs []rowedParagraph `json:"paragraphs"`
	}
	if err := rep.First(g.parasBefore, &paras); err != nil {
		return err
	}
	after, err := lineList(rep, g.linesAfter)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(paras.Paragraphs, func(p rowedParagraph) bool { return p.Paragraph == c.paragraph })
	if i < 0 {
		return ErrBlockMoved
	}
	inBlock := map[int]bool{}
	for _, r := range paras.Paragraphs[i].Rows {
		for _, n := range r {
			inBlock[n] = true
		}
	}
	byLine := map[int]listedLine{}
	for _, l := range before {
		byLine[l.Line] = l
	}
	// Each paragraph's lines in the engine's reading order (its rows).
	inOrder := func(p rowedParagraph) []listedLine {
		var ls []listedLine
		for _, r := range p.Rows {
			for _, n := range r {
				if l, ok := byLine[n]; ok {
					ls = append(ls, l)
				}
			}
		}
		return ls
	}
	var old, others []listedLine
	page := make([][]listedLine, 0, len(paras.Paragraphs))
	for k, p := range paras.Paragraphs {
		ls := inOrder(p)
		page = append(page, ls)
		if k == i {
			old = ls
		}
	}
	for _, l := range before {
		if !inBlock[l.Line] {
			others = append(others, l)
		}
	}
	q := readingFrame(old, page)
	return judgeBlock(turnedLines(old, q), turnedLines(others, q), turnedLines(after, q), c.text)
}

// readingFrame is the quarter turn (0 to 3, clockwise as the page is
// shown) of a block's reading frame: turned back by it (turned), the
// block's rows run left to right and follow each other downwards. block
// is the block's lines in reading order, page every paragraph's of its
// page (the block's among them).
//
// Which way the rows lie is the shape of the block's lines (a line of
// text is longer than it is high); which end they start from is the order
// the block read in before the edit. A block of one line has neither:
// it takes the way the page's lines lie and the order most of the page's
// paragraphs lying that way read in.
func readingFrame(block []listedLine, page [][]listedLine) int {
	// One line alone says too little (a short one, "a.", is higher than
	// it is long): then the page's lines say which way text lies.
	lie := block
	if len(block) < 2 {
		lie = slices.Concat(page...)
	}
	upright := 0
	if sideways(lie) {
		upright = 1
	}
	flipped := upright + 2
	if len(block) > 1 {
		if reads(block, upright) != reads(block, flipped) {
			if reads(block, upright) {
				return upright
			}
			return flipped
		}
	}
	votes := 0
	for _, p := range page {
		if len(p) < 2 || sideways(p) != (upright == 1) || reads(p, upright) == reads(p, flipped) {
			continue
		}
		if reads(p, upright) {
			votes++
		} else {
			votes--
		}
	}
	if votes < 0 {
		return flipped
	}
	return upright
}

// sideways says whether lines run up or down the page as shown: they are
// higher than they are long, taken together.
func sideways(lines []listedLine) bool {
	var w, h float64
	for _, l := range lines {
		w += l.Rect[2] - l.Rect[0]
		h += l.Rect[3] - l.Rect[1]
	}
	return h > w
}

// reads says whether lines, given in reading order, are in that order in
// the frame turned by q quarters: each row under the one before, each
// line of a row right of the one before.
func reads(lines []listedLine, q int) bool {
	t := turnedLines(lines, q)
	for k := 1; k < len(t); k++ {
		if readingOrder(t[k-1], t[k]) > 0 {
			return false
		}
	}
	return true
}

// readingOrder orders two lines of an upright frame as they are read:
// rows top to bottom (lines whose feet are within half a line's height
// are one row), each left to right.
func readingOrder(a, b listedLine) int {
	if math.Abs(a.Rect[3]-b.Rect[3]) > (a.Rect[3]-a.Rect[1])*0.5 {
		return cmp.Compare(a.Rect[3], b.Rect[3])
	}
	return cmp.Compare(a.Rect[0], b.Rect[0])
}

// turnedLines are lines with their boxes turned back by q quarters
// (turned), in a new list.
func turnedLines(lines []listedLine, q int) []listedLine {
	if q == 0 {
		return lines
	}
	out := make([]listedLine, len(lines))
	for k, l := range lines {
		l.Rect = turned(l.Rect, q)
		out[k] = l
	}
	return out
}

// turned is a box of the page as shown, in the frame of text that reads
// after q quarter turns clockwise (1: down the page, 2: right to left and
// upside down, 3: up the page): there that text reads left to right and
// its rows go down. Only how boxes lie to each other matters to the
// guard, so the frame's origin is the page's.
func turned(r [4]float64, q int) [4]float64 {
	switch q {
	case 1:
		return [4]float64{r[1], -r[2], r[3], -r[0]}
	case 2:
		return [4]float64{-r[2], -r[3], -r[0], -r[1]}
	case 3:
		return [4]float64{-r[3], r[0], -r[1], r[2]}
	}
	return r
}

// judgeBlock holds a rewrite to the guard: old are the block's lines
// before, others the page's other lines before, after all the page's lines
// after, text what the person sent. The boxes are in the block's reading
// frame (readingFrame): rows left to right, one under the other.
func judgeBlock(old, others, after []listedLine, text string) error {
	// Every other line is found unchanged; what is left over is the block.
	rest := slices.Clone(after)
	for _, l := range others {
		k := slices.IndexFunc(rest, func(a listedLine) bool { return a.Text == l.Text && sameBox(a.Rect, l.Rect, 0.01) })
		if k < 0 {
			return ErrLayoutChanged
		}
		rest = slices.Delete(rest, k, k+1)
	}
	// The block reads back as the text sent, in reading order: rows top
	// to bottom, each left to right.
	slices.SortStableFunc(rest, readingOrder)
	var got strings.Builder
	for _, l := range rest {
		got.WriteString(l.Text)
	}
	if readBack(got.String()) != readBack(text) {
		return ErrLayoutChanged
	}
	// No row spills sideways over another line.
	edge := math.Inf(-1)
	for _, l := range old {
		edge = max(edge, l.Rect[2])
	}
	for _, l := range rest {
		if l.Rect[2] <= edge+guardTol {
			continue
		}
		for _, o := range others {
			if overlaps(l.Rect, o.Rect) {
				return ErrLayoutChanged
			}
		}
	}
	return nil
}

// readBack is text as compared after a save: its letters (letters) in
// compatibility form, so a ligature the font draws for "fi" reads as the
// two letters typed, without the characters that draw nothing (control
// characters, zero-width spaces and joiners): a rewrite may leave out
// InDesign's "indent to here" (U+0007), which no font has a code for
// (patch 0015).
func readBack(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || (r >= 0x200b && r <= 0x200f) || r == 0x2060 || r == 0xfeff {
			return -1
		}
		return r
	}, letters(norm.NFKC.String(s)))
}

// sameBox says whether two boxes agree to within tol on every side.
func sameBox(a, b [4]float64, tol float64) bool {
	for k := range a {
		if math.Abs(a[k]-b[k]) > tol {
			return false
		}
	}
	return true
}

// overlaps says whether two boxes share more than an edge.
func overlaps(a, b [4]float64) bool {
	return a[0] < b[2]-guardTol && b[0] < a[2]-guardTol && a[1] < b[3]-guardTol && b[1] < a[3]-guardTol
}
