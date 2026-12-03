// Package slidestest holds the presentations the slides packages are
// tested on: two written decks (another app's clinical and photosynthesis
// samples) and a generated corpus of every theme and every kind, its texts
// as long as the layout lets them be, with long words, web addresses,
// right-to-left and other scripts. The same bytes every run; made-up text
// only.
package slidestest

import (
	"embed"
	"fmt"
	"strings"

	"hearth/internal/slides/layout"
	"hearth/internal/slides/spec"
)

//go:embed testdata/*.json
var testdata embed.FS

// Asthma is the clinical deck a another app video once failed on: figures
// that are words, a long institution's name, a rate written as a change, a
// web address wider than the slide.
func Asthma() spec.Deck { return load("asthma.json") }

// Photosynthesis is a deck with a slide of every kind and three sources.
func Photosynthesis() spec.Deck { return load("photosynthesis.json") }

func load(name string) spec.Deck {
	raw, err := testdata.ReadFile("testdata/" + name)
	if err != nil {
		panic(err)
	}
	deck, err := spec.Decode(raw)
	if err != nil {
		panic(err)
	}
	deck, err = spec.Check(deck, spec.Options{MinSlides: 3, MaxSlides: 30})
	if err != nil {
		panic(err)
	}
	return deck
}

// Case is one presentation of the corpus and what it tries. Every case
// is drawn in Look (the logo on its title slide), with Media's pictures.
type Case struct {
	Name string
	Deck spec.Deck
}

// Corpus is every theme times every kind: for each theme a presentation
// whose slides of every kind hold the most text the layout lets them
// (each text grown word by word until one more would be refused), and one
// of the hard texts (scripts, long words, addresses) in the same kinds.
func Corpus() []Case {
	var out []Case
	for _, theme := range spec.Themes {
		out = append(out, Case{Name: theme.ID + "-longest", Deck: longest(theme.ID)})
		out = append(out, Case{Name: theme.ID + "-scripts", Deck: scripts(theme.ID)})
	}
	return out
}

// words is the corpus's filler: plain English words of every length,
// cycled, so a text of n words is always the same text.
var words = strings.Fields(`the light reactions of photosynthesis capture energy from sunlight and store it
as chemical energy in molecules that the plant later uses to build sugars while water is split
and oxygen released into the surrounding air through small openings in the leaves`)

func filler(n, offset int) string {
	out := make([]string, n)
	for i := range out {
		out[i] = words[(i+offset)%len(words)]
	}
	if n > 0 {
		out[0] = strings.ToUpper(out[0][:1]) + out[0][1:]
	}
	return strings.Join(out, " ")
}

// maker builds a slide whose texts are n words long each.
type maker func(n int) spec.Slide

