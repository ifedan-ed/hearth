package compose

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"hearth/internal/slides/layout"
	"hearth/internal/slides/prompt"
	"hearth/internal/slides/spec"
)

// Trim is a slide refused twice, made to fit by cutting its text: parts
// beyond the most its kind holds are dropped, then the longest text is cut
// at a word by about a sixth, again and again, until the slide passes its
// checks and lays out in deck at number n. ok is false when even that
// does not make it fit (a slide of the wrong shape altogether).
//
// It is the last resort the plan names: the presentation is never held up
// for one slide, and the card says the slide was cut, so the person knows
// to look at it.
func Trim(s spec.Slide, deck spec.Deck, n int, sources []spec.Source, look layout.Look) (spec.Slide, bool) {
	s = dropExtras(s)
	s.Cites = knownCites(s.Cites, sources)
	for range 60 {
		checked, problems := spec.CheckSlide(s, n, sources)
		if len(problems) == 0 {
			deck.Slides[n-1] = checked
			if _, fit := layout.Slide(deck, n-1, look); len(fit) == 0 {
				return checked, true
			}
		}
		longest := longestText(&s)
		if longest == nil {
			return spec.Slide{}, false
		}
		count := utf8.RuneCountInString(*longest)
		*longest = cutWords(*longest, count*5/6)
	}
	return spec.Slide{}, false
}

// Plain is a slide made from its outline line when the model could not
// write it: a section slide with the line's title and what it was to say,
// so the presentation keeps its place and the person sees what is
// missing.
func Plain(line prompt.Line, n int, sources []spec.Source) spec.Slide {
	s := spec.Slide{Kind: spec.KindSection, Title: cutWords(line.Title, 80), Subtitle: cutWords(line.Says, 150), Cites: knownCites(line.Cites, sources)}
	if s.Title == "" {
		s.Title = "Slide " + strconv.Itoa(n)
	}
	checked, problems := spec.CheckSlide(s, n, sources)
	if len(problems) > 0 {
		return spec.Slide{Kind: spec.KindSection, Title: "Slide " + strconv.Itoa(n)}
	}
	return checked
}

// dropExtras keeps at most the parts a kind holds (spec's counts).
func dropExtras(s spec.Slide) spec.Slide {
	keep := func(n, most int) int { return min(n, most) }
	bullets := 6
	if s.Kind == spec.KindPicture {
		bullets = 4
	}
	s.Bullets = s.Bullets[:keep(len(s.Bullets), bullets)]
	if s.Left != nil {
		c := *s.Left
		c.Bullets = c.Bullets[:keep(len(c.Bullets), 5)]
		s.Left = &c
	}
	if s.Right != nil {
		c := *s.Right
		c.Bullets = c.Bullets[:keep(len(c.Bullets), 5)]
		s.Right = &c
	}
	s.Columns = s.Columns[:keep(len(s.Columns), 3)]
	s.Rows = append([]spec.Row(nil), s.Rows[:keep(len(s.Rows), 5)]...)
	for i := range s.Rows {
		s.Rows[i].Cells = append([]string(nil), s.Rows[i].Cells...)
	}
	s.Events = append([]spec.Event(nil), s.Events[:keep(len(s.Events), 6)]...)
	s.Stats = append([]spec.Stat(nil), s.Stats[:keep(len(s.Stats), 4)]...)
	s.Steps = append([]spec.Step(nil), s.Steps[:keep(len(s.Steps), 6)]...)
	s.Bars = s.Bars[:keep(len(s.Bars), 8)]
	s.Bullets = append([]string(nil), s.Bullets...)
	return s
}

// knownCites are the cites that name a source given.
func knownCites(cites []int, sources []spec.Source) []int {
	known := map[int]bool{}
	for _, src := range sources {
		known[src.Number] = true
	}
	var out []int
	seen := map[int]bool{}
	for _, c := range cites {
		if known[c] && !seen[c] {
			out = append(out, c)
			seen[c] = true
		}
	}
	return out
}

// longestText is the slide's longest text that may be cut (a stat's
// value is never cut: a figure cut is a wrong figure), or nil when none
// is longer than a word or two.
func longestText(s *spec.Slide) *string {
	var all []*string
	add := func(p ...*string) { all = append(all, p...) }
	add(&s.Title, &s.Subtitle, &s.Quote, &s.Attribution, &s.Caption, &s.Alt)
	for i := range s.Bullets {
		add(&s.Bullets[i])
	}
	for _, c := range []*spec.Column{s.Left, s.Right} {
		if c != nil {
			add(&c.Heading)
			for i := range c.Bullets {
				add(&c.Bullets[i])
			}
		}
	}
	for i := range s.Columns {
		add(&s.Columns[i])
	}
	for i := range s.Rows {
		add(&s.Rows[i].Aspect)
		for j := range s.Rows[i].Cells {
			add(&s.Rows[i].Cells[j])
		}
	}
	for i := range s.Events {
		add(&s.Events[i].Label, &s.Events[i].Text)
	}
	for i := range s.Stats {
		add(&s.Stats[i].Label)
	}
	for i := range s.Steps {
		add(&s.Steps[i].Label, &s.Steps[i].Text)
	}
	for i := range s.Bars {
		add(&s.Bars[i].Label)
	}
	var longest *string
	for _, p := range all {
		if longest == nil || utf8.RuneCountInString(*p) > utf8.RuneCountInString(*longest) {
			longest = p
		}
	}
	if longest == nil || utf8.RuneCountInString(*longest) < 4 {
		return nil
	}
	return longest
}

// cutWords is s cut to at most limit characters, at a word when there is
// one in its second half, with an ellipsis; s itself when it fits.
func cutWords(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	if limit < 2 {
		return string(runes[:max(limit, 0)])
	}
	cut := string(runes[:limit-1])
	if i := strings.LastIndexByte(cut, ' '); i > len(cut)/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,.;:-") + "…"
}
