package pictures

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path"
	"slices"
	"strings"
	"time"

	figures "github.com/ifedan-ed/figures-go"

	"hearth/internal/copilot/tool"
	filestool "hearth/internal/copilot/tools/files"
	hfigures "hearth/internal/figures"
	"hearth/internal/imageops"
	"hearth/internal/svgsafe"
)

// Figures: draw_figure through figures-go (an Apache-2.0 Go library,
// imported; docs/decisions.md, "Copilot figures: figures-go"). The model
// never draws a chart itself: it names a figure type and gives its
// content, figures-go checks every field (refusing in words the model can
// correct from) and its own code lays the figure out and draws it, as an
// SVG for light pages and one for dark. Hearth then passes both through
// svgsafe, keeps them with the chat and shows them as pictures; a figure
// reaches Files only by save_figure, after the person's yes.
//
// figures-go's HTML and Mermaid kinds are left out (the plan: no Mermaid,
// no HTML figures; they need a browser to draw): not in the types offered,
// not in any guide, refused if asked for. There is no Graphviz anywhere.

// FigurePNGWidth is the width of a figure saved as PNG: two and a half
// times the figure's own 800 units, sharp on a phone's screen and in a
// document.
const FigurePNGWidth = 2000

// leftOut and figureTypes are Hearth's figures' (internal/figures).
var (
	leftOut     = hfigures.LeftOut
	figureTypes = hfigures.Types
)

// The declaration the model reads stays short (Maintainer's speed rule: a
// loaded group rides on every later turn of the chat): what draw_figure
// does, the types, the shape of the arguments and one compact example.
// figures-go's rules and worked example for each type are read only when
// needed: figure_guide returns one type's, and a refused figure carries
// its type's.

// figureDescription is draw_figure's description.
const figureDescription = "Draw a figure beside your answer; Hearth lays it out from your content, for light and dark pages. " +
	"Arguments: type, title (a few words), alt (what it shows and its main point), caption (optional), spec (the type's fields). " +
	"Call figure_guide with the type first for its fields and an example. Numbers go in chart types, never in svg; " +
	"svg (your own drawing) only when no type fits. Use only values you are sure of. " +
	`Example: {"type":"bar_chart","title":"Visits","alt":"Visits rose each month.","spec":{"categories":["Jan","Feb"],"series":[{"label":"Visits","values":[3,5]}]}}`

// figureParams are draw_figure's parameters: the types figures-go draws
// here, and the arguments' shape.
var figureParams = func() string {
	enum, _ := json.Marshal(figureTypes)
	return `{"type":"object","properties":{"type":{"type":"string","enum":` + string(enum) + `},"title":{"type":"string"},"alt":{"type":"string"},` +
		`"caption":{"type":"string"},"spec":{"type":"object"}},"required":["type","title","alt","spec"]}`
}()

// guide is one type's rules as the model reads them ("" for no such type).
func guide(kind string) string { return hfigures.Guide(kind) }

// Figures is the figures module.
func Figures(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "figures", Tools: []*tool.Tool{m.draw(), m.saveFigure(), m.figureGuide(), m.chartData()},
		OnDemand: &tool.OnDemand{Summary: "draw charts, plots and diagrams; save them",
			Hints: []string{"chart", "charts", "graph", "plot", "diagram", "flowchart", "timeline", "figure", "draw", "visualise", "visualize", "csv"}}}
}

func (m module) figureGuide() *tool.Tool {
	enum, _ := json.Marshal(figureTypes)
	return &tool.Tool{
		Name:        "figure_guide",
		Areas:       tool.Areas{tool.AreaFiles: tool.Never},
		Title:       "Figure types",
		Description: "The fields, rules and a worked example of one draw_figure type. Read it before drawing a type the first time.",
		Params:      `{"type":"object","properties":{"type":{"type":"string","enum":` + string(enum) + `}},"required":["type"]}`,
		Access:      tool.Access{Area: "figures", Check: "none of the person's data: the figure library's own rules"},
		Parallel:    true, Timeout: 5 * time.Second, MaxResult: 12000,
		Label: func(a tool.Args) string {
			return "Reading how to draw a " + strings.ReplaceAll(a.Str("type"), "_", " ")
		},
		// The model reading the figure library's rules, nothing the
		// person asked about: out of the activity's line.
		Quiet: true,
		Run: func(_ context.Context, c *tool.Call) (tool.Result, error) {
			g := guide(c.Args.Str("type"))
			if g == "" {
				return tool.Result{}, tool.Refuse("type must be one of " + strings.Join(figureTypes, ", "))
			}
			return tool.Result{Text: g, Note: c.Args.Str("type")}, nil
		},
	}
}

