package pictures

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	filestool "hearth/internal/copilot/tools/files"
	filesvc "hearth/internal/files"
	"hearth/internal/imageops"
	picsvc "hearth/internal/pictures"
	"hearth/internal/svgsafe"
)

// The two actions on the person's own pictures: edit_picture applies a
// list of the picture engine's operations (an imageops.Recipe, the same
// the Files editor sends), and write_svg writes an SVG the model wrote,
// sanitised. Each is a proposal showing exactly what will be done and
// where it is saved; nothing is written before the person's yes, and a
// new version is written only over the version they saw (If-Match).

// editOps are the operations the Copilot may ask for (the plan's list:
// crop, resize, rotate, flip, adjust, redact; converting is the output's
// format). Overlays and watermarks are the Files editor's.
var editOps = []string{imageops.OpCrop, imageops.OpResize, imageops.OpRotate, imageops.OpFlip, imageops.OpAdjust, imageops.OpRedact}

const editParams = `{"type":"object","properties":{"path":{"type":"string"},
"ops":{"type":"array","maxItems":20,"items":{"type":"object","properties":{
"op":{"type":"string","enum":["crop","resize","rotate","flip","adjust","redact"]},
"x":{"type":"number"},"y":{"type":"number"},"w":{"type":"number"},"h":{"type":"number"},
"width":{"type":"integer"},"height":{"type":"integer"},"fit":{"type":"string","enum":["inside","exact","cover"]},
"longSide":{"type":"integer"},"percent":{"type":"number"},"position":{"type":"string","enum":["tl","tc","tr","cl","c","cr","bl","bc","br"]},"noEnlarge":{"type":"boolean"},"sharpen":{"type":"boolean"},
"turns":{"type":"integer","minimum":1,"maximum":3},"axis":{"type":"string","enum":["h","v"]},
"adjust":{"type":"object","properties":{"exposure":{"type":"number"},"contrast":{"type":"number"},"highlights":{"type":"number"},"shadows":{"type":"number"},"saturation":{"type":"number"},"warmth":{"type":"number"},"sharpness":{"type":"number"}}},
"rects":{"type":"array","items":{"type":"object","properties":{"x":{"type":"number"},"y":{"type":"number"},"w":{"type":"number"},"h":{"type":"number"}}}},
"color":{"type":"string"}},"required":["op"]}},
"format":{"type":"string","enum":["jpeg","png","webp","avif"]},"quality":{"type":"integer"},
"save":{"type":"string","enum":["copy","version"]},"name":{"type":"string"}},"required":["path","ops"]}`

// edit is what an edit_picture call will do.
type edit struct {
	n       filesvc.Node
	rec     imageops.Recipe
	version bool
	// to is where it is saved (the file itself, or the copy's path).
	to string
}

func (m module) edit() *tool.Tool {
	return &tool.Tool{
		Name:  "edit_picture",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Edit a picture",
		Kind:  tool.Action,
		Description: "Edit a picture in the person's files with ops in order: crop (x, y, w, h) and redact (rects, filled, color #rrggbb, black by default; " +
			"the picture's details go too) in fractions 0 to 1 of the picture; resize (width and/or height in pixels, fit inside by default); " +
			"rotate (quarter turns clockwise); flip (axis h or v); adjust (each -100 to 100, sharpness 0 to 100). format converts it. " +
			"save: copy (the default, beside it, named name) or version (a new version, same format).",
		Params: editParams,
		Access: tool.Access{Area: "files", Check: "internal/pictures through files.Service as the person: update on the file for a new version (If-Match on the version proposed), create in its folder for a copy; end-to-end folders refused"},
		Cites:  []string{"file"}, Needs: m.picturesOn,
		// Rendering a large photo takes a few seconds; the engine's own
		// limit is shorter.
		Timeout: 2 * time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Editing " + path.Base(clean(a.Str("path"))) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			e, err := m.edited(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			saved := "a copy: " + e.to
			if e.version {
				saved = "a new version of " + e.n.Path + " (the picture as it is now stays a version)"
			}
			fields := []tool.ActionField{{Label: "Picture", Value: e.n.Path}, {Label: "Changes", Value: describe(e.rec)},
				{Label: "Format", Value: formatName(e.rec.Output.Format)}, {Label: "Saved as", Value: saved}}
			if e.rec.Redacts() {
				fields = append(fields, tool.ActionField{Label: "Details", Value: "removed (camera, date and place), as every redaction does"})
			}
			return tool.Proposal{Summary: "Edit " + e.n.Name, Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			e, err := m.edited(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			out, err := m.Pictures.Edit(ctx, c.Person.Files, e.n.ID, e.n.ETag, e.rec, picsvc.Save{Copy: !e.version, Name: path.Base(e.to)})
			if errors.Is(err, filesvc.ErrPrecondition) {
				return tool.Result{}, tool.Refuse(e.n.Name + " changed while waiting; propose the edit anew")
			}
			if err != nil {
				return tool.Result{}, err
			}
			line, err := cite(ctx, c, out)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: "Done: saved " + line, Note: "saved " + out.Name, Link: filestool.Link(out.Path)}, nil
		},
	}
}

