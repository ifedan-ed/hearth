package pdfops

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/ocrcloud"
	"hearth/internal/ocrengine"
	"hearth/internal/ocrengine/ocrtest"
	"hearth/internal/pdfdetect"
	"hearth/internal/pdfengine"
	"hearth/internal/pdfengine/pdftest"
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
	if !slices.ContainsFunc(after.Suggestions, func(s pdfdetect.DetectedSuggestion) bool { return s.Kind == pdfdetect.KindSignature }) {
		t.Fatalf("no place to sign found on the recognised scan: %+v", after.Suggestions)
	}
}

// scanJob is a job of e holding the scanned contract as in.pdf.
func scanJob(t *testing.T, e *pdfengine.Engine) *pdfengine.Job {
	t.Helper()
	data, err := os.ReadFile("../../web/e2e/fixtures/scanned-contract.pdf")
	if err != nil {
		t.Fatal(err)
	}
	j, err := e.NewJob()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	if err := j.PutBytes("in.pdf", data); err != nil {
		t.Fatal(err)
	}
	return j
}

// analyseBytes analyses a PDF in a job of its own.
func analyseBytes(t *testing.T, e *pdfengine.Engine, pdf []byte) pdfdetect.Result {
	t.Helper()
	j, err := e.NewJob()
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if err := j.PutBytes("in.pdf", pdf); err != nil {
		t.Fatal(err)
	}
	res, err := AnalyseJob(context.Background(), j)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// TestDetectScanRecognisedByVision: Recognise text with Google Vision
// (OCR_PROVIDER=google-vision) on the scanned contract, against a
// stand-in that answers page 1 with Vision's real recorded answer for
// that very drawing (internal/ocrcloud/testdata) and the other pages with
// no text: page 1's words become the text layer, in their places, and
// Fill & Sign finds the place to sign there; the pages without text stay
// unread. No call leaves the machine.
func TestDetectScanRecognisedByVision(t *testing.T) {
	path := os.Getenv("TEST_PDF_ENGINE")
	if path == "" {
		t.Skip("TEST_PDF_ENGINE not set (scripts/build-pdf-engine.sh)")
	}
	recorded, err := os.ReadFile("../ocrcloud/testdata/vision-contract-p1.json")
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	standin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			_, _ = w.Write(recorded)
			return
		}
		_, _ = w.Write([]byte(`{"responses":[{}]}`))
	}))
	defer standin.Close()
	e, err := pdfengine.New(pdfengine.Config{Path: path, Limiter: jailtest.Program(t), Workers: 2, Timeout: 5 * time.Minute, MemoryMB: 1536, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	j := scanJob(t, e)
	r, err := recogniseJob(context.Background(), j, ocrcloud.NewVision("AIza-test", standin.URL), ocrcloud.ModelVision, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !r.written || r.words < 350 || calls.Load() != 3 {
		t.Fatalf("%d words written %v, %d requests", r.words, r.written, calls.Load())
	}
	layered, err := j.ReadFile("out.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if got := pdftest.Text(t, layered); !strings.Contains(got, "DESIGNATION, CHANGE, OR REVOCATION OF BENEFICIARY") {
		t.Fatalf("the layer's text: %.400q", got)
	}
	res := analyseBytes(t, e, layered)
	t.Logf("unread %v, recognised %v, suggestions %+v", res.Unread, res.Recognised, res.Suggestions)
	signOn1 := 0
	for _, s := range res.Suggestions {
		if s.Page == 1 && s.Kind == pdfdetect.KindSignature {
			signOn1++
		}
	}
	if !slices.Equal(res.Recognised, []int{1}) || !slices.Equal(res.Unread, []int{2, 3}) || signOn1 == 0 {
		t.Fatalf("recognised %v, unread %v, places to sign on page 1: %d", res.Recognised, res.Unread, signOn1)
	}
}

// TestMistralLaysOneBlockAndFindsNoPlace: with Mistral OCR
// (OCR_PROVIDER=mistral, text only) Recognise text lays each page's text
// as one block: the PDF can be searched, and Fill & Sign suggests no
// place it could not put where it belongs.
func TestMistralLaysOneBlockAndFindsNoPlace(t *testing.T) {
	path := os.Getenv("TEST_PDF_ENGINE")
	if path == "" {
		t.Skip("TEST_PDF_ENGINE not set (scripts/build-pdf-engine.sh)")
	}
	standin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"object":"ocr","pages":[{"index":0,"markdown":"# DESIGNATION OF BENEFICIARY\n\n(Written signature of designator in full) ________\n\nDate: ______"}]}`))
	}))
	defer standin.Close()
	e, err := pdfengine.New(pdfengine.Config{Path: path, Limiter: jailtest.Program(t), Workers: 2, Timeout: 5 * time.Minute, MemoryMB: 1536, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	j := scanJob(t, e)
	r, err := recogniseJob(context.Background(), j, ocrcloud.NewMistral(standin.URL, "sk-test"), ocrcloud.ModelMistral, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !r.written || r.words != 3 {
		t.Fatalf("%d words (one block a page), written %v", r.words, r.written)
	}
	layered, err := j.ReadFile("out.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if got := pdftest.Text(t, layered); !strings.Contains(got, "DESIGNATION OF BENEFICIARY") {
		t.Fatalf("the layer's text: %.400q", got)
	}
	res := analyseBytes(t, e, layered)
	if len(res.Suggestions) != 0 || len(res.Unread) != 0 {
		t.Fatalf("suggestions %+v, unread %v: want none", res.Suggestions, res.Unread)
	}
}
