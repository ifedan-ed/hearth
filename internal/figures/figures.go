// Package figures is Hearth's use of figures-go (an Apache-2.0 Go
// library, imported; docs/decisions.md, "Copilot figures: figures-go"):
// the figure types Hearth offers, each type's rules and worked example as
// a model reads them, and a figure drawn in a host's colours. The
// Copilot's draw_figure (internal/copilot/tools/pictures) and the
// presentations' figure slides (internal/slides/compose) share it, so the
// two never offer different types or word the rules apart.
//
// figures-go's HTML and Mermaid kinds are left out everywhere (they need
// a browser to draw); there is no Graphviz anywhere.
package figures

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	figures "github.com/ifedan-ed/figures-go"
)

// LeftOut are figures-go's kinds Hearth never offers.
var LeftOut = []string{"html", "mermaid"}

// Types are the figure types offered, sorted.
var Types = func() []string {
	var out []string
	for _, t := range figures.Types() {
		if !slices.Contains(LeftOut, t) {
			out = append(out, t)
		}
	}
	return out
}()

// guides are figures-go's rules for every figure, and each type's fields
// and worked example, by type, cut once from its description (about
// 37 000 characters in all, read only when needed).
var guides = sync.OnceValues(func() (string, map[string]string) {
	d := figures.Description()
	byType := map[string]string{}
	parts := strings.Split(d, "\n\n### ")
	for _, part := range parts[1:] {
		name, body, _ := strings.Cut(part, "\n")
		// A family's heading ("## Diagrams ...") may follow the block.
		body, _, _ = strings.Cut(body, "\n\n## ")
		if slices.Contains(Types, name) {
			// The kinds left out are not offered as alternatives either
			// (figures-go v0.7.0 sends state diagrams to mermaid; sequence
			// diagrams are its own kind now).
			byType[name] = strings.Replace(body, ", for a state diagram mermaid", "", 1)
		}
	}
	// The rules every figure keeps, between the introduction and the
	// list of types.
	rules := parts[0]
	if at := strings.Index(rules, "Rules for every figure:"); at >= 0 {
		rules = rules[at:]
	}
	if end := strings.Index(rules, "\n\nWhich type to use:"); end >= 0 {
		rules = rules[:end]
	}
	return rules, byType
})

// Fields is one type's fields and worked example ("" for a type not
// offered).
func Fields(kind string) string {
	_, byType := guides()
	return byType[kind]
}

// Rules are the rules every figure keeps.
func Rules() string {
	rules, _ := guides()
	return rules
}

// Guide is one type's fields, example and the common rules, as the
// model reads them before drawing it ("" for a type not offered).
func Guide(kind string) string {
	body := Fields(kind)
	if body == "" {
		return ""
	}
	return "draw_figure type " + kind + ":\n" + body + "\n\n" + Rules()
}

// Palette is a host's colours for a figure (figures-go's: each "#rrggbb",
// Background and Text required, the rest worked out when empty, every
// colour held to contrast on the background).
type Palette = figures.Palette

// Drawn is a figure drawn in a host's colours, without its title (the
// host names it in its own heading).
type Drawn struct {
	// SVG is a complete SVG document, not yet through svgsafe.
	SVG string
	// Width and Height are its size in its own units (the viewBox).
	Width, Height float64
	Alt           string
}

// Draw checks a figure's arguments (draw_figure's: type, title, alt,
// spec) and draws it in palette, untitled. A type not offered, or the
// model's mistakes, are refused (*figures.Refusal, or an error) with the
// type's guide, so the model can correct the figure in one more call.
func Draw(raw []byte, palette Palette) (Drawn, error) {
	var head struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(raw, &head)
	if !slices.Contains(Types, head.Type) {
		return Drawn{}, fmt.Errorf("figure type %q is not drawn here; it must be one of %s", head.Type, strings.Join(Types, ", "))
	}
	f, err := figures.Render(raw)
	if err != nil {
		return Drawn{}, refused(head.Type, err)
	}
	if f.Form != "svg" {
		return Drawn{}, fmt.Errorf("figure type %q is not drawn here", head.Type)
	}
	svg, err := figures.DrawSVG(raw, figures.Look{Palette: &palette, Untitled: true})
	if err != nil {
		return Drawn{}, refused(head.Type, err)
	}
	w, h := viewBox(svg, f.Width, f.Height)
	return Drawn{SVG: svg, Width: w, Height: h, Alt: f.Alt}, nil
}

// refused is a figure's refusal with its type's fields and example, the
// model's to correct; a palette's fault stays Hearth's own error.
func refused(kind string, err error) error {
	var r *figures.Refusal
	if !errors.As(err, &r) {
		return err
	}
	msg := r.Error()
	if g := Fields(kind); g != "" {
		msg += "\nExpected for " + kind + ":\n" + g
	}
	return &Refusal{Message: msg}
}

// Refusal is a figure the model must correct, in words it can act on.
type Refusal struct{ Message string }

func (r *Refusal) Error() string { return r.Message }

// viewBox is an SVG document's size from its root's viewBox (the size
// without the title differs from Render's), or the given size.
func viewBox(svg string, w, h float64) (float64, float64) {
	end := strings.IndexByte(svg, '>')
	at := strings.Index(svg, `viewBox="`)
	if at < 0 || end < 0 || at > end {
		return w, h
	}
	fields := strings.Fields(svg[at+len(`viewBox="`) : at+len(`viewBox="`)+strings.IndexByte(svg[at+len(`viewBox="`):], '"')])
	if len(fields) != 4 {
		return w, h
	}
	vw, err1 := strconv.ParseFloat(fields[2], 64)
	vh, err2 := strconv.ParseFloat(fields[3], 64)
	if err1 != nil || err2 != nil || vw <= 0 || vh <= 0 {
		return w, h
	}
	return vw, vh
}
