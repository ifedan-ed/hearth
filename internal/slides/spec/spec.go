// Package spec is what a model writes when the Copilot makes a
// presentation: each slide's content as structured data, never code and
// never a picture. Trusted code lays it out and draws it (packages
// layout, draw and pptx), so a slide is one short model call and a few
// milliseconds of drawing.
//
// The package decides what a valid slide and a valid presentation are
// (CheckSlide, Check) and what a presentation says as text (Markdown). It
// draws nothing.
//
// Origin: another app's deckspec, commit b099d1e50, same owner (the idea
// itself is another app': a model writes typed slides, trusted code
// draws them). Hearth's own from then on. Changed: a slide is checked on
// its own, so slides written side by side can each be checked as they
// arrive; sources are the chat's numbered sources (a number, a title, a
// link that opens it in Hearth), not a list the model writes; narration
// and build steps are gone (no video).
package spec

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Kind is a slide's layout: what the slide is for, which decides which of
// its fields it has and how it is drawn.
type Kind string

// The kinds. Each is a layout a presentation needs often enough to be
// drawn well every time; anything else is said with bullets.
const (
	KindTitle      Kind = "title"
	KindSection    Kind = "section"
	KindBullets    Kind = "bullets"
	KindTwoColumn  Kind = "two_column"
	KindComparison Kind = "comparison"
	KindQuote      Kind = "quote"
	KindTimeline   Kind = "timeline"
	KindStats      Kind = "stats"
	KindDiagram    Kind = "diagram"
	KindChart      Kind = "chart"
	// KindPicture is a picture with its title and a caption, or beside a
	// few bullets: a picture from the person's files or one made by the
	// image model. The model writes the words; Hearth puts the picture in
	// (Slide.Image).
	KindPicture Kind = "picture"
	// KindFigure is a figure drawn by figures-go from the model's checked
	// spec (Slide.Figure), in the theme's colours: the charts and diagrams
	// the chart and diagram kinds do not draw as editable shapes.
	KindFigure Kind = "figure"
)

// Kinds is every kind, in the order the instructions describe them.
var Kinds = []Kind{KindTitle, KindSection, KindBullets, KindTwoColumn, KindComparison, KindQuote, KindTimeline, KindStats, KindDiagram, KindChart, KindPicture, KindFigure}

// The two diagram styles.
const (
	DiagramFlow  = "flow"
	DiagramCycle = "cycle"
)

// Deck is a whole presentation.
type Deck struct {
	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
	// Theme is one of Themes' ids.
	Theme string `json:"theme"`
	// Sources are what the slides may cite, by their numbers in the chat.
	// A presentation whose slides cite any ends with a slide listing the
	// cited ones (drawn, not written).
	Sources []Source `json:"sources,omitempty"`
	Slides  []Slide  `json:"slides"`
}

// Source is one source a slide may cite: one of the chat's numbered
// sources (a file, a note, a web page, a paper).
type Source struct {
	// Number is the source's number in the chat, the one the answer cites
	// it by.
	Number int    `json:"number"`
	Title  string `json:"title"`
	// Detail is what finds it again away from Hearth: authors and year, a
	// publisher, a folder. Optional.
	Detail string `json:"detail,omitempty"`
	// Link is the whole address that opens it (in Hearth, with the
	// server's origin, or the web page itself). Optional.
	Link string `json:"link,omitempty"`
}

