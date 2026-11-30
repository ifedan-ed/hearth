package score

import (
	"math"
	"testing"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestRetrieval(t *testing.T) {
	// The answer second, after a miss; repeats ignored.
	rec, rr, nd := Retrieval([]string{"x", "x", "a", "y"}, []string{"a"})
	if !near(rec, 1) || !near(rr, 0.5) || !near(nd, 1/math.Log2(3)) {
		t.Errorf("one answer at rank 2: %v %v %v", rec, rr, nd)
	}
	// Two answers, one found at rank 1, the other past ten.
	ranked := []string{"a", "1", "2", "3", "4", "5", "6", "7", "8", "9", "b"}
	rec, rr, nd = Retrieval(ranked, []string{"a", "b"})
	if !near(rec, 0.5) || !near(rr, 1) || !near(nd, 1/(1+1/math.Log2(3))) {
		t.Errorf("half found: %v %v %v", rec, rr, nd)
	}
	if rec, rr, nd = Retrieval(nil, []string{"a"}); rec != 0 || rr != 0 || nd != 0 {
		t.Error("nothing found scores zero")
	}
}

func TestHas(t *testing.T) {
	cases := []struct {
		answer string
		forms  []string
		want   bool
	}{
		{"The total was £3,726.00 [2].", []string{"3726"}, true},
		{"The total was GBP 3726", []string{"3,726"}, true},
		{"Invoice 37260 is another", []string{"3726"}, false},
		{"Seven people still need it", []string{"7", "seven"}, true},
		{"It is run by **Brannigan Training**.", []string{"Brannigan Training"}, true},
		{"Founders’ Day is off", []string{"Founders' Day"}, true},
		{"the leak costs 8 600 pounds", []string{"8600"}, false},
		{"Wendling  Park,\nunit 9", []string{"wendling park"}, true},
	}
	for _, c := range cases {
		if got := Has(c.answer, c.forms); got != c.want {
			t.Errorf("Has(%q, %v) = %v", c.answer, c.forms, got)
		}
	}
}

func TestCitations(t *testing.T) {
	if got := Cited("A [2], B [10] and again [2]."); len(got) != 2 || got[0] != 2 || got[1] != 10 {
		t.Errorf("cited %v", got)
	}
	p, r := Citations([]string{"a", "x"}, []string{"a", "b"})
	if !near(p, 0.5) || !near(r, 0.5) {
		t.Errorf("citations %v %v", p, r)
	}
	if n := Leaks([]string{"s", "f", "f"}, []string{"f"}); n != 1 {
		t.Errorf("leaks %d", n)
	}
}
