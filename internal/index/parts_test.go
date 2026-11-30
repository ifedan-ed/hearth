package index

import (
	"math/rand/v2"
	"strings"
	"testing"
	"unicode/utf8"
)

// The parts of any text, joined, are the text: the whole document is
// always recoverable from its parts.
func TestCutIsLossless(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	words := []string{"invoice", "Larkfield", "calibration", "é", "日本", "budget", "the", "a", "fünf"}
	for round := 0; round < 200; round++ {
		var b strings.Builder
		for p := r.IntN(40); p >= 0; p-- {
			switch r.IntN(6) {
			case 0:
				b.WriteString("# Heading " + words[r.IntN(len(words))] + "\n\n")
			case 1:
				b.WriteString("--- Page 3 ---\n")
			}
			for w := r.IntN(900); w >= 0; w-- {
				b.WriteString(words[r.IntN(len(words))])
				if r.IntN(12) == 0 {
					b.WriteString(". ")
				} else {
					b.WriteByte(' ')
				}
			}
			b.WriteString(strings.Repeat("\n", 1+r.IntN(3)))
		}
		text := b.String()
		parts := Cut(text)
		var joined strings.Builder
		for i, p := range parts {
			if p.N != i {
				t.Fatalf("part %d numbered %d", i, p.N)
			}
			if len(p.Body) > partMax {
				t.Fatalf("part %d holds %d bytes", i, len(p.Body))
			}
			if !utf8.ValidString(p.Body) {
				t.Fatalf("part %d cuts a character", i)
			}
			joined.WriteString(p.Body)
		}
		if joined.String() != text {
			t.Fatalf("round %d: parts do not join to the text", round)
		}
	}
}

func TestCutHeadings(t *testing.T) {
	text := "--- Page 1 ---\n" + strings.Repeat("alpha beta. ", 100) + "\n\n" +
		"--- Page 2 ---\n" + strings.Repeat("gamma delta. ", 100) + "\n\n# Summary\n\nshort end\n"
	parts := Cut(text)
	// Each section big enough starts its own part, under its heading.
	if got := headings(parts); len(got) != 3 || got[0] != "Page 1" || got[1] != "Page 2" || got[2] != "Summary" {
		t.Fatalf("parts: %+v", got)
	}
	// A heading inside a small open part does not cut it.
	small := Cut("# One\n\nshort\n\n# Two\n\nalso short\n")
	if len(small) != 1 || small[0].Heading != "One" {
		t.Fatalf("small sections: %+v", headings(small))
	}
	if got := Cut(""); len(got) != 0 {
		t.Fatalf("empty text: %d parts", len(got))
	}
}

func headings(ps []Part) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Heading)
	}
	return out
}

func TestFrontMatter(t *testing.T) {
	if got := stripFrontMatter("Page.md", "---\nid: abc\n---\n\nHello"); got != "Hello" {
		t.Fatalf("%q", got)
	}
	if got := stripFrontMatter("a.txt", "---\nid: abc\n---\nHello"); !strings.HasPrefix(got, "---") {
		t.Fatal("only Markdown has front matter")
	}
}
