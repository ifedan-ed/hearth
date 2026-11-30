package photos

import (
	"math/rand/v2"
	"slices"
	"testing"
)

func TestSpineCode(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	sp := &spine{version: 9}
	day := int32(20000)
	for len(sp.ids) < 5000 {
		n := 1 + rng.IntN(30)
		sp.days, sp.counts = append(sp.days, day), append(sp.counts, int32(n))
		for i := 0; i < n; i++ {
			sp.ids = append(sp.ids, rng.Int64N(1<<40))
			sp.shapes = append(sp.shapes, byte(rng.IntN(256)))
		}
		day -= int32(1 + rng.IntN(40))
	}
	got, err := decodeSpine(encodeSpine(sp), 9)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.ids, sp.ids) || !slices.Equal(got.days, sp.days) || !slices.Equal(got.counts, sp.counts) || !slices.Equal(got.shapes, sp.shapes) {
		t.Fatal("round trip differs")
	}
	b := encodeSpine(sp)
	for cut := 0; cut < len(b); cut += 97 {
		if _, err := decodeSpine(b[:cut], 9); err == nil {
			t.Fatalf("a spine cut at %d read", cut)
		}
	}
	if s, err := decodeSpine(encodeSpine(&spine{}), 1); err != nil || len(s.ids) != 0 {
		t.Fatal("empty spine")
	}
}
