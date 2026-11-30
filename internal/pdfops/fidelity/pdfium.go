package fidelity

import (
	"fmt"
	"image"
	"math"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/enums"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/structs"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
)

// DPI is the resolution every page is compared at: fine enough that a
// glyph moved by a tenth of a point changes pixels, small enough that a
// whole corpus renders in minutes.
const DPI = 100

// maxPixels caps one page's picture (a plan sheet of A0 and more is drawn
// at a lower resolution instead of hundreds of megapixels).
const maxPixels = 24 << 20

// PDFium renders pages and reads their text with PDFium, the engine
// Hearth's previews use, independent of PdfCraft. Not safe for use from
// several goroutines: one instance, one page at a time.
type PDFium struct {
	pool pdfium.Pool
	inst pdfium.Pdfium
}

// NewPDFium starts one PDFium instance with no file system.
func NewPDFium() (*PDFium, error) {
	pool, err := webassembly.Init(webassembly.Config{MinIdle: 1, MaxIdle: 1, MaxTotal: 1, FSConfig: wazero.NewFSConfig()})
	if err != nil {
		return nil, fmt.Errorf("fidelity: pdfium: %w", err)
	}
	inst, err := pool.GetInstance(time.Minute)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("fidelity: pdfium: %w", err)
	}
	return &PDFium{pool: pool, inst: inst}, nil
}

// Close stops the instance.
func (p *PDFium) Close() {
	_ = p.inst.Close()
	_ = p.pool.Close()
}

// Char is one character PDFium reads on a page, its box in points from
// the top-left of the page as displayed (rotation applied).
type Char struct {
	Text string
	Box  Rect
}

// Page is one rendered page: its picture, the scale it was drawn at
// (pixels per point) and its characters.
type Page struct {
	Image *image.RGBA
	Scale float64
	Chars []Char
}

// Pages renders and reads pages (0-based indexes; nil means all) of a
// PDF. A page outside the document is an error.
func (p *PDFium) Pages(data []byte, password string, which []int) (map[int]*Page, int, error) {
	open := &requests.OpenDocument{File: &data}
	if password != "" {
		open.Password = &password
	}
	doc, err := p.inst.OpenDocument(open)
	if err != nil {
		return nil, 0, fmt.Errorf("fidelity: pdfium open: %w", err)
	}
	defer p.inst.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
	// Forms are drawn as a viewer shows them (widgets with their values).
	form, err := p.inst.FPDFDOC_InitFormFillEnvironment(&requests.FPDFDOC_InitFormFillEnvironment{Document: doc.Document, FormFillInfo: structs.FPDF_FORMFILLINFO{}})
	if err == nil {
		defer p.inst.FPDFDOC_ExitFormFillEnvironment(&requests.FPDFDOC_ExitFormFillEnvironment{FormHandle: form.FormHandle})
	}
	n, err := p.inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return nil, 0, err
	}
	if which == nil {
		for i := 0; i < n.PageCount; i++ {
			which = append(which, i)
		}
	}
	out := map[int]*Page{}
	for _, i := range which {
		if i < 0 || i >= n.PageCount {
			return nil, n.PageCount, fmt.Errorf("fidelity: page %d of %d", i+1, n.PageCount)
		}
		pg, err := p.page(doc.Document, i)
		if err != nil {
			return nil, n.PageCount, fmt.Errorf("fidelity: page %d: %w", i+1, err)
		}
		out[i] = pg
	}
	return out, n.PageCount, nil
}

