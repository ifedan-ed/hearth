package imageops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"hearth/internal/confined"
	"hearth/internal/fault"
	"hearth/internal/svgsafe"
)

// Config is the engine's deploy settings (config.Images).
type Config struct {
	// Path to hearth-image. Empty: New returns nil (pictures are shown as
	// the browser can, without thumbnails or editing).
	Path string
	// Workers is how many jobs run at once.
	Workers int
	// Threads is how many cores one job may use.
	Threads int
	// Timeout is one job's limit.
	Timeout time.Duration
	// MemoryMB is one job's memory limit (confined.Config.MemoryMB).
	MemoryMB int
	// Limiter is the jail program (cmd/hearth-jail) that sets the
	// limits before the engine starts (confined.Config.Limiter).
	Limiter string
	// MaxPixels is the largest picture (width x height) read.
	MaxPixels int64
	// MaxInput is the largest file read, in bytes.
	MaxInput int64
	// WorkDir is where job folders are made ("" the system's temp dir).
	WorkDir string
	// Idle runs every job at the idle priority (confined.Config.Idle);
	// Background sets it.
	Idle bool
}

// Engine runs hearth-image. A nil *Engine means picture tools are off:
// Enabled says so and every method refuses with ErrOff.
type Engine struct {
	cfg    Config
	runner *confined.Runner
}

// Refusals, in words for people.
var (
	ErrOff     = fault.New(503, "images_off", "Picture tools are not set up on this server")
	ErrBusy    = fault.New(503, "images_busy", "Picture tools are busy; try again in a moment")
	ErrTimeout = fault.New(504, "images_timeout", "The picture took too long to process")
	ErrInput   = fault.New(413, "too_large", "The file is too large for the picture tools")
)

// Error is a picture the engine refused or could not read: its message
// says why in plain words ("the picture is too large (...)").
type Error struct{ Message string }

func (e *Error) Error() string { return "imageops: " + e.Message }

// Fault turns an Error into the API's 422.
func (e *Error) Fault() error { return fault.New(422, "image_failed", e.Message) }

// New checks the program and returns the engine, or nil when cfg.Path is
// empty.
func New(cfg Config) (*Engine, error) {
	if cfg.Path == "" {
		return nil, nil
	}
	if cfg.MaxPixels <= 0 || cfg.MaxInput <= 0 || cfg.Threads <= 0 {
		return nil, errors.New("imageops: MaxPixels, MaxInput and Threads are required")
	}
	r, err := confined.New(confined.Config{Path: cfg.Path, Workers: cfg.Workers, Timeout: cfg.Timeout,
		MemoryMB: cfg.MemoryMB, FileMB: int(cfg.MaxInput>>20) + 512, Limiter: cfg.Limiter, WorkDir: cfg.WorkDir, Prefix: "hearth-image-", Idle: cfg.Idle})
	if err != nil {
		return nil, fmt.Errorf("imageops: %w", err)
	}
	return &Engine{cfg: cfg, runner: r}, nil
}

// readPixelBytes is the memory one pixel of a picture costs the engine
// while it is decoded and made smaller: four bytes of RGBA and up to eight
// of the decoder's own (decode.rs gives the decoder max_pixels x 8).
const readPixelBytes = 12

// Background is the same engine for work nobody waits on (the index's
// text recognition): one job at a time in a slot of its own, so it never
// takes a person's place, at the idle priority, so it never takes their
// processor time either. Nil stays nil.
//
// Its only work is drawing pictures smaller for the text reader
// (internal/ocrtext, at most 4,000 pixels a side), so it reads pictures
// as large as its memory can decode rather than the picture tools'
// limit: a diagram exported at 500 % (13,000 x 12,615, 164 megapixels)
// failed recognition for good on 2026-11-28 against the 100-megapixel
// limit, though 3 GB decode it with room to spare. One job at a time
// keeps that bounded.
func (e *Engine) Background() *Engine {
	if e == nil {
		return nil
	}
	cfg := e.cfg
	cfg.Workers, cfg.Idle = 1, true
	if cfg.MemoryMB > 0 {
		cfg.MaxPixels = max(cfg.MaxPixels, int64(cfg.MemoryMB)<<20/readPixelBytes)
	}
	bg, err := New(cfg)
	if err != nil {
		return nil
	}
	return bg
}

