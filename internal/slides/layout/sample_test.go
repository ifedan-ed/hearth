package layout

import (
	"os"
	"strings"
	"testing"

	"hearth/internal/slides/spec"
)

// The sample deck has a slide of every kind; it is drawn in every theme.
func sample(t testing.TB, theme string) spec.Deck {
	t.Helper()
	raw, err := os.ReadFile("../slidestest/testdata/photosynthesis.json")
	if err != nil {
		t.Fatal(err)
	}
	deck, err := spec.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if theme != "" {
		deck.Theme = theme
	}
	deck, err = spec.Check(deck, spec.Options{MinSlides: 3, MaxSlides: 30})
	if err != nil {
		t.Fatal(err)
	}
	return deck
}

func TestEveryThemeHasAPaletteAndEveryPaletteATheme(t *testing.T) {
	for _, theme := range spec.Themes {
		if _, ok := paletteOf(theme.ID, Look{}); !ok {
			t.Errorf("theme %q is offered to the model and has no palette", theme.ID)
		}
	}
	if len(palettes)+1 != len(spec.Themes) {
		t.Errorf("%d palettes and %d themes: a palette nobody can choose", len(palettes), len(spec.Themes))
	}
}

func TestTheSampleDeckFitsInEveryTheme(t *testing.T) {
	for _, theme := range spec.Themes {
		t.Run(theme.ID, func(t *testing.T) {
			deck := sample(t, theme.ID)
			scenes, problems := Layout(deck, Look{})
			if len(problems) > 0 {
				t.Fatalf("problems: %v", problems)
			}
			// Every slide the model wrote, and the sources slide.
			if len(scenes) != len(deck.Slides)+1 {
				t.Fatalf("%d scenes for %d slides and a sources slide", len(scenes), len(deck.Slides))
			}
			for _, scene := range scenes {
				for _, e := range scene.Elements {
					if text, ok := e.(*Text); ok && text.Fit.Height > text.H+0.01 {
						t.Errorf("%s %s: text %.1f pt tall in a box of %.1f", scene.Name, text.Name, text.Fit.Height, text.H)
					}
				}
			}
		})
	}
}

func TestTooMuchTextIsSentBackWithHowMuchToCut(t *testing.T) {
	deck := sample(t, "")
	// Six points of sixty words: past what spec.Check lets through,
	// which is what the renderer must still answer for in words.
	point := strings.Repeat("A long point that goes on and on ", 12)
	deck.Slides[1].Bullets = []string{point, point, point, point, point, point}
	_, problems := Layout(deck, Look{})
	if len(problems) != 1 || problems[0].Slide != 2 || !strings.Contains(problems[0].String(), "slide 2 (bullets) the bullets: there is too much text for its place; cut it by about") {
		t.Fatalf("problems: %v", problems)
	}
}

// The cost of laying out the sample, whose slides fit as designed.
func BenchmarkLayOutTheSample(b *testing.B) {
	deck := sample(b, "")
	b.ReportAllocs()
	for b.Loop() {
		if _, problems := Layout(deck, Look{}); len(problems) > 0 {
			b.Fatal(problems)
		}
	}
}
