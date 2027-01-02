package preview

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/pdflayout"
	"hearth/internal/testenv/budget"
	"hearth/internal/testpdf"
)

// TestPDFPageFigures: on a PDF made from scratch, the embedded pictures
// come with the line right under or right above them; the scan's picture
// comes too (it is an image like any other); the 40-pixel logo, a chart
// drawn with vector shapes, a page of words and a table give nothing.
// Each is a JPEG at most FigureSide on its long side, and drawn (not
// blank).
func TestPDFPageFigures(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: time.Minute})
	defer g.Close()
	got, pages, err := g.PDFPageFigures(ctx, BytesSource(testpdf.Illustrated()), []int{1, 2, 3, 4, 5, 6, 7})
	if err != nil || pages != 6 {
		t.Fatal(pages, err)
	}
	want := map[int]string{
		1: "Figure 1-1 The river delta at dawn, seen from the north bank.",
		3: "",
		6: "Fig. 6 A heron in the reeds.",
	}
	if !slices.Equal(slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want))) {
		t.Fatalf("pages with pictures: %v", got)
	}
	for p, caption := range want {
		if len(got[p]) != 1 || got[p][0].Caption != caption {
			t.Errorf("page %d: %v, want one %q", p, got[p], caption)
			continue
		}
		f := got[p][0]
		img, err := jpeg.Decode(bytes.NewReader(f.Data))
		if err != nil || f.Mime != "image/jpeg" {
			t.Fatalf("page %d: %s %v", p, f.Mime, err)
		}
		if b := img.Bounds(); b.Dx() != f.Width || b.Dy() != f.Height || max(f.Width, f.Height) > FigureSide || white(img) > 0.9 {
			t.Errorf("page %d: %dx%d (said %dx%d), %.0f%% white", p, b.Dx(), b.Dy(), f.Width, f.Height, 100*white(img))
		}
	}
	// The picture: 300 x 225 points at two pixels a point.
	if f := got[1][0]; f.Width < 598 || f.Width > 602 || f.Height < 448 || f.Height > 452 {
		t.Errorf("the picture is %dx%d", f.Width, f.Height)
	}
}

// white is the share of a picture's pixels that are near white.
func white(img image.Image) float64 {
	b := img.Bounds()
	n, w := 0, 0
	for y := b.Min.Y; y < b.Max.Y; y += 4 {
		for x := b.Min.X; x < b.Max.X; x += 4 {
			r, g, bl, _ := img.At(x, y).RGBA()
			n++
			if r > 0xF000 && g > 0xF000 && bl > 0xF000 {
				w++
			}
		}
	}
	return float64(w) / float64(n)
}

// A picture placed on a page again and again is drawn maxFigures times.
func TestPDFPageFiguresBound(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: time.Minute})
	defer g.Close()
	drawn := strings.Repeat("q 50 0 0 50 10 10 cm /I Do Q\n", 3*maxFigures)
	pdf := testObjects("<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 4 0 R /Resources << /XObject << /I 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(drawn), drawn),
		fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width 48 /Height 48 /ColorSpace /DeviceGray /BitsPerComponent 8 /Length %d >>\nstream\n%s\nendstream", 48*48, strings.Repeat("a", 48*48)))
	got, _, err := g.PDFPageFigures(ctx, BytesSource(pdf), []int{1})
	if err != nil || len(got[1]) != maxFigures {
		t.Fatalf("%d pictures: %v", len(got[1]), err)
	}
}