// Batch is the same engine for batches a person started and is watching
// (Files' batch actions): one job at a time in a slot of its own, so a
// batch of five hundred pictures never takes the places a person's open
// picture needs, at the normal priority, since someone is waiting for it
// (unlike Background). Nil stays nil.
func (e *Engine) Batch() *Engine {
	if e == nil {
		return nil
	}
	cfg := e.cfg
	cfg.Workers = 1
	b, err := New(cfg)
	if err != nil {
		return nil
	}
	return b
}

// Enabled reports whether picture tools are available.
func (e *Engine) Enabled() bool { return e != nil }

// PictureInfo is what a picture is (imageops/src/info.rs).
type PictureInfo struct {
	Format       string  `json:"format"`
	Mime         string  `json:"mime"`
	Width        int     `json:"width"`
	Height       int     `json:"height"`
	Orientation  int     `json:"orientation"`
	Alpha        bool    `json:"alpha"`
	Animated     bool    `json:"animated"`
	ColorProfile bool    `json:"colorProfile"`
	XMP          bool    `json:"xmp"`
	Camera       *Camera `json:"camera,omitempty"`
}

// Camera is what EXIF says about how the picture was taken.
type Camera struct {
	Make     string  `json:"make,omitempty"`
	Model    string  `json:"model,omitempty"`
	Lens     string  `json:"lens,omitempty"`
	Taken    string  `json:"taken,omitempty" doc:"ISO 8601, with the offset when the camera wrote one"`
	Exposure float64 `json:"exposure,omitempty" doc:"Seconds"`
	FNumber  float64 `json:"fNumber,omitempty"`
	ISO      int     `json:"iso,omitempty"`
	FocalMM  float64 `json:"focalMm,omitempty"`
	Location *Place  `json:"location,omitempty"`
}

// Place is where a picture was taken.
type Place struct {
	Lat float64  `json:"lat"`
	Lon float64  `json:"lon"`
	Alt *float64 `json:"alt,omitempty"`
}

// Timing is what a job took, for docs/performance.md.
type Timing struct {
	DecodeMS  int `json:"decode_ms"`
	OpsMS     int `json:"ops_ms"`
	EncodeMS  int `json:"encode_ms"`
	TotalMS   int `json:"total_ms"`
	PeakRSSMB int `json:"peak_rss_mb"`
}

// report is the engine's answer (job.rs Report).
type report struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
	Info  *struct {
		PictureInfo
		Camera *struct {
			Make     string  `json:"make"`
			Model    string  `json:"model"`
			Lens     string  `json:"lens"`
			Taken    string  `json:"taken"`
			Exposure float64 `json:"exposure"`
			FNumber  float64 `json:"f_number"`
			ISO      int     `json:"iso"`
			FocalMM  float64 `json:"focal_mm"`
			Location *Place  `json:"location"`
		} `json:"camera"`
		ColorProfile bool `json:"color_profile"`
	} `json:"info"`
	Output *struct {
		Name    string `json:"name"`
		Mime    string `json:"mime"`
		Width   int    `json:"width"`
		Height  int    `json:"height"`
		Bytes   int64  `json:"bytes"`
		Quality int    `json:"quality"`
		Frames  int    `json:"frames"`
	} `json:"output"`
	Sandbox string `json:"sandbox"`
	Timing  Timing `json:"timing"`
}

// job is one engine job's folder.
type job struct {
	e *Engine
	*confined.Dir
}

func (e *Engine) newJob() (*job, error) {
	if e == nil {
		return nil, ErrOff
	}
	d, err := e.runner.NewDir()
	if err != nil {
		return nil, err
	}
	return &job{e: e, Dir: d}, nil
}

