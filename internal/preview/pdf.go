package preview

import (
	"context"
	"fmt"
	"image"

	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
)

// startPDF starts the PDFium pool on first use: compiling the WebAssembly
// module takes a second or so and some memory, which a server that never
// sees a PDF should not pay. The modules get no file system at all (the
// library would mount / by default); documents are handed over as readers.
func (g *Generator) startPDF() error {
	g.pdfOnce.Do(func() {
		g.pdfPool, g.pdfErr = webassembly.Init(webassembly.Config{
			MinIdle: 0, MaxIdle: 1, MaxTotal: g.cfg.PDFWorkers,
			FSConfig: wazero.NewFSConfig(),
		})
	})
	return g.pdfErr
}

// fromPDF renders a PDF's first page.
func (g *Generator) fromPDF(ctx context.Context, src Source, maxW, maxH int) ([]byte, string, error) {
	if err := g.startPDF(); err != nil {
		return nil, "", fmt.Errorf("preview: pdfium: %w", err)
	}
	select {
	case g.pdfSlots <- struct{}{}:
		defer func() { <-g.pdfSlots }()
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	inst, err := g.pdfPool.GetInstanceWithContext(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("preview: pdfium: %w", err)
	}
	defer inst.Close()

	r, err := src.Open(ctx)
	if err != nil {
		return nil, "", err
	}
	defer r.Close()
	doc, err := inst.OpenDocument(&requests.OpenDocument{FileReader: r, FileReaderSize: src.Size()})
	if err != nil {
		// An encrypted or broken PDF has no thumbnail; it still opens in the
		// viewer, which asks for the password.
		return nil, "", ErrUnsupported
	}
	defer inst.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})

	page, err := inst.RenderPageInPixels(&requests.RenderPageInPixels{
		Page:  requests.Page{ByIndex: &requests.PageByIndex{Document: doc.Document, Index: 0}},
		Width: maxW, Height: maxH,
	})
	if err != nil {
		return nil, "", fmt.Errorf("preview: pdf render: %w", err)
	}
	defer page.Cleanup()
	// The pixels live in WebAssembly memory until Cleanup: copy them out on
	// a white page (PDF pages are paper; a transparent one would show the
	// app's background through).
	rendered := page.Result.RenderedImage
	b := rendered.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for i := range out.Pix {
		out.Pix[i] = 0xFF
	}
	drawOver(out, rendered)
	return g.encode(out)
}

// drawOver composites src over dst (same size), so transparent parts of a
// page come out white.
func drawOver(dst *image.RGBA, src image.Image) {
	b := src.Bounds()
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			r, g, bl, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			i := dst.PixOffset(x, y)
			inv := 0xFFFF - a
			dst.Pix[i] = uint8((r + uint32(dst.Pix[i])*inv/0xFF) >> 8)
			dst.Pix[i+1] = uint8((g + uint32(dst.Pix[i+1])*inv/0xFF) >> 8)
			dst.Pix[i+2] = uint8((bl + uint32(dst.Pix[i+2])*inv/0xFF) >> 8)
			dst.Pix[i+3] = 0xFF
		}
	}
}

// PDFText is a PDF's text, page by page, up to maxPages, as PDFium gives
// it (plainPage): internal/extract reads PDFs this way for the content
// index and for comparing versions, on the same pool and slots as the
// thumbnails. A scanned page without a text layer comes back empty.
func (g *Generator) PDFText(ctx context.Context, data []byte, maxPages int) ([]string, error) {
	return g.pdfTexts(ctx, data, maxPages, plainPage)
}

// PDFLaidText is PDFText laid out for reading (laidPage: tables as
// Markdown, columns one after the other): what the Copilot reads of a PDF
// file or attachment (extract's WithLayout).
func (g *Generator) PDFLaidText(ctx context.Context, data []byte, maxPages int) ([]string, error) {
	return g.pdfTexts(ctx, data, maxPages, laidPage)
}

// pdfTexts is the text of a PDF in memory, each page read by read, up to
// maxPages.
func (g *Generator) pdfTexts(ctx context.Context, data []byte, maxPages int, read pageReader) ([]string, error) {
	if err := g.startPDF(); err != nil {
		return nil, fmt.Errorf("preview: pdfium: %w", err)
	}
	select {
	case g.pdfSlots <- struct{}{}:
		defer func() { <-g.pdfSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	inst, err := g.pdfPool.GetInstanceWithContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("preview: pdfium: %w", err)
	}
	defer inst.Close()
	doc, err := inst.OpenDocument(&requests.OpenDocument{File: &data})
	if err != nil {
		return nil, ErrUnsupported
	}
	defer inst.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
	n, err := inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return nil, fmt.Errorf("preview: pdf pages: %w", err)
	}
	pages := min(n.PageCount, maxPages)
	out := make([]string, 0, pages)
	for i := range pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		t, err := read(inst, doc.Document, i)
		if err != nil {
			return nil, fmt.Errorf("preview: pdf text: %w", err)
		}
		out = append(out, t)
	}
	return out, nil
}
