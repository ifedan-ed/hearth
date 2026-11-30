package draw_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hearth/internal/slides/draw"
	"hearth/internal/slides/fonts"
	"hearth/internal/slides/layout"
	"hearth/internal/slides/slidestest"
	"hearth/internal/svgsafe"
)

// Every slide of the corpus, drawn, passes the sanitiser with nothing
// taken out (so the picture shown is the one drawn), is the same bytes
// every time and stays small enough to send to a phone.
//
// SLIDES_TEST_OUT names a folder to write every picture into, for a
// person to look at (web/e2e or a browser draws them).
func TestEverySlideIsASafeSmallPicture(t *testing.T) {
	out := os.Getenv("SLIDES_TEST_OUT")
	largest := 0
	for _, c := range slidestest.Corpus() {
		scenes, problems := layout.Layout(c.Deck, slidestest.Look)
		if len(problems) > 0 {
			t.Fatal(problems)
		}
		for i, scene := range scenes {
			svg := draw.Still(scene, nil)
			if !bytes.Equal(svg, draw.Still(scene, nil)) {
				t.Errorf("%s slide %d: drawn twice, two pictures", c.Name, i+1)
			}
			clean, report, err := svgsafe.Clean(svg)
			if err != nil || report.Changed() {
				t.Errorf("%s slide %d: %v, removed %v", c.Name, i+1, err, report.Removed)
			}
			largest = max(largest, len(clean))
			if out != "" {
				dir := filepath.Join(out, c.Name)
				_ = os.MkdirAll(dir, 0o755)
				if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("slide-%02d.svg", i+1)), svg, 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	// A slide full of text is tens of kilobytes; 400 KB would mean glyphs
	// defined more than once.
	if largest > 400<<10 {
		t.Errorf("the largest slide is %d bytes", largest)
	}
	t.Logf("largest slide picture: %d bytes", largest)
}

// A glyph's outline is above the baseline (y down, so negative), the
// width of its advance, and a character the font lacks is drawn as text
// for the viewer's own font.
func TestTextIsOutlinesWhereTheFontHasThem(t *testing.T) {
	path, ok := fonts.Outline(fonts.SansRegular, 'T')
	if !ok || !strings.HasPrefix(path, "M") || !strings.Contains(path, "-") {
		t.Fatalf("T: %q %v", path, ok)
	}
	if _, ok := fonts.Outline(fonts.SansRegular, 'ض'); ok {
		t.Error("Carlito has Arabic")
	}
	deck := slidestest.Corpus()[1].Deck
	scenes, _ := layout.Layout(deck, layout.Look{})
	svg := string(draw.Still(scenes[0], nil))
	if !strings.Contains(svg, `font-family="sans-serif"`) || !strings.Contains(svg, "مرحبا") {
		t.Errorf("the Arabic title is not drawn as text")
	}
	if !strings.Contains(string(draw.Still(scenes[2], nil)), "<use href=") {
		t.Error("no glyph outlines")
	}
}

// Drawing one slide: under a millisecond or two, beside a model call of
// seconds.
func BenchmarkStill(b *testing.B) {
	scenes, _ := layout.Layout(slidestest.Photosynthesis(), layout.Look{})
	b.ReportAllocs()
	for b.Loop() {
		_ = draw.Still(scenes[2], nil)
	}
}
