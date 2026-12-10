// Package pictures is the Copilot's pictures and figures, two modules
// offered on demand (docs/copilot-v2.md, C4 and "S5b and S4e as built"):
//
//   - Pictures: look at a picture in Files (view_picture, shown to a
//     model that sees pictures), edit one (edit_picture: crop, resize,
//     rotate, flip, convert, adjust, redact) and write or change an SVG
//     file (write_svg); and, when an admin chose an image model, make a
//     picture (generate_image), change one (edit_image) and save one to
//     Files (save_image).
//   - Figures: draw a chart, plot, flowchart, timeline, table or concept
//     map (draw_figure, through figures-go: trusted code draws it from
//     the model's checked spec, as SVG for light and dark pages) and save
//     it to Files (save_figure).
//
// The rules every tool here keeps:
//   - Files are reached only through files.Service as the person (and
//     Files' picture tools, internal/pictures, which act through it), so
//     their rights are the web app's.
//   - Pictures are decoded only by the picture engine (internal/imageops);
//     the server never reads pixels itself. What a model sees is Files'
//     own preview, at most 2048 pixels a side, sent as data, never as a
//     Hearth address.
//   - Every SVG Hearth draws or writes goes through internal/svgsafe, and
//     every picture is shown as an image, never inlined into a page.
//   - Nothing reaches Files before the person confirms: figures and made
//     pictures are kept with the chat (tool.Pictures) and saved by an
//     action; edits are saved as a new version over the version shown
//     (If-Match) or as a copy, as the person asks.
package pictures

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	filestool "hearth/internal/copilot/tools/files"
	"hearth/internal/fault"
	filesvc "hearth/internal/files"
	"hearth/internal/imageops"
	"hearth/internal/llm"
	picsvc "hearth/internal/pictures"
)

// Deps is what the modules work with. Files nil leaves every tool that
// reads files out; Pictures or Engine nil (no picture engine) leaves the
// edits, the image model's tools and PNG copies out; LLM nil leaves
// view_picture and the image model's tools out.
type Deps struct {
	Files    *filesvc.Service
	Pictures *picsvc.Service
	Engine   *imageops.Engine
	LLM      *llm.Client
}

// Setting is the admin setting naming the image model
// (copilot.SettingImageModel).
const Setting = "image_model"

// Side is the longest side of a picture sent to a model: Files' largest
// preview it keeps (the plan's 2 000 pixels rounded to what Files makes,
// as attachments are).
const Side = 2048

type module struct{ Deps }

// Pictures is the pictures module.
func Pictures(d Deps) tool.Module {
	m := module{d}
	return tool.Module{Name: "pictures",
		Tools: []*tool.Tool{m.view(), m.edit(), m.writeSVG(), m.generate(), m.change(), m.saveImage()},
		OnDemand: &tool.OnDemand{Summary: "look at, crop, resize, rotate, convert or redact pictures; write SVG; make images",
			Hints: []string{"picture", "pictures", "photo", "photos", "image", "images", "crop", "rotate", "resize", "redact", "svg", "screenshot"}}}
}

// filesAccess is the check the tools over Files make.
var filesAccess = tool.Access{Area: "files", Check: "files.Service as the person: read on the picture (its preview made by Files); end-to-end folders refused"}

func (m module) filesOn() bool    { return m.Files != nil }
func (m module) picturesOn() bool { return m.Files != nil && m.Pictures.Enabled() }

var errEncrypted = fault.New(403, "encrypted", "This is in a folder encrypted end to end; only its members' devices can read it, not Hearth or the Copilot")