// makers is one of every kind, with their counts at the most a layout
// draws (six bullets, three columns, six events and so on).
var makers = []struct {
	name string
	make maker
}{
	{"title", func(n int) spec.Slide {
		return spec.Slide{Kind: spec.KindTitle, Title: filler(n, 0), Subtitle: filler(n*2, 3)}
	}},
	{"section", func(n int) spec.Slide {
		return spec.Slide{Kind: spec.KindSection, Title: filler(n, 1), Subtitle: filler(n*2, 4)}
	}},
	{"bullets", func(n int) spec.Slide {
		b := make([]string, 6)
		for i := range b {
			b[i] = "**" + filler(2, i) + ":** " + filler(n, i+5)
		}
		return spec.Slide{Kind: spec.KindBullets, Title: filler(min(n, 12), 2), Bullets: b, Cites: []int{1, 2}, Notes: filler(40, 1)}
	}},
	{"two_column", func(n int) spec.Slide {
		col := func(o int) *spec.Column {
			b := make([]string, 5)
			for i := range b {
				b[i] = filler(n, o+i)
			}
			return &spec.Column{Heading: filler(min(n, 6), o), Bullets: b}
		}
		return spec.Slide{Kind: spec.KindTwoColumn, Title: filler(min(n, 12), 3), Left: col(1), Right: col(7), Cites: []int{2}}
	}},
	{"comparison", func(n int) spec.Slide {
		rows := make([]spec.Row, 5)
		for i := range rows {
			rows[i] = spec.Row{Aspect: filler(min(n, 4), i), Cells: []string{filler(n, i+1), filler(n, i+2), filler(n, i+3)}}
		}
		return spec.Slide{Kind: spec.KindComparison, Title: filler(min(n, 12), 4), Columns: []string{filler(min(n, 4), 1), filler(min(n, 4), 2), filler(min(n, 4), 3)}, Rows: rows}
	}},
	{"quote", func(n int) spec.Slide {
		return spec.Slide{Kind: spec.KindQuote, Quote: filler(n*3, 5), Attribution: filler(min(n, 10), 6)}
	}},
	{"timeline", func(n int) spec.Slide {
		ev := make([]spec.Event, 6)
		for i := range ev {
			ev[i] = spec.Event{Label: fmt.Sprintf("Stage %d", i+1), Text: filler(n, i)}
		}
		return spec.Slide{Kind: spec.KindTimeline, Title: filler(min(n, 12), 5), Events: ev}
	}},
	{"stats", func(n int) spec.Slide {
		st := []spec.Stat{{Value: "72%", Label: filler(n, 1)}, {Value: "1.2 million", Label: filler(n, 2)}, {Value: "11.2 → 4.6", Label: filler(n, 3)}, {Value: "3x", Label: filler(n, 4)}}
		return spec.Slide{Kind: spec.KindStats, Title: filler(min(n, 12), 6), Stats: st, Cites: []int{1}}
	}},
	{"flow", func(n int) spec.Slide {
		st := make([]spec.Step, 6)
		for i := range st {
			st[i] = spec.Step{Label: filler(min(n, 4), i), Text: filler(n, i+2)}
		}
		return spec.Slide{Kind: spec.KindDiagram, Style: spec.DiagramFlow, Title: filler(min(n, 12), 7), Steps: st}
	}},
	{"cycle", func(n int) spec.Slide {
		st := make([]spec.Step, 5)
		for i := range st {
			st[i] = spec.Step{Label: filler(min(n, 3), i), Text: filler(n, i+3)}
		}
		return spec.Slide{Kind: spec.KindDiagram, Style: spec.DiagramCycle, Title: filler(min(n, 12), 8), Steps: st}
	}},
	{"chart", func(n int) spec.Slide {
		bars := make([]spec.Bar, 8)
		for i := range bars {
			bars[i] = spec.Bar{Label: filler(min(n, 4), i), Value: float64(1200 + 731*i)}
		}
		return spec.Slide{Kind: spec.KindChart, Title: filler(min(n, 12), 9), Bars: bars, Unit: "people", Caption: filler(n*2, 2)}
	}},
	{"picture", func(n int) spec.Slide {
		photo := Photo
		return spec.Slide{Kind: spec.KindPicture, Title: filler(min(n, 12), 10), Caption: filler(n*2, 3), Alt: filler(12, 4), Image: &photo, Cites: []int{1}}
	}},
	{"picture_bullets", func(n int) spec.Slide {
		b := make([]string, 4)
		for i := range b {
			b[i] = filler(n, i+2)
		}
		portrait := Portrait
		return spec.Slide{Kind: spec.KindPicture, Title: filler(min(n, 12), 11), Bullets: b, Caption: filler(min(n, 8), 6), Alt: filler(10, 1), Image: &portrait}
	}},
	{"picture_words", func(n int) spec.Slide {
		// A picture that failed: its words in the text layout.
		b := make([]string, 4)
		for i := range b {
			b[i] = filler(n, i+3)
		}
		return spec.Slide{Kind: spec.KindPicture, Title: filler(min(n, 12), 12), Bullets: b}
	}},
	{"figure", func(n int) spec.Slide {
		figure := Figure
		return spec.Slide{Kind: spec.KindFigure, Title: filler(min(n, 12), 13), Caption: filler(n*2, 5), Image: &figure,
			Figure: []byte(`{"type":"bar_chart","alt":"Three bars rising.","spec":{"categories":["A","B","C"],"series":[{"label":"Made up","values":[4,7,9]}]}}`)}
	}},
}

// sources are what the corpus cites.
var sources = []spec.Source{
	{Number: 1, Title: "Leaf structure and gas exchange, a made-up textbook chapter", Detail: "Example Press, 2024", Link: "https://hearth.example/files/101"},
	{Number: 2, Title: "Notes on the light reactions", Detail: "Biology folder", Link: "https://hearth.example/files/102"},
}

// longest is a theme's presentation of every kind, each slide's texts
// grown to the most words its checks and layout accept.
func longest(theme string) spec.Deck {
	deck := spec.Deck{Title: "Every kind at its longest", Theme: theme, Sources: sources}
	for _, m := range makers {
		s, _ := grow(deck, m.make)
		deck.Slides = append(deck.Slides, s)
	}
	return deck
}

// grow is the slide m makes with the most words per text that pass
// spec.CheckSlide and lay out without a problem, placed after deck's
// slides, and that number of words.
func grow(deck spec.Deck, m maker) (spec.Slide, int) {
	best, words := m(1), 1
	for n := 1; n <= 40; n++ {
		s, problems := spec.CheckSlide(m(n), len(deck.Slides)+1, deck.Sources)
		if len(problems) > 0 {
			break
		}
		trial := deck
		trial.Slides = append(append([]spec.Slide(nil), deck.Slides...), s)
		if _, fit := layout.Slide(trial, len(trial.Slides)-1, Look); len(fit) > 0 {
			break
		}
		best, words = s, n
	}
	return best, words
}

