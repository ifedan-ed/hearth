package pdfdetect

// Finding the thin lines and empty boxes drawn on a page, from the page's
// picture: the lines a form puts under "Signature", rows of underscores
// or dots, the borders of cells and boxes. A scan's lines are found the
// same way.

import (
	"image"
	"image/color"
)

// Shape limits, in points.
const (
	// minRule is the shortest line taken as a place to write on (an
	// initials line is about this long; a letter's stroke never is).
	minRule = 24
	// maxThick is the thickest line counted as a rule rather than a
	// filled bar or a shaded block.
	maxThick = 3.5
	// minBox is the smallest side of an empty box (an initials box).
	minBox = 10
)

// gray is a page picture as one byte per pixel (0 black, 255 white), read
// once so the scans below index a slice rather than call At.
type gray struct {
	w, h int
	pix  []uint8
}

func toGray(img image.Image) gray {
	b := img.Bounds()
	g := gray{w: b.Dx(), h: b.Dy(), pix: make([]uint8, b.Dx()*b.Dy())}
	if src, ok := img.(*image.Gray); ok && src.Stride == g.w {
		copy(g.pix, src.Pix)
		return g
	}
	for y := 0; y < g.h; y++ {
		for x := 0; x < g.w; x++ {
			g.pix[y*g.w+x] = color.GrayModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.Gray).Y
		}
	}
	return g
}

// Stop says that the analysis has had its time, or that nobody waits for
// it any more. The analysis runs in the server on files anyone may have
// made, and its searches compare lines with lines: a page of nothing but
// dashes would keep it busy for hours. nil never stops.
type Stop func() bool

func (s Stop) now() bool { return s != nil && s() }

// maxMarks is the most lines in one direction, or lines of text, a page
// may have and still be searched: more than a hundred times a dense
// form's or drawing's.
const maxMarks = 20_000

// Shapes are the lines and boxes drawn on a page, in points.
type Shapes struct {
	// Rules are thin horizontal lines; VRules thin vertical ones (column
	// and cell sides).
	Rules, VRules []Rect
	// Cells are the rectangles the lines close (table cells, boxes);
	// Boxes are the cells with nothing inside.
	Cells, Boxes []Rect
}

// FindRules finds the lines and boxes drawn on a page drawn
// at dpi. dark is the grey level below which a pixel counts as ink (a
// little higher for drawn pages, where a thin rule is anti-aliased to
// grey; lower for scans, whose paper is not white). Answers in points.
func FindRules(img image.Image, dpi float64, dark uint8) Shapes {
	return NewPicture(img, dpi, dark).Shapes()
}

// Shapes finds the lines and boxes in the picture (FindRules).
func (p *Picture) Shapes() Shapes {
	g, pt, dark := p.g, p.pt, p.dark
	thickPx := int(maxThick/pt + 0.5)
	hs := runs(g, dark, true, int(minRule/pt), thickPx, p.Stop)
	vs := runs(g, dark, false, int(minBox/pt), thickPx, p.Stop)
	var sh Shapes
	for _, r := range hs {
		sh.Rules = append(sh.Rules, scale(r, pt))
	}
	for _, v := range vs {
		sh.VRules = append(sh.VRules, scale(v, pt))
	}
	for _, b := range rectangles(hs, vs, int(minBox/pt), p.Stop) {
		if p.Stop.now() {
			break
		}
		sh.Cells = append(sh.Cells, scale(b, pt))
		if empty(g, b, dark) {
			sh.Boxes = append(sh.Boxes, scale(b, pt))
		}
	}
	if p.Stop.now() {
		return Shapes{} // half a page's lines would name wrong places
	}
	return sh
}

// pxRect is a box in pixels.
type pxRect struct{ x0, y0, x1, y1 int }

func scale(r pxRect, pt float64) Rect {
	return Rect{float64(r.x0) * pt, float64(r.y0) * pt, float64(r.x1+1) * pt, float64(r.y1+1) * pt}
}

