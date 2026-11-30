package layout

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"hearth/internal/slides/fonts"
	"hearth/internal/slides/spec"
)

// The grid every content slide shares, in points.
const (
	marginX     = 64.0
	contentW    = SlideW - 2*marginX
	headingY    = 34.0
	headingH    = 84.0
	contentTop  = 146.0
	contentBot  = 486.0
	contentH    = contentBot - contentTop
	footerY     = 502.0
	footerH     = 20.0
	footerSize  = 12.0
	headingMost = 36.0
	headingLess = 24.0
	// The least size of any body text: what a slide read across a room
	// needs, and the layout rules' floor for a body of text (16 pt).
	bodyLeast = 16.0
)

// FitProblem is text that does not fit its place even at the least size
// its layout allows, in the widest arrangement the slide has, worded for
// the model that wrote it: which slide, which part of it (named as the
// deck's fields are, "stat 3's value"), and either the word that is too
// wide, with the room there is, or roughly how much to cut. The model
// fixes what it is told precisely; "a word in the figures' values is too
// long" left it to guess which word, and the guess was usually wrong.
// Slide 0 is a problem of the whole deck.
type FitProblem struct {
	Slide int
	// Kind is the slide's kind, as Check's problems say it ("stats"); the
	// sources slide, which the model does not write, is "sources".
	Kind string
	What string
	// Keep is the share of the text that fits, when there is too much of
	// it (0 when Word is set).
	Keep float64
	// Word is the word too wide for its line (or the part of it between
	// two places a line may break inside it); Need is its width and Room
	// the line's, both in points, at Size, the least size the place
	// allows.
	Word             string
	Need, Room, Size float64
}

func (p FitProblem) String() string {
	if p.Slide == 0 {
		// A problem of the whole deck, said as it is.
		return p.What
	}
	at := fmt.Sprintf("slide %d (%s) %s", p.Slide, p.Kind, p.What)
	if p.Word != "" {
		// The room in characters as well as points: a model cannot measure
		// points, and the number of letters that fit is what it can act on.
		chars := utf8.RuneCountInString(p.Word)
		fits := int(math.Floor(float64(chars) * p.Room / p.Need))
		return fmt.Sprintf("%s: the word %q is too wide for its line even at %g pt, the least size there, in the widest layout the slide has: "+
			"it needs %.0f pt and the line is %.0f pt, room for about %d of its %d characters; use a shorter word or an abbreviation",
			at, p.Word, p.Size, p.Need, p.Room, fits, chars)
	}
	cut := int(math.Ceil((1-p.Keep)*10)) * 10
	return fmt.Sprintf("%s: there is too much text for its place; cut it by about %d%%", at, max(cut, 10))
}

// builder lays out one slide of a presentation.
type builder struct {
	deck     spec.Deck
	look     Look
	pal      palette
	problems []FitProblem
	slide    int
	// kind is the slide's kind, as its problems name it.
	kind string
}

// Look is what a presentation is drawn in beyond its theme.
type Look struct {
	// Accent is the organisation's colour (six hex digits, no "#"), the
	// accent of the default theme; other themes keep their own.
	Accent string
	// Logo is the organisation's logo, put on the title slide in every
	// theme; nil: none.
	Logo *spec.Image
}

// newBuilder is a builder for deck in look, or the problem of a theme
// nothing draws.
func newBuilder(deck spec.Deck, look Look) (*builder, *FitProblem) {
	pal, ok := paletteOf(deck.Theme, look)
	if !ok {
		// spec.Check refuses an unknown theme, so only an unchecked
		// presentation gets here; it is answered like any other problem
		// rather than drawn in a look nobody chose.
		return nil, &FitProblem{What: "theme " + strconv.Quote(deck.Theme) + " is not a theme"}
	}
	return &builder{deck: deck, look: look, pal: pal}, nil
}

// Layout lays out every slide of a checked presentation, plus the closing
// sources slide when its slides cite any. Text that cannot fit is
// returned as problems, all at once; nothing is cut or shrunk past what a
// room can read.
func Layout(deck spec.Deck, look Look) ([]Scene, []FitProblem) {
	scenes := make([]Scene, 0, len(deck.Slides)+1)
	var problems []FitProblem
	for i := range deck.Slides {
		scene, p := Slide(deck, i, look)
		scenes = append(scenes, scene)
		problems = append(problems, p...)
	}
	if scene, ok := Sources(deck, look); ok {
		scenes = append(scenes, scene)
	}
	return scenes, problems
}

