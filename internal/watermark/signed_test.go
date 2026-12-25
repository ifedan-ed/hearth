package watermark

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/pdfengine"
	"hearth/internal/pdfengine/pdftest"
	"hearth/internal/testpdf"
)

// A signed PDF is shown marked as any other, and the marked copy holds
// nothing of the unmarked file; it was refused, and so could not be
// opened at all under a watermark policy.
func TestASignedPDFIsMarked(t *testing.T) {
	path := os.Getenv("TEST_PDF_ENGINE")
	if path == "" {
		t.Skip("TEST_PDF_ENGINE not set (scripts/build-pdf-engine.sh)")
	}
	e, err := pdfengine.New(pdfengine.Config{Path: path, Limiter: jailtest.Program(t), Timeout: time.Minute, MemoryMB: 1536, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	j, err := e.NewJob()
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if err := j.PutBytes("in.pdf", testpdf.Book(2, 3, map[int]string{1: "Discharge summary"})); err != nil {
		t.Fatal(err)
	}
	if err := j.PutBytes("id.p12", pdftest.New(t).Identity(t, "Ann", "ann@example.org", "pw")); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Run(context.Background(), []pdfengine.Step{{Tool: "hearth_sign",
		Args: map[string]any{"path": "in.pdf", "out": "signed.pdf", "id": "id.p12", "password": "pw"}}}); err != nil {
		t.Fatal(err)
	}
	signed, err := j.ReadFile("signed.pdf")
	if err != nil {
		t.Fatal(err)
	}
	s := New(e, nil)
	c, err := s.Draw(context.Background(), KindPDF, "application/pdf", Mark{Who: "nurse", At: time.Now()},
		func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(signed)), nil })
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(pdftest.Text(t, c.Data)), "")
	if !strings.Contains(text, "Dischargesummary") || !strings.Contains(text, "nurse") || bytes.Contains(c.Data, []byte("/ByteRange")) {
		t.Fatalf("the marked copy: %q", text)
	}
}
