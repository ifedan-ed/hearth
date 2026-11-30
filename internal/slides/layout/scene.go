package layout

import "hearth/internal/slides/fonts"

// A slide is laid out once, as a scene: every shape, line, picture and
// block of text at its place in points, with the text already wrapped and
// sized. The .pptx (package pptx) and the still picture (package draw) are
// two drawings of the same scene, so the picture in the chat shows the
// file's own slide, not a look-alike.

// The slide, in points: 13.333 by 7.5 inches, PowerPoint's widescreen.
const (
	SlideW = 960.0
	SlideH = 540.0
)

// Box is a shape: a filled or outlined rectangle, rounded rectangle or
// ellipse.
type Box struct {
	Name       string
	X, Y, W, H float64
	// Preset is "rect", "roundRect" or "ellipse".
	Preset string
	Fill   string
	Line   string
	LineW  float64
	// Radius is a rounded rectangle's corner, in points.
	Radius float64
}

// Stroke is a straight line, with an arrowhead at its end when Arrow.
type Stroke struct {
	Name           string
	X1, Y1, X2, Y2 float64
	Color          string
	Width          float64
	Arrow          bool
}

// Text is a block of text in a box, fitted.
type Text struct {
	Name       string
	X, Y, W, H float64
	Paras      []Para
	Family     fonts.Family
	Fit        Fitted
	Color      string
	// Align is "l", "ctr" or "r"; Anchor "t", "ctr" or "b".
	Align, Anchor string
	// Spacing is the line spacing the block was fitted at (1 is single).
	Spacing float64
}

// Image is a picture placed on a slide: Ref names it (the caller gives
// its bytes when the slide is drawn or written), the box is the picture's
// own shape, never stretched, and Alt is its description.
type Image struct {
	Name       string
	X, Y, W, H float64
	Ref        string
	Alt        string
}

// Scene is one slide laid out.
type Scene struct {
	Name       string
	Background string
	// Elements are *Box, *Stroke, *Text and *Image, in the order they are
	// drawn.
	Elements []any
	Notes    string
}

func (s *Scene) add(elements ...any) { s.Elements = append(s.Elements, elements...) }

// Media is a placed picture's bytes, for drawing or writing its slide.
type Media struct {
	// Mime is "image/png" or "image/jpeg"; Data the picture in it.
	Mime string
	Data []byte
	// SVG is a figure's own drawing, written into the .pptx beside its
	// PNG copy (Data), as PowerPoint expects; nil for a photograph.
	SVG []byte
}

// MediaFunc gives a picture's bytes by its Ref; false when there is none
// (the picture is drawn as a placeholder, never left out silently).
type MediaFunc func(ref string) (Media, bool)
