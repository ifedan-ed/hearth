package layout

import (
	"fmt"
	"math"

	"hearth/internal/slides/fonts"
	"hearth/internal/slides/spec"
)

// The slides that are mostly type: the title, a section divider, a quote.

// coverGround is the title and section slides' ground.
func (b *builder) coverGround() string {
	switch b.pal.cover {
	case "accent":
		return b.pal.accent
	case "tint":
		return b.pal.tint
	}
	return b.pal.paper
}

// coverInk is text on the cover's ground: white on an accent, else ink.
func (b *builder) coverInk(ground string, size float64) string {
	if ground == b.pal.accent {
		return onFill(ground, b.darkest(), size)
	}
	return b.ink(ground, size)
}

func (b *builder) titleSlide(scene *Scene, s spec.Slide) {
	ground := b.coverGround()
	scene.Background = ground
	if ground != b.pal.accent {
		scene.add(&Box{Name: "Cover band", X: 0, Y: 0, W: 26, H: SlideH, Preset: "rect", Fill: b.pal.accent})
	}
	const x, w = 104.0, 752.0
	if logo := b.look.Logo; logo != nil && logo.Ref != "" {
		// The organisation's own picture, never recoloured, above the
		// title: at most 64 points high and a quarter of the slide wide.
		scene.add(placed("Logo", logo, "", x, 40, 240, 64, "l"))
	}
	scene.add(b.text("Title", "the title", x, 120, w, 220, []Para{plain(s.Title)}, b.pal.head.Headed(), 60, 34, 1,
		b.coverInk(ground, 34), "l", "b"))
	rule := b.pal.accent
	if ground == b.pal.accent {
		rule = "FFFFFF"
	}
	scene.add(&Box{Name: "Title rule", X: x, Y: 358, W: 96, H: 5, Preset: "rect", Fill: rule})
	if s.Subtitle != "" {
		colour := b.muted(ground, 18)
		if ground == b.pal.accent {
			colour = b.coverInk(ground, 18)
		}
		scene.add(b.text("Subtitle", "the subtitle", x, 382, w, 100, []Para{plain(s.Subtitle)}, b.pal.body, 28, 18, 1,
			colour, "l", "t"))
	}
}

func (b *builder) sectionSlide(scene *Scene, s spec.Slide) {
	ground := b.coverGround()
	if ground == b.pal.paper {
		ground = b.pal.tint
	}
	scene.Background = ground
	number := 0
	for _, earlier := range b.deck.Slides[:b.slide] {
		if earlier.Kind == spec.KindSection {
			number++
		}
	}
	const x, w = 104.0, 752.0
	numberColour := legible(b.pal.accent, ground, b.opposite(ground), 80)
	if ground == b.pal.accent {
		numberColour = b.coverInk(ground, 80)
	}
	scene.add(b.text("Section number", "the section number", x, 96, 300, 110, []Para{plain(fmt.Sprintf("%02d", number))}, b.pal.head.Headed(), 88, 88, 1,
		numberColour, "l", "b"))
	scene.add(b.text("Title", "the title", x, 214, w, 150, []Para{plain(s.Title)}, b.pal.head.Headed(), 50, 30, 1,
		b.coverInk(ground, 30), "l", "t"))
	if s.Subtitle != "" {
		colour := b.muted(ground, 18)
		if ground == b.pal.accent {
			colour = b.coverInk(ground, 18)
		}
		scene.add(b.text("Subtitle", "the subtitle", x, 376, w, 96, []Para{plain(s.Subtitle)}, b.pal.body, 26, 18, 1,
			colour, "l", "t"))
	}
}

func (b *builder) quoteSlide(scene *Scene, s spec.Slide) {
	top, height := 120.0, 260.0
	if s.Title != "" {
		b.heading(scene, s.Title)
		top, height = contentTop+20, 230.0
	}
	// The mark is ornament, drawn faint at 200 pt and over, which the
	// layout rules leave out of contrast as WCAG leaves out decoration. A
	// quote with a heading has no room for it above the text.
	if s.Title == "" {
		mark := mix(b.pal.accent, b.pal.paper, 0.72)
		markText := []Para{plain("“")}
		scene.add(&Text{Name: "Quote mark", X: marginX - 24, Y: top - 92, W: 150, H: 280, Paras: markText, Family: b.pal.head,
			Fit: ownFit(markText, b.pal.head, 220, 150), Color: mark, Align: "l", Anchor: "t", Spacing: 1})
	}
	const x, w = 164.0, 690.0
	italic := fonts.Family{Regular: b.pal.head.Italic, Bold: b.pal.head.Bold, Italic: b.pal.head.Italic}
	scene.add(b.text("Quote", "the quote", x, top, w, height, []Para{plain(s.Quote)}, italic, 40, 22, 1,
		b.ink(b.pal.paper, 22), "l", "ctr"))
	if s.Attribution != "" {
		scene.add(b.text("Attribution", "the attribution", x, top+height+16, w, 60, []Para{plain("— " + s.Attribution)}, b.pal.body, 24, 16, 1,
			b.muted(b.pal.paper, 16), "l", "t"))
	}
}

// ownFit wraps text the layout itself writes (a mark, a number) at a size
// the layout chose for a box it made to hold it.
func ownFit(paras []Para, fam fonts.Family, size, w float64) Fitted {
	f, _, _ := fit(paras, fam, size, size, 1, w, math.Inf(1))
	return f
}
