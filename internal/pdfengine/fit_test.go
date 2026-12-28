package pdfengine

import (
	"bytes"
	"image"
	"image/png"
	"math"
	"testing"
)

// A picture in a box of another shape keeps its own, in the box's middle.
func TestFitPNG(t *testing.T) {
	box := []float64{100, 200, 270, 250} // 170 x 50
	for _, c := range []struct {
		name string
		w, h int
		want []float64
	}{
		{"a long typed name", 963, 111, []float64{100, 215.2025, 270, 234.7975}},
		{"tall", 50, 100, []float64{172.5, 200, 197.5, 250}},
		{"the box's shape", 340, 100, box},
	} {
		var b bytes.Buffer
		if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, c.w, c.h))); err != nil {
			t.Fatal(err)
		}
		got := FitPNG(b.Bytes(), box)
		for i := range got {
			if math.Abs(got[i]-c.want[i]) > 0.001 {
				t.Errorf("%s: %v, want %v", c.name, got, c.want)
				break
			}
		}
	}
	if got := FitPNG([]byte("no picture"), box); got[1] != 200 {
		t.Errorf("no picture: %v", got)
	}
}