// stage copies the picture in as "in"; an SVG is replaced by its
// sanitised form first, so the engine never sees what was removed.
func (j *job) stage(src io.Reader) error {
	if err := j.Put("in", src, j.e.cfg.MaxInput); err != nil {
		if errors.Is(err, confined.ErrTooLarge) {
			return ErrInput
		}
		return err
	}
	f, err := j.Open("in")
	if err != nil {
		return err
	}
	head := make([]byte, 4096)
	n, _ := io.ReadFull(f, head)
	_ = f.Close()
	if !svgsafe.Is(head[:n]) {
		return nil
	}
	data, err := j.ReadFile("in")
	if err != nil {
		return err
	}
	clean, _, err := svgsafe.Clean(data)
	if err != nil {
		return &Error{Message: "the SVG cannot be read safely (" + err.Error() + ")"}
	}
	return os.WriteFile(j.Root()+"/in", clean, 0o600)
}

// run sends the job and reads the report.
func (j *job) run(ctx context.Context, spec map[string]any) (*report, error) {
	spec["input"] = "in"
	spec["limits"] = map[string]any{"max_pixels": j.e.cfg.MaxPixels, "threads": j.e.cfg.Threads}
	body, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	res, err := j.e.runner.Run(ctx, j.Dir, []string{"run", "--root", j.Root()}, body, 1<<20)
	switch {
	case errors.Is(err, confined.ErrBusy):
		return nil, ErrBusy
	case errors.Is(err, confined.ErrTimeout):
		return nil, ErrTimeout
	case err != nil:
		return nil, err
	}
	var rep report
	if jerr := json.Unmarshal(res.Stdout, &rep); jerr != nil {
		// No report: the process was killed (memory limit) or crashed.
		return nil, &Error{Message: "the picture could not be processed (the engine stopped: " + exitText(res) + ")"}
	}
	if !rep.OK {
		return &rep, &Error{Message: rep.Error}
	}
	return &rep, nil
}

func exitText(r *confined.Result) string {
	if r.Stderr != "" {
		return r.Stderr
	}
	if r.Exit != nil {
		return r.Exit.Error()
	}
	return "no answer"
}

// Info describes a picture.
func (e *Engine) Info(ctx context.Context, src io.Reader) (PictureInfo, error) {
	j, err := e.newJob()
	if err != nil {
		return PictureInfo{}, err
	}
	defer j.Close()
	if err := j.stage(src); err != nil {
		return PictureInfo{}, err
	}
	rep, err := j.run(ctx, map[string]any{"cmd": "info"})
	if err != nil {
		return PictureInfo{}, err
	}
	if rep.Info == nil {
		return PictureInfo{}, &Error{Message: "no description came back"}
	}
	in := rep.Info.PictureInfo
	in.ColorProfile = rep.Info.ColorProfile
	if c := rep.Info.Camera; c != nil {
		in.Camera = &Camera{Make: c.Make, Model: c.Model, Lens: c.Lens, Taken: c.Taken, Exposure: c.Exposure,
			FNumber: c.FNumber, ISO: c.ISO, FocalMM: c.FocalMM, Location: c.Location}
	}
	return in, nil
}

// Thumbnail makes an upright copy that fits maxW x maxH (never enlarged),
// as JPEG, or PNG when it has transparency.
func (e *Engine) Thumbnail(ctx context.Context, src io.Reader, maxW, maxH int) ([]byte, string, error) {
	j, err := e.newJob()
	if err != nil {
		return nil, "", err
	}
	defer j.Close()
	if err := j.stage(src); err != nil {
		return nil, "", err
	}
	rep, err := j.run(ctx, map[string]any{"cmd": "thumbnail", "max_width": maxW, "max_height": maxH, "output": map[string]any{"name": "out"}})
	if err != nil {
		return nil, "", err
	}
	data, err := j.ReadFile("out")
	if err != nil {
		return nil, "", err
	}
	return data, rep.Output.Mime, nil
}

