package pdflayout

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// The pages PDFium reads are tested in internal/preview (synthetic PDFs
// through PDFium). These tests build the characters by hand, for what a
// PDF of Helvetica cannot easily show.

// piece is text drawn at x, y in a font of fixed advance (6 points a
// character, 9 high), in the order given; pdfium adds a space between
// pieces on one line and a line break between lines, as PDFium does.
type piece struct {
	x, y float64
	s    string
}

func pdfium(pieces ...piece) []Char {
	var out []Char
	for i, p := range pieces {
		if i > 0 {
			if pieces[i-1].y == p.y {
				out = append(out, Char{R: ' '})
			} else {
				out = append(out, Char{R: '\r'}, Char{R: '\n'})
			}
		}
		for k, r := range p.s {
			x := p.x + float64(k)*6
			out = append(out, Char{R: r, Left: x + 0.5, Bottom: p.y, Right: x + 5.5, Top: p.y + 9})
		}
	}
	return out
}

func TestJoinHyphens(t *testing.T) {
	for in, want := range map[string]string{
		"no mark":                 "no mark",
		"infor\x02mation":         "information",
		"infor\x02\r\nmation":     "information",
		"Größen\x02änderung":      "Größenänderung",
		"page 12\x02\r\n13":       "page 12-\r\n13",
		"ends here\x02":           "ends here-",
		"two\x02parts, a\x02void": "twoparts, avoid",
	} {
		if got := JoinHyphens(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// TestTableMixedWithText: a table PDFium reads mixed with other text (a
// note drawn between its rows) is left as PDFium read it.
func TestTableMixedWithText(t *testing.T) {
	chars := pdfium(
		piece{72, 700, "Drug"}, piece{200, 700, "Dose"},
		piece{72, 686, "Amoxicillin"}, piece{200, 686, "25 mg/kg"},
		piece{72, 500, "A note further down."},
		piece{72, 672, "Azithromycin"}, piece{200, 672, "10 mg/kg"},
		piece{72, 658, "Cefalexin"}, piece{200, 658, "12.5 mg/kg"},
	)
	if got, want := Text(chars), Plain(chars); got != want {
		t.Fatalf("%q\nwant %q", got, want)
	}
	// Drawn in order, the same table is a table.
	chars = pdfium(
		piece{72, 700, "Drug"}, piece{200, 700, "Dose"},
		piece{72, 686, "Amoxicillin"}, piece{200, 686, "25 mg/kg"},
		piece{72, 672, "Azithromycin"}, piece{200, 672, "10 mg/kg"},
		piece{72, 658, "Cefalexin"}, piece{200, 658, "12.5 mg/kg"},
		piece{72, 500, "A note further down."},
	)
	want := "| Drug | Dose |\r\n| --- | --- |\r\n| Amoxicillin | 25 mg/kg |\r\n| Azithromycin | 10 mg/kg |\r\n| Cefalexin | 12.5 mg/kg |\r\n\r\nA note further down."
	if got := Text(chars); got != want {
		t.Fatalf("%q\nwant %q", got, want)
	}
}

// TestUnclearLeftAlone: what only looks a little like a table stays as
// it was: rows that do not line up, a header and one row, text set
// sideways (a character a line), a cell's line reaching over two columns.
func TestUnclearLeftAlone(t *testing.T) {
	pages := map[string][]Char{
		"not aligned": pdfium(
			piece{72, 700, "Drug"}, piece{200, 700, "Dose"},
			piece{72, 686, "Amoxicillin"}, piece{260, 686, "25 mg/kg"},
			piece{72, 672, "Azithromycin and more words here"}, piece{300, 672, "10"},
		),
		"one row": pdfium(
			piece{72, 700, "Drug"}, piece{200, 700, "Dose"},
			piece{72, 686, "Amoxicillin"}, piece{200, 686, "25 mg/kg"},
		),
		"sideways": pdfium(
			piece{72, 700, "D"}, piece{200, 700, "X"}, piece{72, 690, "r"}, piece{200, 690, "Y"},
			piece{72, 680, "u"}, piece{200, 680, "Z"}, piece{72, 670, "g"}, piece{200, 670, "W"},
		),
		"spanning line": pdfium(
			piece{72, 700, "Drug"}, piece{200, 700, "Dose"},
			piece{72, 686, "Amoxicillin"}, piece{200, 686, "25 mg/kg"},
			piece{100, 672, "a line running across both columns"},
			piece{72, 658, "Cefalexin"}, piece{200, 658, "12.5 mg/kg"},
		),
	}
	for name, chars := range pages {
		if got, want := Text(chars), Plain(chars); got != want {
			t.Errorf("%s: %q\nwant %q", name, got, want)
		}
	}
}

// A stretch of columns is followed for so many lines and no further, so
// that a page of very many lines does not cost the square of them; what
// follows is the next stretch.
func TestColumnsFollowedSoFar(t *testing.T) {
	var pieces []piece
	const lines = 2*maxTableLines + 100
	for i := range lines {
		y := float64(lines-i) * 11
		pieces = append(pieces, piece{72, y, "aaaa bbbb cccc dddd eeee"}, piece{300, y, "ffff gggg hhhh iiii jjjj"})
	}
	runs := newPage(pdfium(pieces...)).columnRuns()
	if len(runs) != 3 || runs[0].to != maxTableLines-1 || runs[1].from != maxTableLines || runs[2].to != lines-1 {
		t.Fatalf("%+v", runs)
	}
}

// TestTextTime: the layout itself (PDFium's calls aside) on a page of
// 8,000 characters, a dense table, takes a few milliseconds.
func TestTextTime(t *testing.T) {
	var pieces []piece
	for i := range 80 {
		for c := range 5 {
			pieces = append(pieces, piece{36 + float64(c)*110, 760 - float64(i)*9.5, fmt.Sprintf("r%02d c%d text", i, c)})
		}
	}
	chars := pdfium(pieces...)
	t0 := time.Now()
	const n = 20
	var got string
	for range n {
		got = Text(chars)
	}
	took := time.Since(t0) / n
	t.Logf("%d characters laid out in %v", len(chars), took)
	if !strings.HasPrefix(got, "| r00 c0 text | r00 c1 text |") || strings.Count(got, "\r\n") != 80 {
		t.Fatalf("%.300s", got)
	}
	if took > 200*time.Millisecond {
		t.Fatalf("%v", took)
	}
}