// runs finds the thin straight lines of ink in one direction: horizontal
// (along rows) or vertical (along columns), at least minLen pixels long.
// Gaps of a few pixels are bridged, so dotted lines and dashes count, as
// long as at least half of the line is ink. A run counts only if the
// pixels a few rows away on both sides are mostly paper: that keeps
// letters, underlined words with descenders and filled bars out.
// Consecutive rows (a rule two pixels thick) merge into one line, and a
// line thicker than maxThickPx after merging is dropped (a bar).
func runs(g gray, dark uint8, horizontal bool, minLen, maxThickPx int, stop Stop) []pxRect {
	along, across := g.w, g.h
	if !horizontal {
		along, across = g.h, g.w
	}
	ink := func(a, c int) bool {
		if c < 0 || c >= across || a < 0 || a >= along {
			return false
		}
		if horizontal {
			return g.pix[c*g.w+a] < dark
		}
		return g.pix[a*g.w+c] < dark
	}
	const gap = 4 // bridged pixels (dots of a dotted line, dashes)
	thick := 3    // rows of ink one line may be
	var found []pxRect
	for c := 0; c < across && !stop.now(); c++ {
		a := 0
		for a < along {
			if !ink(a, c) {
				a++
				continue
			}
			start, last, inked := a, a, 0
			for a < along && a-last <= gap {
				if ink(a, c) {
					last = a
					inked++
				}
				a++
			}
			n := last - start + 1
			if n < minLen || inked*2 < n {
				continue
			}
			// Thin: within reach on each side the line gives way to paper.
			// A solid line may be a few pixels thick (a 2 pt rule); a
			// broken one (dots, dashes) must be a pixel or two, since a
			// row through a word of small bold letters is broken too and
			// several pixels thick.
			up, ok1 := paperBeside(ink, start, last, c, -1, thick)
			down, ok2 := paperBeside(ink, start, last, c, 1, thick)
			if !ok1 || !ok2 || (inked*100 < n*85 && up+down > 3) {
				continue
			}
			found = append(found, orient(horizontal, start, last, c))
		}
	}
	merged := merge(found, horizontal)
	if len(merged) > maxMarks {
		return nil
	}
	var thin []pxRect
	for _, l := range join(merged, horizontal, stop) {
		if (horizontal && l.y1-l.y0 < maxThickPx) || (!horizontal && l.x1-l.x0 < maxThickPx) {
			thin = append(thin, l)
		}
	}
	return thin
}

// paperBeside says whether the line at c, followed on the side dir, ends
// in paper within thick rows: each row out from c is either still the
// line (at least half ink, a rule drawn several pixels thick) or paper
// (at most a sixth ink). A row in between, partly ink, is a letter's
// strokes: the run was a row through text, not a rule.
//
// It answers how many rows out the paper starts.
func paperBeside(ink func(a, c int) bool, start, last, c, dir, thick int) (int, bool) {
	n := last - start + 1
	for k := 1; k <= thick+1; k++ {
		inked := 0
		for a := start; a <= last; a++ {
			if ink(a, c+dir*k) {
				inked++
			}
		}
		switch {
		case inked*6 <= n:
			return k, true
		case inked*2 < n:
			return k, false
		}
	}
	return 0, false
}

func orient(horizontal bool, start, last, c int) pxRect {
	if horizontal {
		return pxRect{start, c, last, c}
	}
	return pxRect{c, start, c, last}
}

// merge joins lines on neighbouring rows (or columns) that overlap along
// most of their length: one rule drawn two or three pixels thick.
func merge(ls []pxRect, horizontal bool) []pxRect {
	var out []pxRect
	for _, l := range ls {
		joined := false
		for i := len(out) - 1; i >= 0 && i >= len(out)-40; i-- {
			o := &out[i]
			if horizontal {
				if l.y0-o.y1 <= 1 && l.y0 >= o.y0 && overlap1(o.x0, o.x1, l.x0, l.x1) {
					o.x0, o.x1, o.y1 = min(o.x0, l.x0), max(o.x1, l.x1), l.y1
					joined = true
					break
				}
			} else if l.x0-o.x1 <= 1 && l.x0 >= o.x0 && overlap1(o.y0, o.y1, l.y0, l.y1) {
				o.y0, o.y1, o.x1 = min(o.y0, l.y0), max(o.y1, l.y1), l.x1
				joined = true
				break
			}
		}
		if !joined {
			out = append(out, l)
		}
	}
	return out
}

