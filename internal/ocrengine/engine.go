// Package ocrengine runs Hearth's text recognition helper, hearth-ocr
// (ocr/ in this repository: PaddleOCR's PP-OCRv6 models on ONNX Runtime
// through oar-ocr), for everything that reads words from pictures: the
// content index's background recognition of scans and photos
// (internal/ocrtext) and the PDF workspace's Recognise text
// (internal/pdfops), whose words the PDF engine lays as the invisible
// text layer (decisions.md, "Text recognition on PP-OCR").
//
// Each reading is one short-lived process in a folder of its own, run by
// internal/confined as the other engines are: no part of Hearth's
// environment, its memory and file-size limits set by hearth-jail's
// limits-only mode before its first instruction, and the helper confines
// itself (Landlock, seccomp) once its models are loaded. The pictures are
// copied in, the answer comes back as JSON lines (protocol.go), and the
// folder is removed afterwards. A crash or a hostile picture costs one
// reading, never the server.
//
// Why a process of its own and not part of the PDF engine: ONNX Runtime
// is C++ built for glibc, and the PDF engine is a static musl program;
// the helper is the one program in the image that needs the C library
// (the image's base is distroless/cc for it).
package ocrengine

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"hearth/internal/confined"
	"hearth/internal/fault"
)

// Model is one of the helper's model sizes.
type Model string

// The models (decisions.md, "Text recognition on PP-OCR", for the
// evaluation): small reads; tiny stands in while the server is busy.
const (
	// Small: character errors 4.1 % on the 200-page evaluation, about
	// 1 GB a page.
	Small Model = "small"
	// Tiny: 4.7 %, about 0.5 GB, twice as fast.
	Tiny Model = "tiny"
)

// Config is the helper's deploy settings (config.OCR).
type Config struct {
	// Path to hearth-ocr. Empty: New returns nil (no recognition).
	Path string
	// ModelsDir holds a folder per model (small, tiny).
	ModelsDir string
	// Limiter is the jail program that sets the limits before the helper
	// starts (confined.Config.Limiter).
	Limiter string
	// Workers is how many readings run at once.
	Workers int
	// Threads is the cores one reading uses.
	Threads int
	// Timeout is one reading's limit.
	Timeout time.Duration
	// MemoryMB is one reading's memory limit (confined.Config.MemoryMB).
	MemoryMB int
	// WorkDir is where job folders are made ("" the system's temp dir).
	WorkDir string
	// Idle runs every reading at the idle priority; Background sets it.
	Idle bool
	// Tiny says when the tiny model reads instead of small (choose.go).
	Tiny Thresholds
	// Load is what Tiny is judged on (jobs.ProcLoad); nil: always small.
	Load Pressure
}

// Engine runs readings. A nil *Engine means there is no recognition on
// this server: Read refuses with ErrOff.
type Engine struct {
	cfg    Config
	runner *confined.Runner
}

// ErrOff is the answer when no helper is configured.
var ErrOff = fault.New(503, "ocr_off", "Text recognition is not set up on this server")

// ErrBusy is the answer when a reading waited for a free slot past its
// context.
var ErrBusy = fault.New(503, "ocr_busy", "Text recognition is busy; try again in a moment")

// New checks the program exists and returns the engine, or nil when
// cfg.Path is empty.
func New(cfg Config) (*Engine, error) {
	if cfg.Path == "" {
		return nil, nil
	}
	if cfg.ModelsDir == "" {
		return nil, errors.New("ocrengine: the models' folder is required")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 5 * time.Minute
	}
	cfg.Threads = max(cfg.Threads, 1)
	// The pictures go in as files, the answer comes out on stdout: the
	// helper writes nothing of its own, so a small file limit is a wall.
	r, err := confined.New(confined.Config{Path: cfg.Path, Workers: cfg.Workers, Timeout: cfg.Timeout, MemoryMB: cfg.MemoryMB,
		FileMB: 16, Limiter: cfg.Limiter, WorkDir: cfg.WorkDir, Prefix: "hearth-ocr-", Idle: cfg.Idle})
	if err != nil {
		return nil, fmt.Errorf("ocrengine: %w", err)
	}
	return &Engine{cfg: cfg, runner: r}, nil
}

// backgroundThreads is how many cores a background reading uses: idle
// priority already keeps it off a person's processors, and two keep its
// memory and the machine's caches modest (the evaluation's speeds were
// measured at four on the test machine; docs/performance.md has both).
const backgroundThreads = 2

// Background is the same helper for work nobody waits on (the content
// index's recognition): one reading at a time in a slot of its own, at
// the idle priority, so it never takes a person's place or processor.
// Nil stays nil, as does a helper whose program has gone.
func (e *Engine) Background() *Engine {
	if e == nil {
		return nil
	}
	cfg := e.cfg
	cfg.Workers, cfg.Idle, cfg.Threads = 1, true, backgroundThreads
	bg, err := New(cfg)
	if err != nil {
		return nil
	}
	return bg
}

// Picture is one picture to read: its bytes (PNG or JPEG; the helper
// also reads TIFF, GIF, BMP and WebP) and the extension it is stored
// under in the job's folder.
type Picture struct {
	Data []byte
	Ext  string
}

// maxAnswer bounds what is read back: a page's words with their boxes
// are a few hundred kilobytes at most.
const maxAnswer = 64 << 20

// Read reads the pictures with the model, in one process (the models
// load once), and returns a page for each, in order; a picture the
// helper could not read is its page's Err. A process that could not run,
// timed out or crashed is the error.
func (e *Engine) Read(ctx context.Context, model Model, pics []Picture) ([]Page, error) {
	if e == nil {
		return nil, ErrOff
	}
	if model != Small && model != Tiny {
		return nil, fmt.Errorf("ocrengine: unknown model %q", model)
	}
	if len(pics) == 0 {
		return nil, nil
	}
	d, err := e.runner.NewDir()
	if err != nil {
		return nil, fmt.Errorf("ocrengine: %w", err)
	}
	defer d.Close()
	args := []string{"read", "--models", e.cfg.ModelsDir, "--model", string(model), "--threads", strconv.Itoa(e.cfg.Threads)}
	names := make([]string, len(pics))
	for i, p := range pics {
		ext := p.Ext
		if ext == "" {
			ext = "png"
		}
		names[i] = "p" + strconv.Itoa(i+1) + "." + ext
		if err := d.PutBytes(names[i], p.Data); err != nil {
			return nil, err
		}
	}
	res, err := e.runner.Run(ctx, d, append(args, names...), nil, maxAnswer)
	switch {
	case errors.Is(err, confined.ErrBusy):
		return nil, ErrBusy
	case errors.Is(err, confined.ErrTimeout):
		return nil, fault.New(504, "ocr_timeout", "Reading the text took too long")
	case err != nil:
		return nil, err
	}
	pages, perr := decode(res.Stdout, names, model)
	if res.Exit != nil || perr != nil {
		return nil, fmt.Errorf("ocrengine: the helper stopped (%v, %v): %s", res.Exit, perr, res.Stderr)
	}
	return pages, nil
}