// edited checks an edit_picture call as the person: the picture, the
// operations (the engine's own checks), the format and where it goes.
// The first proposal records the version it was made from ("etag"), so
// the confirmed edit is refused when the picture changed meanwhile.
func (m module) edited(ctx context.Context, c *tool.Call) (edit, error) {
	n, err := m.picture(ctx, c.Person.Files, c.Args.Str("path"))
	if err != nil {
		return edit{}, err
	}
	if seen := c.Args.Str("etag"); seen != "" && seen != n.ETag {
		return edit{}, tool.Refuse(n.Name + " changed after this edit was proposed; propose it anew")
	}
	raw, _ := json.Marshal(c.Args["ops"])
	var ops []imageops.Op
	if err := json.Unmarshal(raw, &ops); err != nil || len(ops) == 0 {
		return edit{}, tool.Refuse("ops must be a list of operations (crop, resize, rotate, flip, adjust, redact)")
	}
	for i := range ops {
		if !slices.Contains(editOps, ops[i].Op) {
			return edit{}, tool.Refuse(fmt.Sprintf("operation %d: %q is not one of crop, resize, rotate, flip, adjust, redact", i+1, ops[i].Op))
		}
		if ops[i].Op == imageops.OpResize && ops[i].Fit == "" && (ops[i].Width > 0 || ops[i].Height > 0) {
			ops[i].Fit = imageops.FitInside
		}
	}
	own := imageops.FormatOf(n.Mime)
	format := c.Args.Str("format")
	version := c.Args.Str("save") == "version"
	switch {
	case format == "" && own != "":
		format = own
	case format == "" && n.Mime == "image/svg+xml":
		format = imageops.PNG
	case format == "":
		format = imageops.JPEG
	}
	rec := imageops.Recipe{Ops: ops, Output: imageops.Output{Format: format, Quality: int(c.Args.Num("quality")), Metadata: imageops.KeepAll}}
	if err := rec.Validate(); err != nil {
		return edit{}, tool.Refuse(err.Error())
	}
	e := edit{n: n, rec: rec, version: version, to: n.Path}
	if version {
		if !n.Perm.Has(filesvc.PermUpdate) {
			return edit{}, tool.Refuse("you may not change " + n.Name + "; save a copy instead")
		}
		if own == "" {
			return edit{}, tool.Refuse(n.Name + " cannot be saved in its own format; save a copy as JPEG, PNG, WebP or AVIF")
		}
		if format != own {
			return edit{}, tool.Refuse("a new version keeps the file's format (" + formatName(own) + "); save a copy to convert it")
		}
	} else {
		dir, err := m.folder(ctx, c.Person.Files, path.Dir(n.Path))
		if err != nil {
			return edit{}, err
		}
		name := c.Args.Str("name")
		if name == "" {
			name = strings.TrimSuffix(n.Name, path.Ext(n.Name)) + " (edited)"
		}
		free, err := m.freeName(ctx, c, dir, name, imageops.Extension(format))
		if err != nil {
			return edit{}, err
		}
		e.to = path.Join(dir.Path, free)
	}
	c.Args["path"], c.Args["etag"], c.Args["format"] = n.Path, n.ETag, format
	if !version {
		c.Args["save"] = "copy"
	}
	return e, nil
}

// formatName is a format as people write it.
func formatName(f string) string {
	switch f {
	case imageops.JPEG:
		return "JPEG"
	case imageops.WebP:
		return "WebP"
	}
	return strings.ToUpper(f)
}

// percent writes a fraction as a percentage.
func percent(f float64) string { return fmt.Sprintf("%.0f%%", f*100) }

