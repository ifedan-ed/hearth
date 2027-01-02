package typstlive

import (
	"math/rand/v2"
	"strings"
	"testing"
)

// Apply reads CodeMirror's change sets (UTF-16 positions), and Diff
// writes one that Apply turns a into b, for any texts (emoji and other
// characters outside the BMP included).
func TestApplyAndDiff(t *testing.T) {
	got, err := Apply("Hello world", Change(`[6,[5,"Typst","and more"]]`))
	if err != nil || got != "Hello Typst\nand more" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := Apply("abc", Change(`[2]`)); err == nil {
		t.Fatal("a change shorter than the document was taken")
	}
	if _, err := Apply("abc", Change(`[5]`)); err == nil {
		t.Fatal("a change longer than the document was taken")
	}
	// 🙂 is two UTF-16 units: position 3 is after it.
	if got, _ := Apply("a🙂b", Change(`[3,[0,"x"],1]`)); got != "a🙂xb" {
		t.Fatalf("surrogates: %q", got)
	}
	alphabet := []string{"a", "b", "\n", "🙂", "é", "张", " "}
	r := rand.New(rand.NewPCG(1, 2))
	word := func() string {
		var b strings.Builder
		for range r.IntN(12) {
			b.WriteString(alphabet[r.IntN(len(alphabet))])
		}
		return b.String()
	}
	for range 2000 {
		a, b := word(), word()
		if r.IntN(2) == 0 {
			b = string([]rune(a)[:len([]rune(a))/2]) + b
		}
		got, err := Apply(a, Diff(a, b))
		if err != nil || got != b {
			t.Fatalf("Diff(%q, %q) = %s gave %q %v", a, b, Diff(a, b), got, err)
		}
	}
}

// Merge3 takes what one side changed, both sides' different changes to
// the same lines, and never loses a line either wrote.
func TestMerge3(t *testing.T) {
	base := "one\ntwo\nthree\nfour\n"
	cases := []struct{ ours, theirs, want string }{
		{"one\nTWO\nthree\nfour\n", "one\ntwo\nthree\nFOUR\n", "one\nTWO\nthree\nFOUR\n"},
		{"one\ntwo\nthree\nfour\n", "zero\none\ntwo\nthree\nfour\n", "zero\none\ntwo\nthree\nfour\n"},
		{"one\n2\nthree\nfour\n", "one\nII\nthree\nfour\n", "one\n2\nII\nthree\nfour\n"},
		{"one\nthree\nfour\n", "one\ntwo\nthree\nfour\nfive\n", "one\nthree\nfour\nfive\n"},
		{"same\ntwo\nthree\nfour\n", "same\ntwo\nthree\nfour\n", "same\ntwo\nthree\nfour\n"},
	}
	for _, c := range cases {
		if got := Merge3(base, c.ours, c.theirs); got != c.want {
			t.Errorf("Merge3(%q, %q) = %q, want %q", c.ours, c.theirs, got, c.want)
		}
	}
	// No newline at the end of the file: the two sides stay two lines.
	if got := Merge3("one\nend", "one\nend\nx", "one\nend\ny"); !strings.Contains(got, "x\n") || !strings.HasSuffix(got, "\ny") {
		t.Errorf("without a last newline: %q", got)
	}
}
