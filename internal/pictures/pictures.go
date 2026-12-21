// Package pictures is the picture tools of Files on the server: a
// picture's details, edits saved as a new version or a copy, the place
// removed, SVG cleaned or exported, and batch actions over a selection.
//
// Every operation names files by id and acts as the person through
// files.Service, so shares, team folders and permissions decide what may
// be read or changed, and every save is an ordinary write: the content
// before becomes a version (restorable from the Versions tab), quotas,
// the virus scan and the activity feed apply. A save never overwrites
// without that version: edits go through If-Match on the etag the editor
// was opened at. The pixels are internal/imageops's (hearth-image).
package pictures

import (
	"context"
	"io"
	"log/slog"
	"path"
	"strings"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/imageops"
	"hearth/internal/jobs"
	"hearth/internal/svgsafe"
)

// Service is Files' picture tools.
type Service struct {
	files  *files.Service
	engine *imageops.Engine
	// bulk is the engine's batch copy (imageops.Engine.Batch): batches
	// run through it, never through the slots of engine.
	bulk *imageops.Engine
	kv   valkey.Client
	jobs *jobs.Runner
	log  *slog.Logger
}

// Deps is what the service needs.
type Deps struct {
	Files  *files.Service
	Engine *imageops.Engine
	KV     valkey.Client
	Jobs   *jobs.Runner
	Log    *slog.Logger
}

// New returns the service; with no engine every tool refuses with
// imageops.ErrOff.
func New(d Deps) *Service {
	return &Service{files: d.Files, engine: d.Engine, bulk: d.Engine.Batch(), kv: d.KV, jobs: d.Jobs, log: d.Log}
}

// Enabled reports whether the picture tools are available.
func (s *Service) Enabled() bool { return s != nil && s.engine.Enabled() }

// Refusals.
var (
	ErrNotPicture = fault.Invalid("not_picture", "That is not a picture")
	ErrReadOnly   = fault.New(403, "read_only", "You can only read this file")
	ErrFormat     = fault.Invalid("format_changes", "A new version keeps the file's format: save a copy to change it")
	ErrNoWrite    = fault.Invalid("cannot_write_format", "Pictures of this kind cannot be saved in their own format: save a copy as JPEG, PNG, WebP or AVIF")
)

// pictureTypes are the MIME types the tools take (what hearth-image
// reads).
var pictureTypes = map[string]bool{
	"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true, "image/tiff": true,
	"image/bmp": true, "image/x-ms-bmp": true, "image/heic": true, "image/heif": true, "image/avif": true,
	"image/svg+xml": true,
}

// IsPicture says whether a file is one the tools take.
func IsPicture(n files.Node) bool {
	return !n.IsDir && pictureTypes[strings.ToLower(n.Mime)]
}

// isSVG says whether a file is an SVG.
func isSVG(n files.Node) bool { return strings.EqualFold(n.Mime, "image/svg+xml") }

// picture finds a picture u can see, by id.
func (s *Service) picture(ctx context.Context, u files.User, id int64) (files.Node, error) {
	if !s.Enabled() {
		return files.Node{}, imageops.ErrOff
	}
	nodes, err := s.files.ByIDs(ctx, u, []int64{id})
	if err != nil {
		return files.Node{}, err
	}
	if len(nodes) == 0 {
		return files.Node{}, files.ErrNotFound
	}
	if !IsPicture(nodes[0]) {
		return files.Node{}, ErrNotPicture
	}
	return nodes[0], nil
}

// editable finds a picture u may change, as it was when they opened it.
func (s *Service) editable(ctx context.Context, u files.User, id int64, etag string) (files.Node, error) {
	n, err := s.picture(ctx, u, id)
	if err != nil {
		return n, err
	}
	if !n.Perm.Has(files.PermUpdate) {
		return n, ErrReadOnly
	}
	if etag == "" || etag != n.ETag {
		return n, files.ErrPrecondition
	}
	return n, nil
}

// open reads a node's content as u.
func (s *Service) open(ctx context.Context, u files.User, n files.Node) (io.ReadCloser, error) {
	r, _, err := s.files.Read(ctx, u, n.Path, 0, -1)
	return r, err
}

