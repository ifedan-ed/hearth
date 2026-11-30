package pdfengine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/fault"
	"hearth/internal/pdfengine/pdftest"
)

// engine is the hearth-pdf named by TEST_PDF_ENGINE (scripts/test.sh sets
// it when scripts/build-pdf-engine.sh has built one into pdf/bin); the
// tests skip without it.
func engine(t *testing.T, mut func(*Config)) *Engine {
	t.Helper()
	p := os.Getenv("TEST_PDF_ENGINE")
	if p == "" {
		t.Skip("TEST_PDF_ENGINE not set (scripts/build-pdf-engine.sh builds pdf/bin/hearth-pdf)")
	}
	cfg := Config{Path: p, Limiter: jailtest.Program(t), ModelsDir: os.Getenv("TEST_PDF_MODELS"), Workers: 2, Timeout: time.Minute, MemoryMB: 1536, WorkDir: t.TempDir()}
	if mut != nil {
		mut(&cfg)
	}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func job(t *testing.T, e *Engine) *Job {
	t.Helper()
	j, err := e.NewJob()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })
	return j
}

// textPDF makes a PDF of text through the engine itself.
func textPDF(t *testing.T, j *Job, name, text string) {
	t.Helper()
	_, err := j.Run(context.Background(), []Step{
		{Tool: "doc_create", Args: map[string]any{"from": "text", "text": text}},
		{Tool: "doc_save", Args: map[string]any{"doc": 1, "path": name}},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestOffWithoutPath(t *testing.T) {
	e, err := New(Config{})
	if err != nil || e != nil || e.Enabled() || e.OCR() || e.TSA() != "" {
		t.Fatalf("New(empty) = %v, %v", e, err)
	}
	if _, err := e.NewJob(); !errors.Is(err, ErrOff) {
		t.Fatalf("NewJob on a nil engine = %v", err)
	}
	if _, err := New(Config{Path: t.TempDir()}); err == nil {
		t.Fatal("a folder was accepted as the engine")
	}
}

// A file over the limit is the API's 413 in PDF words (the folder's
// rules themselves are internal/confined's tests).
func TestPutOverLimitIs413(t *testing.T) {
	prog := filepath.Join(t.TempDir(), "engine")
	if err := os.WriteFile(prog, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e, err := New(Config{Path: prog, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	j := job(t, e)
	var f *fault.Error
	if err := j.Put("big", strings.NewReader("12345"), 4); !errors.As(err, &f) || f.Status != 413 {
		t.Fatalf("Put over the limit = %v", err)
	}
}

func TestMergeRotateAndText(t *testing.T) {
	e := engine(t, nil)
	j := job(t, e)
	textPDF(t, j, "a.pdf", "Alpha page")
	textPDF(t, j, "b.pdf", "Beta page")
	rep, err := j.Run(context.Background(), []Step{
		{Tool: "doc_combine", Args: map[string]any{"paths": []string{"a.pdf", "b.pdf"}, "out": "ab0.pdf"}},
		{Tool: "doc_open", Args: map[string]any{"path": "ab0.pdf"}},
		{Tool: "page_rotate", Args: map[string]any{"doc": 1, "pages": []int{2}, "degrees": 90}},
		{Tool: "doc_save", Args: map[string]any{"doc": 1, "path": "ab.pdf"}},
		{Tool: "doc_open", Args: map[string]any{"path": "ab.pdf"}},
		{Tool: "doc_info", Args: map[string]any{"doc": 2}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var info struct {
		Pages []struct {
			Rotation int `json:"rotation"`
		} `json:"pages"`
	}
	if err := rep.First(5, &info); err != nil || len(info.Pages) != 2 || info.Pages[0].Rotation != 0 || info.Pages[1].Rotation != 90 {
		t.Fatalf("pages = %+v, %v", info.Pages, err)
	}
	data, _ := j.ReadFile("ab.pdf")
	if got := pdftest.Text(t, data); !strings.Contains(got, "Alpha") || !strings.Contains(got, "Beta") {
		t.Fatalf("merged text = %q", got)
	}
}

// Redaction removes the text for good: PDFium, reading the saved file,
// finds no trace of it, while the rest of the page survives.
func TestRedactionLeavesNoText(t *testing.T) {
	e := engine(t, nil)
	j := job(t, e)
	textPDF(t, j, "in.pdf", "Account number 4711-0815 belongs to Jane.\nThe rest stays.")
	_, err := j.Run(context.Background(), []Step{
		{Tool: "doc_open", Args: map[string]any{"path": "in.pdf"}},
		{Tool: "redact_mark", Args: map[string]any{"doc": 1, "find": "4711-0815"}},
		{Tool: "redact_apply", Args: map[string]any{"doc": 1}},
		{Tool: "doc_save", Args: map[string]any{"doc": 1, "path": "out.pdf"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := j.ReadFile("out.pdf")
	got := pdftest.Text(t, data)
	if strings.Contains(got, "4711") || strings.Contains(got, "0815") {
		t.Fatalf("redacted text still readable: %q", got)
	}
	if !strings.Contains(got, "The rest stays") {
		t.Fatalf("unredacted text lost: %q", got)
	}
	if strings.Contains(string(data), "4711") {
		t.Fatal("redacted text still in the file's bytes")
	}
}

// A broken file is a step error with the engine's words, not a crash.
func TestBrokenFileIsAStepError(t *testing.T) {
	e := engine(t, nil)
	j := job(t, e)
	if err := j.PutBytes("bad.pdf", []byte("%PDF-1.7\nthis is not a pdf")); err != nil {
		t.Fatal(err)
	}
	_, err := j.Run(context.Background(), []Step{{Tool: "doc_open", Args: map[string]any{"path": "bad.pdf"}}})
	var se *StepError
	if !errors.As(err, &se) || se.Tool != "doc_open" || se.Message == "" {
		t.Fatalf("err = %v", err)
	}
}

// The engine cannot read outside its folder.
func TestEngineConfinedToJob(t *testing.T) {
	e := engine(t, nil)
	j := job(t, e)
	_, err := j.Run(context.Background(), []Step{{Tool: "doc_open", Args: map[string]any{"path": "/etc/passwd"}}})
	var se *StepError
	if !errors.As(err, &se) {
		t.Fatalf("reading /etc/passwd: %v", err)
	}
	_, err = j.Run(context.Background(), []Step{{Tool: "hearth_dss", Args: map[string]any{"path": "../../etc/passwd"}}})
	if !errors.As(err, &se) || !strings.Contains(se.Message, "inside the job folder") {
		t.Fatalf("hearth_dss outside: %v", err)
	}
}

func TestTimeoutKillsTheJob(t *testing.T) {
	e := engine(t, func(c *Config) { c.Timeout = time.Millisecond })
	j := job(t, e)
	_, err := j.Run(context.Background(), []Step{{Tool: "doc_create", Args: map[string]any{"from": "blank", "pages": 2000}}})
	if err == nil || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("err = %v", err)
	}
}

// A scanned page (only a picture) becomes searchable: the words OCR reads
// are there for PDFium afterwards. Within the job memory limit.
func TestOCRMakesAScanSearchable(t *testing.T) {
	e := engine(t, nil)
	if !e.OCR() {
		t.Skip("TEST_PDF_MODELS not set")
	}
	j := job(t, e)
	textPDF(t, j, "text.pdf", "Quarterly report\nRevenue grew in the northern region.")
	_, err := j.Run(context.Background(), []Step{
		{Tool: "doc_open", Args: map[string]any{"path": "text.pdf"}},
		{Tool: "page_render", Args: map[string]any{"doc": 1, "page": 1, "dpi": 200}, Out: "page.png"},
		{Tool: "doc_create", Args: map[string]any{"from": "images", "paths": []string{"page.png"}, "dpi": 200}},
		{Tool: "doc_save", Args: map[string]any{"doc": 2, "path": "scan.pdf"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	scan, _ := j.ReadFile("scan.pdf")
	if got := pdftest.Text(t, scan); strings.TrimSpace(got) != "" {
		t.Fatalf("the scan already has text: %q", got)
	}
	_, err = j.Run(context.Background(), []Step{
		{Tool: "doc_open", Args: map[string]any{"path": "scan.pdf"}},
		{Tool: "ocr_recognize", Args: map[string]any{"doc": 1, "engine": "ocrs"}},
		{Tool: "doc_save", Args: map[string]any{"doc": 1, "path": "ocr.pdf"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := j.ReadFile("ocr.pdf")
	got := strings.ToLower(pdftest.Text(t, data))
	for _, w := range []string{"quarterly", "report", "revenue", "northern"} {
		if !strings.Contains(got, w) {
			t.Errorf("OCR text lacks %q: %q", w, got)
		}
	}
}
