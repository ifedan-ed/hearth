package fidelity

import (
	"image"
	"image/color"
	"math"
)

// Rect is a box in points from the top-left corner of the page as
// displayed: [x0, y0, x1, y1], the engine's own coordinates.
type Rect [4]float64

// Union is the smallest box holding r and o; an empty r takes o.
func (r Rect) Union(o Rect) Rect {
	if r.Empty() {
		return o
	}
	if o.Empty() {
		return r
	}
	return Rect{math.Min(r[0], o[0]), math.Min(r[1], o[1]), math.Max(r[2], o[2]), math.Max(r[3], o[3])}
}

// Empty says whether r holds no area.
func (r Rect) Empty() bool { return r[2] <= r[0] || r[3] <= r[1] }

// Pad grows r by d points on every side.
func (r Rect) Pad(d float64) Rect { return Rect{r[0] - d, r[1] - d, r[2] + d, r[3] + d} }

// Contains says whether the point (x, y) lies in r.
func (r Rect) Contains(x, y float64) bool { return x >= r[0] && x <= r[2] && y >= r[1] && y <= r[3] }

// Overlaps says whether r and o share area.
func (r Rect) Overlaps(o Rect) bool {
	return r[0] < o[2] && o[0] < r[2] && r[1] < o[3] && o[1] < r[3]
}

// Mask is the region an operation is allowed to change on one page: the
// boxes it reports as changed. Anything outside must stay as it was.
type Mask []Rect

// Covers says whether the point (x, y) in points is inside the mask.
func (m Mask) Covers(x, y float64) bool {
	for _, r := range m {
		if r.Contains(x, y) {
			return true
		}
	}
	return false
}

// CoversBox says whether a box lies mostly inside the mask (its centre),
// which is how a character counts as part of the edited region.
func (m Mask) CoversBox(b Rect) bool {
	return m.Covers((b[0]+b[2])/2, (b[1]+b[3])/2)
}

// MaskPad is how far around an operation's boxes pixels may change: one
// pixel of anti-aliasing at DPI plus half a point of rounding in the
// engine's reported boxes.
const MaskPad = 1.5

// Diff is the outcome of comparing two pictures of a page.
type Diff struct {
	// Differing is how many pixels outside the mask differ at all.
	Differing int
	// Beyond is how many of those differ by more than the tolerance.
	Beyond int
	// MaxDelta is the largest channel difference outside the mask.
	MaxDelta int
	// SizeChanged: the pages are not the same size (every pixel counts).
	SizeChanged bool
	// Bounds is the box (in pixels) around the differing pixels.
	Bounds image.Rectangle
	// Picture shows the after page faded, the mask in blue and every
	// differing pixel outside it in red.
	Picture *image.RGBA
}

// Compare compares before and after pixel by pixel outside mask (points,
// at scale pixels per point). tolerance is the channel difference that
// still counts as equal for Beyond (0 for exact operations).
func Compare(before, after *image.RGBA, scale float64, mask Mask, tolerance int) Diff {
	bb, ab := before.Bounds(), after.Bounds()
	if bb.Dx() != ab.Dx() || bb.Dy() != ab.Dy() {
		return Diff{SizeChanged: true, Differing: ab.Dx() * ab.Dy(), Beyond: ab.Dx() * ab.Dy(), Picture: fade(after)}
	}
	masked := rasterMask(mask, scale, ab.Dx(), ab.Dy())
	pic := fade(after)
	var d Diff
	for y := 0; y < ab.Dy(); y++ {
		for x := 0; x < ab.Dx(); x++ {
			i := y*ab.Dx() + x
			if masked[i] {
				o := pic.PixOffset(x, y)
				pic.Pix[o+2] = uint8(min(255, int(pic.Pix[o+2])+40))
				continue
			}
			po, ao := before.PixOffset(x, y), after.PixOffset(x, y)
			delta := 0
			for c := 0; c < 3; c++ {
				delta = max(delta, absInt(int(before.Pix[po+c])-int(after.Pix[ao+c])))
			}
			if delta == 0 {
				continue
			}
			d.Differing++
			if delta > tolerance {
				d.Beyond++
			}
			d.MaxDelta = max(d.MaxDelta, delta)
			d.Bounds = d.Bounds.Union(image.Rect(x, y, x+1, y+1))
			pic.SetRGBA(x, y, color.RGBA{R: 230, A: 255})
		}
	}
	d.Picture = pic
	return d
}

