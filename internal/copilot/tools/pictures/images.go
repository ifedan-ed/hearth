package pictures

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	filestool "hearth/internal/copilot/tools/files"
	filesvc "hearth/internal/files"
	"hearth/internal/imageops"
	"hearth/internal/llm"
)

// The image model's tools, offered only when an admin chose an image
// model (Administration, Copilot, "Image model"; tool.Setting): make a
// picture (generate_image), change one (edit_image), both through
// LiteLLM's image endpoints only, and save one to Files (save_image, an
// action). A made picture is checked by the picture engine (it must be a
// picture the engine reads, within its limits) and kept with the chat;
// it reaches Files only by save_image, after the person's yes.
//
// Each call costs money: the deployment's daily limits per tool
// (Administration, Copilot) apply to them as to every tool, none by
// default (Maintainer's answer 10).

// imageAccess is what the image model's tools touch.
var imageAccess = tool.Access{Area: "images", Check: "LiteLLM's image model the admin chose; the picture kept with the person's chat; a source picture from Files read as the person (its preview)"}

// sizes are the sizes a model may be asked for ("auto": the model's).
const sizeParam = `"size":{"type":"string","enum":["auto","1024x1024","1536x1024","1024x1536"],"description":"Square, landscape or portrait; auto by default"}`

func (m module) imagesOn() bool { return m.LLM != nil && m.Engine.Enabled() }

func (m module) generate() *tool.Tool {
	return &tool.Tool{
		Name:  "generate_image",
		Areas: tool.Areas{tool.AreaFiles: tool.Never},
		Title: "Make a picture",
		Description: "Make a picture with the image model from a description (what it shows, its style, its words if any). It is shown to the person; " +
			"save it to their files with save_image only when they ask.",
		Params: `{"type":"object","properties":{"prompt":{"type":"string","maxLength":4000},` + sizeParam + `},"required":["prompt"]}`,
		Access: imageAccess, Parallel: true, Needs: m.imagesOn, Setting: Setting,
		// Image models take up to a minute or two.
		Timeout: 3 * time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Making a picture of " + tool.OneLine(a.Str("prompt"), 60) },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			prompt := c.Args.Str("prompt")
			if prompt == "" {
				return tool.Result{}, tool.Refuse("prompt is empty")
			}
			img, err := m.LLM.Generate(ctx, llm.ImageRequest{Model: c.Settings[Setting], Prompt: prompt, Size: size(c)})
			if err != nil {
				return tool.Result{}, imageFailed(err)
			}
			return m.keep(ctx, c, img, prompt, 0, "")
		},
	}
}

func (m module) change() *tool.Tool {
	return &tool.Tool{
		Name:  "edit_image",
		Areas: tool.Areas{tool.AreaFiles: tool.Part},
		Title: "Redraw a picture",
		Description: "Change a picture with the image model as the prompt says (remove the background, change the style, add or take away things): " +
			"a picture in the person's files (path) or one made or drawn in this chat (picture, its number). The result is shown to the person; " +
			"save it with save_image only when they ask. For crops, sizes, rotation and redaction use edit_picture.",
		Params: `{"type":"object","properties":{"prompt":{"type":"string","maxLength":4000},"path":{"type":"string"},"picture":{"type":"integer"},` + sizeParam + `},"required":["prompt"]}`,
		Access: imageAccess, Cites: []string{"file"}, Parallel: true, Needs: m.imagesOn, Setting: Setting,
		Timeout: 3 * time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Changing a picture: " + tool.OneLine(a.Str("prompt"), 60) },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			prompt := c.Args.Str("prompt")
			if prompt == "" {
				return tool.Result{}, tool.Refuse("prompt is empty")
			}
			src, ctype, file, etag, err := m.source(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			img, err := m.LLM.Edit(ctx, llm.ImageRequest{Model: c.Settings[Setting], Prompt: prompt, Size: size(c), Source: src, SourceType: ctype})
			if err != nil {
				return tool.Result{}, imageFailed(err)
			}
			return m.keep(ctx, c, img, prompt, file, etag)
		},
	}
}