// hard are texts a renderer gets wrong: right-to-left scripts, scripts
// Carlito does not cover, marks over dotted letters, a long word with no
// place to break, a web address, and numbers with units.
var hard = []string{
	"مرحبا بالعالم: التمثيل الضوئي في الأوراق",
	"שלום עולם: הפוטוסינתזה בעלים",
	"Ìmọ̀ ẹ̀kọ́ nípa ewé àti oòrùn",
	"Фотосинтез в листьях растений",
	"Φωτοσύνθεση στα φύλλα",
	"光合作用在叶子中进行",
	"Pneumonoultramicroscopicsilicovolcanoconiosis",
	"https://example.org/biology/photosynthesis/light-reactions?part=2",
	"CO₂ + H₂O → C₆H₁₂O₆ + O₂ at 25 °C",
}

// scripts is a theme's presentation of the hard texts in every kind.
func scripts(theme string) spec.Deck {
	h := func(i int) string { return hard[i%len(hard)] }
	deck := spec.Deck{Title: h(0), Theme: theme, Sources: sources}
	add := func(s spec.Slide) {
		checked, problems := spec.CheckSlide(s, len(deck.Slides)+1, deck.Sources)
		if len(problems) > 0 {
			panic(fmt.Sprint(problems))
		}
		deck.Slides = append(deck.Slides, checked)
	}
	add(spec.Slide{Kind: spec.KindTitle, Title: h(0), Subtitle: h(1)})
	add(spec.Slide{Kind: spec.KindSection, Title: h(2), Subtitle: h(3)})
	add(spec.Slide{Kind: spec.KindBullets, Title: h(4), Bullets: []string{h(0), h(1), "**" + h(2) + ":** " + h(3), h(6), h(7), h(8)}, Cites: []int{1}})
	add(spec.Slide{Kind: spec.KindTwoColumn, Title: h(5), Left: &spec.Column{Heading: "Фотосинтез", Bullets: []string{h(0), h(7)}}, Right: &spec.Column{Heading: "Φωτοσύνθεση", Bullets: []string{h(1), h(6)}}})
	add(spec.Slide{Kind: spec.KindComparison, Title: h(8), Columns: []string{"Arabic", "Hebrew", "Yoruba"}, Rows: []spec.Row{{Aspect: "Greeting", Cells: []string{h(0), h(1), h(2)}}, {Aspect: "Address", Cells: []string{h(7), h(3), h(8)}}}})
	add(spec.Slide{Kind: spec.KindQuote, Quote: h(0) + " " + h(1), Attribution: h(2)})
	add(spec.Slide{Kind: spec.KindTimeline, Title: h(3), Events: []spec.Event{{Label: "١٩٦٩", Text: h(0)}, {Label: "2015–2019", Text: h(7)}, {Label: "第三", Text: h(5)}}})
	add(spec.Slide{Kind: spec.KindStats, Title: h(4), Stats: []spec.Stat{{Value: "٧٢٪", Label: h(0)}, {Value: "25 °C", Label: h(8)}, {Value: "6CO₂", Label: h(3)}}, Cites: []int{2}})
	add(spec.Slide{Kind: spec.KindDiagram, Style: spec.DiagramFlow, Title: h(5), Steps: []spec.Step{{Label: "Ìmọ̀", Text: h(2)}, {Label: "Свет", Text: h(3)}, {Label: "光", Text: h(5)}}})
	add(spec.Slide{Kind: spec.KindDiagram, Style: spec.DiagramCycle, Title: h(1), Steps: []spec.Step{{Label: "אור", Text: h(1)}, {Label: "ضوء", Text: h(0)}, {Label: "Φως", Text: h(4)}, {Label: "Ewé", Text: h(2)}}})
	add(spec.Slide{Kind: spec.KindChart, Title: h(8), Bars: []spec.Bar{{Label: "العربية", Value: 12}, {Label: "עברית", Value: 7.5}, {Label: "Yorùbá", Value: 30}}, Unit: "%", Caption: h(7)})
	photo, portrait := Photo, Portrait
	add(spec.Slide{Kind: spec.KindPicture, Title: h(0), Caption: h(1), Alt: h(2), Image: &photo})
	add(spec.Slide{Kind: spec.KindPicture, Title: h(3), Bullets: []string{h(0), h(6), h(7)}, Caption: h(5), Alt: h(4), Image: &portrait})
	add(spec.Slide{Kind: spec.KindPicture, Title: h(5), Caption: h(8)})
	if _, problems := layout.Layout(deck, Look); len(problems) > 0 {
		panic(fmt.Sprint(theme, problems))
	}
	return deck
}
