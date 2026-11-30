package gen

import "testing"

// The same seed gives the same bytes; another seed other bytes.
func TestSameSeedSameBytes(t *testing.T) {
	p := []int64{1, 2, 3}
	if Hash(1, 2000, p) != Hash(1, 2000, p) {
		t.Fatal("two runs of one seed differ")
	}
	if Hash(1, 2000, p) == Hash(2, 2000, p) {
		t.Fatal("two seeds agree")
	}
	if len(Columns()) != 20 {
		t.Fatalf("%d columns, want 20", len(Columns()))
	}
}