func (p *PDFium) page(doc references.FPDF_DOCUMENT, i int) (*Page, error) {
	ref := requests.Page{ByIndex: &requests.PageByIndex{Document: doc, Index: i}}
	size, err := p.inst.GetPageSize(&requests.GetPageSize{Page: ref})
	if err != nil {
		return nil, err
	}
	// GetPageSize answers the unrotated size; the picture's own bounds
	// give the displayed one, so only the area matters here.
	dpi := float64(DPI)
	if px := size.Width * size.Height * (dpi / 72) * (dpi / 72); px > maxPixels {
		dpi = math.Floor(dpi * math.Sqrt(maxPixels/px))
	}
	r, err := p.inst.RenderPageInDPI(&requests.RenderPageInDPI{
		Page: ref, DPI: int(dpi), Document: &doc, RenderForm: true,
		RenderFlags: enums.FPDF_RENDER_FLAG_ANNOT,
	})
	if err != nil {
		return nil, err
	}
	rgba, ok := r.Result.RenderedImage.(*image.RGBA)
	if !ok {
		r.Cleanup()
		return nil, fmt.Errorf("unexpected picture type %T", r.Result.RenderedImage)
	}
	img := flatten(rgba)
	r.Cleanup()
	text, err := p.inst.GetPageTextStructured(&requests.GetPageTextStructured{Page: ref, Mode: requests.GetPageTextStructuredModeChars})
	if err != nil {
		return nil, err
	}
	// Characters come in PDF user space (y up, the page's own origin);
	// the harness works in the displayed page's top-left points, as the
	// engine does. The page's own mapping (crop box, rotation) is read
	// from PDFium as an affine map.
	b := img.Bounds()
	toView, err := p.viewMap(ref, float64(b.Dx())/(dpi/72), float64(b.Dy())/(dpi/72))
	if err != nil {
		return nil, err
	}
	chars := make([]Char, 0, len(text.Chars))
	for _, c := range text.Chars {
		pp := c.PointPosition
		x0, y0 := toView(pp.Left, pp.Top)
		x1, y1 := toView(pp.Right, pp.Bottom)
		chars = append(chars, Char{Text: c.Text, Box: Rect{math.Min(x0, x1), math.Min(y0, y1), math.Max(x0, x1), math.Max(y0, y1)}})
	}
	return &Page{Image: img, Scale: dpi / 72, Chars: chars}, nil
}

// flatten copies a rendered picture out of WebAssembly memory onto white
// paper (transparent parts of a page are paper, not black).
func flatten(src *image.RGBA) *image.RGBA {
	b := src.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		so := src.PixOffset(b.Min.X, b.Min.Y+y)
		do := out.PixOffset(0, y)
		for x := 0; x < b.Dx(); x++ {
			s := src.Pix[so+4*x : so+4*x+4]
			a := uint32(s[3])
			d := out.Pix[do+4*x : do+4*x+4]
			// Premultiplied source over white.
			d[0] = uint8(uint32(s[0]) + 255 - a)
			d[1] = uint8(uint32(s[1]) + 255 - a)
			d[2] = uint8(uint32(s[2]) + 255 - a)
			d[3] = 255
		}
	}
	return out
}

// viewMap is the page's map from user space to displayed top-left points
// (w x h), found by asking PDFium where three points land on a device a
// thousand times the page's size (its answers are whole pixels).
func (p *PDFium) viewMap(ref requests.Page, w, h float64) (func(x, y float64) (float64, float64), error) {
	const k = 1000.0
	dev := func(x, y float64) (float64, float64, error) {
		r, err := p.inst.FPDF_PageToDevice(&requests.FPDF_PageToDevice{Page: ref, SizeX: int(w * k), SizeY: int(h * k), PageX: x, PageY: y})
		if err != nil {
			return 0, 0, err
		}
		return float64(r.DeviceX) / k, float64(r.DeviceY) / k, nil
	}
	ox, oy, err := dev(0, 0)
	if err != nil {
		return nil, err
	}
	ax, ay, err := dev(100, 0)
	if err != nil {
		return nil, err
	}
	bx, by, err := dev(0, 100)
	if err != nil {
		return nil, err
	}
	a, b, c, d := (ax-ox)/100, (ay-oy)/100, (bx-ox)/100, (by-oy)/100
	return func(x, y float64) (float64, float64) { return ox + a*x + c*y, oy + b*x + d*y }, nil
}