// Result is a rendered picture, in its job's folder until Close.
type Result struct {
	*os.File
	Mime   string
	Width  int
	Height int
	Size   int64
	// Quality is what a size limit (Output.MaxBytes) chose; 0 otherwise.
	Quality int
	Timing  Timing
	job     *job
}

// Close closes the file and removes the job's folder.
func (r *Result) Close() error {
	_ = r.File.Close()
	return r.job.Close()
}

// Pictures gives the bytes of watermark pictures by file id (the caller
// reads them as the person, so permissions apply).
type Pictures func(ctx context.Context, id int64) (io.ReadCloser, error)

// Render applies a recipe to a picture. SVG layers are sanitised here,
// so no caller can hand the engine an unsafe one. svgWidth, for an SVG
// source, is the width to draw it at (0: its own size).
func (e *Engine) Render(ctx context.Context, src io.Reader, rec Recipe, pics Pictures, svgWidth int) (*Result, error) {
	if err := rec.Validate(); err != nil {
		return nil, fault.Invalid("bad_recipe", err.Error())
	}
	j, err := e.newJob()
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = j.Close()
		}
	}()
	if err := j.stage(src); err != nil {
		return nil, err
	}
	ops := make([]map[string]any, 0, len(rec.Ops))
	for i, o := range rec.Ops {
		m, err := j.engineOp(ctx, i, o, pics)
		if err != nil {
			return nil, err
		}
		ops = append(ops, m)
	}
	q := rec.Output.Quality
	if q == 0 {
		q = 85
	}
	meta := rec.Output.Metadata
	if meta == "" {
		meta = KeepAll
	}
	out := map[string]any{"name": "out", "format": rec.Output.Format, "quality": q, "metadata": meta, "srgb": rec.Output.SRGB}
	if rec.Output.MaxBytes > 0 {
		out["max_bytes"] = rec.Output.MaxBytes
	}
	spec := map[string]any{"cmd": "render", "ops": ops, "output": out}
	if rec.StillOnly {
		spec["still_only"] = true
	}
	if svgWidth > 0 {
		spec["svg_width"] = svgWidth
	}
	rep, err := j.run(ctx, spec)
	if err != nil {
		return nil, err
	}
	f, err := j.Open("out")
	if err != nil {
		return nil, err
	}
	ok = true
	return &Result{File: f, Mime: rep.Output.Mime, Width: rep.Output.Width, Height: rep.Output.Height, Size: rep.Output.Bytes, Quality: rep.Output.Quality, Timing: rep.Timing, job: j}, nil
}

