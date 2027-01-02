package preview

import (
	"context"
	"fmt"
	"image"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
)

// fromPDF renders a PDF's first page (pdfEngine.draw).
func (g *Generator) fromPDF(ctx context.Context, src Source, maxW, maxH int) ([]byte, string, error) {
	a, err := g.pdf.do(ctx, src, pdfWork{Kind: workDraw, Width: maxW, Height: maxH, Quality: g.cfg.JPEGQuality}, nil)
	return a.Data, a.Type, err
}

// draw is a document's first page as a thumbnail, and its content type.
func (e *pdfEngine) draw(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, maxW, maxH, quality int) ([]byte, string, error) {
	page, err := inst.RenderPageInPixels(&requests.RenderPageInPixels{
		Page:  requests.Page{ByIndex: &requests.PageByIndex{Document: doc, Index: 0}},
		Width: maxW, Height: maxH,
	})
	if err != nil {
		return nil, "", fmt.Errorf("preview: pdf render: %w", err)
	}
	defer page.Cleanup()
	// On a white page: PDF pages are paper; a transparent one would show
	// the app's background through.
	rendered := page.Result.RenderedImage
	b := rendered.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for i := range out.Pix {
		out.Pix[i] = 0xFF
	}
	drawOver(out, rendered)
	return encode(out, quality)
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
// it: internal/extract reads PDFs this way for the content
// index and for comparing versions, on the same slots as the
// thumbnails. A scanned page without a text layer comes back empty.
func (g *Generator) PDFText(ctx context.Context, data []byte, maxPages int) ([]string, error) {
	return g.pdfTexts(ctx, data, maxPages, false)
}

// PDFLaidText is PDFText laid out for reading (tables as
// Markdown, columns one after the other): what the Copilot reads of a PDF
// file or attachment (extract's WithLayout).
func (g *Generator) PDFLaidText(ctx context.Context, data []byte, maxPages int) ([]string, error) {
	return g.pdfTexts(ctx, data, maxPages, true)
}

// pdfTexts is the text of a PDF in memory, plain or laid out, up to
// maxPages.
func (g *Generator) pdfTexts(ctx context.Context, data []byte, maxPages int, laid bool) ([]string, error) {
	var out []string
	_, err := g.eachPage(ctx, BytesSource(data), 1, maxPages, laid, func(_ int, text string) bool {
		out = append(out, text)
		return true
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}