// join puts back together a line found in pieces end to end: anti-
// aliasing moves a long rule by a pixel along its length, and where it
// does the scan sees two lines on neighbouring rows, barely overlapping.
// Pieces within a pixel across and a few pixels along join.
func join(ls []pxRect, horizontal bool, stop Stop) []pxRect {
	for changed := true; changed && !stop.now(); {
		changed = false
		for i := 0; i < len(ls) && !changed && !stop.now(); i++ {
			for j := i + 1; j < len(ls); j++ {
				a, b := ls[i], ls[j]
				var near bool
				if horizontal {
					near = b.y0 <= a.y1+1 && a.y0 <= b.y1+1 && b.x0 <= a.x1+4 && a.x0 <= b.x1+4
				} else {
					near = b.x0 <= a.x1+1 && a.x0 <= b.x1+1 && b.y0 <= a.y1+4 && a.y0 <= b.y1+4
				}
				if near {
					ls[i] = pxRect{min(a.x0, b.x0), min(a.y0, b.y0), max(a.x1, b.x1), max(a.y1, b.y1)}
					ls = append(ls[:j], ls[j+1:]...)
					changed = true
					break
				}
			}
		}
	}
	return ls
}

// overlap1 says whether two spans overlap by more than half the shorter.
func overlap1(a0, a1, b0, b1 int) bool {
	ov := min(a1, b1) - max(a0, b0)
	return ov*2 > min(a1-a0, b1-b0)
}

// rectangles pairs horizontal lines (top and bottom) whose ends line up
// with vertical lines on both sides: drawn boxes and table cells.
func rectangles(hs, vs []pxRect, minSide int, stop Stop) []pxRect {
	const tol = 3
	var out []pxRect
	for i, top := range hs {
		for _, bot := range hs[i+1:] {
			if bot.y0-top.y1 < minSide {
				continue
			}
			x0, x1 := max(top.x0, bot.x0), min(top.x1, bot.x1)
			if x1-x0 < minSide {
				continue
			}
			if stop.now() {
				return nil
			}
			left := sideAt(vs, x0, top.y0, bot.y1, tol)
			right := sideAt(vs, x1, top.y0, bot.y1, tol)
			if left < 0 || right < 0 || right-left < minSide {
				continue
			}
			out = append(out, pxRect{left, top.y1, right, bot.y0})
		}
	}
	return smallest(out, stop)
}

// sideAt finds a vertical line near x (within tol) spanning y0..y1 and
// returns its x, or -1. Cells of a table share their sides with their
// neighbours, so the nearest line within reach is taken.
func sideAt(vs []pxRect, x, y0, y1, tol int) int {
	best, bestD := -1, tol+1
	for _, v := range vs {
		d := abs(v.x0 - x)
		if d <= tol && v.y0 <= y0+tol && v.y1 >= y1-tol && d < bestD {
			best, bestD = v.x0, d
		}
	}
	return best
}

// smallest keeps only boxes that hold no other box: a table's cells, not
// the table, and a box drawn inside a cell rather than the cell.
func smallest(rs []pxRect, stop Stop) []pxRect {
	var out []pxRect
	for i, r := range rs {
		if stop.now() {
			return nil
		}
		holds := false
		for j, o := range rs {
			if i != j && o.x0 >= r.x0-1 && o.x1 <= r.x1+1 && o.y0 >= r.y0-1 && o.y1 <= r.y1+1 && (o.x1-o.x0)*(o.y1-o.y0) < (r.x1-r.x0)*(r.y1-r.y0) {
				holds = true
				break
			}
		}
		if !holds {
			out = append(out, r)
		}
	}
	return out
}

