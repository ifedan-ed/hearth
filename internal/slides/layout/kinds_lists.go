package layout

import (
	"fmt"
	"strconv"
	"strings"

	"hearth/internal/slides/spec"
)

// The list slides: bullets, two columns, and the closing sources slide.

// list places points, each with a marker, top-down in a box: one size for
// every point, the largest that lets them all fit; the space left over
// goes between them, up to a limit, so a short list does not huddle at the
// top. what names the list as a whole and point(i) one of its points, as the
// deck's fields are named, for the problems sent back.
func (b *builder) list(scene *Scene, name, what string, point func(int) string, points []string, x, y, w, h float64, ground, marker string, most float64) {
	const markerSize, indent, minGap, maxGap = 11.0, 28.0, 14.0, 34.0
	items := make([][]Para, len(points))
	for i, p := range points {
		items[i] = []Para{leadBold(p)}
	}
	fits, misses := fitTogether(items, b.pal.body, most, bodyLeast, 1, w-indent, h, minGap)
	if misses != nil {
		b.report(misses, what, point)
		return
	}
	used := minGap * float64(len(points)-1)
	for _, f := range fits {
		used += f.Height
	}
	gap := minGap
	if len(points) > 1 {
		gap = min(maxGap, minGap+(h-used)/float64(len(points)))
	}
	size := fits[0].Size
	colour := b.ink(ground, size)
	at := y
	for i, f := range fits {
		centre := at + f.Ascent - size*0.32
		scene.add(&Box{Name: fmt.Sprintf("%s marker %d", name, i+1), X: x, Y: centre - markerSize/2, W: markerSize, H: markerSize,
			Preset: "ellipse", Fill: marker})
		text := &Text{Name: fmt.Sprintf("%s %d", name, i+1), X: x + indent, Y: at, W: w - indent, H: f.Height + 2, Paras: items[i],
			Family: b.pal.body, Fit: f, Color: colour, Align: "l", Anchor: "t", Spacing: 1}
		scene.add(text)
		at += f.Height + gap
	}
}

func (b *builder) bulletsSlide(scene *Scene, s spec.Slide) {
	b.heading(scene, s.Title)
	b.list(scene, "Bullet", "the bullets", func(i int) string { return fmt.Sprintf("bullet %d", i+1) }, s.Bullets, marginX, contentTop+6, contentW, contentH-6, b.pal.paper, b.pal.accent, 28)
}

func (b *builder) twoColumnSlide(scene *Scene, s spec.Slide) {
	b.heading(scene, s.Title)
	const gap, pad, headH = 28.0, 24.0, 40.0
	w := (contentW - gap) / 2
	for i, col := range []*spec.Column{s.Left, s.Right} {
		side := [2]string{"Left", "Right"}[i]
		fill := [2]string{b.pal.tint, b.pal.tintAlt}[i]
		marker := [2]string{b.pal.accent, b.pal.accentAlt}[i]
		x := marginX + float64(i)*(w+gap)
		card, ground := b.card(side+" column", x, contentTop, w, contentH, fill)
		scene.add(card)
		scene.add(b.text(side+" heading", "the "+[2]string{"left", "right"}[i]+" column's heading", x+pad, contentTop+pad-4, w-2*pad, headH, []Para{plain(col.Heading)},
			b.pal.head.Headed(), 26, 18, 1, legible(marker, ground, b.opposite(ground), 18), "l", "ctr"))
		lower := [2]string{"left", "right"}[i]
		b.list(scene, side+" bullet", "the "+lower+" column's bullets", func(j int) string { return fmt.Sprintf("%s column bullet %d", lower, j+1) }, col.Bullets, x+pad, contentTop+pad+headH+12, w-2*pad, contentH-2*pad-headH-12,
			ground, legible(marker, ground, b.opposite(ground), 18), 22)
	}
}

// sourcesSlide lists the cited sources, by the numbers the slides cite
// them by. Each source is a box of its own: a reference list is read up
// close, so it may go down to the slide's floor of 12 pt, which the layout
// rules allow for single paragraphs and not for a body of three or more in
// one box. The list is written by code, not the model, so it cannot be
// sent back: when it does not fit, the details go, then each title is
// shortened at a word until it does.
func (b *builder) sourcesSlide(scene *Scene, cited []spec.Source) {
	b.heading(scene, "Sources")
	for _, attempt := range []struct {
		details bool
		title   int
	}{{true, 0}, {false, 0}, {false, 120}, {false, 70}, {false, 40}} {
		if b.sourceList(scene, cited, attempt.details, attempt.title) {
			return
		}
	}
	// Forty characters of each of at most fifteen titles always fit two
	// columns; were it ever not so, the slide is left with its heading.
}

// sourceList places the list, with or without details and with titles
// cut to at most title characters (0: whole), and reports whether it fit.
func (b *builder) sourceList(scene *Scene, cited []spec.Source, details bool, title int) bool {
	items := make([][]Para, len(cited))
	for i, source := range cited {
		text := cutAtWord(source.Title, title)
		if details && source.Detail != "" {
			text += ". " + source.Detail
		}
		items[i] = []Para{{Spans: []Span{{Text: strconv.Itoa(source.Number) + ".", Bold: true}, {Text: " " + text, Link: source.Link}}}}
	}
	// One column holds up to about eight; more go in two.
	columns := [][][]Para{items}
	if len(items) > 8 {
		half := (len(items) + 1) / 2
		columns = [][][]Para{items[:half], items[half:]}
	}
	const between, gap = 28.0, 12.0
	w := (contentW - between*float64(len(columns)-1)) / float64(len(columns))
	colour := b.ink(b.pal.paper, 12)
	var placed []any
	n := 0
	for c, col := range columns {
		x := marginX + float64(c)*(w+between)
		fits, misses := fitTogether(col, b.pal.body, 20, 12, 1, w, contentH, gap)
		if misses != nil {
			return false
		}
		at := contentTop
		for i, f := range fits {
			n++
			placed = append(placed, &Text{Name: fmt.Sprintf("Source %d", n), X: x, Y: at, W: w, H: f.Height + 2, Paras: col[i], Family: b.pal.body, Fit: f,
				Color: colour, Align: "l", Anchor: "t", Spacing: 1})
			at += f.Height + gap
		}
	}
	scene.add(placed...)
	return true
}

// cutAtWord is text cut to at most limit characters at a word, with an
// ellipsis; limit 0 leaves it whole.
func cutAtWord(text string, limit int) string {
	runes := []rune(text)
	if limit == 0 || len(runes) <= limit {
		return text
	}
	cut := string(runes[:limit-1])
	if i := strings.LastIndexByte(cut, ' '); i > limit/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,.;:") + "…"
}
