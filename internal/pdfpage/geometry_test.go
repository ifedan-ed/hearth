package pdfpage

import "testing"

// TestLineHidden: what counts as a line that does not show in a window.
func TestLineHidden(t *testing.T) {
	window := rect{20, 65, 592, 727}
	for name, c := range map[string]struct {
		box    rect
		hidden bool
	}{
		"inside":                        {rect{30, 100, 500, 112}, false},
		"above":                         {rect{30, 740, 500, 752}, true},
		"below":                         {rect{30, 10, 500, 22}, true},
		"left of it":                    {rect{-400, 100, 10, 112}, true},
		"cut in half by the top":        {rect{30, 721, 500, 733}, false},
		"a sliver under the top":        {rect{30, 725, 500, 737}, true},
		"mostly off to the right":       {rect{560, 100, 1400, 112}, false},
		"a hair's width at the right":   {rect{590, 100, 1400, 112}, true},
		"a short word half shown":       {rect{586, 100, 598, 112}, false},
		"no area, inside":               {rect{100, 100, 100, 100}, false},
		"no area, outside":              {rect{100, 800, 100, 800}, true},
		"touching the edge from beyond": {rect{30, 727, 500, 739}, true},
	} {
		if got := lineHidden(c.box, window); got != c.hidden {
			t.Errorf("%s: hidden %v, want %v", name, got, c.hidden)
		}
	}
	if !lineHidden(rect{30, 100, 500, 112}, rect{5, 5, 5, 5}) {
		t.Error("nothing shows in an empty window")
	}
}

// TestMatrix: a form's matrix followed by its holder's, and the box of a
// rectangle moved by one.
func TestMatrix(t *testing.T) {
	scale := matrix{0.5, 0, 0, 0.5, 20, -100}
	if got := scale.box(rect{0, 400, 1000, 424}); got != (rect{20, 100, 520, 112}) {
		t.Errorf("scaled box %+v", got)
	}
	inner := matrix{1, 0, 0, 1, 10, 200}
	if got := inner.then(scale).box(rect{0, 200, 1000, 224}); got != (rect{25, 100, 525, 112}) {
		t.Errorf("inner then scale %+v", got)
	}
	// A quarter turn: the box of the turned rectangle.
	turn := matrix{0, 1, -1, 0, 0, 0}
	if got := turn.box(rect{10, 0, 110, 12}); got != (rect{-12, 10, 0, 110}) {
		t.Errorf("turned box %+v", got)
	}
	if !(rect{0, 0, 10, 10}).holds(rect{-0.5, 0, 10.5, 10}) || (rect{0, 0, 10, 10}).holds(rect{-3, 0, 10, 10}) {
		t.Error("holds: a point of slack and no more")
	}
	if (everywhere.and(rect{1, 2, 3, 4})) != (rect{1, 2, 3, 4}) {
		t.Error("everywhere limits nothing")
	}
}