// Slide lays out slide i of deck (numbered i+1), on its own: what a slide
// written alone is drawn with the moment it arrives. Only a section
// slide's number looks at the slides before it.
func Slide(deck spec.Deck, i int, look Look) (Scene, []FitProblem) {
	b, bad := newBuilder(deck, look)
	if bad != nil {
		return Scene{}, []FitProblem{*bad}
	}
	s := deck.Slides[i]
	b.slide, b.kind = i+1, string(s.Kind)
	scene := Scene{Name: fmt.Sprintf("Slide %d", i+1), Background: b.pal.paper, Notes: s.Notes}
	switch s.Kind {
	case spec.KindTitle:
		b.titleSlide(&scene, s)
	case spec.KindSection:
		b.sectionSlide(&scene, s)
	case spec.KindBullets:
		b.bulletsSlide(&scene, s)
	case spec.KindTwoColumn:
		b.twoColumnSlide(&scene, s)
	case spec.KindComparison:
		b.comparisonSlide(&scene, s)
	case spec.KindQuote:
		b.quoteSlide(&scene, s)
	case spec.KindTimeline:
		b.timelineSlide(&scene, s)
	case spec.KindStats:
		b.statsSlide(&scene, s)
	case spec.KindDiagram:
		if s.Style == spec.DiagramCycle {
			b.cycleSlide(&scene, s)
		} else {
			b.flowSlide(&scene, s)
		}
	case spec.KindChart:
		b.chartSlide(&scene, s)
	case spec.KindPicture:
		b.pictureSlide(&scene, s)
	case spec.KindFigure:
		b.figureSlide(&scene, s)
	}
	if s.Kind != spec.KindTitle {
		b.footer(&scene, s.Cites)
	}
	return scene, b.problems
}

