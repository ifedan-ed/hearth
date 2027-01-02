package order

import (
	"math/rand/v2"
	"sort"
	"testing"
)

// TestBetween: thousands of random insertions keep every key valid,
// distinct and in order.
func TestBetween(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	keys := Spread(20)
	for i := 1; i < len(keys); i++ {
		if keys[i-1] >= keys[i] || !Valid(keys[i]) {
			t.Fatalf("spread out of order: %q %q", keys[i-1], keys[i])
		}
	}
	for range 5000 {
		at := r.IntN(len(keys) + 1)
		a, b := "", ""
		if at > 0 {
			a = keys[at-1]
		}
		if at < len(keys) {
			b = keys[at]
		}
		k := Between(a, b)
		if !Valid(k) || (a != "" && k <= a) || (b != "" && k >= b) {
			t.Fatalf("Between(%q, %q) = %q", a, b, k)
		}
		keys = append(keys[:at], append([]string{k}, keys[at:]...)...)
	}
	if !sort.StringsAreSorted(keys) {
		t.Fatal("keys out of order")
	}
	long := 0
	for _, k := range keys {
		long = max(long, len(k))
	}
	t.Logf("5,000 random insertions: longest key %d characters", long)
}

// A diary written every day for ten years keeps its order.
func TestAlwaysFirst(t *testing.T) {
	k := Between("", "")
	for day := range 3650 {
		next := Between("", k)
		if next >= k || !Valid(next) {
			t.Fatalf("day %d: a key of %d characters", day, len(next))
		}
		k = next
	}
}