// size is the size asked for ("" for the model's own).
func size(c *tool.Call) string {
	if s := c.Args.Str("size"); s != "auto" {
		return s
	}
	return ""
}

// imageFailed is the image model's failure as the model is told it.
func imageFailed(err error) error {
	if le, ok := errors.AsType[*llm.Error](err); ok {
		return tool.Refuse("the image model failed: " + le.Reason)
	}
	return err
}

// source is the picture an edit_image call changes, as bytes the image
// model takes: a file's preview (Files makes it; the server never decodes
// the picture), or a picture of this chat (a figure drawn as PNG by the
// picture engine first). file and etag name the file it came from.
func (m module) source(ctx context.Context, c *tool.Call) (data []byte, ctype string, file int64, etag string, err error) {
	from, id := c.Args.Str("path"), c.Args.Num("picture")
	switch {
	case (from == "") == (id == 0):
		return nil, "", 0, "", tool.Refuse("give the picture to change: a path in the person's files, or a picture's number in this chat")
	case from != "":
		if m.Files == nil {
			return nil, "", 0, "", tool.Refuse("files cannot be read here")
		}
		n, err := m.picture(ctx, c.Person.Files, from)
		if err != nil {
			return nil, "", 0, "", err
		}
		data, ctype, _, err := m.Files.Preview(ctx, c.Person.Files, n.Path, Side, Side)
		if errors.Is(err, filesvc.ErrNoPreview) {
			return nil, "", 0, "", tool.Refuse(n.Name + " could not be read as a picture")
		}
		if err != nil {
			return nil, "", 0, "", err
		}
		if _, err := cite(ctx, c, n); err != nil {
			return nil, "", 0, "", err
		}
		return data, ctype, n.ID, n.ETag, nil
	}
	if c.Pictures == nil {
		return nil, "", 0, "", tool.Refuse("this chat keeps no pictures")
	}
	p, err := c.Pictures.Get(ctx, id)
	if err != nil {
		return nil, "", 0, "", err
	}
	if p.Kind == tool.PictureFigure {
		data, err := m.raster(ctx, p.Data, Side)
		return data, "image/png", 0, "", err
	}
	return p.Data, p.Mime, p.File, p.FileETag, nil
}

// raster draws an SVG (already sanitised) as a PNG this many pixels wide,
// through the picture engine (resvg inside it), within the engine's
// memory and time limits.
func (m module) raster(ctx context.Context, svg []byte, width int) ([]byte, error) {
	res, err := m.Engine.Render(ctx, bytes.NewReader(svg), imageops.Recipe{Output: imageops.Output{Format: imageops.PNG, Metadata: imageops.KeepNone}}, nil, width)
	if err != nil {
		return nil, engineRefusal(err)
	}
	defer res.Close()
	return io.ReadAll(res)
}

// engineRefusal: the engine's refusal of a picture is told to the model.
func engineRefusal(err error) error {
	if e, ok := errors.AsType[*imageops.Error](err); ok {
		return e.Fault()
	}
	return err
}

// shown are the picture types a browser shows, which a made picture
// must be.
var shown = map[string]bool{"image/png": true, "image/jpeg": true, "image/webp": true, "image/avif": true}

// keep checks a made picture with the picture engine and keeps it with
// the chat, for the person to see and, on their word, save.
func (m module) keep(ctx context.Context, c *tool.Call, img llm.Image, prompt string, file int64, etag string) (tool.Result, error) {
	if c.Pictures == nil {
		return tool.Result{}, tool.Refuse("this chat keeps no pictures")
	}
	info, err := m.Engine.Info(ctx, bytes.NewReader(img.Data))
	if err != nil || !shown[info.Mime] {
		return tool.Result{}, tool.Refuse("the image model's answer is not a picture Hearth can show")
	}
	p, err := c.Pictures.Keep(ctx, tool.Picture{Kind: tool.PictureGenerated, Mime: info.Mime, Width: info.Width, Height: info.Height,
		Data: img.Data, Title: tool.OneLine(prompt, 120), File: file, FileETag: etag})
	if err != nil {
		return tool.Result{}, err
	}
	text := fmt.Sprintf("Made picture %d (%d x %d pixels) and showed it to the person. To save it to their files, call save_image with picture %d.",
		p.ID, p.Width, p.Height, p.ID)
	if img.Revised != "" {
		text += " The image model drew it from: " + tool.OneLine(img.Revised, 400)
	}
	return tool.Result{Text: text, Note: fmt.Sprintf("%d x %d", p.Width, p.Height), View: pictureView(p, "")}, nil
}

