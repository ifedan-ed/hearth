package pdfops

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/ocrengine"
	"hearth/internal/ocrengine/ocrtest"
	"hearth/internal/pdfdetect"
	"hearth/internal/pdfengine"
)

// A scanned contract (web/e2e/fixtures/scanned-contract.pdf, a picture
// of a 1939 form and nothing else) as Fill & Sign meets it:
//
//   - Not recognised yet: the analysis finds no place and lists its page
//     as unread (all three), recognising nothing itself (the engine here
//     has no
//     recognition models: the analysis must not need them; the engine's
//     own recognition went past a job's memory and found nothing,
//     2026-12-05).
//   - After Recognise text (the recogniseJob the background job runs,
//     with the recognition helper): the page is read through the text
//     layer it laid, marked recognised, and its place to sign found.
//
// Needs the engine (TEST_PDF_ENGINE) and the recognition helper
// (TEST_OCR_HELPER, TEST_OCR_MODELS).
func TestDetectScannedContract(t *testing.T) {
	path := os.Getenv("TEST_PDF_ENGINE")
	if path == "" {
		t.Skip("TEST_PDF_ENGINE not set (scripts/build-pdf-engine.sh)")
	}
	ocr := ocrtest.Engine(t)
	data, err := os.ReadFile("../../web/e2e/fixtures/scanned-contract.pdf")
	if err != nil {
		t.Fatal(err)
	}
	// A job's default memory, and no models.
	e, err := pdfengine.New(pdfengine.Config{Path: path, Limiter: jailtest.Program(t), Workers: 2,
		Timeout: 5 * time.Minute, MemoryMB: 1536, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	detector := e.Separate(1)
	analyse := func(pdf []byte) pdfdetect.Result {
		t.Helper()
		j, err := detector.NewJob()
		if err != nil {
			t.Fatal(err)
		}
		defer j.Close()
		if err := j.PutBytes("in.pdf", pdf); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		res, err := AnalyseJob(context.Background(), j)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("analysed in %v: unread %v, recognised %v, %d suggestions, counts %+v", time.Since(start).Round(time.Millisecond),
			res.Unread, res.Recognised, len(res.Suggestions), res.Counts())
		return res
	}

	before := analyse(data)
	if len(before.Unread) != before.Pages || len(before.Suggestions) != 0 || len(before.Recognised) != 0 {
		t.Fatalf("not recognised yet: unread %v of %d pages, recognised %v, suggestions %v: want every page unread and nothing found",
			before.Unread, before.Pages, before.Recognised, before.Suggestions)
	}

	// Recognise text, as the background job runs it.
	j, err := e.NewJob()
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if err := j.PutBytes("in.pdf", data); err != nil {
		t.Fatal(err)
	}
	r, err := recogniseJob(context.Background(), j, ocr, ocrengine.Small, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !r.written || r.words < 50 {
		t.Fatalf("recognised %d words on %d pages, written %v", r.words, r.pages, r.written)
	}
	layered, err := j.ReadFile("out.pdf")
	if err != nil {
		t.Fatal(err)
	}

	after := analyse(layered)
	if len(after.Unread) != 0 || !slices.Equal(after.Recognised, before.Unread) {
		t.Fatalf("recognised: unread %v, recognised %v: want every page read through its text layer", after.Unread, after.Recognised)
	}
	if after.Counts().Sign == 0 {
		t.Fatalf("no place to sign found on the recognised scan: %+v", after.Suggestions)
	}
}
