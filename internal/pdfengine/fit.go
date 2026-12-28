package pdfengine

import (
	"bytes"
	"image/png"
)

// FitPNG is the largest box of the picture's own shape inside rect
// ([x0, y0, x1, y1]), in its middle: where the screens show a picture put
// in a box (object-fit: contain). page_add_image fills the rectangle it is
// given, which stretched a long typed name to the height of its box. A
// picture that does not read, or a box of no size, is answered with rect.
func FitPNG(data []byte, rect []float64) []float64 {
	c, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || len(rect) != 4 || c.Width < 1 || c.Height < 1 {
		return rect
	}
	w, h := rect[2]-rect[0], rect[3]-rect[1]
	if w <= 0 || h <= 0 {
		return rect
	}
	scale := min(w/float64(c.Width), h/float64(c.Height))
	dx, dy := (w-float64(c.Width)*scale)/2, (h-float64(c.Height)*scale)/2
	return []float64{rect[0] + dx, rect[1] + dy, rect[2] - dx, rect[3] - dy}
}