// TestPDFPageTextFigures: read_pages' one pass gives the same text as
// reading the text alone, and the same pictures as finding them alone,
// for the pages asked for only.
func TestPDFPageTextFigures(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: time.Minute})
	defer g.Close()
	src := BytesSource(testpdf.Illustrated())
	texts, figs, pages, err := g.PDFPageTextFigures(ctx, src, 1, 6, func(p int) bool { return p != 3 })
	if err != nil || pages != 6 {
		t.Fatal(pages, err)
	}
	alone, _, err := g.PDFPageText(ctx, src, 1, 6)
	if err != nil || !slices.Equal(texts, alone) {
		t.Fatalf("the text differs: %v\n%q\n%q", err, texts, alone)
	}
	want, _, err := g.PDFPageFigures(ctx, src, []int{1, 6})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(slices.Sorted(maps.Keys(figs)), []int{1, 6}) {
		t.Fatalf("pictures of pages %v", slices.Sorted(maps.Keys(figs)))
	}
	for p, w := range want {
		if len(figs[p]) != 1 || figs[p][0].Caption != w[0].Caption || !bytes.Equal(figs[p][0].Data, w[0].Data) {
			t.Errorf("page %d: %v, want %v", p, figs[p], w)
		}
	}
}

// TestLines: characters inside a box are read back line by line, left to
// right, with a space where PDFium's text has one; a full stop sitting
// low stays on its line.
func TestLines(t *testing.T) {
	var cs []pdflayout.Char
	put := func(x, base float64, s string) {
		for _, r := range s {
			if r == ' ' {
				cs = append(cs, pdflayout.Char{R: ' '})
				x += 3
				continue
			}
			top := base + 7
			if r == '.' {
				top = base + 1
			}
			cs = append(cs, pdflayout.Char{R: r, Left: x, Bottom: base, Right: x + 5, Top: top})
			x += 5.5
		}
	}
	put(100, 300, "Fig. 2 A heron.")
	cs = append(cs, pdflayout.Char{R: '\n'})
	put(100, 288, "Next line")
	cs = append(cs, pdflayout.Char{R: '\n'})
	put(400, 300, "Elsewhere")
	if got := lines(cs, box{90, 280, 300, 320}); !slices.Equal(got, []string{"Fig. 2 A heron.", "Next line"}) {
		t.Fatalf("%q", got)
	}
}

// TestPDFPageFiguresSpeed: what the pictures add to read_pages' pass, on
// pages as full as a textbook's (6 000 characters, an 800 x 600 picture,
// a 120-bar chart, a logo): 15 pages' text alone and with their pictures
// in the same pass; within 150 ms a page. And one such page's pictures
// alone, the file opened for it.
func TestPDFPageFiguresSpeed(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: time.Minute})
	defer g.Close()
	src := BytesSource(testpdf.DenseIllustrated(30))
	got, _, err := g.PDFPageFigures(ctx, src, []int{1})
	if err != nil || len(got[1]) != 1 || got[1][0].Caption != "Figure 1-1 A field of barley under a summer storm." {
		t.Fatalf("a dense page: %v %v", got[1], err)
	}
	t.Logf("a dense page: %v, %d bytes of JPEG", got[1], len(got[1][0].Data))
	all := func(int) bool { return true }
	var plain, with []time.Duration
	for range 5 {
		t0 := time.Now()
		if _, _, err := g.PDFPageText(ctx, src, 10, 24); err != nil {
			t.Fatal(err)
		}
		plain = append(plain, time.Since(t0))
		t0 = time.Now()
		_, figs, _, err := g.PDFPageTextFigures(ctx, src, 10, 24, all)
		if err != nil || len(figs) != 15 {
			t.Fatalf("15 pages: %d with pictures, %v", len(figs), err)
		}
		with = append(with, time.Since(t0))
	}
	added := (budget.Median(with) - budget.Median(plain)) / 15
	t.Logf("15 dense pages: text alone %v, with pictures %v; the pictures add %v a page",
		budget.Median(plain).Round(time.Millisecond), budget.Median(with).Round(time.Millisecond), added.Round(time.Millisecond))
	if added > 150*time.Millisecond && !budget.RaceOn {
		t.Errorf("the pictures add %v a page; the budget is 150ms", added)
	}
	p := 0
	budget.Hold(t, "one dense page's pictures alone, the file opened for it", 150*time.Millisecond, 15, "", 0, func() {
		p = p%30 + 1
		if _, _, err := g.PDFPageFigures(ctx, src, []int{p}); err != nil {
			t.Fatal(err)
		}
	})
}