// Cited is the deck's sources that some slide cites, in the order of
// their numbers: what the closing slide lists.
func Cited(deck spec.Deck) []spec.Source {
	cited := map[int]bool{}
	for _, s := range deck.Slides {
		for _, c := range s.Cites {
			cited[c] = true
		}
	}
	var out []spec.Source
	for _, source := range deck.Sources {
		if cited[source.Number] {
			out = append(out, source)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out
}

// Sources lays out the closing slide that lists the cited sources, after
// the deck's last slide; false when no slide cites any. It is drawn, not
// written, so it never refuses: a list too long for the slide loses its
// details, then its titles are shortened.
func Sources(deck spec.Deck, look Look) (Scene, bool) {
	cited := Cited(deck)
	if len(cited) == 0 {
		return Scene{}, false
	}
	b, bad := newBuilder(deck, look)
	if bad != nil {
		return Scene{}, false
	}
	b.slide, b.kind = len(deck.Slides)+1, "sources"
	scene := Scene{Name: fmt.Sprintf("Slide %d", b.slide), Background: b.pal.paper}
	b.sourcesSlide(&scene, cited)
	b.footer(&scene, nil)
	return scene, true
}

// text fits paras into a box and returns the block, or records what does
// not fit and returns a block at the least size (never drawn: a deck with
// problems is refused).
func (b *builder) text(name, what string, x, y, w, h float64, paras []Para, fam fonts.Family, most, least, spacing float64, colour, align, anchor string) *Text {
	f, short, ok := fit(paras, fam, most, least, spacing, w, h)
	if !ok {
		b.problem(what, short)
	}
	return &Text{Name: name, X: x, Y: y, W: w, H: h, Paras: paras, Family: fam, Fit: f, Color: colour,
		Align: align, Anchor: anchor, Spacing: spacing}
}

// problem records one text that does not fit, on the slide being laid out.
func (b *builder) problem(what string, short shortfall) {
	p := FitProblem{Slide: b.slide, Kind: b.kind, What: what, Keep: short.keep}
	if short.wide != nil {
		p.Keep = 0
		p.Word, p.Need, p.Room, p.Size = short.wide.word, short.wide.need, short.wide.room, short.wide.size
	}
	b.problems = append(b.problems, p)
}

// report records the texts of a group that do not fit, each named by
// name(i); a miss of the group as a whole (cell -1, a list too tall for
// its box) is named group.
func (b *builder) report(misses []miss, group string, name func(int) string) {
	for _, m := range misses {
		what := group
		if m.cell >= 0 {
			what = name(m.cell)
		}
		b.problem(what, m.short)
	}
}

// ink is text colour on ground at size: the theme's ink, made legible.
func (b *builder) ink(ground string, size float64) string {
	return legible(b.pal.ink, ground, b.opposite(ground), size)
}

// muted is the theme's quiet text colour on ground, made legible.
func (b *builder) muted(ground string, size float64) string {
	return legible(b.pal.muted, ground, b.opposite(ground), size)
}

// accentText is the accent as text on ground, deepened (or lightened) only
// as far as it must be to read.
func (b *builder) accentText(ground string, size float64) string {
	return legible(b.pal.accent, ground, b.opposite(ground), size)
}

// darkest is the theme's darkest colour: its ink, or a dark theme's paper.
func (b *builder) darkest() string {
	if b.pal.dark {
		return b.pal.paper
	}
	return b.pal.ink
}

// opposite is what text is moved towards on ground: black on a light
// ground, white on a dark one.
func (b *builder) opposite(ground string) string {
	if luminance(ground) > 0.4 {
		return "000000"
	}
	return "FFFFFF"
}

// card is the ground of a card: its fill, or the paper when the theme
// outlines its cards.
func (b *builder) card(name string, x, y, w, h float64, fill string) (*Box, string) {
	box := &Box{Name: name, X: x, Y: y, W: w, H: h, Preset: "roundRect", Radius: b.pal.radius, Fill: fill}
	if b.pal.radius == 0 {
		box.Preset = "rect"
	}
	if b.pal.outline {
		box.Fill, box.Line, box.LineW = b.pal.paper, b.pal.ink, 2
		return box, b.pal.paper
	}
	return box, fill
}

// heading sets a content slide's title and its theme's mark.
func (b *builder) heading(scene *Scene, title string) {
	ground := b.pal.paper
	switch b.pal.heading {
	case "band":
		ground = b.pal.accent
		scene.add(&Box{Name: "Heading band", X: 0, Y: 0, W: SlideW, H: headingY + headingH + 14, Preset: "rect", Fill: ground})
	case "bar":
		scene.add(&Box{Name: "Heading bar", X: marginX - 22, Y: headingY + 20, W: 7, H: headingH - 24, Preset: "rect", Fill: b.pal.accent})
	}
	colour := b.ink(ground, headingLess)
	if b.pal.heading == "band" {
		colour = onFill(ground, b.darkest(), headingLess)
	}
	scene.add(b.text("Title", "the title", marginX, headingY, contentW, headingH, []Para{plain(title)}, b.pal.head.Headed(),
		headingMost, headingLess, 1, colour, "l", "b"))
	if b.pal.heading == "rule" {
		scene.add(&Box{Name: "Heading rule", X: marginX, Y: headingY + headingH + 10, W: 72, H: 4, Preset: "rect", Fill: b.pal.accent})
	}
}

// footer is the slide's number and the sources it cites, quiet, at the
// bottom.
func (b *builder) footer(scene *Scene, cites []int) {
	colour := b.muted(scene.Background, footerSize)
	if scene.Background == b.pal.accent {
		colour = onFill(scene.Background, b.darkest(), footerSize)
	}
	number := strconv.Itoa(b.slide)
	scene.add(b.text("Slide number", "the slide number", SlideW-marginX-60, footerY, 60, footerH, []Para{plain(number)}, b.pal.body,
		footerSize, footerSize, 1, colour, "r", "ctr"))
	if len(cites) > 0 {
		list := make([]string, len(cites))
		for i, c := range cites {
			list[i] = strconv.Itoa(c)
		}
		word := "Source "
		if len(cites) > 1 {
			word = "Sources "
		}
		scene.add(b.text("Sources cited", "the sources line", marginX, footerY, 400, footerH, []Para{plain(word + strings.Join(list, ", "))}, b.pal.body,
			footerSize, footerSize, 1, colour, "l", "ctr"))
	}
}

// fitTogether fits several blocks at one size, the largest at which every
// one fits its width and all of them, stacked with gap between, fit
// height. Points of a list read as one list when they share a size. As fit
// does, it breaks a word only when no size holds it whole. When they do
// not fit at the least size, the misses are each block with a word too
// wide for its line, or else the list as a whole (cell -1) with the share
// of it that fits.
func fitTogether(items [][]Para, fam fonts.Family, most, least, spacing, w, height, gap float64) ([]Fitted, []miss) {
	for _, breakWords := range []bool{false, true} {
		top := most
		for _, paras := range items {
			top = math.Min(top, topSize(paras, fam, w, breakWords))
		}
		for size := top; size >= least-1e-9; size -= 0.5 {
			out := make([]Fitted, len(items))
			total := gap * float64(len(items)-1)
			ok := true
			for i, paras := range items {
				f, _, fits := fitSizes(paras, fam, size, size, spacing, w, math.Inf(1), breakWords)
				if !fits {
					ok = false
					break
				}
				out[i] = f
				total += f.Height
			}
			if ok && total <= height+0.01 {
				return out, nil
			}
		}
		// Why, at the least size.
		var misses []miss
		total := gap * float64(len(items)-1)
		for i, paras := range items {
			f, short, fits := fitSizes(paras, fam, least, least, spacing, w, math.Inf(1), breakWords)
			if !fits {
				misses = append(misses, miss{cell: i, short: short})
				continue
			}
			total += f.Height
		}
		if len(misses) == 0 {
			return nil, []miss{{cell: -1, short: shortfall{keep: height / total}}}
		}
		if breakWords {
			return nil, misses
		}
	}
	panic("unreachable")
}
