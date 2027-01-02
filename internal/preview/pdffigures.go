package preview

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"slices"
	"strings"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/enums"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/structs"

	"hearth/internal/pdflayout"
	"hearth/internal/pdfpage"
)

// The pictures embedded in a PDF's pages, for the Copilot to look at
// beside the pages' text (internal/pagefigures keeps them, read_pages
// passes them to the model). Each image object PDFium lists on a page is
// one picture: drawn by PDFium as it shows on the page, at most
// FigureSide pixels on its long side (a large photo is never decoded at
// full size), as JPEG; its caption is the line of text right below it,
// else right above. Images under minPixels on a side (bullets, rules,
// icons) cannot be figures and are left out. Nothing else is looked for.

// PageFigure is one picture on a page, ready for a model.
type PageFigure struct {
	// Caption is the line right next to the picture ("" when none).
	Caption string `json:"caption,omitempty"`
	// Mime, Width, Height and Data: the picture as drawn (JPEG).
	Mime   string `json:"mime"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Data   []byte `json:"data"`
}

const (
	// FigureSide: a picture's long side at most, in pixels; figureScale:
	// pixels per point at most (144 dpi, so small type stays legible);
	// jpegFigure: the JPEG quality.
	FigureSide  = 1024
	figureScale = 2.0
	jpegFigure  = 80
	// minPixels: an image smaller than this on either side is left out.
	minPixels = 48
	// maxFigures: pictures of one page at most (the same small one may be
	// placed thousands of times).
	maxFigures = 30
	// nearBand: how far below or above a picture its caption line may sit
	// (points); captionChars: its length at most.
	nearBand     = 24.0
	captionChars = 200
)

// PDFPageFigures are the pictures on the given pages of a PDF (1-based;
// pages past the end are left out), opening the file once, and how many
// pages it has. A page with none has no entry.
func (g *Generator) PDFPageFigures(ctx context.Context, src Source, pages []int) (out map[int][]PageFigure, count int, err error) {
	out = map[int][]PageFigure{}
	at := 0
	err = g.readPDF(ctx, &g.pdf, src, func(r *pdfpage.Reader, inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, n int) (bool, error) {
		count = n
		for ; at < len(pages); at++ {
			p := pages[at]
			if p < 1 || p > count {
				continue
			}
			if r.Spent() {
				return true, nil
			}
			if err := ctx.Err(); err != nil {
				return false, err
			}
			figs, err := pageFigures(inst, doc, p-1, func() ([]pdflayout.Char, error) { return r.Chars(p - 1) })
			if err != nil {
				return false, fmt.Errorf("preview: pictures of page %d: %w", p, err)
			}
			if len(figs) > 0 {
				out[p] = figs
			}
		}
		return false, nil
	})
	return out, count, err
}

// PDFPageTextFigures is PDFPageText and PDFPageFigures in one pass over
// the pages from to to: each page is loaded once and its characters read
// once, for its laid-out text (pdflayout) and for its pictures'
// captions; pictures only of the pages figures says (nil: none). A page
// without pictures has no entry in figs.
func (g *Generator) PDFPageTextFigures(ctx context.Context, src Source, from, to int, figures func(page int) bool) (texts []string, figs map[int][]PageFigure, pages int, err error) {
	figs = map[int][]PageFigure{}
	p := max(from, 1)
	e := &g.pdfFast
	if figures != nil {
		e = &g.pdf // it may draw
	}
	err = g.readPDF(ctx, e, src, func(r *pdfpage.Reader, inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, n int) (bool, error) {
		pages = n
		for ; p <= min(to, pages); p++ {
			if r.Spent() {
				return true, nil
			}
			if err := ctx.Err(); err != nil {
				return false, err
			}
			chars, err := r.Chars(p - 1)
			if err != nil {
				return false, fmt.Errorf("preview: pdf text: %w", err)
			}
			texts = append(texts, pdflayout.Text(chars))
			if figures == nil || !figures(p) {
				continue
			}
			f, err := pageFigures(inst, doc, p-1, func() ([]pdflayout.Char, error) { return chars, nil })
			if err != nil {
				return false, fmt.Errorf("preview: pictures of page %d: %w", p, err)
			}
			if len(f) > 0 {
				figs[p] = f
			}
		}
		return false, nil
	})
	return texts, figs, pages, err
}

// box is a rectangle in PDF page space: points, y up.
type box struct{ l, b, r, t float64 }

// pageFigures draws one page's pictures, top to bottom. The page is
// named by its index, as the text readers name it, so PDFium's loaded
// page is shared with them (go-pdfium keeps the page last loaded); chars
// gives its characters, asked for only when the page has a picture.
func pageFigures(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, index int, chars func() ([]pdflayout.Char, error)) ([]PageFigure, error) {
	page := requests.Page{ByIndex: &requests.PageByIndex{Document: doc, Index: index}}
	n, err := inst.FPDFPage_CountObjects(&requests.FPDFPage_CountObjects{Page: page})
	if err != nil {
		return nil, err
	}
	var at []box
	for i := 0; i < n.Count; i++ {
		o, err := inst.FPDFPage_GetObject(&requests.FPDFPage_GetObject{Page: page, Index: i})
		if err != nil {
			return nil, err
		}
		t, err := inst.FPDFPageObj_GetType(&requests.FPDFPageObj_GetType{PageObject: o.PageObject})
		if err != nil || t.Type != enums.FPDF_PAGEOBJ_IMAGE {
			continue
		}
		px, err := inst.FPDFImageObj_GetImagePixelSize(&requests.FPDFImageObj_GetImagePixelSize{ImageObject: o.PageObject})
		if err != nil || px.Width < minPixels || px.Height < minPixels {
			continue
		}
		b, err := inst.FPDFPageObj_GetBounds(&requests.FPDFPageObj_GetBounds{PageObject: o.PageObject})
		if err != nil {
			continue
		}
		at = append(at, box{float64(b.Left), float64(b.Bottom), float64(b.Right), float64(b.Top)})
	}
	if len(at) == 0 {
		return nil, nil
	}
	slices.SortStableFunc(at, func(a, b box) int { return int(math.Round(b.t - a.t)) })
	at = at[:min(len(at), maxFigures)]
	w, err := inst.FPDF_GetPageWidthF(&requests.FPDF_GetPageWidthF{Page: page})
	if err != nil {
		return nil, err
	}
	h, err := inst.FPDF_GetPageHeightF(&requests.FPDF_GetPageHeightF{Page: page})
	if err != nil {
		return nil, err
	}
	text, err := chars()
	if err != nil {
		return nil, err
	}
	var out []PageFigure
	for _, b := range at {
		img, err := drawRegion(inst, page, float64(w.PageWidth), float64(h.PageHeight), b)
		if err != nil {
			continue // wholly off the page
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegFigure}); err != nil {
			return nil, err
		}
		out = append(out, PageFigure{Caption: caption(b, text), Mime: "image/jpeg", Width: img.Bounds().Dx(), Height: img.Bounds().Dy(), Data: buf.Bytes()})
	}
	return out, nil
}

// caption is the line of text right below a picture (within nearBand),
// else right above it; "" when neither has one.
func caption(at box, chars []pdflayout.Char) string {
	if l := lines(chars, box{at.l, at.b - nearBand, at.r, at.b}); len(l) > 0 {
		return cut(l[0])
	}
	if l := lines(chars, box{at.l, at.t, at.r, at.t + nearBand}); len(l) > 0 {
		return cut(l[len(l)-1])
	}
	return ""
}

// cut shortens a caption to captionChars on a word.
func cut(s string) string {
	r := []rune(s)
	if len(r) <= captionChars {
		return s
	}
	s = string(r[:captionChars])
	if i := strings.LastIndexByte(s, ' '); i > captionChars/2 {
		s = s[:i]
	}
	return s + " …"
}

// lines are the characters whose middle is inside b, line by line from
// the top, each read left to right, with a space where PDFium's text has
// one. A character joins the line whose height it overlaps (a full stop
// sits low, a capital high: both overlap their line's letters, never the
// next line's).
func lines(chars []pdflayout.Char, b box) []string {
	// spaced: the character follows a space or a line break in PDFium's
	// order (its own spaces' boxes are not where the space is).
	type spaced struct {
		pdflayout.Char
		space bool
	}
	var cs []spaced
	gap := false
	for _, c := range chars {
		if c.R <= ' ' {
			gap = true
			continue
		}
		x, y := (c.Left+c.Right)/2, (c.Bottom+c.Top)/2
		if x >= b.l && x <= b.r && y >= b.b && y <= b.t {
			cs = append(cs, spaced{c, gap})
		}
		gap = false
	}
	slices.SortStableFunc(cs, func(a, c spaced) int { return int(math.Round(100 * ((c.Bottom + c.Top) - (a.Bottom + a.Top)))) })
	var rows [][]spaced
	var lo, hi float64
	for _, c := range cs {
		if n := len(rows); n > 0 && c.Top > lo && c.Bottom < hi {
			rows[n-1] = append(rows[n-1], c)
			lo, hi = min(lo, c.Bottom), max(hi, c.Top)
			continue
		}
		rows = append(rows, []spaced{c})
		lo, hi = c.Bottom, c.Top
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		slices.SortStableFunc(row, func(a, c spaced) int { return int(math.Round(100 * (a.Left - c.Left))) })
		var s strings.Builder
		for j, c := range row {
			if j > 0 && c.space {
				s.WriteByte(' ')
			}
			if c.R == pdflayout.Hyphen {
				c.R = '-'
			}
			s.WriteRune(c.R)
		}
		out = append(out, s.String())
	}
	return out
}

// drawRegion draws the part at of a page (in its own space) as PDFium
// renders it, on white: figureScale pixels a point, at most FigureSide on
// the long side. pw and ph are the page's size as shown.
func drawRegion(inst pdfium.Pdfium, page requests.Page, pw, ph float64, at box) (*image.RGBA, error) {
	scale := min(figureScale, FigureSide/max(at.r-at.l, at.t-at.b))
	// Where the region falls on the page drawn at this scale: PDFium maps
	// its corners (the page's rotation included).
	fw, fh := int(math.Round(pw*scale)), int(math.Round(ph*scale))
	x0, y0, x1, y1 := math.MaxInt, math.MaxInt, math.MinInt, math.MinInt
	for _, p := range [4][2]float64{{at.l, at.b}, {at.l, at.t}, {at.r, at.b}, {at.r, at.t}} {
		d, err := inst.FPDF_PageToDevice(&requests.FPDF_PageToDevice{Page: page, SizeX: fw, SizeY: fh, PageX: p[0], PageY: p[1]})
		if err != nil {
			return nil, err
		}
		x0, y0, x1, y1 = min(x0, d.DeviceX), min(y0, d.DeviceY), max(x1, d.DeviceX), max(y1, d.DeviceY)
	}
	x0, y0, x1, y1 = max(x0, 0), max(y0, 0), min(x1, fw), min(y1, fh)
	bw, bh := x1-x0, y1-y0
	if bw <= 0 || bh <= 0 {
		return nil, fmt.Errorf("an empty region")
	}
	bm, err := inst.FPDFBitmap_Create(&requests.FPDFBitmap_Create{Width: bw, Height: bh, Alpha: 0})
	if err != nil {
		return nil, err
	}
	defer inst.FPDFBitmap_Destroy(&requests.FPDFBitmap_Destroy{Bitmap: bm.Bitmap})
	if _, err := inst.FPDFBitmap_FillRect(&requests.FPDFBitmap_FillRect{Bitmap: bm.Bitmap, Width: bw, Height: bh, Color: 0xFFFFFFFF}); err != nil {
		return nil, err
	}
	s := float32(scale)
	if _, err := inst.FPDF_RenderPageBitmapWithMatrix(&requests.FPDF_RenderPageBitmapWithMatrix{Bitmap: bm.Bitmap, Page: page,
		Matrix:   structs.FPDF_FS_MATRIX{A: s, D: s, E: -float32(x0), F: -float32(y0)},
		Clipping: structs.FPDF_FS_RECTF{Left: 0, Top: 0, Right: float32(bw), Bottom: float32(bh)},
		Flags:    enums.FPDF_RENDER_FLAG_ANNOT}); err != nil {
		return nil, err
	}
	st, err := inst.FPDFBitmap_GetStride(&requests.FPDFBitmap_GetStride{Bitmap: bm.Bitmap})
	if err != nil {
		return nil, err
	}
	buf, err := inst.FPDFBitmap_GetBuffer(&requests.FPDFBitmap_GetBuffer{Bitmap: bm.Bitmap})
	if err != nil {
		return nil, err
	}
	// The buffer is PDFium's memory until the bitmap is destroyed: copied
	// out now, BGRx to RGBA.
	img := image.NewRGBA(image.Rect(0, 0, bw, bh))
	for y := 0; y < bh; y++ {
		row := buf.Buffer[y*st.Stride : y*st.Stride+bw*4]
		dst := img.Pix[y*img.Stride : y*img.Stride+bw*4]
		for x := 0; x < bw*4; x += 4 {
			dst[x], dst[x+1], dst[x+2], dst[x+3] = row[x+2], row[x+1], row[x], 0xFF
		}
	}
	return img, nil
}

// String names a picture for logs and tests.
func (f PageFigure) String() string { return fmt.Sprintf("%dx%d %q", f.Width, f.Height, f.Caption) }
