package photos

// ThumbHash (Evan Wallace, github.com/evanw/thumbhash, MIT licence, the
// notice in THIRD_PARTY below): a picture's placeholder in about 25 bytes.
// It keeps the picture's colours, a little of its layout and its aspect
// ratio, so a tile draws a blurred version of the right shape before any
// thumbnail arrives. Written here from the reference encoder; the web
// app's decoder (web/src/screens/photos/thumbhash.ts) is the reference
// decoder, and a test checks the two agree on known pictures.
//
// THIRD_PARTY: ThumbHash, Copyright (c) 2023 Evan Wallace, MIT licence.

import (
	"image"
	"image/draw"
	"math"

	xdraw "golang.org/x/image/draw"
)

// Thumbhash encodes a picture (any size: it is scaled to fit 100 x 100
// first, as the format requires).
func Thumbhash(img image.Image) []byte {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}
	if w > 100 || h > 100 {
		s := 100 / float64(max(w, h))
		w, h = max(1, int(math.Round(float64(w)*s))), max(1, int(math.Round(float64(h)*s)))
	}
	small := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.ApproxBiLinear.Scale(small, small.Bounds(), img, b, draw.Src, nil)
	return encodeThumbhash(w, h, small.Pix)
}

// encodeThumbhash is the reference's rgbaToThumbHash.
func encodeThumbhash(w, h int, rgba []uint8) []byte {
	n := w * h
	var avgR, avgG, avgB, avgA float64
	for i := 0; i < n; i++ {
		a := float64(rgba[i*4+3]) / 255
		avgR += a / 255 * float64(rgba[i*4])
		avgG += a / 255 * float64(rgba[i*4+1])
		avgB += a / 255 * float64(rgba[i*4+2])
		avgA += a
	}
	if avgA > 0 {
		avgR /= avgA
		avgG /= avgA
		avgB /= avgA
	}
	hasAlpha := avgA < float64(n)
	lLimit := 7
	if hasAlpha {
		lLimit = 5
	}
	mx := float64(max(w, h))
	lx := max(1, int(math.Round(float64(lLimit*w)/mx)))
	ly := max(1, int(math.Round(float64(lLimit*h)/mx)))
	l := make([]float64, n)
	p := make([]float64, n)
	q := make([]float64, n)
	al := make([]float64, n)
	for i := 0; i < n; i++ {
		a := float64(rgba[i*4+3]) / 255
		r := avgR*(1-a) + a/255*float64(rgba[i*4])
		g := avgG*(1-a) + a/255*float64(rgba[i*4+1])
		bl := avgB*(1-a) + a/255*float64(rgba[i*4+2])
		l[i] = (r + g + bl) / 3
		p[i] = (r+g)/2 - bl
		q[i] = r - g
		al[i] = a
	}
	encode := func(ch []float64, nx, ny int) (float64, []float64, float64) {
		var dc, scale float64
		var ac []float64
		fx := make([]float64, w)
		for cy := 0; cy < ny; cy++ {
			for cx := 0; cx*ny < nx*(ny-cy); cx++ {
				f := 0.0
				for x := 0; x < w; x++ {
					fx[x] = math.Cos(math.Pi / float64(w) * float64(cx) * (float64(x) + 0.5))
				}
				for y := 0; y < h; y++ {
					fy := math.Cos(math.Pi / float64(h) * float64(cy) * (float64(y) + 0.5))
					for x := 0; x < w; x++ {
						f += ch[x+y*w] * fx[x] * fy
					}
				}
				f /= float64(n)
				if cx > 0 || cy > 0 {
					ac = append(ac, f)
					scale = math.Max(scale, math.Abs(f))
				} else {
					dc = f
				}
			}
		}
		if scale > 0 {
			for i := range ac {
				ac[i] = 0.5 + 0.5/scale*ac[i]
			}
		}
		return dc, ac, scale
	}
	lDC, lAC, lScale := encode(l, max(3, lx), max(3, ly))
	pDC, pAC, pScale := encode(p, 3, 3)
	qDC, qAC, qScale := encode(q, 3, 3)
	var aDC, aScale float64
	var aAC []float64
	if hasAlpha {
		aDC, aAC, aScale = encode(al, 5, 5)
	}
	rnd := func(v float64) int { return int(math.Round(v)) }
	b2i := func(v bool) int {
		if v {
			return 1
		}
		return 0
	}
	landscape := w > h
	h24 := rnd(63*lDC) | rnd(31.5+31.5*pDC)<<6 | rnd(31.5+31.5*qDC)<<12 | rnd(31*lScale)<<18 | b2i(hasAlpha)<<23
	side := lx
	if landscape {
		side = ly
	}
	h16 := side | rnd(63*pScale)<<3 | rnd(63*qScale)<<9 | b2i(landscape)<<15
	hash := []byte{byte(h24), byte(h24 >> 8), byte(h24 >> 16), byte(h16), byte(h16 >> 8)}
	acStart := 5
	if hasAlpha {
		hash = append(hash, byte(rnd(15*aDC)|rnd(15*aScale)<<4))
		acStart = 6
	}
	groups := [][]float64{lAC, pAC, qAC}
	if hasAlpha {
		groups = append(groups, aAC)
	}
	idx := 0
	for _, g := range groups {
		for _, f := range g {
			at := acStart + idx>>1
			for len(hash) <= at {
				hash = append(hash, 0)
			}
			hash[at] |= byte(rnd(15*f) << ((idx & 1) << 2))
			idx++
		}
	}
	return hash
}
