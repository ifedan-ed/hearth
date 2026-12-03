// Package layoutcheck holds a drawn presentation to where its text was
// meant to be, by measurement: a .pptx and the PDF an office program drew
// from it (LibreOffice through Gotenberg, or Hearth Office's own
// converter), every drawn word's box read back with poppler's pdftotext
// and matched to the shape it belongs to.
//
// It is the independent check of the renderer (packages layout and pptx),
// off the path of a presentation: the tests run it on the corpus of every
// theme and every kind (slidestest), in both programs, and a finding fails
// the build. On the path, the renderer's own measurement during layout is
// exact for the fonts a slide is drawn in, and it is what the model can
// act on; nothing here is waited for when a presentation is made.
//
// The rules (layout_rules.go): every word on its slide; no two words over
// each other; each box's text whole inside its box; no line through text;
// no filled shape hiding text; nothing under 12 pt and no body under
// 16 pt; text that reads against what it sits on (WCAG 2.1).
//
// Origin: another app's deliverables (layout.go, layout_rules.go and the
// .pptx half of structure.go), commit b099d1e50, same owner; Hearth's own
// from then on. Changed: a package of its own with one entry point,
// Check, and the two converters a test calls.
package layoutcheck

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Check is every finding of a presentation's structure and of its drawn
// PDF: none means it was drawn as laid out. It runs pdftotext, which must
// be installed.
func Check(ctx context.Context, pptx, pdf []byte) ([]string, error) {
	structural := checkPPTX(pptx)
	findings := append([]string(nil), structural.findings...)
	listed, err := words(ctx, pdf)
	if err != nil {
		return nil, err
	}
	pages, err := readPDFWords(listed)
	if err != nil {
		return nil, fmt.Errorf("layoutcheck: reading the drawn words: %w", err)
	}
	if structural.pages > 0 && len(pages) != structural.pages {
		findings = append(findings, fmt.Sprintf("the drawing has %d pages for %d slides", len(pages), structural.pages))
		return findings, nil
	}
	deck, err := readDeckShapes(pptx)
	if err != nil {
		return nil, fmt.Errorf("layoutcheck: reading the presentation's shapes: %w", err)
	}
	return append(findings, layoutFindings(pages, &deck)...), nil
}

// words is pdftotext -bbox-layout's list of every word and its box.
func words(ctx context.Context, pdf []byte) ([]byte, error) {
	dir, err := os.MkdirTemp("", "layoutcheck-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	in, out := filepath.Join(dir, "drawn.pdf"), filepath.Join(dir, "words.html")
	if err := os.WriteFile(in, pdf, 0o600); err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "pdftotext", "-bbox-layout", in, out)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("layoutcheck: pdftotext: %w: %s", err, stderr.String())
	}
	return os.ReadFile(out)
}
