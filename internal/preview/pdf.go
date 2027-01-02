package preview

import (
	"context"
	"fmt"
	"image"
	"sync"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/responses"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
)

// compiledPDF keeps the compiled PDFium for every Generator of the process.
// Each one compiled it anew, which took the tests many minutes.
var compiledPDF = wazero.NewCompilationCache()

// pdfEngine is a pool of PDFium instances, started on first use: compiling
// the WebAssembly module takes a second or so and some memory, which a
// server that never sees a PDF should not pay.
type pdfEngine struct {
	// stops: a call can be stopped in its middle (withPDF). It makes every
	// call into PDFium dearer: laid-out text, which asks for each character,
	// takes three to four times as long.
	stops bool
	once  sync.Once
	pool  pdfium.Pool
	err   error
}

// start starts the pool. The modules get no file system at all (the
// library would mount / by default); documents are handed over as readers.
func (e *pdfEngine) start(workers int) error {
	e.once.Do(func() {
		e.pool, e.err = webassembly.Init(webassembly.Config{
			MinIdle: 0, MaxIdle: 1, MaxTotal: workers,
			FSConfig: wazero.NewFSConfig(),
			// The library's own features.
			RuntimeConfig: wazero.NewRuntimeConfig().WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling).
				WithCloseOnContextDone(e.stops).WithCompilationCache(compiledPDF),
		})
	})
	return e.err
}

// fromPDF renders a PDF's first page.
func (g *Generator) fromPDF(ctx context.Context, src Source, maxW, maxH int) ([]byte, string, error) {
	var out *image.RGBA
	err := g.withPDF(ctx, &g.pdf, src, func(inst pdfium.Pdfium, doc *responses.OpenDocument) error {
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
	return g.pdfTexts(ctx, &g.pdf, data, maxPages, plainPage)
}

// PDFLaidText is PDFText laid out for reading (laidPage: tables as
// Markdown, columns one after the other): what the Copilot reads of a PDF
// file or attachment (extract's WithLayout).
func (g *Generator) PDFLaidText(ctx context.Context, data []byte, maxPages int) ([]string, error) {
	return g.pdfTexts(ctx, &g.pdfFast, data, maxPages, laidPage)
}

// pdfTexts is the text of a PDF in memory, each page read by read, up to
// maxPages.
func (g *Generator) pdfTexts(ctx context.Context, e *pdfEngine, data []byte, maxPages int, read pageReader) ([]string, error) {
	var out []string
	_, err := g.eachPage(ctx, e, BytesSource(data), 1, maxPages, read, func(_ int, text string) bool {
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
