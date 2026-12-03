package layoutcheck

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"

	"hearth/internal/slides/layout"
	"hearth/internal/slides/pptx"
	"hearth/internal/slides/slidestest"
)

// The corpus through both office programs (scripts/test-slides.sh starts
// them):
//
//   - TEST_GOTENBERG_URL: LibreOffice, through Gotenberg, as Hearth's own
//     conversions run;
//   - TEST_HEARTH_OFFICE_X2T: the name of a running Hearth Office
//     container (idle, its font lists made) whose /work is the folder
//     TEST_HEARTH_OFFICE_WORK: its own converter, x2t, draws the PDF with
//     the fonts the editor uses.
//
// TEST_SLIDES_OUT keeps every .pptx and drawn PDF, for a person to look
// at. Each needs pdftotext.

// converters are the programs this run has, by name.
func converters(t *testing.T) map[string]Converter {
	t.Helper()
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext is not installed here")
	}
	out := map[string]Converter{}
	if url := os.Getenv("TEST_GOTENBERG_URL"); url != "" {
		out["libreoffice"] = Gotenberg(url, "pptx")
	}
	if container := os.Getenv("TEST_HEARTH_OFFICE_X2T"); container != "" {
		out["hearth-office"] = X2T(container, os.Getenv("TEST_HEARTH_OFFICE_WORK"), "pptx")
	}
	if len(out) == 0 {
		t.Skip("neither TEST_GOTENBERG_URL nor TEST_HEARTH_OFFICE_X2T is set (scripts/test-slides.sh)")
	}
	return out
}

// Every theme times every kind, at the longest texts the layout allows
// and in the hard scripts, drawn by each office program: no finding at
// all. A finding is a fault of the renderer, fixed there.
func TestTheCorpusIsDrawnAsLaidOut(t *testing.T) {
	programs := converters(t)
	keep := os.Getenv("TEST_SLIDES_OUT")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	for _, c := range slidestest.Corpus() {
		scenes, problems := layout.Layout(c.Deck, slidestest.Look)
		if len(problems) > 0 {
			t.Fatalf("%s: %v", c.Name, problems)
		}
		data, err := pptx.Write(c.Deck.Title, "Test", scenes, time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC), slidestest.Media)
		if err != nil {
			t.Fatal(err)
		}
		for program, convert := range programs {
			t.Run(program+"/"+c.Name, func(t *testing.T) {
				pdf, err := convert(ctx, c.Name, data)
				if err != nil {
					t.Fatal(err)
				}
				if keep != "" {
					dir := filepath.Join(keep, program)
					_ = os.MkdirAll(dir, 0o755)
					_ = os.WriteFile(filepath.Join(dir, c.Name+".pptx"), data, 0o644)
					_ = os.WriteFile(filepath.Join(dir, c.Name+".pdf"), pdf, 0o644)
				}
				findings, err := Check(ctx, data, pdf)
				if err != nil {
					t.Fatal(err)
				}
				for _, f := range findings {
					if program == "hearth-office" && strings.ContainsFunc(f, arabicOrHebrew) {
						// Hearth Office's PDF export joins Arabic letters
						// wrongly and writes its text layer with wrong
						// letters for joined forms (docs/todo.md), so a
						// right-to-left word cannot be found in its PDF;
						// its boxes are checked in LibreOffice's.
						continue
					}
					t.Error(f)
				}
			})
		}
	}
}

// The check is proven to catch faults in a real office program: a
// presentation a model's python-pptx program once made, with a line
// through text, words over each other, 9 pt type, faint text, a picture
// off the slide and text under a card (another app's
// TestTheLayoutRulesStillCatchAFaultyDeck).
func TestTheCheckCatchesAFaultyDeck(t *testing.T) {
	programs := converters(t)
	data, err := os.ReadFile("testdata/faulty-deck.pptx")
	if err != nil {
		t.Fatal(err)
	}
	for program, convert := range programs {
		t.Run(program, func(t *testing.T) {
			pdf, err := convert(context.Background(), "faulty", data)
			if err != nil {
				t.Fatal(err)
			}
			findings, err := Check(context.Background(), data, pdf)
			if err != nil {
				t.Fatal(err)
			}
			all := strings.Join(findings, "\n")
			for _, want := range []string{
				`slide 1: the line "Staircase" crosses the text of "Source"`,
				`slide 2: words are drawn over each other`,
				`slide 2: "Fine print" in Fine print is set at 9 pt`,
				`slide 2: "Faint words on a pale ground" in Faint is #C8C8C8 on #FFFFFF`,
				`slide 2: the picture "Chart" runs off the slide`,
				`slide 2: the text of "Covered" ("Hidden behind the card") is hidden under the shape "Late card"`,
			} {
				if !strings.Contains(all, want) {
					t.Errorf("no finding %q in:\n%s", want, all)
				}
			}
		})
	}
}

// arabicOrHebrew reports a right-to-left letter or an Arabic-Indic digit.
func arabicOrHebrew(r rune) bool { return unicode.In(r, unicode.Arabic, unicode.Hebrew) }