// empty says whether a box's inside (its border trimmed) is nearly all
// paper: under one percent ink.
func empty(g gray, r pxRect, dark uint8) bool {
	n, inked := 0, 0
	for y := r.y0 + 3; y <= r.y1-3; y++ {
		for x := r.x0 + 3; x <= r.x1-3; x++ {
			n++
			if g.pix[y*g.w+x] < dark {
				inked++
			}
		}
	}
	return n > 0 && inked*100 < n
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// Picture is a page's picture kept for one question: is a place already
// written in (a signature or a date put there by hand, by Fill & Sign or
// on paper before the scan)?
type Picture struct {
	g    gray
	pt   float64 // points per pixel
	dark uint8
	// Stop ends the search for shapes early (Input.Stop).
	Stop Stop
}

// NewPicture keeps a page picture drawn at dpi.
func NewPicture(img image.Image, dpi float64, dark uint8) *Picture {
	return &Picture{g: toGray(img), pt: 72 / dpi, dark: dark}
}

// written says whether more than 0.7 % of a place's inside (a couple of
// points in from its edges, off its rule) is ink that is neither the
// page's text nor its drawn lines: label letters reaching into the box
// and a cell's border crossing it are not writing; a signature or a date
// put there by hand or by Fill & Sign is.
func (p *Picture) written(r Rect, text []Line) bool {
	x0, y0 := max(0, int((r[0]+2)/p.pt)), max(0, int((r[1]+2)/p.pt))
	x1, y1 := min(p.g.w-1, int((r[2]-2)/p.pt)), min(p.g.h-1, int((r[3]-3)/p.pt))
	if x1 <= x0 || y1 <= y0 {
		return false
	}
	var masks []pxRect
	for _, l := range text {
		if in := l.Rect.inter(r); in.W() < -2 || in.H() < -2 {
			continue // nowhere near the place
		}
		masks = append(masks, pxRect{int((l.Rect[0] - 1) / p.pt), int((l.Rect[1] - 1) / p.pt), int((l.Rect[2] + 1) / p.pt), int((l.Rect[3] + 1) / p.pt)})
	}
	ink := func(x, y int) bool {
		if p.g.pix[y*p.g.w+x] >= p.dark {
			return false
		}
		for _, m := range masks {
			if x >= m.x0 && x <= m.x1 && y >= m.y0 && y <= m.y1 {
				return false
			}
		}
		return true
	}
	// Rows and columns that are nearly all ink are drawn lines.
	w, h := x1-x0+1, y1-y0+1
	lineRow := make([]bool, h)
	for y := y0; y <= y1; y++ {
		k := 0
		for x := x0; x <= x1; x++ {
			if ink(x, y) {
				k++
			}
		}
		lineRow[y-y0] = k*10 >= w*8
	}
	lineCol := make([]bool, w)
	for x := x0; x <= x1; x++ {
		k := 0
		for y := y0; y <= y1; y++ {
			if ink(x, y) {
				k++
			}
		}
		lineCol[x-x0] = k*10 >= h*8
	}
	inked := 0
	for y := y0; y <= y1; y++ {
		for x := x0; x <= x1; x++ {
			if !lineRow[y-y0] && !lineCol[x-x0] && ink(x, y) {
				inked++
			}
		}
	}
	// A signature's strokes are thin: a written line is a few percent
	// ink at most, so the bar is low; stray specks stay under it.
	return inked*1000 > w*h*7
}

// TrimToInk moves r's right edge back to the last ink in its middle
// band (half its height, off any rule under or over it), or leaves r
// when there is none. A recognised text layer's line (Recognise text,
// the engine's ocr_add_words) ends in a space laid across the gap to the
// next word, and its box spans that gap: kept, it covered the empty
// place beside a label as if it were text there.
func (p *Picture) TrimToInk(r Rect) Rect {
	h := r[3] - r[1]
	y0 := max(0, int((r[1]+h/4)/p.pt))
	y1 := min(p.g.h-1, int((r[3]-h/4)/p.pt))
	x0 := max(0, int(r[0]/p.pt))
	for x := min(p.g.w-1, int(r[2]/p.pt)); x > x0; x-- {
		for y := y0; y <= y1; y++ {
			if p.g.pix[y*p.g.w+x] < p.dark {
				r[2] = min(r[2], float64(x+1)*p.pt)
				return r
			}
		}
	}
	return r
}

// Inked says whether a page picture has any marks on it (more than a
// thousandth of its pixels), so a blank page is not sent to text
// recognition as if it were a scan.
func (p *Picture) Inked() bool {
	n := 0
	for _, v := range p.g.pix {
		if v < p.dark {
			n++
		}
	}
	return n*1000 > len(p.g.pix)
}