// engineErr turns the engine's refusals into the API's words.
func engineErr(err error) error {
	if e, ok := err.(*imageops.Error); ok {
		return e.Fault()
	}
	return err
}

// Info describes a picture.
func (s *Service) Info(ctx context.Context, u files.User, id int64) (imageops.PictureInfo, error) {
	n, err := s.picture(ctx, u, id)
	if err != nil {
		return imageops.PictureInfo{}, err
	}
	r, err := s.open(ctx, u, n)
	if err != nil {
		return imageops.PictureInfo{}, err
	}
	defer r.Close()
	in, err := s.engine.Info(ctx, r)
	return in, engineErr(err)
}

// pics reads watermark pictures as u.
func (s *Service) pics(u files.User) imageops.Pictures {
	return func(ctx context.Context, id int64) (io.ReadCloser, error) {
		n, err := s.picture(ctx, u, id)
		if err != nil {
			return nil, err
		}
		return s.open(ctx, u, n)
	}
}

// Save says where an edit goes: a new version of the same file, or a
// copy beside it (Name, or "<name> (edited)" when empty).
type Save struct {
	Copy bool   `json:"copy"`
	Name string `json:"name,omitempty" maxLength:"250"`
}

// render reads the selected version even if another device is writing
// the same path. The file hold ends at the first byte, before rendering.
func (s *Service) render(ctx context.Context, u files.User, n files.Node, rec imageops.Recipe, svgWidth int) (*imageops.Result, error) {
	r, _, err := s.files.ReadHeld(ctx, u, n.Path, func(current files.Node) (int64, int64, error) {
		if current.ID != n.ID || current.ETag != n.ETag {
			return 0, 0, files.ErrPrecondition
		}
		return 0, -1, nil
	})
	if err != nil {
		return nil, err
	}
	defer r.Close()
	res, err := s.engine.Render(ctx, r, rec, s.pics(u), svgWidth)
	return res, engineErr(err)
}

// Edit applies rec to the picture and saves the result as said.
func (s *Service) Edit(ctx context.Context, u files.User, id int64, etag string, rec imageops.Recipe, save Save) (files.Node, error) {
	var n files.Node
	var err error
	if save.Copy {
		// A copy needs read access to the source. Older clients may omit
		// its ETag, but the editor supplies the version the person saw.
		n, err = s.picture(ctx, u, id)
		if err == nil && etag != "" && etag != n.ETag {
			err = files.ErrPrecondition
		}
	} else {
		n, err = s.editable(ctx, u, id, etag)
	}
	if err != nil {
		return n, err
	}
	if !save.Copy {
		own := imageops.FormatOf(n.Mime)
		if own == "" {
			return n, ErrNoWrite
		}
		if own != rec.Output.Format {
			return n, ErrFormat
		}
	}
	// The engine checks the very bytes being edited, in the same job.
	rec.StillOnly = true
	res, err := s.render(ctx, u, n, rec, 0)
	if err != nil {
		return files.Node{}, err
	}
	defer res.Close()
	return s.store(ctx, u, n, res, save, rec.Output.Format)
}

// store writes a result as a version of n or as a copy beside it.
func (s *Service) store(ctx context.Context, u files.User, n files.Node, res *imageops.Result, save Save, format string) (files.Node, error) {
	if !save.Copy {
		out, _, err := s.files.Write(ctx, u, n.Path, res, res.Size, files.WriteOptions{IfMatch: n.ETag})
		return out, err
	}
	// A name people typed is checked by files.Service like any other.
	name := save.Name
	if name == "" {
		name = base(n.Name) + " (edited)" + imageops.Extension(format)
	} else if !strings.EqualFold(path.Ext(name), imageops.Extension(format)) && !(format == imageops.JPEG && strings.EqualFold(path.Ext(name), ".jpeg")) {
		name += imageops.Extension(format)
	}
	dir := path.Dir(n.Path)
	free, err := s.files.FreeName(ctx, u, dir, name)
	if err != nil {
		return files.Node{}, err
	}
	out, _, err := s.files.Write(ctx, u, path.Join(dir, free), res, res.Size, files.WriteOptions{IfNoneMatch: "*"})
	return out, err
}

