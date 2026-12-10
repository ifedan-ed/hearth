package pdfpage

import "math"

// far is past any coordinate a PDF page uses (PDFium keeps them as
// 32-bit floats).
const far = 1e9

// rect is a rectangle in PDF space: points, y up.
type rect struct{ l, b, r, t float64 }

var (
	// everywhere is no limit at all (an object without a clip).
	everywhere = rect{-far, -far, far, far}
	// nowhere is the empty rectangle that with grows from.
	nowhere = rect{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
)

// ordered is the rectangle with its sides the right way round.
func (a rect) ordered() rect {
	return rect{min(a.l, a.r), min(a.b, a.t), max(a.l, a.r), max(a.b, a.t)}
}

// empty says the rectangle has no area.
func (a rect) empty() bool { return !(a.l < a.r && a.b < a.t) }

// and is the part of a inside o.
func (a rect) and(o rect) rect {
	return rect{max(a.l, o.l), max(a.b, o.b), min(a.r, o.r), min(a.t, o.t)}
}

// with is a grown to take the point in.
func (a rect) with(x, y float64) rect {
	return rect{min(a.l, x), min(a.b, y), max(a.r, x), max(a.t, y)}
}

// holds says o lies inside a, give or take a point: a form wholly in
// view has nothing to take out.
func (a rect) holds(o rect) bool {
	const slack = 1
	return o.l >= a.l-slack && o.b >= a.b-slack && o.r <= a.r+slack && o.t <= a.t+slack
}

// lineHidden says a text object with box b does not show within window:
// none of it lies inside, or less than a quarter of its height does, or
// across the page only a sliver thinner than a quarter of a letter. (A
// line three quarters outside sideways still shows words; a line three
// quarters above the window shows none that can be read.) A box with no
// area is judged by where it is.
func lineHidden(b, window rect) bool {
	if window.empty() {
		return true
	}
	w, h := b.r-b.l, b.t-b.b
	if w <= 0 || h <= 0 {
		x, y := (b.l+b.r)/2, (b.b+b.t)/2
		return x < window.l || x > window.r || y < window.b || y > window.t
	}
	in := b.and(window)
	if in.empty() {
		return true
	}
	return in.t-in.b < shows*h || in.r-in.l < shows*min(w, h)
}

// matrix is a PDF transformation: x' = a·x + c·y + e, y' = b·x + d·y + f.
type matrix struct{ a, b, c, d, e, f float64 }

var identity = matrix{1, 0, 0, 1, 0, 0}

// then is m followed by o: a form's matrix, then that of what holds it.
func (m matrix) then(o matrix) matrix {
	return matrix{
		m.a*o.a + m.b*o.c, m.a*o.b + m.b*o.d,
		m.c*o.a + m.d*o.c, m.c*o.b + m.d*o.d,
		m.e*o.a + m.f*o.c + o.e, m.e*o.b + m.f*o.d + o.f,
	}
}

// box is the bounding box of a rectangle moved by m.
func (m matrix) box(a rect) rect {
	out := nowhere
	for _, p := range [4][2]float64{{a.l, a.b}, {a.l, a.t}, {a.r, a.b}, {a.r, a.t}} {
		out = out.with(m.a*p[0]+m.c*p[1]+m.e, m.b*p[0]+m.d*p[1]+m.f)
	}
	return out
}

// outside says box b reaches past view by more than a point: some text
// lies where the page does not show it.
func outside(b, view rect) bool { return !view.holds(b) }
