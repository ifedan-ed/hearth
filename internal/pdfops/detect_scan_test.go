package pdfops

import (
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/pdfengine"
)

// A scanned contract's place to sign is found by text recognition with a
// job's default memory (PDF_MEMORY_MB, 1536), whatever the machine's
// processor: the recognition of one scanned page went past it on the
// AMD EPYC test machine, the engine stopped, and the browser test of
// Fill & Sign through a scan (web/e2e/pdf-detect.spec.ts) found nothing
// to sign (pdfengine's analysisMemoryMB).
// Needs the engine and its models (TEST_PDF_ENGINE, TEST_PDF_MODELS).
func TestDetectScannedContract(t *testing.T) {
	path, models := os.Getenv("TEST_PDF_ENGINE"), os.Getenv("TEST_PDF_MODELS")
	if path == "" || models == "" {
		t.Skip("TEST_PDF_ENGINE and TEST_PDF_MODELS not set (scripts/build-pdf-engine.sh)")
	}
	data, err := os.ReadFile("../../web/e2e/fixtures/scanned-contract.pdf")
	if err != nil {
		t.Fatal(err)
	}
	e, err := pdfengine.New(pdfengine.Config{Path: path, Limiter: jailtest.Program(t), ModelsDir: models, Workers: 2,
		Timeout: 5 * time.Minute, MemoryMB: 1536, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	// The detector the service runs the analysis on (New's Separate(1)).
	j, err := e.Separate(1).NewJob()
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if err := j.PutBytes("in.pdf", data); err != nil {
		t.Fatal(err)
	}
	res, err := AnalyseJob(context.Background(), j, true, slog.New(slog.NewTextHandler(testWriter{t}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Recognised) == 0 || res.Counts().Sign == 0 {
		t.Fatalf("recognised pages %v, places to sign %d: want the scan read and its signature line found", res.Recognised, res.Counts().Sign)
	}
}

// testWriter sends the analysis's log (a page recognition failed on) to
// the test's own log.
type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Log(string(p))
	return len(p), nil
}
