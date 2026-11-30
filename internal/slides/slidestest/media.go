package slidestest

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"sync"

	"hearth/internal/slides/layout"
	"hearth/internal/slides/spec"
)

// The corpus's pictures: made here from numbers, the same bytes every
// run, never anyone's photographs. A landscape photograph (JPEG), a
// portrait picture (PNG), a figure's PNG copy with an SVG beside it, and
// a logo wider than it is high.
var (
	Photo    = spec.Image{Ref: "corpus-photo", Width: 1600, Height: 1067}
	Portrait = spec.Image{Ref: "corpus-portrait", Width: 900, Height: 1200}
	Figure   = spec.Image{Ref: "corpus-figure", Width: 1920, Height: 1200}
	Logo     = spec.Image{Ref: "corpus-logo", Width: 600, Height: 200}
)

// Look is the corpus's look beyond its theme: the logo on its title
// slides.
var Look = layout.Look{Logo: &Logo}

// Media gives the corpus's pictures by Ref, for drawing and writing it.
func Media(ref string) (layout.Media, bool) {
	m, ok := media()[ref]
	return m, ok
}

var media = sync.OnceValue(func() map[string]layout.Media {
	return map[string]layout.Media{
		Photo.Ref:    {Mime: "image/jpeg", Data: encode(gradient(Photo, color.RGBA{46, 125, 50, 255}, color.RGBA{255, 214, 102, 255}), true)},
		Portrait.Ref: {Mime: "image/png", Data: encode(gradient(Portrait, color.RGBA{21, 101, 192, 255}, color.RGBA{224, 242, 241, 255}), false)},
		Figure.Ref: {Mime: "image/png", Data: encode(bars(Figure), false),
			SVG: []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1920 1200"><rect width="1920" height="1200" fill="#fff"/>` +
				`<rect x="200" y="700" width="300" height="400" fill="#0082c9"/><rect x="800" y="400" width="300" height="700" fill="#475569"/>` +
				`<rect x="1400" y="200" width="300" height="900" fill="#0082c9"/></svg>`)},
		Logo.Ref: {Mime: "image/png", Data: encode(gradient(Logo, color.RGBA{0, 130, 201, 255}, color.RGBA{0, 60, 100, 255}), false)},
	}
})

// gradient is a picture of img's size shading from a to b, corner to
// corner: something with detail a converter must place, never a flat
// colour it could drop.
func gradient(img spec.Image, a, b color.RGBA) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, img.Width, img.Height))
	for y := range img.Height {
		for x := range img.Width {
			t := float64(x+y) / float64(img.Width+img.Height)
			mixed := func(p, q uint8) uint8 { return uint8(float64(p)*(1-t) + float64(q)*t) }
			out.SetRGBA(x, y, color.RGBA{mixed(a.R, b.R), mixed(a.G, b.G), mixed(a.B, b.B), 255})
		}
	}
	return out
}

// bars is the figure's PNG copy: three bars on white, as its SVG draws.
func bars(img spec.Image) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, img.Width, img.Height))
	for y := range img.Height {
		for x := range img.Width {
			c := color.RGBA{255, 255, 255, 255}
			switch {
			case x >= 200 && x < 500 && y >= 700 && y < 1100, x >= 1400 && x < 1700 && y >= 200 && y < 1100:
				c = color.RGBA{0, 130, 201, 255}
			case x >= 800 && x < 1100 && y >= 400 && y < 1100:
				c = color.RGBA{71, 85, 105, 255}
			}
			out.SetRGBA(x, y, c)
		}
	}
	return out
}

func encode(img image.Image, asJPEG bool) []byte {
	var b bytes.Buffer
	if asJPEG {
		_ = jpeg.Encode(&b, img, &jpeg.Options{Quality: 80})
	} else {
		_ = png.Encode(&b, img)
	}
	return b.Bytes()
}
