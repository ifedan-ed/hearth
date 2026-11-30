package httpapi_test

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/confined/jailtest"
	"hearth/internal/ocrengine/ocrtest"
	"hearth/internal/pdfengine/pdftest"
)

// Text recognition in the background, end to end with the real engines
// and the job runner: a picture of text and a two-page scanned PDF are
// found by their words once the "ocr" lane has read them, the PDF's
// bytes untouched (nothing is written to a person's file); the admin
// view counts what is left and what was read. Skips without the PDF
// engine and the recognition helper.
func TestIndexRecognisesScansInTheBackground(t *testing.T) {
	engine := os.Getenv("TEST_PDF_ENGINE")
	if helper, _ := ocrtest.Paths(); engine == "" || helper == "" {
		t.Skip("TEST_PDF_ENGINE and TEST_OCR_HELPER not set (scripts/build-pdf-engine.sh, scripts/build-ocr-helper.sh)")
	}
	e, _, _ := indexEnv(t, func(c *config.Config) {
		c.PDF = config.PDF{Engine: engine, Limiter: jailtest.Program(t), Workers: 2, Timeout: 2 * time.Minute, MemoryMB: 1536}
		c.OCR = ocrConfig(t)
	})
	ctx := context.Background()
	set, err := e.app.Content.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !set.OCR {
		t.Fatal("recognition is not on by default")
	}
	set.OCRRateDay, set.OCRRateNight = 10000, 10000
	if _, err := e.app.Content.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	e.user("root", true, "user")
	e.user("alice", false, "user")
	al, ad := e.client(), e.client()
	must(t, al.signin("alice", pw), 200)
	must(t, ad.signin("root", pw), 200)

	must(t, al.putBytes("/Scans/notice.png", pdftest.TextPNG(t, "PARKING PERMIT", "VALID UNTIL MARCH")), 200)
	// A scan: a PDF made from two pictures, with no text layer.
	must(t, al.putBytes("/Scans/p1.png", pdftest.TextPNG(t, "FIRST PAGE")), 200)
	must(t, al.putBytes("/Scans/p2.png", pdftest.TextPNG(t, "SEARCHABLE TEXT")), 200)
	ids := []int64{}
	for _, p := range []string{"/Scans/p1.png", "/Scans/p2.png"} {
		ids = append(ids, pnum(must(t, al.do("GET", "/api/v1/files/stat?path="+q(p), nil), 200).body["id"]))
	}
	must(t, al.do("POST", "/api/v1/pdf/new", map[string]any{"folder": "/Scans", "name": "Letter", "from": "images", "images": ids}), 200)
	before := download(t, al, "/Scans/Letter.pdf")
	// Before its text is read, a scan cannot be attached and says why
	// (once the index has found it, its recognition is hurried too:
	// index.HurryOCR, tested in internal/index).
	letterID := pnum(must(t, al.do("GET", "/api/v1/files/stat?path="+q("/Scans/Letter.pdf"), nil), 200).body["id"])
	if r := al.do("POST", "/api/v1/copilot/attachments", map[string]any{"file": letterID}); r.status != 422 || !strings.Contains(string(r.raw), "recognised") {
		t.Fatalf("a scan attached before recognition: %d %s", r.status, r.raw)
	}

	// Recognition runs at the idle priority: on a busy machine it waits
	// for free processors, so the wait is long.
	deadline := time.Now().Add(5 * time.Minute)
	for {
		st := must(t, ad.do("GET", "/api/v1/admin/index", nil), 200)
		if st.body["ocrPossible"] != true {
			t.Fatalf("no recognition: %s", st.raw)
		}
		if pnum(st.body["toRecognise"]) == 0 && pnum(st.body["recognised"]) >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("recognition never finished: %s", st.raw)
		}
		time.Sleep(time.Second)
	}
	settle(t, e) // the documents indexed again with their text
	for q, want := range map[string]string{"permit": "/Scans/notice.png", "searchable": "/Scans/Letter.pdf"} {
		if got := hitPaths(search(t, al, q)); !strings.Contains(strings.Join(got, " "), want) {
			t.Fatalf("%q found %v, want %s", q, got, want)
		}
	}
	// The scan attaches to a Copilot question with its recognised text.
	must(t, al.do("POST", "/api/v1/copilot/attachments", map[string]any{"file": letterID}), 201)
	if after := download(t, al, "/Scans/Letter.pdf"); !bytes.Equal(before, after) {
		t.Fatal("recognition wrote to the person's file")
	}
}
