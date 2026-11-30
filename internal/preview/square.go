package preview

// Square pictures for contact photos: centre-cropped, upright, scaled and
// written as JPEG on white (a vCard photo has no use for transparency, and
// JPEG keeps the card small).

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"

	xdraw "golang.org/x/image/draw"
)

// PictureMaxPixels caps what Picture (and so Square) decodes: 24
// megapixels, any phone photo, never a decompression bomb.
const PictureMaxPixels = 24_000_000

// ErrNotPicture is data no image decoder reads.
var ErrNotPicture = errors.New("preview: not a picture")

// Picture decodes a JPEG, PNG, GIF (its first frame), WebP, BMP or TIFF
// picture held in memory and turns it upright (EXIF), refusing anything
// over PictureMaxPixels from its header before decoding. It is the one
// door for small uploaded pictures: contact photos (Square) and the
// theming's background photo, which is measured for its text's contrast.
func Picture(data []byte) (image.Image, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, ErrNotPicture
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > PictureMaxPixels {
		return nil, ErrTooLarge
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotPicture, err)
	}
	if format == "jpeg" {
		img = orient(img, jpegOrientation(io.Reader(bytes.NewReader(data))))
	}
	return img, nil
}

// Shrink scales img down to fit maxW x maxH, never enlarging it, as the
// thumbnails are scaled.
func Shrink(img image.Image, maxW, maxH int) image.Image { return scale(img, maxW, maxH) }

// Square reads a picture (as Picture), crops the middle square and scales
// it to size x size (never enlarged), as JPEG.
func Square(data []byte, size int) ([]byte, error) {
	img, err := Picture(data)
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	side := min(b.Dx(), b.Dy())
	crop := image.Rect(b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2, 0, 0)
	crop.Max = crop.Min.Add(image.Pt(side, side))
	out := min(size, side)
	dst := image.NewRGBA(image.Rect(0, 0, out, out))
	// White under any transparency, then the picture over it.
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, crop, draw.Over, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
