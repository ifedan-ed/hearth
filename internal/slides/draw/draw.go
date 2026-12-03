// Package draw draws a laid-out slide as one still SVG: the picture the
// chat shows while a presentation is made, the slide viewer's and the
// Files preview's.
//
// Text is drawn as the outlines of the very glyphs it was measured in
// (package fonts), each glyph defined once per slide and placed where
// layout put it. So the picture needs no font on the viewer's device and
// no font in the picture engine, shows the file's own line breaks, and
// is safe to show as an image: it holds only paths, shapes and, for a
// character the slide's fonts lack (Arabic, Chinese), plain text in the
// viewer's own sans-serif, which shapes it.
//
// Origin: another app's deckrender (tosvg.go), commit b099d1e50, same owner;
// Hearth's own from then on. Changed: no animation (a still, not a
// video's frames), and text as glyph outlines instead of font names a
// rasteriser had to find.
package draw

import (
	"encoding/base64"
	"fmt"
	"math"
	"strconv"
	"strings"

	"hearth/internal/slides/fonts"
	"hearth/internal/slides/layout"
)

// Width and Height are the picture's size in pixels: 1920 by 1080, the
// slide's 16:9 at full HD.
const (
	Width  = 1920
	Height = 1080
)

// Still is scene as an SVG document. media gives the bytes of the
// pictures placed on it (nil: none), embedded as data so the picture
// stays one self-contained file a browser shows as an image; the caller
// gives a screen-sized copy, not the .pptx's full one.
func Still(scene layout.Scene, media layout.MediaFunc) []byte {
	d := drawing{glyphs: map[glyphKey]string{}}
	var body strings.Builder
	body.Grow(16 << 10)
	fmt.Fprintf(&body, `<rect width="%g" height="%g" fill="#%s"/>`, layout.SlideW, layout.SlideH, scene.Background)
	for _, e := range scene.Elements {
		switch v := e.(type) {
		case *layout.Box:
			box(&body, v)
		case *layout.Stroke:
			stroke(&body, v)
		case *layout.Text:
			d.text(&body, v)
		case *layout.Image:
			picture(&body, v, media)
		}
	}
	var b strings.Builder
	b.Grow(body.Len() + d.defs.Len() + 256)
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %g %g">`, Width, Height, layout.SlideW, layout.SlideH)
	if d.defs.Len() > 0 {
		b.WriteString("<defs>" + d.defs.String() + "</defs>")
	}
	b.WriteString(body.String())
	b.WriteString(`</svg>`)
	return []byte(b.String())
}

// glyphKey is one glyph of one face.
type glyphKey struct {
	file string
	r    rune
}

// drawing is one slide's glyphs being defined as they are first used.
type drawing struct {
	glyphs map[glyphKey]string
	defs   strings.Builder
}

// glyph is the id of r's outline in face, defined on first use; "" for a
// glyph with no ink (a space).
func (d *drawing) glyph(face fonts.Face, r rune) string {
	key := glyphKey{face.File, r}
	if id, ok := d.glyphs[key]; ok {
		return id
	}
	path, _ := fonts.Outline(face, r)
	id := ""
	if path != "" {
		id = "g" + strconv.Itoa(len(d.glyphs))
		fmt.Fprintf(&d.defs, `<path id="%s" d="%s"/>`, id, path)
	}
	d.glyphs[key] = id
	return id
}

// covered reports whether face has every character of text.
func covered(face fonts.Face, text string) bool {
	for _, r := range text {
		if _, ok := fonts.Outline(face, r); !ok && r != ' ' {
			return false
		}
	}
	return true
}

// text draws a fitted block's lines where the file's text box puts them:
// the block anchored in its box, each line aligned, each piece at its
// measured offset, each glyph at the advance it was measured with.
func (d *drawing) text(b *strings.Builder, v *layout.Text) {
	f := v.Fit
	top := v.Y
	switch v.Anchor {
	case "ctr":
		top = v.Y + (v.H-f.Height)/2
	case "b":
		top = v.Y + v.H - f.Height
	}
	fmt.Fprintf(b, `<g fill="#%s">`, v.Color)
	y := top + f.Ascent
	scale := strconv.FormatFloat(f.Size/1000, 'f', -1, 64)
	for i, l := range f.Lines {
		if i > 0 {
			y += f.LineHeight
			if l.First {
				y += v.Paras[l.Para].Gap * f.LineHeight
			}
		}
		x := v.X
		switch v.Align {
		case "ctr":
			x = v.X + (v.W-l.Width)/2
		case "r":
			x = v.X + v.W - l.Width
		}
		for _, pc := range l.Pieces {
			at := x + pc.X
			if !covered(pc.Face, pc.Text) {
				// The viewer's own font draws (and shapes) what the
				// slide's fonts do not have.
				fmt.Fprintf(b, `<text x="%s" y="%s" font-family="sans-serif" font-size="%s" font-weight="%s" font-style="%s">%s</text>`,
					num(at), num(y), num(f.Size), weight(pc.Face), style(pc.Face), escape(pc.Text))
				continue
			}
			for _, r := range pc.Text {
				if id := d.glyph(pc.Face, r); id != "" {
					fmt.Fprintf(b, `<use href="#%s" transform="translate(%s %s) scale(%s)"/>`, id, num(at), num(y), scale)
				}
				at += fonts.Advance(pc.Face, r) * f.Size
			}
		}
	}
	b.WriteString(`</g>`)
}

