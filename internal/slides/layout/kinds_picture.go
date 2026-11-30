package layout

import (
	"encoding/json"
	"fmt"

	"hearth/internal/slides/spec"
)

// The slides that carry a picture: a picture with its title and caption,
// a picture beside a few bullets, and a figure (a chart or diagram drawn
// by figures-go, placed as a picture).
//
// Text is laid out in the same boxes whether the picture has arrived,
// is still being made (a quiet placeholder where it goes) or is the right
// size, so a slide checked while its picture is made never stops fitting
// when it arrives. A slide whose picture failed (Image nil) is drawn in
// its text-only layout, which always has more room for the same words.

// The picture slides' measures, in points.
const (
	// pictureListW is the bullets' share of the content's width beside a
	// picture; the picture has the rest less pictureGap.
	pictureListW = contentW * 0.44
	pictureGap   = 32.0
	// captionH is the caption's box under a picture: one or two lines.
	captionH   = 46.0
	captionGap = 10.0
	// placeholderAspect is the shape of a picture still being made: a
	// landscape photograph's 3:2, what the image model is asked for.
	placeholderAspect = 1.5
)

func (b *builder) pictureSlide(scene *Scene, s spec.Slide) {
	b.heading(scene, s.Title)
	bullets := func(x, w float64) {
		b.list(scene, "Bullet", "the bullets", func(i int) string { return fmt.Sprintf("bullet %d", i+1) }, s.Bullets, x, contentTop+6, w, contentH-6, b.pal.paper, b.pal.accent, 26)
	}
	if s.Image == nil {
		// No picture: its words alone.
		if len(s.Bullets) > 0 {
			bullets(marginX, contentW)
		} else {
			b.statement(scene, s.Caption)
		}
		return
	}
	if len(s.Bullets) > 0 {
		bullets(marginX, pictureListW)
		x := marginX + pictureListW + pictureGap
		b.pictureWithCaption(scene, s.Image, s.Alt, s.Caption, x, contentW-pictureListW-pictureGap)
		return
	}
	b.pictureWithCaption(scene, s.Image, s.Alt, s.Caption, marginX, contentW)
}

func (b *builder) figureSlide(scene *Scene, s spec.Slide) {
	b.heading(scene, s.Title)
	if s.Image == nil {
		// The figure could not be drawn (only after a later change of
		// theme); its caption stands for it.
		b.statement(scene, s.Caption)
		return
	}
	b.pictureWithCaption(scene, s.Image, figureAlt(s), s.Caption, marginX, contentW)
}

// pictureWithCaption places a picture in a column of the content area,
// x and w wide, with its caption, if any, under it.
func (b *builder) pictureWithCaption(scene *Scene, img *spec.Image, alt, caption string, x, w float64) {
	h := contentH
	if caption != "" {
		h -= captionH + captionGap
	}
	var bottom float64
	if img.Pending() {
		px, py, pw, ph := fitInside(placeholderAspect, x, contentTop, w, h, "ctr")
		box, _ := b.card("Picture being made", px, py, pw, ph, b.pal.tint)
		scene.add(box)
		bottom = py + ph
	} else {
		p := placed("Picture", img, alt, x, contentTop, w, h, "ctr")
		scene.add(p)
		bottom = p.Y + p.H
	}
	if caption != "" {
		scene.add(b.text("Caption", "the caption", x, bottom+captionGap, w, captionH, []Para{plain(caption)}, b.pal.body, 20, bodyLeast, 1,
			b.muted(b.pal.paper, bodyLeast), "ctr", "t"))
	}
}

// statement is a slide's one sentence set large in the content area: a
// picture slide's caption when it has no picture.
func (b *builder) statement(scene *Scene, text string) {
	if text == "" {
		return
	}
	scene.add(b.text("Caption", "the caption", marginX, contentTop+20, contentW, contentH-40, []Para{plain(text)}, b.pal.body, 32, 20, 1,
		b.ink(b.pal.paper, 20), "l", "ctr"))
}

// placed is img fitted inside the box x, y, w, h at its own shape, never
// stretched, aligned "l" (left, top) or "ctr" (centred both ways).
func placed(name string, img *spec.Image, alt string, x, y, w, h float64, align string) *Image {
	aspect := placeholderAspect
	if img.Width > 0 && img.Height > 0 {
		aspect = float64(img.Width) / float64(img.Height)
	}
	px, py, pw, ph := fitInside(aspect, x, y, w, h, align)
	return &Image{Name: name, X: px, Y: py, W: pw, H: ph, Ref: img.Ref, Alt: alt}
}

// fitInside is the largest box of aspect (width over height) inside x, y,
// w, h, aligned "l" (left, top) or "ctr".
func fitInside(aspect, x, y, w, h float64, align string) (float64, float64, float64, float64) {
	pw, ph := w, w/aspect
	if ph > h {
		pw, ph = h*aspect, h
	}
	if align == "ctr" {
		return x + (w-pw)/2, y + (h-ph)/2, pw, ph
	}
	return x, y, pw, ph
}

// figureAlt is a figure's own alt text, read from its arguments.
func figureAlt(s spec.Slide) string {
	var f struct {
		Alt string `json:"alt"`
	}
	_ = json.Unmarshal(s.Figure, &f)
	return f.Alt
}