// describe is a recipe's operations in words, one a line, for the card.
func describe(r imageops.Recipe) string {
	var lines []string
	for _, o := range r.Ops {
		switch o.Op {
		case imageops.OpCrop:
			lines = append(lines, fmt.Sprintf("Crop to %s wide and %s high, from %s across and %s down", percent(o.W), percent(o.H), percent(o.X), percent(o.Y)))
		case imageops.OpResize:
			switch {
			case o.LongSide > 0:
				lines = append(lines, fmt.Sprintf("Resize so the longer side is %d pixels", o.LongSide))
			case o.Percent > 0:
				lines = append(lines, fmt.Sprintf("Resize to %g%%", o.Percent))
			case o.Fit == imageops.FitCover:
				lines = append(lines, fmt.Sprintf("Resize to fill %d x %d pixels, cutting what sticks out", o.Width, o.Height))
			case o.Fit == imageops.FitExact:
				lines = append(lines, fmt.Sprintf("Resize to exactly %d x %d pixels", o.Width, o.Height))
			case o.Width > 0 && o.Height > 0:
				lines = append(lines, fmt.Sprintf("Resize to fit %d x %d pixels", o.Width, o.Height))
			case o.Width > 0:
				lines = append(lines, fmt.Sprintf("Resize to %d pixels wide", o.Width))
			default:
				lines = append(lines, fmt.Sprintf("Resize to %d pixels high", o.Height))
			}
		case imageops.OpRotate:
			lines = append(lines, fmt.Sprintf("Rotate %d° clockwise", 90*o.Turns))
		case imageops.OpFlip:
			if o.Axis == "h" {
				lines = append(lines, "Flip left to right")
			} else {
				lines = append(lines, "Flip top to bottom")
			}
		case imageops.OpAdjust:
			a := o.Adjust
			var parts []string
			for _, s := range []struct {
				name string
				v    float64
			}{{"exposure", a.Exposure}, {"contrast", a.Contrast}, {"highlights", a.Highlights}, {"shadows", a.Shadows},
				{"saturation", a.Saturation}, {"warmth", a.Warmth}, {"sharpness", a.Sharpness}} {
				if s.v != 0 {
					parts = append(parts, fmt.Sprintf("%s %+.0f", s.name, s.v))
				}
			}
			if len(parts) == 0 {
				parts = []string{"nothing"}
			}
			lines = append(lines, "Adjust "+strings.Join(parts, ", "))
		case imageops.OpRedact:
			colour := o.Color
			if colour == "" {
				colour = "black"
			}
			lines = append(lines, fmt.Sprintf("Redact %s, filled %s (burnt into the pixels)", tool.Count(len(o.Rects), "box"), colour))
		}
	}
	if len(lines) == 0 {
		return "None (converted only)"
	}
	return strings.Join(lines, "\n")
}

// maxSVG is the largest SVG write_svg writes (the card shows it whole).
const maxSVG = 512 << 10

// svgWrite is what a write_svg call will do: the sanitised drawing, and
// the file it becomes (a new file, or a new version of node).
type svgWrite struct {
	clean   []byte
	report  svgsafe.Report
	to      string
	version bool
	node    filesvc.Node
}

