package ocrtext

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/imageops"
	"hearth/internal/ocrengine"
	"hearth/internal/ocrengine/ocrtest"
	"hearth/internal/pdfengine"
	"hearth/internal/pdfengine/pdftest"
)

// engines are the background copies of the helper and the PDF and
// picture engines the tests' environment names (scripts/test.sh); the
// test skips without the helper or the PDF engine.
func engines(t *testing.T) (*ocrengine.Engine, *pdfengine.Engine, *imageops.Engine) {
	t.Helper()
	ocr := ocrtest.Engine(t)
	p := os.Getenv("TEST_PDF_ENGINE")
	if p == "" {
		t.Skip("TEST_PDF_ENGINE not set (scripts/build-pdf-engine.sh)")
	}
	jail := jailtest.Program(t)
	pdf, err := pdfengine.New(pdfengine.Config{Path: p, Limiter: jail, Workers: 2, Timeout: 2 * time.Minute, MemoryMB: 1536, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var img *imageops.Engine
	if ip := os.Getenv("TEST_IMAGE_ENGINE"); ip != "" {
		if img, err = imageops.New(imageops.Config{Path: ip, Limiter: jail, Workers: 1, Threads: 2, Timeout: time.Minute, MemoryMB: 1024,
			MaxPixels: 100_000_000, MaxInput: 64 << 20, WorkDir: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
	}
	return ocr.Background(), pdf.Background(), img.Background()
}

// A scanned PDF is read a page at a time, with its page count; a picture
// is read as one page, upright and scaled down first when it needs it
// (an SVG the helper does not read, one larger than MaxSide). Nothing
// reads text that is not there; each reading says its model.
func TestRecognise(t *testing.T) {
	ocr, pdf, img := engines(t)
	r := New(ocr, pdf, img)
	ctx := context.Background()

	scan := scanPDF(t, pdf, [][]string{{"FIRST PAGE OF THE LETTER"}, {"REFUND WITHIN THIRTY DAYS", "REFERENCE QX 4471"}})
	rd, err := r.Recognise(ctx, "scan.pdf", "application/pdf", scan, 2, "small")
	if err != nil || rd.Pages != 2 || rd.Model != "small" || !strings.Contains(rd.Text, "WITHIN") || !strings.Contains(rd.Text, "4471") ||
		!strings.Contains(rd.Text, "\n") || strings.Contains(rd.Text, "FIRST") {
		t.Fatalf("page 2: %+v %v", rd, err)
	}
	if strings.Index(rd.Text, "REFUND") > strings.Index(rd.Text, "REFERENCE") {
		t.Fatalf("lines out of order: %q", rd.Text)
	}

	words := pdftest.TextPNG(t, "OPENING HOURS", "MONDAY TO FRIDAY")
	rd, err = r.Recognise(ctx, "hours.png", "image/png", words, 1, "tiny")
	if err != nil || rd.Pages != 1 || rd.Model != "tiny" || !strings.Contains(rd.Text, "HOURS") {
		t.Fatalf("png with tiny: %+v %v", rd, err)
	}

	blank := encode(t, image.NewGray(image.Rect(0, 0, 800, 600)), "png")
	if rd, err = r.Recognise(ctx, "blank.png", "image/png", blank, 1, "small"); err != nil || strings.TrimSpace(rd.Text) != "" {
		t.Fatalf("blank: %+v %v", rd, err)
	}

	if _, err := r.Recognise(ctx, "a.zip", "application/zip", []byte("PK"), 1, "small"); err != ErrNotReadable {
		t.Fatalf("a zip: %v", err)
	}
	// Not a picture at all, under a picture's type: never words (the
	// picture engine refuses it, or the helper answers it unreadable).
	if rd, _ = r.Recognise(ctx, "bad.png", "image/png", []byte("not a picture"), 1, "small"); rd.Text != "" {
		t.Fatalf("a broken picture: %+v", rd)
	}

	if img == nil {
		t.Log("TEST_IMAGE_ENGINE not set: the pictures the picture engine draws first are not checked")
		return
	}
	// Larger than MaxSide: drawn smaller first, then read.
	src, _ := png.Decode(bytes.NewReader(words))
	big := image.NewGray(image.Rect(0, 0, MaxSide+800, 1200))
	for y := range big.Bounds().Dy() {
		for x := range big.Bounds().Dx() {
			big.Set(x, y, color.White)
		}
	}
	for y := range src.Bounds().Dy() {
		for x := range src.Bounds().Dx() {
			big.Set(x*2+100, y*2+100, src.At(x, y))
			big.Set(x*2+101, y*2+100, src.At(x, y))
			big.Set(x*2+100, y*2+101, src.At(x, y))
			big.Set(x*2+101, y*2+101, src.At(x, y))
		}
	}
	rd, err = r.Recognise(ctx, "big.jpg", "image/jpeg", encode(t, big, "jpeg"), 1, "small")
	if err != nil || !strings.Contains(rd.Text, "HOURS") {
		t.Fatalf("a large photo: %+v %v", rd, err)
	}
	// A format the helper does not read: drawn as a PNG first.
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="1600" height="400"><rect width="1600" height="400" fill="white"/>` +
		`<text x="40" y="200" font-family="sans-serif" font-size="96" fill="black">PARKING AT THE BACK</text></svg>`
	rd, err = r.Recognise(ctx, "sign.svg", "image/svg+xml", []byte(svg), 1, "small")
	if err != nil || !strings.Contains(rd.Text, "PARKING") {
		t.Fatalf("svg: %+v %v", rd, err)
	}
}

// scanPDF makes a PDF whose pages are pictures of text (a scan), through
// the engine itself.
func scanPDF(t *testing.T, e *pdfengine.Engine, pages [][]string) []byte {
	t.Helper()
	j, err := e.NewJob()
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	var names []string
	for i, lines := range pages {
		name := "p" + string(rune('1'+i)) + ".png"
		if err := j.PutBytes(name, pdftest.TextPNG(t, lines...)); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if _, err := j.Run(context.Background(), []pdfengine.Step{{Tool: "doc_create_multiple", Args: map[string]any{"paths": names, "out": "scan.pdf"}}}); err != nil {
		t.Fatal(err)
	}
	data, err := j.ReadFile("scan.pdf")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func encode(t *testing.T, m image.Image, format string) []byte {
	t.Helper()
	var b bytes.Buffer
	var err error
	if format == "jpeg" {
		err = jpeg.Encode(&b, m, &jpeg.Options{Quality: 90})
	} else {
		err = png.Encode(&b, m)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestRecogniseALargeScan: a long scanned PDF (letter pages at 300 dpi,
// each a picture of forty lines of text) is read a page a job as the
// index reads it, every page by the small model under the server's
// limits (the PDF engine's 1.5 GB, the helper's 2 GB), and each page's
// words come back for the index to make findable. The processes' peak
// memory is logged (2026-12-04: the reading of 22 pages had failed out of
// memory).
func TestRecogniseALargeScan(t *testing.T) {
	ocr, pdf, img := engines(t)
	r := New(ocr, pdf, img)
	ctx := context.Background()
	const pages = 12
	j, err := pdf.NewJob()
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	// A word for each page (digits read as letters now and then: 0 and O).
	words := strings.Fields("ALPHA BRAVO CHARLIE DELTA ECHO FOXTROT GOLF HOTEL INDIA JULIET KILO LIMA")
	var names []string
	for p := range pages {
		var lines []string
		for i := range 40 {
			lines = append(lines, fmt.Sprintf("%s LINE %d THE WARD ROUND STARTS AT EIGHT", words[p], i+1))
		}
		name := fmt.Sprintf("p%02d.png", p+1)
		if err := j.PutBytes(name, ocrtest.Page(t, 2550, 3300, 3, lines...)); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if _, err := j.Run(ctx, []pdfengine.Step{{Tool: "doc_create_multiple", Args: map[string]any{"paths": names, "out": "scan.pdf"}}}); err != nil {
		t.Fatal(err)
	}
	scan, err := j.ReadFile("scan.pdf")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for n := 1; n <= pages; n++ {
		rd, err := r.Recognise(ctx, "scan.pdf", "application/pdf", scan, n, "small")
		if err != nil {
			t.Fatalf("page %d: %v", n, err)
		}
		want := words[n-1] + " LINE 39"
		if rd.Pages != pages || rd.Model != "small" || !strings.Contains(rd.Text, want) || !strings.Contains(rd.Text, "WARD ROUND") {
			t.Fatalf("page %d: %d pages, %s, %q", n, rd.Pages, rd.Model, rd.Text)
		}
	}
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_CHILDREN, &ru)
	t.Logf("%d pages in %v; the engines' peak resident memory %d MB", pages, time.Since(start).Round(time.Second), ru.Maxrss/1024)
}