// rasterMask marks the pixels the mask covers (rounded outwards).
func rasterMask(mask Mask, scale float64, w, h int) []bool {
	out := make([]bool, w*h)
	for _, r := range mask {
		x0 := max(0, int(math.Floor(r[0]*scale)))
		y0 := max(0, int(math.Floor(r[1]*scale)))
		x1 := min(w, int(math.Ceil(r[2]*scale)))
		y1 := min(h, int(math.Ceil(r[3]*scale)))
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				out[y*w+x] = true
			}
		}
	}
	return out
}

// fade is a light copy of a page, the background the differences are
// drawn on.
func fade(src *image.RGBA) *image.RGBA {
	out := image.NewRGBA(src.Bounds())
	for i := 0; i+3 < len(src.Pix); i += 4 {
		for c := 0; c < 3; c++ {
			out.Pix[i+c] = uint8(255 - (255-int(src.Pix[i+c]))/3)
		}
		out.Pix[i+3] = 255
	}
	return out
}

// Rotate turns a picture clockwise by a multiple of 90 degrees, to
// compare a page turned by the operation with the page before it.
func Rotate(src *image.RGBA, degrees int) *image.RGBA {
	q := ((degrees/90)%4 + 4) % 4
	if q == 0 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	var out *image.RGBA
	if q == 2 {
		out = image.NewRGBA(image.Rect(0, 0, w, h))
	} else {
		out = image.NewRGBA(image.Rect(0, 0, h, w))
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var nx, ny int
			switch q {
			case 1:
				nx, ny = h-1-y, x
			case 2:
				nx, ny = w-1-x, h-1-y
			case 3:
				nx, ny = y, w-1-x
			}
			copy(out.Pix[out.PixOffset(nx, ny):out.PixOffset(nx, ny)+4], src.Pix[src.PixOffset(x, y):src.PixOffset(x, y)+4])
		}
	}
	return out
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// Display turns a box in PDF user space (an annotation's /Rect) into the
// page's displayed top-left coordinates, the crop box's origin and the
// page's rotation applied.
func Display(r []float64, p PageStruct) Rect {
	box := p.CropBox
	if len(box) != 4 {
		box = p.MediaBox
	}
	if len(r) != 4 || len(box) != 4 {
		return Rect{}
	}
	x0, x1 := math.Min(r[0], r[2])-box[0], math.Max(r[0], r[2])-box[0]
	y0, y1 := math.Min(r[1], r[3])-box[1], math.Max(r[1], r[3])-box[1]
	w, h := math.Abs(box[2]-box[0]), math.Abs(box[3]-box[1])
	switch ((p.Rotate % 360) + 360) % 360 {
	case 90:
		return Rect{y0, x0, y1, x1}
	case 180:
		return Rect{w - x1, y0, w - x0, y1}
	case 270:
		return Rect{h - y1, w - x1, h - y0, w - x0}
	}
	return Rect{x0, h - y1, x1, h - y0}
}

// CropTo is the part of a picture drawn at exactly scale pixels per point
// inside box (points from its top-left corner), as a picture of its own.
// Only for a renderer that draws at the exact scale, as poppler does;
// PDFium's ordinary render stretches the page to whole pixels, so a crop
// compares PDFium.Draw pictures instead (Expect.Drawn).
func CropTo(src *image.RGBA, box Rect, scale float64) *image.RGBA {
	r := image.Rect(int(math.Round(box[0]*scale)), int(math.Round(box[1]*scale)), int(math.Round(box[2]*scale)), int(math.Round(box[3]*scale))).Intersect(src.Bounds())
	out := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	for y := 0; y < r.Dy(); y++ {
		copy(out.Pix[y*out.Stride:y*out.Stride+r.Dx()*4], src.Pix[src.PixOffset(r.Min.X, r.Min.Y+y):])
	}
	return out
}

// Common trims two pictures to the size they share when they differ by
// at most a pixel each way (a renderer rounding a page's size up), so
// they can be compared; otherwise it returns them as they are.
func Common(a, b *image.RGBA) (*image.RGBA, *image.RGBA) {
	w, h := min(a.Bounds().Dx(), b.Bounds().Dx()), min(a.Bounds().Dy(), b.Bounds().Dy())
	if max(a.Bounds().Dx(), b.Bounds().Dx())-w > 1 || max(a.Bounds().Dy(), b.Bounds().Dy())-h > 1 {
		return a, b
	}
	return CropTo(a, Rect{0, 0, float64(w), float64(h)}, 1), CropTo(b, Rect{0, 0, float64(w), float64(h)}, 1)
}
