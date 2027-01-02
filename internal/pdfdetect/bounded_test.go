package pdfdetect

import (
	"image"
	"image/color"
	"strings"
	"testing"
	"time"
)

// The search for places ends when it is told to, wherever it is, and the
// document's own fields are in the answer all the same. The page is made
// to be slow: a sheet of short dashes both ways (every pair of lines is
// tried as a box), and small print where every line is a label.
func TestTheSearchStopsWhenTold(t *testing.T) {
	const w, h = 2800, 2800
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	for y := 10; y < h-10; y += 7 {
		for x := 0; x < w/2; x++ {
			if x%50 < 40 {
				img.SetGray(x, y, color.Gray{})
				img.SetGray(w/2+y/2, x, color.Gray{})
			}
		}
	}
	var lines []Line
	for i := 0; i < maxMarks; i++ {
		x, y := float64(i%80)*25, 5+float64(i/80)*8
		lines = append(lines, Line{Text: "Signature:", Rect: Rect{x, y, x + 20, y + 6}})
	}
	field := DetectedField{Name: "name", Type: "text", Page: 1, Box: Rect{72, 72, 200, 90}}
	start := time.Now()
	stop := Stop(func() bool { return time.Since(start) > 3*time.Second })
	pic := NewPicture(img, RenderDPI, 200)
	pic.Stop = stop
	pg := Page{Number: 1, Width: 2016, Height: 2016, Lines: lines, Shapes: pic.Shapes(), Picture: pic}
	res := Analyse(Input{Pages: 1, Fields: []DetectedField{field}, Analysed: []Page{pg}, Stop: stop})
	if took := time.Since(start); took > 15*time.Second {
		t.Fatalf("it went on for %v", took)
	}
	if !res.Partial || len(res.Fields) != 1 || res.Counts().Fill != 1 {
		t.Fatalf("partial %v, fields %+v", res.Partial, res.Fields)
	}
}

// One made-up line of megabytes is no label, and is not searched.
func TestALineOfMegabytes(t *testing.T) {
	line := strings.Repeat("date ", 400_000)
	start := time.Now()
	if got := findLabels(line); got != nil {
		t.Fatalf("%d labels", len(got))
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("it took %v", took)
	}
}