// Estimate is the size a recipe's result would have, without saving it
// (the editor shows it beside the quality control).
type Estimate struct {
	Bytes  int64 `json:"bytes"`
	Width  int   `json:"width"`
	Height int   `json:"height"`
	MS     int   `json:"ms" doc:"How long the render took"`
}

// Estimate renders and measures.
func (s *Service) Estimate(ctx context.Context, u files.User, id int64, rec imageops.Recipe) (Estimate, error) {
	n, err := s.picture(ctx, u, id)
	if err != nil {
		return Estimate{}, err
	}
	rec.StillOnly = true
	res, err := s.render(ctx, u, n, rec, 0)
	if err != nil {
		return Estimate{}, err
	}
	defer res.Close()
	return Estimate{Bytes: res.Size, Width: res.Width, Height: res.Height, MS: res.Timing.TotalMS}, nil
}

// Strip removes the place ("location") or every detail but the colour
// profile ("all") as a new version; the pixels are not touched.
func (s *Service) Strip(ctx context.Context, u files.User, id int64, etag, what string) (files.Node, error) {
	n, err := s.editable(ctx, u, id, etag)
	if err != nil {
		return n, err
	}
	r, err := s.open(ctx, u, n)
	if err != nil {
		return n, err
	}
	defer r.Close()
	res, err := s.engine.Strip(ctx, r, what)
	if err != nil {
		return n, engineErr(err)
	}
	defer res.Close()
	return s.store(ctx, u, n, res, Save{}, "")
}

// CleanSVGText sanitises SVG text (the code view's live preview).
func CleanSVGText(text string) ([]byte, svgsafe.Report, error) {
	out, rep, err := svgsafe.Clean([]byte(text))
	if err != nil {
		return nil, rep, fault.Invalid("bad_svg", "This is not a valid SVG: "+strings.TrimPrefix(err.Error(), "svgsafe: "))
	}
	return out, rep, nil
}

// CleanSVG saves an SVG file's sanitised form as a new version.
func (s *Service) CleanSVG(ctx context.Context, u files.User, id int64, etag string) (files.Node, svgsafe.Report, error) {
	n, err := s.editable(ctx, u, id, etag)
	if err != nil {
		return n, svgsafe.Report{}, err
	}
	if !isSVG(n) {
		return n, svgsafe.Report{}, ErrNotPicture
	}
	r, err := s.open(ctx, u, n)
	if err != nil {
		return n, svgsafe.Report{}, err
	}
	data, err := io.ReadAll(io.LimitReader(r, svgsafe.MaxBytes+1))
	r.Close()
	if err != nil {
		return n, svgsafe.Report{}, err
	}
	clean, rep, err := CleanSVGText(string(data))
	if err != nil {
		return n, rep, err
	}
	if !rep.Changed() {
		return n, rep, nil
	}
	out, _, err := s.files.Write(ctx, u, n.Path, strings.NewReader(string(clean)), int64(len(clean)), files.WriteOptions{IfMatch: n.ETag})
	return out, rep, err
}

// ExportSVG draws an SVG at a width and saves it beside the file as a
// PNG (or another raster format).
func (s *Service) ExportSVG(ctx context.Context, u files.User, id int64, width int, format string) (files.Node, error) {
	n, err := s.picture(ctx, u, id)
	if err != nil {
		return n, err
	}
	if !isSVG(n) {
		return n, ErrNotPicture
	}
	if width < 1 || width > 16384 {
		return n, fault.Invalid("bad_width", "The width is 1 to 16384 pixels")
	}
	res, err := s.render(ctx, u, n, imageops.Recipe{Output: imageops.Output{Format: format, Quality: 92, Metadata: imageops.KeepNone}}, width)
	if err != nil {
		return files.Node{}, err
	}
	defer res.Close()
	return s.store(ctx, u, n, res, Save{Copy: true, Name: base(n.Name) + imageops.Extension(format)}, format)
}

// base is a file name without its extension.
func base(name string) string { return strings.TrimSuffix(name, path.Ext(name)) }
