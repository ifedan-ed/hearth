package searchpage

import (
	"errors"
	"slices"
	"testing"
)

// order is an order of n rows (0..n-1) read as SQL's LIMIT and OFFSET
// would, counting the statements.
func order(n int, reads *int) Read[int] {
	return func(off, lim int) ([]int, error) {
		*reads++
		var out []int
		for i := off; i < min(n, off+lim); i++ {
			out = append(out, i)
		}
		return out, nil
	}
}

// walk pages through an order from the start, as a client follows next.
func walk(t *testing.T, n, limit int, keep Keep[int]) []int {
	t.Helper()
	var got []int
	at, reads := 0, 0
	for range 1000 {
		rows, next, more, err := Page(at, limit, order(n, &reads), keep)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) > limit {
			t.Fatalf("page of %d rows for limit %d", len(rows), limit)
		}
		got = append(got, rows...)
		if !more {
			return got
		}
		at = next
	}
	t.Fatal("no last page")
	return nil
}

func TestPagesNeitherRepeatNorSkip(t *testing.T) {
	odd := func(b []int) ([]bool, error) {
		ok := make([]bool, len(b))
		for i, r := range b {
			ok[i] = r%2 == 1
		}
		return ok, nil
	}
	// Only every 7th row: the page needs more rounds than one.
	sparse := func(b []int) ([]bool, error) {
		ok := make([]bool, len(b))
		for i, r := range b {
			ok[i] = r%7 == 0
		}
		return ok, nil
	}
	for _, n := range []int{0, 1, 5, 6, 7, 50, 101} {
		for _, limit := range []int{1, 3, 6, 20} {
			var all, odds, sevens []int
			for i := range n {
				all = append(all, i)
				if i%2 == 1 {
					odds = append(odds, i)
				}
				if i%7 == 0 {
					sevens = append(sevens, i)
				}
			}
			if got := walk(t, n, limit, nil); !slices.Equal(got, all) {
				t.Fatalf("n %d limit %d: %v", n, limit, got)
			}
			if got := walk(t, n, limit, odd); !slices.Equal(got, odds) {
				t.Fatalf("odd, n %d limit %d: %v", n, limit, got)
			}
			if got := walk(t, n, limit, sparse); !slices.Equal(got, sevens) {
				t.Fatalf("sparse, n %d limit %d: %v", n, limit, got)
			}
		}
	}
}

func TestOnePageOneStatement(t *testing.T) {
	reads := 0
	rows, next, more, _ := Page(0, 8, order(100, &reads), nil)
	if len(rows) != 8 || next != 8 || !more || reads != 1 {
		t.Fatalf("rows %v next %d more %v reads %d", rows, next, more, reads)
	}
	reads = 0
	if _, _, more, _ := Page(0, 8, order(8, &reads), nil); more || reads != 1 {
		t.Fatalf("an exact last page: more %v reads %d", more, reads)
	}
}

func TestCursors(t *testing.T) {
	if at, err := At(""); at != 0 || err != nil {
		t.Fatalf("empty: %d %v", at, err)
	}
	if at, err := At(Next(40, true)); at != 40 || err != nil {
		t.Fatalf("round trip: %d %v", at, err)
	}
	if Next(40, false) != "" || Next(MaxOffset+1, true) != "" {
		t.Fatal("a next past the end")
	}
	for _, bad := range []string{"x", "eyJvIjotMX0", Encode(Offset{At: MaxOffset + 1}), "%%%"} {
		if _, err := At(bad); !errors.Is(err, ErrCursor) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}