// picture draws a placed picture as an embedded image, or, when its bytes
// are not to be had, a quiet grey box where it goes.
func picture(b *strings.Builder, v *layout.Image, media layout.MediaFunc) {
	var m layout.Media
	ok := false
	if media != nil {
		m, ok = media(v.Ref)
	}
	if !ok || (m.Mime != "image/png" && m.Mime != "image/jpeg") {
		fmt.Fprintf(b, `<rect x="%s" y="%s" width="%s" height="%s" fill="#E2E8F0"/>`, num(v.X), num(v.Y), num(v.W), num(v.H))
		return
	}
	fmt.Fprintf(b, `<image x="%s" y="%s" width="%s" height="%s" preserveAspectRatio="xMidYMid meet" href="data:%s;base64,%s"/>`,
		num(v.X), num(v.Y), num(v.W), num(v.H), m.Mime, base64.StdEncoding.EncodeToString(m.Data))
}

// box draws a shape.
func box(b *strings.Builder, v *layout.Box) {
	style := fill(v.Fill)
	if v.Line != "" {
		style += fmt.Sprintf(` stroke="#%s" stroke-width="%s"`, v.Line, num(v.LineW))
	}
	switch v.Preset {
	case "ellipse":
		fmt.Fprintf(b, `<ellipse cx="%s" cy="%s" rx="%s" ry="%s"%s/>`, num(v.X+v.W/2), num(v.Y+v.H/2), num(v.W/2), num(v.H/2), style)
	case "roundRect":
		r := math.Min(v.Radius, math.Min(v.W, v.H)/2)
		fmt.Fprintf(b, `<rect x="%s" y="%s" width="%s" height="%s" rx="%s"%s/>`, num(v.X), num(v.Y), num(v.W), num(v.H), num(r), style)
	default:
		fmt.Fprintf(b, `<rect x="%s" y="%s" width="%s" height="%s"%s/>`, num(v.X), num(v.Y), num(v.W), num(v.H), style)
	}
}

func fill(hex string) string {
	if hex == "" {
		return ` fill="none"`
	}
	return ` fill="#` + hex + `"`
}

// stroke draws a line and its arrowhead, the size PowerPoint's medium
// arrowhead is for this width, its tip on the end.
func stroke(b *strings.Builder, v *layout.Stroke) {
	dx, dy := v.X2-v.X1, v.Y2-v.Y1
	length := math.Hypot(dx, dy)
	if length == 0 {
		return
	}
	ux, uy := dx/length, dy/length
	head := 0.0
	if v.Arrow {
		head = 3 * v.Width
	}
	drawn := length - head
	fmt.Fprintf(b, `<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="#%s" stroke-width="%s" stroke-linecap="round"/>`,
		num(v.X1), num(v.Y1), num(v.X1+ux*drawn), num(v.Y1+uy*drawn), v.Color, num(v.Width))
	if v.Arrow {
		base := [2]float64{v.X2 - ux*head*1.2, v.Y2 - uy*head*1.2}
		half := 1.5 * v.Width
		fmt.Fprintf(b, `<polygon points="%s,%s %s,%s %s,%s" fill="#%s"/>`,
			num(v.X2), num(v.Y2), num(base[0]-uy*half), num(base[1]+ux*half), num(base[0]+uy*half), num(base[1]-ux*half), v.Color)
	}
}

// num writes a coordinate with at most two decimals: a hundredth of a
// point is far below a pixel at 1920 wide.
func num(v float64) string { return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64) }

func weight(f fonts.Face) string {
	if f.Bold {
		return "bold"
	}
	return "normal"
}

func style(f fonts.Face) string {
	if f.Italic {
		return "italic"
	}
	return "normal"
}

var escaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// escape is text safe inside an element, without what XML cannot hold
// (package spec refuses control characters; this keeps a missed one from
// breaking the picture).
func escape(s string) string {
	return escaper.Replace(strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\t' {
			return -1
		}
		return r
	}, s))
}

// Glyphs draws lines of text as glyph outlines for a drawing other than a
// slide (an infographic, internal/slides/poster), on the same rule as a
// slide's: each glyph defined once, placed at the advance it was measured
// with, and a character the faces lack left to the viewer's sans-serif.
// Its outlines go in the document's <defs> (Defs).
type Glyphs struct{ d drawing }

// NewGlyphs starts a drawing's glyphs.
func NewGlyphs() *Glyphs { return &Glyphs{d: drawing{glyphs: map[glyphKey]string{}}} }

// Line writes text in face at size, its baseline at y, starting at x, in
// fill (six hex digits).
func (g *Glyphs) Line(b *strings.Builder, face fonts.Face, text string, x, y, size float64, fill string) {
	if !covered(face, text) {
		fmt.Fprintf(b, `<text x="%s" y="%s" fill="#%s" font-family="sans-serif" font-size="%s" font-weight="%s" font-style="%s">%s</text>`,
			num(x), num(y), fill, num(size), weight(face), style(face), escape(text))
		return
	}
	scale := strconv.FormatFloat(size/1000, 'f', -1, 64)
	fmt.Fprintf(b, `<g fill="#%s">`, fill)
	for _, r := range text {
		if id := g.d.glyph(face, r); id != "" {
			fmt.Fprintf(b, `<use href="#%s" transform="translate(%s %s) scale(%s)"/>`, id, num(x), num(y), scale)
		}
		x += fonts.Advance(face, r) * size
	}
	b.WriteString(`</g>`)
}

// Defs are the outlines used so far, for the document's <defs>.
func (g *Glyphs) Defs() string { return g.d.defs.String() }