func (m module) writeSVG() *tool.Tool {
	return &tool.Tool{
		Name:  "write_svg",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Write an SVG",
		Kind:  tool.Action,
		Description: "Write an SVG drawing into the person's files: a new .svg file, or new content for an existing one (its old content stays a version; " +
			"new: true saves beside it instead). Static drawing only: scripts, links, outside references and embedded HTML are removed.",
		Params: `{"type":"object","properties":{"path":{"type":"string","description":"The .svg file"},"content":{"type":"string","description":"The whole SVG document"},` +
			`"new":{"type":"boolean","description":"Save beside an existing file instead of as its new version"}},"required":["path","content"]}`,
		Access: tool.Access{Area: "files", Check: "files.Service as the person: update on the file (If-Match on the version proposed) or create in its folder; the drawing sanitised by svgsafe; end-to-end folders refused"},
		Cites:  []string{"file"}, Needs: m.filesOn,
		// The drawing is shown as a picture on the card, never as text.
		PictureFields: []string{"Drawing"},
		Timeout:       time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Drawing " + path.Base(clean(a.Str("path"))) },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			w, err := m.svgWritten(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			saved := "a new file"
			if w.version {
				saved = "a new version of " + w.node.Name + " (its old content stays a version)"
			}
			fields := []tool.ActionField{{Label: "File", Value: w.to}, {Label: "Saved as", Value: saved}}
			if w.report.Changed() {
				fields = append(fields, tool.ActionField{Label: "Removed", Value: strings.Join(w.report.Removed, ", ")})
			}
			// The drawing last: the card draws it as a picture
			// (PictureFields; web/src/screens/copilot/views/Drawing.tsx).
			fields = append(fields, tool.ActionField{Label: "Drawing", Value: string(w.clean)})
			return tool.Proposal{Summary: "Write " + path.Base(w.to), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			w, err := m.svgWritten(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			opt := filesvc.WriteOptions{IfNoneMatch: "*"}
			if w.version {
				opt = filesvc.WriteOptions{IfMatch: w.node.ETag}
			}
			out, _, err := m.Files.Write(ctx, c.Person.Files, w.to, strings.NewReader(string(w.clean)), int64(len(w.clean)), opt)
			if errors.Is(err, filesvc.ErrPrecondition) || errors.Is(err, filesvc.ErrExists) {
				return tool.Result{}, tool.Refuse(path.Base(w.to) + " changed while waiting; propose the drawing anew")
			}
			if err != nil {
				return tool.Result{}, err
			}
			line, err := cite(ctx, c, out)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: "Done: saved " + line, Note: "saved " + out.Name, Link: filestool.Link(out.Path)}, nil
		},
	}
}

// svgWritten checks a write_svg call as the person and sanitises the
// drawing. The first proposal records whether the file existed and at
// which version ("etag"), so the confirmed write never lands over a
// change made meanwhile, nor over a file made meanwhile.
func (m module) svgWritten(ctx context.Context, c *tool.Call) (svgWrite, error) {
	p := clean(c.Args.Str("path"))
	if !strings.EqualFold(path.Ext(p), ".svg") {
		return svgWrite{}, tool.Refuse("the file must be an .svg")
	}
	text := c.Args.Raw("content")
	if len(text) > maxSVG {
		return svgWrite{}, tool.Refuse(fmt.Sprintf("the drawing is %d KB; at most %d KB", len(text)>>10, maxSVG>>10))
	}
	out, rep, err := picsvc.CleanSVGText(text)
	if err != nil {
		return svgWrite{}, tool.Refuse(strings.TrimPrefix(err.Error(), "bad_svg: "))
	}
	if !svgsafe.Is(out) {
		return svgWrite{}, tool.Refuse("this is not an SVG document")
	}
	w := svgWrite{clean: out, report: rep, to: p}
	n, err := m.stat(ctx, c.Person.Files, p)
	exists := err == nil
	if err != nil && !errors.Is(err, filesvc.ErrNotFound) {
		return svgWrite{}, err
	}
	// etag "" records that the file did not exist when proposed.
	seen, proposed := c.Args["etag"].(string)
	switch {
	case exists && n.IsDir:
		return svgWrite{}, tool.Refuse(p + " is a folder")
	case exists && !c.Args.Bool("new"):
		if !n.Perm.Has(filesvc.PermUpdate) {
			return svgWrite{}, tool.Refuse("you may not change " + n.Name + "; save it as a new file with new: true")
		}
		if proposed && seen != n.ETag {
			return svgWrite{}, tool.Refuse(n.Name + " changed after this drawing was proposed; propose it anew")
		}
		w.version, w.node = true, n
		c.Args["etag"] = n.ETag
	default:
		if proposed && seen != "" && !c.Args.Bool("new") {
			// Proposed over an existing file, which has gone since.
			return svgWrite{}, tool.Refuse(path.Base(p) + " changed after this drawing was proposed; propose it anew")
		}
		c.Args["etag"] = ""
		dir, err := m.folder(ctx, c.Person.Files, path.Dir(p))
		if err != nil {
			return svgWrite{}, err
		}
		name := path.Base(p)
		if exists {
			// new: true beside an existing file: the next free name.
			name = strings.TrimSuffix(name, path.Ext(name))
		}
		free, err := m.freeName(ctx, c, dir, name, ".svg")
		if err != nil {
			return svgWrite{}, err
		}
		w.to = path.Join(dir.Path, free)
	}
	c.Args["path"] = p
	return w, nil
}
