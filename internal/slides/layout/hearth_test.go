package layout

import (
	"reflect"
	"strings"
	"testing"

	"hearth/internal/slides/spec"
)

// Hearth's own layout tests (the ported ones are fit_test.go and
// sample_test.go).

// A slide laid out alone, as it arrives, is the slide the whole
// presentation lays out: what the card shows while slides are written is
// what the file holds.
func TestASlideAloneIsTheSlideInTheWhole(t *testing.T) {
	for _, theme := range spec.Themes {
		deck := sample(t, theme.ID)
		scenes, problems := Layout(deck, Look{})
		if len(problems) > 0 {
			t.Fatal(problems)
		}
		for i := range deck.Slides {
			alone, problems := Slide(deck, i, Look{})
			if len(problems) > 0 || !reflect.DeepEqual(alone, scenes[i]) {
				t.Errorf("%s slide %d differs alone (%v)", theme.ID, i+1, problems)
			}
		}
	}
}

// The closing slide lists the sources some slide cites, by the chat's
// numbers, in their order; a presentation that cites nothing has none.
func TestTheSourcesSlideListsWhatIsCited(t *testing.T) {
	deck := sample(t, "")
	deck.Sources = []spec.Source{{Number: 9, Title: "Nine"}, {Number: 2, Title: "Two"}, {Number: 5, Title: "Five, never cited"}}
	for i := range deck.Slides {
		deck.Slides[i].Cites = nil
	}
	deck.Slides[1].Cites = []int{9}
	deck.Slides[3].Cites = []int{2}
	scene, ok := Sources(deck, Look{})
	if !ok {
		t.Fatal("no sources slide")
	}
	var lines []string
	for _, e := range scene.Elements {
		if text, ok := e.(*Text); ok && strings.HasPrefix(text.Name, "Source ") {
			var b strings.Builder
			for _, s := range text.Paras[0].Spans {
				b.WriteString(s.Text)
			}
			lines = append(lines, b.String())
		}
	}
	if strings.Join(lines, "|") != "2. Two|9. Nine" {
		t.Errorf("sources listed: %q", lines)
	}
	for i := range deck.Slides {
		deck.Slides[i].Cites = nil
	}
	if _, ok := Sources(deck, Look{}); ok {
		t.Error("a sources slide for a presentation that cites nothing")
	}
}

// The sources slide is written by code, not the model, so it never
// refuses: fifteen long sources lose their details and are shortened,
// and every text still fits its box.
func TestALongSourceListFitsWithoutRefusing(t *testing.T) {
	deck := sample(t, "")
	deck.Sources = nil
	for n := 1; n <= 15; n++ {
		deck.Sources = append(deck.Sources, spec.Source{Number: n, Title: strings.Repeat("A very long source title ", 7), Detail: strings.Repeat("detail ", 30)})
	}
	for i := range deck.Slides {
		deck.Slides[i].Cites = []int{i%15 + 1, (i+7)%15 + 1}
	}
	scene, ok := Sources(deck, Look{})
	if !ok {
		t.Fatal("no sources slide")
	}
	count := 0
	for _, e := range scene.Elements {
		if text, ok := e.(*Text); ok && strings.HasPrefix(text.Name, "Source ") {
			count++
			if text.Fit.Height > text.H+0.01 || text.Y+text.H > contentBot+0.01 {
				t.Errorf("%s runs out of its place", text.Name)
			}
		}
	}
	if count != len(Cited(deck)) {
		t.Errorf("%d sources drawn of %d cited", count, len(Cited(deck)))
	}
}

// Every text of every slide reads against what it is drawn on (WCAG: 4.5:1
// under 24 pt, 3:1 from 24 pt), in every theme and, for the default
// theme, whatever colour the organisation chose: a pale yellow, a pure
// green, black, white, grey. The ground is the last filled shape drawn
// before the text under its middle, else the slide.
func TestTextReadsInEveryThemeAndAccent(t *testing.T) {
	type look struct {
		theme string
		Look
	}
	var looks []look
	for _, theme := range spec.Themes {
		looks = append(looks, look{theme.ID, Look{}})
	}
	for _, accent := range []string{"FFEB3B", "00FF00", "0082C9", "000000", "FFFFFF", "7F7F7F", "E91E63", "#ff5722"} {
		looks = append(looks, look{spec.DefaultTheme, Look{Accent: accent}})
	}
	for _, l := range looks {
		deck := sample(t, l.theme)
		scenes, problems := Layout(deck, l.Look)
		if len(problems) > 0 {
			t.Fatalf("%s %s: %v", l.theme, l.Accent, problems)
		}
		for _, scene := range scenes {
			for i, e := range scene.Elements {
				text, ok := e.(*Text)
				if !ok || len(text.Fit.Lines) == 0 {
					continue
				}
				ground := scene.Background
				cx, cy := text.X+text.W/2, text.Y+text.H/2
				for _, before := range scene.Elements[:i] {
					if b, ok := before.(*Box); ok && b.Fill != "" && cx > b.X && cx < b.X+b.W && cy > b.Y && cy < b.Y+b.H {
						ground = b.Fill
					}
				}
				// The quote mark is ornament, which WCAG leaves out.
				if text.Name == "Quote mark" {
					continue
				}
				if r := contrastRatio(text.Color, ground); r < needFor(text.Fit.Size)-0.01 {
					t.Errorf("%s %s %s %s: #%s on #%s at %g pt, %.2f:1", l.theme, l.Accent, scene.Name, text.Name, text.Color, ground, text.Fit.Size, r)
				}
			}
		}
	}
}