// engineOp writes one operation in the engine's form, putting its files
// (layers, watermark pictures) into the folder.
func (j *job) engineOp(ctx context.Context, i int, o Op, pics Pictures) (map[string]any, error) {
	switch o.Op {
	case OpRotate:
		return map[string]any{"op": o.Op, "turns": o.Turns}, nil
	case OpFlip:
		return map[string]any{"op": o.Op, "axis": o.Axis}, nil
	case OpStraighten:
		return map[string]any{"op": o.Op, "degrees": o.Degrees}, nil
	case OpAngle:
		return map[string]any{"op": o.Op, "degrees": o.Degrees, "fill": fillOr(o.Fill)}, nil
	case OpCrop:
		return map[string]any{"op": o.Op, "x": o.X, "y": o.Y, "w": o.W, "h": o.H}, nil
	case OpAdjust:
		a := o.Adjust
		return map[string]any{"op": o.Op, "exposure": a.Exposure, "contrast": a.Contrast, "highlights": a.Highlights,
			"shadows": a.Shadows, "saturation": a.Saturation, "warmth": a.Warmth, "sharpness": a.Sharpness}, nil
	case OpRedact:
		c := o.Color
		if c == "" {
			c = "#000000"
		}
		return map[string]any{"op": o.Op, "rects": o.Rects, "color": c}, nil
	case OpOverlay:
		clean, _, err := svgsafe.Clean([]byte(o.Layer))
		if err != nil {
			return nil, fault.Invalid("bad_layer", "The drawing layer is not a valid SVG")
		}
		name := "layer" + strconv.Itoa(i) + ".svg"
		if err := j.PutBytes(name, clean); err != nil {
			return nil, err
		}
		return map[string]any{"op": o.Op, "file": name}, nil
	case OpWatermark:
		w := o.Watermark
		m := map[string]any{"op": o.Op, "anchor": w.Anchor, "size": w.Size, "opacity": w.Opacity}
		if w.Color != "" {
			m["color"] = w.Color
		}
		if w.Text != "" {
			m["text"] = w.Text
			return m, nil
		}
		if pics == nil {
			return nil, fault.Invalid("bad_watermark", "A picture watermark needs a picture")
		}
		r, err := pics(ctx, w.File)
		if err != nil {
			return nil, err
		}
		defer r.Close()
		name := "mark" + strconv.Itoa(i)
		if err := j.Put(name, r, j.e.cfg.MaxInput); err != nil {
			return nil, err
		}
		m["file"] = name
		return m, nil
	case OpResize:
		fit := o.Fit
		if fit == "" {
			fit = FitInside
		}
		m := map[string]any{"op": o.Op, "fit": fit, "no_enlarge": o.NoEnlarge, "sharpen": o.Sharpen}
		for k, v := range map[string]int{"width": o.Width, "height": o.Height, "long_side": o.LongSide} {
			if v > 0 {
				m[k] = v
			}
		}
		if o.Percent > 0 {
			m["percent"] = o.Percent
		}
		if o.Position != "" {
			m["position"] = o.Position
		}
		if o.Fill != "" {
			m["fill"] = o.Fill
		}
		return m, nil
	case OpPad:
		m := map[string]any{"op": o.Op, "ratio_w": o.RatioW, "ratio_h": o.RatioH, "fill": fillOr(o.Fill)}
		if o.Position != "" {
			m["position"] = o.Position
		}
		return m, nil
	case OpBorder:
		return map[string]any{"op": o.Op, "size": o.Border, "fill": fillOr(o.Fill)}, nil
	}
	return nil, fmt.Errorf("imageops: unknown operation %q", o.Op)
}

// fillOr is a fill colour, white when none was given.
func fillOr(c string) string {
	if c == "" {
		return "#ffffff"
	}
	return c
}

// Strip removes the place (what "location") or every detail but the
// colour profile (what "all") from a JPEG, PNG or WebP without touching
// its pixels.
func (e *Engine) Strip(ctx context.Context, src io.Reader, what string) (*Result, error) {
	if what != "location" && what != "all" {
		return nil, fault.Invalid("bad_strip", `strip is "location" or "all"`)
	}
	j, err := e.newJob()
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = j.Close()
		}
	}()
	if err := j.stage(src); err != nil {
		return nil, err
	}
	rep, err := j.run(ctx, map[string]any{"cmd": "metadata", "strip": what, "output": map[string]any{"name": "out"}})
	if err != nil {
		return nil, err
	}
	f, err := j.Open("out")
	if err != nil {
		return nil, err
	}
	ok = true
	return &Result{File: f, Mime: rep.Output.Mime, Width: rep.Output.Width, Height: rep.Output.Height, Size: rep.Output.Bytes, Timing: rep.Timing, job: j}, nil
}

// Sandbox runs a tiny job and returns which confinement held
// ("seccomp+landlock"), for the startup log and the tests.
func (e *Engine) Sandbox(ctx context.Context) (string, error) {
	j, err := e.newJob()
	if err != nil {
		return "", err
	}
	defer j.Close()
	// A 1 x 1 PNG.
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\xff\xff?\x00\x05\xfe\x02\xfe\xa7\x35\x81\x84\x00\x00\x00\x00IEND\xaeB`\x82")
	if err := j.PutBytes("in", png); err != nil {
		return "", err
	}
	rep, err := j.run(ctx, map[string]any{"cmd": "info"})
	if err != nil {
		return "", err
	}
	return rep.Sandbox, nil
}
