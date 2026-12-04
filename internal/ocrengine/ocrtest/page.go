package ocrtest

import (
	"bytes"
	"image"
	"image/draw"
	"image/png"
	"testing"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// Page is a w x h picture of a scanned page (PNG, grey): the lines in
// basicfont drawn scale times larger, one under the other from the top
// left, the rest white. The memory tests use it to give the helper a
// page of a real scan's size and shape (a letter page at 300 dpi is
// 2550 x 3300; a diagram exported at 300 % was 7,800 x 7,569) without a
// file in the repository.
func Page(t testing.TB, w, h, scale int, lines ...string) []byte {
	t.Helper()
	// Drawn small, then each pixel made a scale x scale block: basicfont
	// is a 7 x 13 bitmap face, too small to read at a scan's resolution.
	sw, sh := w/scale, h/scale
	small := image.NewGray(image.Rect(0, 0, sw, sh))
	draw.Draw(small, small.Bounds(), image.White, image.Point{}, draw.Src)
	d := font.Drawer{Dst: small, Src: image.Black, Face: basicfont.Face7x13}
	for i, l := range lines {
		d.Dot = fixed.P(20, 24*(i+1))
		d.DrawString(l)
	}
	big := image.NewGray(image.Rect(0, 0, w, h))
	for y := range h {
		row := big.Pix[y*big.Stride : y*big.Stride+w]
		src := small.Pix[min(y/scale, sh-1)*small.Stride:]
		for x := range w {
			row[x] = src[min(x/scale, sw-1)]
		}
	}
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, big); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
