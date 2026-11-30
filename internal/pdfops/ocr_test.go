package pdfops

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/ocrengine"
	"hearth/internal/ocrengine/ocrtest"
	"hearth/internal/pdfengine"
	"hearth/internal/pdfops/fidelity"
)

// Recognise text's layer read by extractors that share no code with the
// engine (docs/decisions.md, "Text recognition on PP-OCR"): poppler's
// pdftotext -raw (the drawing order, no layout analysis; it ran the tight
// lines of this 1911 scan together before) and PDFium give back the
// recognised words one for one and in order, the left column before the
// right one, and PDFium makes up no space inside a line: the engine
// writes them. The viewer's copy is checked by
// web/e2e/pdf-ocr.spec.ts. Needs the engine (TEST_PDF_ENGINE), the
// recognition helper (TEST_OCR_HELPER) and the PDF tools image.
func TestRecognisedTextReadsApart(t *testing.T) {
	path := os.Getenv("TEST_PDF_ENGINE")
	if path == "" {
		t.Skip("TEST_PDF_ENGINE not set (scripts/build-pdf-engine.sh)")
	}
	if !fidelity.HaveTools() {
		t.Skipf("the %s image is missing (scripts/pdftools/build.sh)", fidelity.ToolsImage)
	}
	ocr := ocrtest.Engine(t)
	e, err := pdfengine.New(pdfengine.Config{Path: path, Limiter: jailtest.Program(t), ModelsDir: os.Getenv("TEST_PDF_MODELS"), Workers: 1,
		Timeout: 5 * time.Minute, MemoryMB: 4096, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	j, err := e.NewJob()
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	scan, err := os.ReadFile("../ocrengine/testdata/quality/twocol.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if err := j.PutBytes("scan.jpg", scan); err != nil {
		t.Fatal(err)
	}
	if _, err := run(ctx, j, step("doc_create", map[string]any{"from": "images", "paths": []string{"scan.jpg"}}),
		step("doc_save", map[string]any{"doc": 1, "path": "in.pdf"})); err != nil {
		t.Fatal(err)
	}
	res, err := recogniseJob(ctx, j, ocr, ocrengine.Small, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.written || res.words < 500 {
		t.Fatalf("recognised %d words, written %v", res.words, res.written)
	}
	out, err := j.ReadFile("out.pdf")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "out.pdf")
	if err := os.WriteFile(file, out, 0o644); err != nil {
		t.Fatal(err)
	}
	tools, err := fidelity.StartTools(dir, fmt.Sprintf("hearth-ocr-spaces-%d", os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	defer tools.Stop()
	raw, err := tools.PopplerRawText(file, "")
	if err != nil {
		t.Fatal(err)
	}
	pd, err := fidelity.NewPDFium()
	if err != nil {
		t.Fatal(err)
	}
	defer pd.Close()
	pdfium, madeUp, err := pd.Text(out, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	// PDFium joins a word hyphenated at a line's end, marking the hyphen
	// U+FFFE; it is read back as the hyphen and the line's end.
	pdfium = strings.ReplaceAll(pdfium, "\ufffe", "-\n")
	// The helper's own words for the page, read again from the same
	// drawing (the reading is deterministic): what the layer must give
	// back, word for word and in order.
	pages, err := readBatch(ctx, j, ocr, ocrengine.Small, false, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, l := range pages[0].Lines {
		for _, w := range l.Words {
			want = append(want, strings.Fields(w.Text)...)
		}
	}
	for _, r := range []struct{ name, text string }{{"pdftotext -raw", raw}, {"PDFium", pdfium}} {
		got := strings.Fields(r.text)
		if d := wordsDiffer(want, got); d != "" {
			t.Errorf("%s does not read the recognised words apart and in order (%d words read, %d recognised): %s", r.name, len(got), len(want), d)
		}
		at := func(w string) int { return strings.Index(r.text, w) }
		order := []string{"Nepheline", "Bushmen", "Ambriz", "Communications"}
		for i, w := range order {
			if at(w) < 0 {
				t.Errorf("%s has no %q", r.name, w)
			} else if i > 0 && at(order[i-1]) > at(w) {
				t.Errorf("%s reads %q after %q: the columns are out of order", r.name, order[i-1], w)
			}
		}
	}
	// Spaces PDFium may still make up: between two of the reader's lines
	// that share a row (a line the detector cut in two), where the layer
	// ends one line and starts the next rather than writing a space.
	var joins []string
	for i := 1; i < len(pages[0].Lines); i++ {
		a, b := pages[0].Lines[i-1].Words, pages[0].Lines[i].Words
		joins = append(joins, a[len(a)-1].Text+" "+b[0].Text)
	}
	for _, m := range madeUp {
		if !slices.ContainsFunc(joins, func(j string) bool { return strings.Contains(m, j) }) {
			t.Errorf("PDFium made up a space inside a line (the layer should write it): %q", m)
		}
	}
	t.Logf("PDFium made up %d spaces, each where two of the reader's lines meet", len(madeUp))
}

// wordsDiffer says where got first parts from want ("" when they are the
// same words in the same order), with a few words of context.
func wordsDiffer(want, got []string) string {
	for i := 0; i < max(len(want), len(got)); i++ {
		if i >= len(want) || i >= len(got) || want[i] != got[i] {
			ctx := func(ws []string) string { return strings.Join(ws[max(0, i-3):min(len(ws), i+3)], " ") }
			return fmt.Sprintf("word %d: recognised %q, read %q", i+1, ctx(want), ctx(got))
		}
	}
	return ""
}
