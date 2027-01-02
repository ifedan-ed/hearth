package pim

import (
	"slices"
	"strings"
	"testing"
)

// A card's folded lines are joined in one go however many there are, and
// as before: a photo of ten megabytes copied hundreds of gigabytes.
func TestUnfoldLargePhoto(t *testing.T) {
	within(t, func() {
		piece := strings.Repeat("A", 20)
		n := 400000
		got := unfold([]byte("PHOTO:" + piece + strings.Repeat("\r\n "+piece, n) + "\r\nFN:A"))
		if len(got) != 2 || len(got[0]) != len("PHOTO:")+(n+1)*len(piece) || got[1] != "FN:A" {
			t.Errorf("%d lines", len(got))
		}
	})
	for in, want := range map[string][]string{
		"A:1\r\nB:2":   {"A:1", "B:2"},
		"A:1\n 2\n\t3": {"A:123"},
		" A:1\nB:2\n":  {" A:1", "B:2", ""},
		"NOTE;ENCODING=QUOTED-PRINTABLE:a=\nb=\n c\nD:e=\nF:g": {"NOTE;ENCODING=QUOTED-PRINTABLE:ab c", "D:e=", "F:g"},
		"NOTE;ENCODING=QUOTED-\n PRINTABLE:a=\nb:c=3D\nFN:x\n": {"NOTE;ENCODING=QUOTED-PRINTABLE:ab:c=3D", "FN:x", ""},
	} {
		if got := unfold([]byte(in)); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// Two very long names that differ are not searched for typos.
func TestCloseNamesLong(t *testing.T) {
	within(t, func() {
		a := strings.Repeat("a", 1<<20)
		if closeNames(a+"b", a+"c") {
			t.Error("names of a million letters were compared letter by letter")
		}
		if !closeNames(a, a) {
			t.Error("equal long names are not the same")
		}
	})
	if !closeNames("jonathan hopper", "jonathon hopper") {
		t.Error("a typo is no longer seen")
	}
}
