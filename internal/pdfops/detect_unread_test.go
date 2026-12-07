package pdfops

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/pdfengine"
)

// TestDetectUnreadOnScans: of every PDF the PDF tests use (the browser
// tests' fixtures and the detection corpus's committed forms), only the
// real scan (scanned-contract.pdf, a picture of a 1939 form) has pages
// listed as unread, all of them; a lab report full of text with a logo,
// a pictured chart on a page of its own and a drawn chart on another
// (lab-report.pdf) has none, nor has any other document of text with
// pictures (brochure.pdf, certificate.pdf). Recognise text is offered
// for those pages only (web/src/screens/pdf/FillSign.tsx).
func TestDetectUnreadOnScans(t *testing.T) {
	path := os.Getenv("TEST_PDF_ENGINE")
	if path == "" {
		t.Skip("TEST_PDF_ENGINE not set (scripts/build-pdf-engine.sh)")
	}
	e, err := pdfengine.New(pdfengine.Config{Path: path, Limiter: jailtest.Program(t), Workers: 2, Timeout: 5 * time.Minute, MemoryMB: 1536, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, glob := range []string{"../../web/e2e/fixtures/*.pdf", "../pdfdetect/testdata/*.pdf"} {
		m, err := filepath.Glob(glob)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, m...)
	}
	if !slices.ContainsFunc(files, func(f string) bool { return filepath.Base(f) == "lab-report.pdf" }) {
		t.Fatal("lab-report.pdf missing from the fixtures")
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			res := analyseBytes(t, e, data)
			var want []int
			if filepath.Base(f) == "scanned-contract.pdf" {
				for p := 1; p <= res.Pages; p++ {
					want = append(want, p)
				}
			}
			if !slices.Equal(res.Unread, want) {
				t.Fatalf("unread %v of %d pages, want %v", res.Unread, res.Pages, want)
			}
		})
	}
}