func (m module) draw() *tool.Tool {
	return &tool.Tool{
		Name:        figures.ToolName,
		Areas:       tool.Areas{tool.AreaFiles: tool.Part},
		Title:       "Draw a figure",
		Description: figureDescription,
		Params:      figureParams,
		Access:      tool.Access{Area: "figures", Check: "none of the person's data: drawn in Hearth from the arguments, kept with the person's chat"},
		Parallel:    true,
		Timeout:     30 * time.Second, MaxResult: 16000,
		Label: func(a tool.Args) string { return "Drawing " + tool.OneLine(a.Str("title"), 60) },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			if c.Pictures == nil {
				return tool.Result{}, tool.Refuse("this chat keeps no pictures")
			}
			if slices.Contains(leftOut, c.Args.Str("type")) {
				return tool.Result{}, tool.Refuse("type " + c.Args.Str("type") + " is not drawn here; use one of " + strings.Join(figureTypes, ", "))
			}
			raw, err := json.Marshal(c.Args)
			if err != nil {
				return tool.Result{}, err
			}
			p, f, err := m.render(ctx, c, raw, c.Args.Str("type"))
			if err != nil {
				return tool.Result{}, err
			}
			v, saved, err := m.deliverFigure(ctx, c, p, f)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{
				Text: fmt.Sprintf("Drew picture %d, %q, shown to the person beside your answer (do not repeat it as text or markup). %s", p.ID, f.Title, saved),
				Note: "drawn", View: v}, nil
		},
	}
}

// deliverFigure writes a figure, as drawn for light pages, as a new SVG
// in the person's Copilot folder (Maintainer, 2026-12-02: a chart is a
// deliverable that lands in Files; files.Deliver writes only new files,
// so nothing asks first). Its view carries the file; the text tells the
// model where, and that save_figure makes a PNG or a copy elsewhere.
func (m module) deliverFigure(ctx context.Context, c *tool.Call, p tool.Picture, f *figures.Figure) (View, string, error) {
	v := pictureView(p, f.Alt)
	more := fmt.Sprintf("For a PNG, a dark version or another folder, call save_figure with picture %d.", p.ID)
	n, err := filestool.Deliver(ctx, m.Files, c, "", TitleName(f.Title, "Figure")+".svg", p.Data)
	if errors.Is(err, filestool.ErrNotDelivered) {
		return v, "It stays in this chat. " + more, nil
	}
	if text, ok := filestool.NotSaved(err); ok {
		return v, text + " " + more, nil
	}
	if err != nil {
		return v, "", err
	}
	v.File, v.Path = n.ID, n.Path
	return v, n.Where + " " + more, nil
}

// render draws a figure from draw_figure's arguments (raw, of type kind)
// through figures-go, cleans both versions with svgsafe and keeps them
// with the chat. A refusal carries the type's rules, so the model can
// correct the call without another round.
func (m module) render(ctx context.Context, c *tool.Call, raw []byte, kind string) (tool.Picture, *figures.Figure, error) {
	f, err := figures.Render(raw)
	if err != nil {
		if r, ok := err.(*figures.Refusal); ok {
			msg := r.Error()
			if g := guide(kind); g != "" {
				msg += "\n\nExpected:\n" + g
			}
			return tool.Picture{}, nil, tool.Refuse(msg)
		}
		return tool.Picture{}, nil, err
	}
	if f.Form != "svg" {
		return tool.Picture{}, nil, tool.Refuse("this figure is not drawn here")
	}
	light, _, err := svgsafe.Clean([]byte(f.SVG))
	if err != nil {
		return tool.Picture{}, nil, err
	}
	dark, _, err := svgsafe.Clean([]byte(f.SVGDark))
	if err != nil {
		return tool.Picture{}, nil, err
	}
	p, err := c.Pictures.Keep(ctx, tool.Picture{Kind: tool.PictureFigure, Mime: "image/svg+xml", Width: int(math.Round(f.Width)),
		Height: int(math.Round(f.Height)), Data: light, Dark: dark, Title: f.Title})
	p.Data = light
	return p, f, err
}

