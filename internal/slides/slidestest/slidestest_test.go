package slidestest

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"hearth/internal/slides/layout"
	"hearth/internal/slides/pptx"
	"hearth/internal/slides/spec"
)

// Every case of the corpus is a checked presentation that lays out with
// no problem, and the longest cases really are at the edge: one more word
// on a slide is refused by its checks or its layout.
func TestTheCorpusLaysOut(t *testing.T) {
	cases := Corpus()
	if len(cases) != 2*len(spec.Themes) {
		t.Fatalf("%d cases", len(cases))
	}
	for _, c := range cases {
		if _, err := spec.Check(c.Deck, spec.Options{MinSlides: 3, MaxSlides: 30}); err != nil {
			t.Errorf("%s: %v", c.Name, err)
		}
		scenes, problems := layout.Layout(c.Deck, Look)
		if len(problems) > 0 {
			t.Errorf("%s: %v", c.Name, problems)
		}
		if len(scenes) != len(c.Deck.Slides)+1 {
			t.Errorf("%s: %d scenes for %d slides and the sources", c.Name, len(scenes), len(c.Deck.Slides))
		}
	}
	deck := longest(spec.DefaultTheme)
	for i, m := range makers {
		if _, n := grow(spec.Deck{Theme: deck.Theme, Sources: deck.Sources, Slides: deck.Slides[:i]}, m.make); n < 2 {
			t.Errorf("%s grew to %d words a text", m.name, n)
		}
	}
}

// SLIDES_CORPUS_OUT names a folder to write the corpus into as .pptx
// files, for the browser test that opens them in Hearth Office
// (web/e2e/slides-office.spec.ts).
func TestWriteTheCorpus(t *testing.T) {
	out := os.Getenv("SLIDES_CORPUS_OUT")
	if out == "" {
		t.Skip("SLIDES_CORPUS_OUT is not set")
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range Corpus() {
		scenes, _ := layout.Layout(c.Deck, Look)
		data, err := pptx.Write(c.Deck.Title, "Corpus", scenes, time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC), Media)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(out, c.Name+".pptx"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
