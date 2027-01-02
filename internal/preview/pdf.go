package preview

import (
	"context"
	"fmt"
	"image"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/responses"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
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
			// The library's own features, and a page being drawn can be
			// stopped (withPDF).
			RuntimeConfig: wazero.NewRuntimeConfig().WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling).
				WithCloseOnContextDone(true),
		})
	})
	return g.pdfErr
}

// fromPDF renders a PDF's first page.
func (g *Generator) fromPDF(ctx context.Context, src Source, maxW, maxH int) ([]byte, string, error) {
	var out *image.RGBA
	err := g.withPDF(ctx, src, func(inst pdfium.Pdfium, doc *responses.OpenDocument) error {
		page, err := inst.RenderPageInPixels(&requests.RenderPageInPixels{
			Page:  requests.Page{ByIndex: &requests.PageByIndex{Document: doc.Document, Index: 0}},
			Width: maxW, Height: maxH,
		})
		if err != nil {
			return fmt.Errorf("preview: pdf render: %w", err)
		}
		defer page.Cleanup()
		// The pixels live in WebAssembly memory until Cleanup: copy them
		// out on a white page (PDF pages are paper; a transparent one
		// would show the app's background through).
		rendered := page.Result.RenderedImage
		b := rendered.Bounds()
		out = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		for i := range out.Pix {
			out.Pix[i] = 0xFF
		}
		drawOver(out, rendered)
		return nil
	})
	if err != nil {
		return nil, "", err
	}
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
	var out []string
	_, err := g.eachPage(ctx, BytesSource(data), 1, maxPages, read, func(_ int, text string) bool {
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