// View is what a picture's view in the chat shows
// (web/src/screens/copilot/views/Picture.tsx): the picture by its key,
// its size (so the space is kept before it loads) and its words.
type View struct {
	Key    string `json:"key"`
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Alt    string `json:"alt,omitempty"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	// ID is its number in the chat, as the model names it.
	ID int64 `json:"id"`
	// File is the file a figure was delivered as (0: none) and Path where.
	File int64  `json:"file,omitempty"`
	Path string `json:"path,omitempty"`
}

func pictureView(p tool.Picture, alt string) View {
	return View{Key: p.Key, Kind: p.Kind, Title: p.Title, Alt: alt, Width: p.Width, Height: p.Height, ID: p.ID}
}

// saved is where a save_picture call puts a chat's picture: a new file,
// or a new version of the file it was edited from.
type saved struct {
	p       tool.Picture
	to      string
	version bool
	node    filesvc.Node
	// format is what the bytes are written as ("" as made).
	format string
}

func (m module) saveImage() *tool.Tool {
	return &tool.Tool{
		Name:  "save_image",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Save a made picture",
		Kind:  tool.Action,
		Description: "Save a picture made in this chat (generate_image, edit_image) into the person's files: a new file in a folder, " +
			"or, for a picture changed from one of their files, version: true saves it as that file's new version.",
		Params: `{"type":"object","properties":{"picture":{"type":"integer"},"folder":{"type":"string","description":"Only one the person named; else their Copilot folder"},"name":{"type":"string"},` +
			`"version":{"type":"boolean"}},"required":["picture"]}`,
		Access: tool.Access{Area: "files", Check: "files.Service as the person: create in the folder, or update on the file it was changed from over the version it was made from (If-Match); the picture is this chat's own"},
		Cites:  []string{"file"}, Needs: m.imagesOn, Setting: Setting,
		Timeout: time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Saving picture " + a.Str("picture") },
		Propose: func(ctx context.Context, c *tool.Call) (tool.Proposal, error) {
			s, err := m.savedImage(ctx, c)
			if err != nil {
				return tool.Proposal{}, err
			}
			where := "a new file: " + s.to
			if s.version {
				where = "a new version of " + s.to + " (the picture as it is now stays a version)"
			}
			fields := []tool.ActionField{{Label: "Picture", Value: fmt.Sprintf("%d: %s (%d x %d)", s.p.ID, s.p.Title, s.p.Width, s.p.Height)}, {Label: "Saved as", Value: where}}
			if s.format != "" {
				fields = append(fields, tool.ActionField{Label: "Format", Value: formatName(s.format) + ", as the file is"})
			}
			if !s.version {
				fields = filestool.WithNewFolder(c, fields)
			}
			return tool.Proposal{Summary: "Save picture " + path.Base(s.to), Fields: fields}, nil
		},
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			s, err := m.savedImage(ctx, c)
			if err != nil {
				return tool.Result{}, err
			}
			data := s.p.Data
			if s.format != "" {
				res, err := m.Engine.Render(ctx, bytes.NewReader(data), imageops.Recipe{Output: imageops.Output{Format: s.format, Quality: 90, Metadata: imageops.KeepNone}}, nil, 0)
				if err != nil {
					return tool.Result{}, engineRefusal(err)
				}
				data, err = io.ReadAll(res)
				res.Close()
				if err != nil {
					return tool.Result{}, err
				}
			}
			if s.version {
				return m.write(ctx, c, s.to, data, filesvc.WriteOptions{IfMatch: s.p.FileETag})
			}
			return m.writeNew(ctx, c, s.to, data)
		},
	}
}

// writeNew saves a picture as a new file, in the folder the card showed:
// made first when it was missing (filestool.Into, in the proposal).
func (m module) writeNew(ctx context.Context, c *tool.Call, to string, data []byte) (tool.Result, error) {
	made, err := filestool.MakeFolders(ctx, m.Files, c)
	if err != nil {
		return tool.Result{}, err
	}
	res, err := m.write(ctx, c, to, data, filesvc.WriteOptions{IfNoneMatch: "*"})
	res.Text = made + res.Text
	return res, err
}

// write saves a picture's bytes as the person and says where.
func (m module) write(ctx context.Context, c *tool.Call, to string, data []byte, opt filesvc.WriteOptions) (tool.Result, error) {
	out, _, err := m.Files.Write(ctx, c.Person.Files, to, bytes.NewReader(data), int64(len(data)), opt)
	if errors.Is(err, filesvc.ErrPrecondition) || errors.Is(err, filesvc.ErrExists) {
		return tool.Result{}, tool.Refuse(path.Base(to) + " changed while waiting; propose the save anew")
	}
	if err != nil {
		return tool.Result{}, err
	}
	line, err := cite(ctx, c, out)
	if err != nil {
		return tool.Result{}, err
	}
	return tool.Result{Text: filestool.Told(c, "Done: saved "+line, out.Path), Note: "saved " + out.Name, Link: filestool.Link(out.Path)}, nil
}

// savedImage checks a save_image call as the person: the chat's picture,
// and the folder they may add to, or the file it came from, which they may
// change and which is still the version it was made from.
func (m module) savedImage(ctx context.Context, c *tool.Call) (saved, error) {
	if c.Pictures == nil {
		return saved{}, tool.Refuse("this chat keeps no pictures")
	}
	p, err := c.Pictures.Get(ctx, c.Args.Num("picture"))
	if err != nil {
		return saved{}, err
	}
	if p.Kind != tool.PictureGenerated {
		return saved{}, tool.Refuse(fmt.Sprintf("picture %d is a figure; save it with save_figure", p.ID))
	}
	s := saved{p: p}
	if c.Args.Bool("version") {
		if p.File == 0 {
			return saved{}, tool.Refuse("this picture was not changed from a file; save it as a new file")
		}
		nodes, err := m.Files.ByIDs(ctx, c.Person.Files, []int64{p.File})
		if err != nil {
			return saved{}, err
		}
		if len(nodes) == 0 {
			return saved{}, tool.Refuse("the file it was changed from is gone; save it as a new file")
		}
		n, err := m.picture(ctx, c.Person.Files, nodes[0].Path)
		if err != nil {
			return saved{}, err
		}
		if !n.Perm.Has(filesvc.PermUpdate) {
			return saved{}, tool.Refuse("you may not change " + n.Name + "; save it as a new file")
		}
		if n.ETag != p.FileETag {
			return saved{}, tool.Refuse(n.Name + " changed after this picture was made from it; save it as a new file")
		}
		own := imageops.FormatOf(n.Mime)
		if own == "" {
			return saved{}, tool.Refuse(n.Name + " cannot be written in its own format; save it as a new file")
		}
		if imageops.FormatOf(p.Mime) != own {
			s.format = own
		}
		s.to, s.version, s.node = n.Path, true, n
		return s, nil
	}
	dir, err := m.placed(ctx, c, c.Args.Str("folder"))
	if err != nil {
		return saved{}, err
	}
	c.Args["folder"] = dir.Path
	name := c.Args.Str("name")
	if name == "" {
		name = TitleName(p.Title, "Picture")
	}
	free, err := m.freeName(ctx, c, dir, strings.TrimSuffix(name, path.Ext(name)), imageops.Extension(imageops.FormatOf(p.Mime)))
	if err != nil {
		return saved{}, err
	}
	s.to = path.Join(dir.Path, free)
	return s, nil
}