func (m module) saveFigure() *tool.Tool {
	return &tool.Tool{
		Name:  "save_figure",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Save a figure",
		Kind:  tool.Action,
		Description: "Save a figure drawn in this chat (draw_figure's picture number) into the person's files: as SVG (the default) or PNG, " +
			"for light pages (the default) or dark.",
		Params: `{"type":"object","properties":{"picture":{"type":"integer"},"folder":{"type":"string","description":"Only one the person named; else their Copilot folder"},"name":{"type":"string"},` +
			`"format":{"type":"string","enum":["svg","png"]},"theme":{"type":"string","enum":["light","dark"]}},"required":["picture"]}`,
		Access: tool.Access{Area: "files", Check: "files.Service as the person: create in the folder; never over another file; the figure is this chat's own"},
		Cites:  []string{"file"}, Needs: m.filesOn,
		Timeout: time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Saving figure " + a.Str("picture") },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			p, to, png, dark, err := m.savedFigure(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			format := "SVG"
			if png {
				format = fmt.Sprintf("PNG, %d pixels wide", FigurePNGWidth)
			}
			theme := "for light pages"
			if dark {
				theme = "for dark pages"
			}
			return tool.Proposal{Summary: "Save figure " + path.Base(to), Fields: filestool.WithNewFolder(c, []tool.ActionField{
				{Label: "Figure", Value: fmt.Sprintf("%d: %s", p.ID, p.Title)}, {Label: "Saved as", Value: "a new file: " + to},
				{Label: "Format", Value: format + ", " + theme}})}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			p, to, png, dark, err := m.savedFigure(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			data := p.Data
			if dark && len(p.Dark) > 0 {
				data = p.Dark
			}
			if png {
				if data, err = m.raster(ctx, data, FigurePNGWidth); err != nil {
					return tool.Result{}, err
				}
			}
			return m.writeNew(ctx, c, to, data)
		},
	}
}

// savedFigure checks a save_figure call as the person: the chat's figure,
// the folder they may add to, the name it gets and how it is drawn.
func (m module) savedFigure(ctx context.Context, c *tool.Call) (p tool.Picture, to string, png, dark bool, err error) {
	if c.Pictures == nil {
		return p, "", false, false, tool.Refuse("this chat keeps no pictures")
	}
	if p, err = c.Pictures.Get(ctx, c.Args.Num("picture")); err != nil {
		return p, "", false, false, err
	}
	if p.Kind != tool.PictureFigure {
		return p, "", false, false, tool.Refuse(fmt.Sprintf("picture %d is not a figure; save it with save_image", p.ID))
	}
	png, dark = c.Args.Str("format") == "png", c.Args.Str("theme") == "dark"
	if png && !m.Engine.Enabled() {
		return p, "", false, false, tool.Refuse("PNG copies need the picture engine, which this server does not have; save it as SVG")
	}
	dir, err := m.placed(ctx, c, c.Args.Str("folder"))
	if err != nil {
		return p, "", false, false, err
	}
	c.Args["folder"] = dir.Path
	name := c.Args.Str("name")
	if name == "" {
		name = TitleName(p.Title, "Figure")
	}
	ext := ".svg"
	if png {
		ext = imageops.Extension(imageops.PNG)
	}
	free, err := m.freeName(ctx, c, dir, strings.TrimSuffix(name, path.Ext(name)), ext)
	if err != nil {
		return p, "", false, false, err
	}
	return p, path.Join(dir.Path, free), png, dark, nil
}
