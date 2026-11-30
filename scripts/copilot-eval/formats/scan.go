package formats

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math/rand/v2"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// Scans: text drawn as a picture of a page at 150 dots per inch, on
// slightly grey paper with a few specks, as a flatbed scanner gives it.
// The words can only be got back by recognising the picture (OCR), which
// is what the corpus's scan questions test. A real typeface (Go Regular)
// is used rather than a pixel font, so the recognition is of print, not
// of a font no scanner ever sees.

const (
	scanW, scanH = 1240, 1754 // A4 at 150 dpi
	scanMargin   = 110
	scanSize     = 21 // px
	scanLineH    = 31
	// scanChars is about what fits one line at scanSize.
	scanChars = 88
)

// Gray is an 8-bit grey picture of a page.
type Gray struct {
	W, H int
	Pix  []byte
}

// faceMu: a font.Face is not safe for concurrent use, and the loader
// renders scans from several goroutines.
var faceMu sync.Mutex

var scanFace = func() font.Face {
	f, err := opentype.Parse(goregular.TTF)
	if err != nil {
		panic(err)
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: scanSize, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		panic(err)
	}
	return face
}()

// ScanPages draws the text (already laid out as the document's lines) on
// as many pages as it needs. seed makes the specks the same every time.
func ScanPages(title string, blocks []Block, seed uint64) []*Gray {
	faceMu.Lock()
	defer faceMu.Unlock()
	var lines []string
	for _, l := range layout(title, blocks) {
		lines = append(lines, wrap(l.text, scanChars)...)
	}
	perPage := (scanH - 2*scanMargin) / scanLineH
	r := rand.New(rand.NewPCG(seed, 0x5ca9))
	var pages []*Gray
	for start := 0; start < len(lines); start += perPage {
		end := min(start+perPage, len(lines))
		img := image.NewGray(image.Rect(0, 0, scanW, scanH))
		// Paper: not white, a little uneven from top to bottom.
		for y := range scanH {
			shade := uint8(238 + (y*7)/scanH)
			for x := range scanW {
				img.Pix[y*img.Stride+x] = shade
			}
		}
		d := &font.Drawer{Dst: img, Src: image.NewUniform(color.Gray{Y: 28}), Face: scanFace}
		for i, l := range lines[start:end] {
			d.Dot = fixed.P(scanMargin+r.IntN(3), scanMargin+(i+1)*scanLineH)
			d.DrawString(l)
		}
		// Specks: dust on the glass.
		for range 140 {
			x, y := r.IntN(scanW-3), r.IntN(scanH-3)
			draw.Draw(img, image.Rect(x, y, x+1+r.IntN(3), y+1+r.IntN(2)), image.NewUniform(color.Gray{Y: uint8(60 + r.IntN(120))}), image.Point{}, draw.Src)
		}
		pages = append(pages, &Gray{W: scanW, H: scanH, Pix: img.Pix})
	}
	return pages
}

// ScanJPEG is the first page as a photo-like JPEG (a picture of a
// document taken with a phone or saved from a scanner).
func ScanJPEG(p *Gray) []byte {
	img := &image.Gray{Pix: p.Pix, Stride: p.W, Rect: image.Rect(0, 0, p.W, p.H)}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 80}); err != nil {
		panic(err) // encoding to memory cannot fail
	}
	return b.Bytes()
}