// Slide is one slide. Which fields a slide has is decided by its kind
// (CheckSlide says so field by field); the rest stay empty.
type Slide struct {
	Kind  Kind   `json:"kind"`
	Title string `json:"title,omitempty"`
	// Subtitle is a title or section slide's second line.
	Subtitle string `json:"subtitle,omitempty"`
	// Bullets are a bullets slide's points. A point may start with a lead
	// phrase in **bold**.
	Bullets []string `json:"bullets,omitempty"`
	// Left and Right are a two-column slide's columns.
	Left  *Column `json:"left,omitempty"`
	Right *Column `json:"right,omitempty"`
	// Columns and Rows are a comparison: two or three things compared
	// aspect by aspect.
	Columns []string `json:"columns,omitempty"`
	Rows    []Row    `json:"rows,omitempty"`
	// Quote and Attribution are a quote slide's.
	Quote       string `json:"quote,omitempty"`
	Attribution string `json:"attribution,omitempty"`
	// Events are a timeline's, in order.
	Events []Event `json:"events,omitempty"`
	// Stats are a stats slide's figures.
	Stats []Stat `json:"stats,omitempty"`
	// Style and Steps are a diagram's: a flow left to right, or a cycle.
	Style string `json:"style,omitempty"`
	Steps []Step `json:"steps,omitempty"`
	// Bars, Unit and Caption are a bar chart's. Every bar is a number the
	// sources give; the chart is drawn from them, never estimated.
	Bars    []Bar  `json:"bars,omitempty"`
	Unit    string `json:"unit,omitempty"`
	Caption string `json:"caption,omitempty"`
	// Alt is a picture slide's description of its picture, for screen
	// readers and the .pptx's alternative text.
	Alt string `json:"alt,omitempty"`
	// Figure is a figure slide's figure: draw_figure's arguments (type,
	// alt, spec; the slide's title is the figure's), checked and drawn by
	// package figure.
	Figure json.RawMessage `json:"figure,omitempty"`
	// Image is the picture on a picture or figure slide, set by Hearth and
	// never by the model (compose clears what a model writes here). Nil:
	// none, and the slide is drawn in its text-only layout.
	Image *Image `json:"image,omitempty"`
	// Notes are the speaker notes.
	Notes string `json:"notes,omitempty"`
	// Cites are the numbers of the chat's sources this slide draws on.
	Cites []int `json:"cites,omitempty"`
}

// Image is a picture placed on a slide: which one (Ref, resolved by the
// caller when the slide is drawn or written) and its size in pixels, so
// the layout keeps its shape. A Ref of "" is a picture still being made:
// the slide shows a quiet placeholder where it goes.
type Image struct {
	Ref    string `json:"ref,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// Pending reports whether the picture is still being made.
func (i *Image) Pending() bool { return i != nil && i.Ref == "" }

// Column is one column of a two-column slide.
type Column struct {
	Heading string   `json:"heading"`
	Bullets []string `json:"bullets"`
}

// Row is one aspect of a comparison: its name and one cell per column.
type Row struct {
	Aspect string   `json:"aspect"`
	Cells  []string `json:"cells"`
}

// Event is one point on a timeline.
type Event struct {
	// Label is when: "1969", "Week 2", "Stage 1".
	Label string `json:"label"`
	Text  string `json:"text"`
}

// Stat is one figure: a value with its unit as it should read ("72%",
// "1.2 million", "3x") and what it measures.
type Stat struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Step is one stage of a diagram.
type Step struct {
	Label string `json:"label"`
	Text  string `json:"text,omitempty"`
}

// Bar is one bar of a chart.
type Bar struct {
	Label string  `json:"label"`
	Value float64 `json:"value"`
}

// DecodeSlide reads one slide from JSON. A field the schema does not have
// is refused by name: a model that invents one ("image", "layout")
// believes it asked for something that would not be drawn, and should be
// told.
func DecodeSlide(raw []byte) (Slide, error) {
	// The picture is Hearth's to put in (Slide.Image): from a model it is
	// a field the schema does not have.
	var hearths struct {
		Image json.RawMessage `json:"image"`
	}
	if json.Unmarshal(raw, &hearths) == nil && hearths.Image != nil {
		return Slide{}, fmt.Errorf(`the slide does not fit the schema: json: unknown field "image"; Hearth puts in the picture`)
	}
	var s Slide
	if err := strict(raw, &s); err != nil {
		return Slide{}, fmt.Errorf("the slide does not fit the schema: %w", err)
	}
	return s, nil
}

// Decode reads a whole presentation from JSON, as DecodeSlide does a
// slide (a kept draft, a test's corpus).
func Decode(raw []byte) (Deck, error) {
	var d Deck
	if err := strict(raw, &d); err != nil {
		return Deck{}, fmt.Errorf("the presentation does not fit the schema: %w", err)
	}
	return d, nil
}

// strict decodes one JSON value into v, refusing unknown fields and
// anything after the value.
func strict(raw []byte, v any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil {
		return err
	}
	if decoder.More() {
		return fmt.Errorf("there is more after the object")
	}
	return nil
}
