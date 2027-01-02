package preview

import (
	"bytes"
	"context"
	"image"
	"image/draw"
	_ "image/gif" // registers GIF (first frame) with image.Decode
	"image/jpeg"
	"image/png"

	xdraw "golang.org/x/image/draw"

	_ "golang.org/x/image/bmp"  // registers BMP
	_ "golang.org/x/image/tiff" // registers TIFF
	_ "golang.org/x/image/webp" // registers WebP
)

// fromImage has the picture engine make the thumbnail: the file's bytes
// go to a confined process, never to a decoder in the server.
func (g *Generator) fromImage(ctx context.Context, src Source, maxW, maxH int) ([]byte, string, error) {
	if g.cfg.Images == nil {
		return nil, "", ErrUnsupported
	}
	r, err := src.Open(ctx)
	if err != nil {
		return nil, "", err
	}
	defer r.Close()
	return g.cfg.Images.Thumbnail(ctx, r, maxW, maxH)
}

// fit is the size of a w x h picture scaled to fit maxW x maxH, never
// enlarged, at least 1 x 1.
func fit(w, h, maxW, maxH int) (int, int) {
	if w <= maxW && h <= maxH {
		return w, h
	}
	nw, nh := maxW, h*maxW/w
	if nh > maxH {
		nw, nh = w*maxH/h, maxH
	}
	return max(nw, 1), max(nh, 1)
}

// scale shrinks img to fit maxW x maxH. A large reduction goes in two
// steps: a fast bilinear pass to twice the target, then Catmull-Rom for the
// last step. Catmull-Rom alone over a 12-megapixel source costs several
// times as much for no visible gain at thumbnail size (BenchmarkThumbnail).
func scale(img image.Image, maxW, maxH int) image.Image {
	b := img.Bounds()
	w, h := fit(b.Dx(), b.Dy(), maxW, maxH)
	if w == b.Dx() && h == b.Dy() {
		return img
	}
	if b.Dx() > 4*w {
		mid := image.NewRGBA(image.Rect(0, 0, 2*w, 2*h))
		xdraw.ApproxBiLinear.Scale(mid, mid.Bounds(), img, b, draw.Src, nil)
		img, b = mid, mid.Bounds()
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
	return dst
}

// opaque reports whether every pixel is fully opaque, which decides JPEG
// (smaller) over PNG (keeps transparency).
func opaque(img image.Image) bool {
	if o, ok := img.(interface{ Opaque() bool }); ok {
		return o.Opaque()
	}
	return false
}

// encode writes the thumbnail: JPEG when opaque, else PNG.
func (g *Generator) encode(img image.Image) ([]byte, string, error) {
	return encode(img, g.cfg.JPEGQuality)
}

// encode is Generator.encode at a JPEG quality.
func encode(img image.Image, quality int) ([]byte, string, error) {
	var buf bytes.Buffer
	if opaque(img) {
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), "image/jpeg", nil
	}
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), "image/png", nil
}

// orient applies an EXIF orientation (1-8) so the picture shows upright.
func orient(img image.Image, o int) image.Image {
	if o <= 1 || o > 8 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch o {
			case 2: // mirrored
				dx, dy = w-1-x, y
			case 3: // upside down
				dx, dy = w-1-x, h-1-y
			case 4: // upside down, mirrored
				dx, dy = x, h-1-y
			case 5: // transposed
				dx, dy = y, x
			case 6: // turned right (90 clockwise to show)
				dx, dy = h-1-y, x
			case 7: // transversed
				dx, dy = h-1-y, w-1-x
			case 8: // turned left
				dx, dy = y, w-1-x
			}
			dst.Set(dx, dy, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}