// Draw renders page (0-based) of a PDF onto a w x h picture of white
// paper through matrix, which maps the displayed page (points from its
// top-left corner, rotation applied) to the picture's pixels. Comments
// and fields are drawn from their appearances alone, with no form
// filling: what Draw makes of an original under an expected map and of
// a result under its plain scale is drawn the same way, so the two can
// be compared pixel for pixel (a page turned by any angle, a page
// fitted to a sheet).
func (p *PDFium) Draw(data []byte, password string, page int, matrix [6]float64, w, h int) (*image.RGBA, error) {
	open := &requests.OpenDocument{File: &data}
	if password != "" {
		open.Password = &password
	}
	doc, err := p.inst.OpenDocument(open)
	if err != nil {
		return nil, fmt.Errorf("fidelity: pdfium open: %w", err)
	}
	defer p.inst.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
	pg, err := p.inst.FPDF_LoadPage(&requests.FPDF_LoadPage{Document: doc.Document, Index: page})
	if err != nil {
		return nil, fmt.Errorf("fidelity: page %d: %w", page+1, err)
	}
	defer p.inst.FPDF_ClosePage(&requests.FPDF_ClosePage{Page: pg.Page})
	bm, err := p.inst.FPDFBitmap_Create(&requests.FPDFBitmap_Create{Width: w, Height: h, Alpha: 0})
	if err != nil {
		return nil, err
	}
	defer p.inst.FPDFBitmap_Destroy(&requests.FPDFBitmap_Destroy{Bitmap: bm.Bitmap})
	if _, err := p.inst.FPDFBitmap_FillRect(&requests.FPDFBitmap_FillRect{Bitmap: bm.Bitmap, Width: w, Height: h, Color: 0xFFFFFFFF}); err != nil {
		return nil, err
	}
	m := structs.FPDF_FS_MATRIX{A: float32(matrix[0]), B: float32(matrix[1]), C: float32(matrix[2]), D: float32(matrix[3]), E: float32(matrix[4]), F: float32(matrix[5])}
	clip := structs.FPDF_FS_RECTF{Left: 0, Top: 0, Right: float32(w), Bottom: float32(h)}
	if _, err := p.inst.FPDF_RenderPageBitmapWithMatrix(&requests.FPDF_RenderPageBitmapWithMatrix{
		Bitmap: bm.Bitmap, Page: requests.Page{ByReference: &pg.Page}, Matrix: m, Clipping: clip, Flags: enums.FPDF_RENDER_FLAG_ANNOT,
	}); err != nil {
		return nil, err
	}
	buf, err := p.inst.FPDFBitmap_GetBuffer(&requests.FPDFBitmap_GetBuffer{Bitmap: bm.Bitmap})
	if err != nil {
		return nil, err
	}
	// BGRx, four bytes a pixel, rows w*4 apart (no alpha: already on paper).
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	if len(buf.Buffer) < w*h*4 {
		return nil, fmt.Errorf("fidelity: a short picture buffer")
	}
	for i := 0; i < w*h; i++ {
		s, d := buf.Buffer[4*i:4*i+4], out.Pix[4*i:4*i+4]
		d[0], d[1], d[2], d[3] = s[2], s[1], s[0], 255
	}
	return out, nil
}

// Text is PDFium's text of page i (0-based) as a viewer built on PDFium
// copies it (FPDFText_GetText: words, the spaces between them, line
// breaks), and the spaces PDFium made up from the gaps between characters
// rather than read from the page (FPDFText_IsGenerated), each as the text
// around it. A text layer that writes its own spaces leaves PDFium none
// to make up.
func (p *PDFium) Text(data []byte, password string, i int) (text string, madeUp []string, err error) {
	open := &requests.OpenDocument{File: &data}
	if password != "" {
		open.Password = &password
	}
	doc, err := p.inst.OpenDocument(open)
	if err != nil {
		return "", nil, fmt.Errorf("fidelity: pdfium open: %w", err)
	}
	defer p.inst.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
	tp, err := p.inst.FPDFText_LoadPage(&requests.FPDFText_LoadPage{Page: requests.Page{ByIndex: &requests.PageByIndex{Document: doc.Document, Index: i}}})
	if err != nil {
		return "", nil, fmt.Errorf("fidelity: pdfium page %d: %w", i+1, err)
	}
	defer p.inst.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: tp.TextPage})
	n, err := p.inst.FPDFText_CountChars(&requests.FPDFText_CountChars{TextPage: tp.TextPage})
	if err != nil {
		return "", nil, err
	}
	all, err := p.inst.FPDFText_GetText(&requests.FPDFText_GetText{TextPage: tp.TextPage, StartIndex: 0, Count: n.Count})
	if err != nil {
		return "", nil, err
	}
	for c := 0; c < n.Count; c++ {
		u, err := p.inst.FPDFText_GetUnicode(&requests.FPDFText_GetUnicode{TextPage: tp.TextPage, Index: c})
		if err != nil {
			return "", nil, err
		}
		if u.Unicode != ' ' {
			continue
		}
		g, err := p.inst.FPDFText_IsGenerated(&requests.FPDFText_IsGenerated{TextPage: tp.TextPage, Index: c})
		if err != nil {
			return "", nil, err
		}
		if g.IsGenerated {
			from := max(0, c-20)
			around, err := p.inst.FPDFText_GetText(&requests.FPDFText_GetText{TextPage: tp.TextPage, StartIndex: from, Count: min(n.Count-from, 40)})
			if err != nil {
				return "", nil, err
			}
			madeUp = append(madeUp, around.Text)
		}
	}
	return all.Text, madeUp, nil
}
