package textdiff

import (
	"strings"
	"testing"
)

// TestUnified: one changed line with its context; equal texts give
// nothing; changes far apart are separate hunks, near ones one hunk; a
// line added at the end; and a huge rewrite falls back to whole blocks.
func TestUnified(t *testing.T) {
	a := "one\ntwo\nthree\nfour\nfive\n"
	b := "one\ntwo\nTHREE\nfour\nfive\n"
	if got, want := Unified(a, b, 1), "@@ -2,3 +2,3 @@\n two\n-three\n+THREE\n four\n"; got != want {
		t.Fatalf("one line:\n%s", got)
	}
	if Unified(a, a, 2) != "" {
		t.Fatal("equal texts")
	}
	var x, y []string
	for i := range 40 {
		l := "line " + string(rune('a'+i%26))
		x, y = append(x, l), append(y, l)
	}
	y[3], y[30] = "changed early", "changed late"
	got := Unified(strings.Join(x, "\n"), strings.Join(y, "\n"), 2)
	if strings.Count(got, "@@ -") != 2 || !strings.Contains(got, "-line d\n+changed early") {
		t.Fatalf("two hunks:\n%s", got)
	}
	y[5] = "changed near"
	if got := Unified(strings.Join(x, "\n"), strings.Join(y, "\n"), 2); strings.Count(got, "@@ -") != 2 || !strings.Contains(got, "+changed near") {
		t.Fatalf("near changes joined:\n%s", got)
	}
	if got := Unified("a\n", "a\nb\n", 3); got != "@@ -1,1 +1,2 @@\n a\n+b\n" {
		t.Fatalf("added at the end:\n%s", got)
	}
	if r, ad := Counts("a\nb\nc", "a\nB\nc\nd"); r != 1 || ad != 2 {
		t.Fatalf("counts %d %d", r, ad)
	}
	big := strings.Repeat("x\n", 3000)
	other := strings.Repeat("y\n", 3000)
	if r, ad := Counts(big, other); r != 3000 || ad != 3000 {
		t.Fatalf("a rewrite: %d %d", r, ad)
	}
}