// clean is a path in the person's tree from a model's argument.
func clean(p string) string {
	p = strings.TrimSpace(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return path.Clean(p)
}

// open is an item of the person's, outside folders encrypted end to end.
func (m module) open(ctx context.Context, u filesvc.User, p string) (filesvc.Node, error) {
	n, err := m.stat(ctx, u, p)
	if errors.Is(err, filesvc.ErrNotFound) {
		return n, tool.Refuse("there is no " + p + " in your files")
	}
	return n, err
}

// stat is open with a missing item left as files.ErrNotFound.
func (m module) stat(ctx context.Context, u filesvc.User, p string) (filesvc.Node, error) {
	n, err := m.Files.Stat(ctx, u, p)
	if err != nil {
		return n, err
	}
	c, err := m.Files.CryptOf(ctx, u, p)
	if err != nil {
		return n, err
	}
	if c != nil && c.Mode == filesvc.CryptE2EE {
		return n, errEncrypted
	}
	return n, nil
}

// picture is a picture of the person's by path.
func (m module) picture(ctx context.Context, u filesvc.User, p string) (filesvc.Node, error) {
	n, err := m.open(ctx, u, clean(p))
	if err != nil {
		return n, err
	}
	if !picsvc.IsPicture(n) {
		return n, tool.Refuse(n.Name + " is not a picture")
	}
	return n, nil
}

// folder is a folder the person may add files to, which must be there:
// the folder of a picture being edited.
func (m module) folder(ctx context.Context, u filesvc.User, p string) (filesvc.Node, error) {
	d, err := m.open(ctx, u, clean(p))
	if err != nil {
		return d, err
	}
	if !d.IsDir {
		return d, tool.Refuse(d.Path + " is not a folder")
	}
	if !d.Perm.Has(filesvc.PermCreate) {
		return d, tool.Refuse("you may not add files to " + d.Path)
	}
	return d, nil
}

// placed is the folder a new picture of the Copilot's goes in, by the
// named-folder rule (tools/files deliver.go): asked (the folder the
// model gave, "" for none) when the person named it in this chat, else
// their Copilot folder. The caller writes the folder back into the
// call's arguments, so the card shows it and the confirmed run uses it.
// A missing folder the person named is made on the yes (filestool.Into).
func (m module) placed(ctx context.Context, c *tool.Call, asked string) (filesvc.Node, error) {
	dir, err := filestool.Settle(ctx, m.Files, c, asked)
	if err != nil {
		return filesvc.Node{}, err
	}
	return filestool.Into(ctx, m.Files, c, dir)
}

// freeName is the name a new file gets in a folder: the name asked for
// (its extension made ext), or the next free one beside it, recorded in
// the call's arguments so the confirmed run writes exactly what the
// person saw.
func (m module) freeName(ctx context.Context, c *tool.Call, dir filesvc.Node, name, ext string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		return "", tool.Refuse("the name must be a file name without / or \\")
	}
	if !strings.EqualFold(path.Ext(name), ext) && !(ext == ".jpg" && strings.EqualFold(path.Ext(name), ".jpeg")) {
		name += ext
	}
	if seen := c.Args.Str("saved_as"); seen != "" && path.Dir(seen) == dir.Path {
		// The confirmed run: the name the person saw, if still free.
		if _, err := m.Files.Stat(ctx, c.Person.Files, seen); err == nil {
			return "", tool.Refuse(path.Base(seen) + " was made in " + dir.Path + " meanwhile; propose the save again")
		}
		return path.Base(seen), nil
	}
	free, err := m.Files.FreeName(ctx, c.Person.Files, dir.Path, name)
	if err != nil {
		return "", err
	}
	c.Args["saved_as"] = path.Join(dir.Path, free)
	return free, nil
}

// TitleName is a file name from a picture's title (also the Copilot's
// Save to Files in its picture viewer, internal/copilot pictures.go).
func TitleName(title, fallback string) string {
	t := strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r < ' ' {
			return ' '
		}
		return r
	}, title)
	t = strings.Join(strings.Fields(t), " ")
	if r := []rune(t); len(r) > 60 {
		t = strings.TrimSpace(string(r[:60]))
	}
	if t == "" || t == "." || t == ".." {
		return fallback
	}
	return t
}

// cite numbers a file and writes its line for the model.
func cite(ctx context.Context, c *tool.Call, n filesvc.Node) (string, error) {
	num, err := c.Sources.Number(ctx, "file", strconv.FormatInt(n.ID, 10), n.Name, filestool.Link(n.Path), path.Dir(n.Path))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("[%d] %s (%s)", num, n.Name, n.Path), nil
}

func (m module) view() *tool.Tool {
	return &tool.Tool{
		Name:  "view_picture",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Look at a picture",
		Description: "Look at a picture in the person's files (JPEG, PNG, WebP, HEIC, GIF, TIFF, SVG): it is shown to you after the results, " +
			"at most 2048 pixels a side. Works only when you see pictures.",
		Params: `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`,
		Access: filesAccess, Cites: []string{"file"}, Parallel: true, Needs: func() bool { return m.Files != nil && m.LLM != nil },
		Timeout: time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Looking at " + path.Base(clean(a.Str("path"))) },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			sees, err := m.LLM.Vision(ctx, c.Model)
			if err != nil {
				return tool.Result{}, err
			}
			if !sees {
				return tool.Result{}, tool.Refuse(c.Model + " does not see pictures; the person can choose a model that does in the chat's model menu")
			}
			n, err := m.picture(ctx, c.Person.Files, c.Args.Str("path"))
			if err != nil {
				return tool.Result{}, err
			}
			// Files' own preview, made now if it is not kept yet, is what
			// the model will be shown; one that cannot be made is refused
			// here rather than missing later.
			if !m.Files.HasPreview(n) {
				return tool.Result{}, tool.Refuse(n.Name + " cannot be shown as a picture")
			}
			if _, _, _, err := m.Files.Preview(ctx, c.Person.Files, n.Path, Side, Side); err != nil {
				if errors.Is(err, filesvc.ErrNoPreview) {
					return tool.Result{}, tool.Refuse(n.Name + " could not be read as a picture")
				}
				return tool.Result{}, err
			}
			line, err := cite(ctx, c, n)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.Result{Text: line + ", " + n.Mime + ": shown to you as a picture after these results.", Note: "shown", Pictures: []int64{n.ID}}, nil
		},
	}
}
