// Package pdfengine runs Hearth's PDF engine, hearth-pdf (pdf/ in this
// repository: PdfCraft's tools plus PAdES signing), for everything that
// changes or inspects a PDF on the server: page edits, merging and
// splitting, compression, redaction, OCR, forms, comparison, conversion,
// signing and verifying.
//
// Each job is one short-lived process in a folder of its own, run by
// internal/confined (no environment, limits on time, memory and
// number at once): the files it needs are copied in (Job.Put), its steps
// go to the process as JSON, its report comes back as JSON, and the
// folder is removed when the job is closed. The process is told to work
// only in that folder (`--root`). A crash or a hostile file costs one
// job, never the server.
//
// Why a process and not a library: the engine is Rust (docs/decisions.md,
// "PDF engine"); a separate process keeps Hearth's binary pure Go and
// static, and makes the limits real.
package pdfengine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"hearth/internal/confined"
	"hearth/internal/fault"
)

// Config is the engine's deploy settings (config.PDF).
type Config struct {
	// Path to hearth-pdf. Empty: New returns nil (PDF tools off).
	Path string
	// ModelsDir holds the OCR models; empty: OCR is unavailable.
	ModelsDir string
	// FontsDir holds the fonts drawn appearances use for text beyond
	// Western European (SignatureFonts); empty: Latin, Greek and Cyrillic
	// only.
	FontsDir string
	// ServerFontsDir holds complete faces of fonts PDFs name (the Office
	// core fonts on the live server): an edit of a subset font writes the
	// letters the subset lacks in the complete face of that same font
	// (pdf/src/main.rs, HEARTH_PDF_SERVER_FONTS). Empty: none.
	ServerFontsDir string
	// Workers is how many jobs run at once.
	Workers int
	// Timeout is one job's limit.
	Timeout time.Duration
	// MemoryMB is one job's memory limit (confined.Config.MemoryMB).
	MemoryMB int
	// Limiter is the jail program (cmd/hearth-jail) that sets the
	// limits before the engine starts (confined.Config.Limiter).
	Limiter string
	// TSA is the timestamp authority's URL for signatures ("" none).
	TSA string
	// WorkDir is where job folders are made ("" the system's temp dir).
	WorkDir string
	// Idle runs every job at the idle priority (confined.Config.Idle);
	// Background sets it.
	Idle bool
	// Threads caps the threads a job's text recognition uses (0: one a
	// processor, the engine's own choice); Background sets it.
	Threads int
}

// Engine runs jobs. A nil *Engine means the PDF tools are off: Enabled
// says so, and every other method refuses with ErrOff.
type Engine struct {
	cfg    Config
	runner *confined.Runner
	// serverFonts indexes cfg.ServerFontsDir on first use (serverfonts.go).
	serverFonts *serverFonts
}

// ErrOff is the answer when no engine is configured.
var ErrOff = fault.New(503, "pdf_off", "The PDF tools are not set up on this server")

// ErrBusy is the answer when a job waited for a free slot past its context.
var ErrBusy = fault.New(503, "pdf_busy", "The PDF tools are busy; try again in a moment")

// New checks the program exists and returns the engine, or nil when
// cfg.Path is empty.
func New(cfg Config) (*Engine, error) {
	if cfg.Path == "" {
		return nil, nil
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 5 * time.Minute
	}
	var env []string
	if cfg.ModelsDir != "" {
		env = append(env, "PDFCRAFT_MODELS="+cfg.ModelsDir)
	}
	if cfg.FontsDir != "" {
		env = append(env, "HEARTH_PDF_FONTS="+cfg.FontsDir)
	}
	if cfg.ServerFontsDir != "" {
		env = append(env, "HEARTH_PDF_SERVER_FONTS="+cfg.ServerFontsDir)
	}
	if cfg.Threads > 0 {
		// The recognition models run on rayon's pool, one thread a
		// processor unless told.
		env = append(env, "RAYON_NUM_THREADS="+strconv.Itoa(cfg.Threads))
	}
	r, err := confined.New(confined.Config{Path: cfg.Path, Workers: cfg.Workers, Timeout: cfg.Timeout, MemoryMB: cfg.MemoryMB,
		Limiter: cfg.Limiter, Env: env, WorkDir: cfg.WorkDir, Prefix: "hearth-pdf-", Idle: cfg.Idle})
	if err != nil {
		return nil, fmt.Errorf("pdfengine: %w", err)
	}
	return &Engine{cfg: cfg, runner: r, serverFonts: &serverFonts{}}, nil
}

// Separate is the same engine with slots of its own (workers jobs at
// once): work nobody is waiting on to finish an edit (the analysis of
// what a PDF asks for) runs there, so it never holds up the person's own
// tools. Its jobs may use analysisMemoryMB, more than an edit's: the
// analysis reads scanned pages with the engine's text recognition. Nil
// stays nil; so does an engine whose program has gone since it was made
// (New checks it again).
func (e *Engine) Separate(workers int) *Engine {
	if e == nil {
		return nil
	}
	cfg := e.cfg
	cfg.Workers = workers
	if cfg.MemoryMB > 0 {
		cfg.MemoryMB = max(cfg.MemoryMB, analysisMemoryMB)
	}
	sep, err := New(cfg)
	if err != nil {
		return nil
	}
	return sep
}

// analysisMemoryMB is the least memory (RLIMIT_DATA) an analysis job
// gets. The engine's recognition (ocrs) of one scanned letter-size page
// reached 2,126 to 3,151 MB of data (1.2 to 2.0 GB resident) on the AMD
// EPYC test machine, at 200 dpi as at 300 (2026-12-05): past the
// default 1,536 MB, so the engine stopped and a scanned contract showed
// no place to sign (pdfops TestDetectScannedContract). One analysis runs
// at a time (Separate(1)), so the cap adds at most this to the
// container's peak. It goes when the analysis moves to hearth-ocr
// (docs/todo.md).
const analysisMemoryMB = 4096

// backgroundThreads is how many threads a background job's recognition
// uses: idle priority already keeps it off a person's processors, and
// a few threads keep its memory and the machine's caches modest. Measured
// on a scanned A4 page (2026-11-27): 4.6 s with a thread a processor,
// about the same with two, as the models' work is mostly one long chain.
const backgroundThreads = 2

// Background is the same engine for work nobody waits on (the content
// index's text recognition): one job at a time in a slot of its own, so
// it never takes a person's place in the PDF tools, at the idle priority
// (confined.Config.Idle), so it never takes their processor time. Nil
// stays nil, as does an engine whose program has gone.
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

// Enabled reports whether PDF tools are available.
func (e *Engine) Enabled() bool { return e != nil }

// OCR reports whether text recognition is available (models installed).
func (e *Engine) OCR() bool { return e != nil && e.cfg.ModelsDir != "" }

// TSA is the timestamp authority signatures use ("" none).
func (e *Engine) TSA() string {
	if e == nil {
		return ""
	}
	return e.cfg.TSA
}

// Step is one engine tool call: Tool is a PdfCraft automation tool (see
// `hearth-pdf tools`) or hearth_sign / hearth_dss; paths inside Args are
// relative to the job folder. Out, for page_render, is where the picture
// is written.
type Step struct {
	Tool string         `json:"tool"`
	Args map[string]any `json:"args"`
	Out  string         `json:"out,omitempty"`
}

// StepResult is one step's outcome as the engine reports it.
type StepResult struct {
	Step   int               `json:"step"`
	Tool   string            `json:"tool"`
	Status string            `json:"status"` // ok, error, skipped
	Result []json.RawMessage `json:"result,omitempty"`
	Error  string            `json:"error,omitempty"`
}

// Report is a whole job's outcome.
type Report struct {
	OK    bool         `json:"ok"`
	Steps []StepResult `json:"steps"`
}

// First decodes the first value step i (0-based) returned into v.
func (r *Report) First(i int, v any) error {
	if i >= len(r.Steps) || len(r.Steps[i].Result) == 0 {
		return fmt.Errorf("pdfengine: step %d returned nothing", i+1)
	}
	return json.Unmarshal(r.Steps[i].Result[0], v)
}

// StepError is a job whose step failed: the engine's message, which says
// what was wrong with the document or the request in plain words.
type StepError struct {
	Tool    string
	Message string
}

func (e *StepError) Error() string { return fmt.Sprintf("pdf %s: %s", e.Tool, e.Message) }

// Fault turns a StepError into the API's 422 with the engine's message
// (minus the "step n (tool): " prefix), so people see why.
func (e *StepError) Fault() error {
	msg := e.Message
	if i := strings.Index(msg, "): "); i >= 0 && strings.HasPrefix(msg, "step ") {
		msg = msg[i+3:]
	}
	return fault.New(422, "pdf_failed", msg)
}

// Job is one job's folder (Put, PutBytes, Open, ReadFile and List come
// from confined.Dir).
type Job struct {
	e *Engine
	*confined.Dir
}

// NewJob makes an empty job folder; Close removes it.
func (e *Engine) NewJob() (*Job, error) {
	if e == nil {
		return nil, ErrOff
	}
	d, err := e.runner.NewDir()
	if err != nil {
		return nil, fmt.Errorf("pdfengine: %w", err)
	}
	return &Job{e: e, Dir: d}, nil
}

// Put writes r to name in the folder (at most limit bytes; -1 none).
func (j *Job) Put(name string, r io.Reader, limit int64) error {
	err := j.Dir.Put(name, r, limit)
	if errors.Is(err, confined.ErrTooLarge) {
		return fault.New(413, "too_large", "The file is too large for the PDF tools")
	}
	return err
}

// PutBytes writes data to name.
func (j *Job) PutBytes(name string, data []byte) error {
	return j.Put(name, bytes.NewReader(data), -1)
}

// maxReport bounds what is read back from the engine: answers are JSON
// summaries, never file contents.
const maxReport = 32 << 20

// Run runs steps in the job's folder and returns the report. A step that
// failed comes back as *StepError (with the report); a process that could
// not run, timed out or crashed as an ordinary error.
func (j *Job) Run(ctx context.Context, steps []Step) (*Report, error) {
	script, err := json.Marshal(steps)
	if err != nil {
		return nil, err
	}
	res, err := j.e.runner.Run(ctx, j.Dir, []string{"run", "--root", j.Root()}, script, maxReport)
	switch {
	case errors.Is(err, confined.ErrBusy):
		return nil, ErrBusy
	case errors.Is(err, confined.ErrTimeout):
		return nil, fault.New(504, "pdf_timeout", "The PDF took too long to process")
	case err != nil:
		return nil, err
	}
	var rep Report
	if jerr := json.Unmarshal(res.Stdout, &rep); jerr != nil || len(rep.Steps) == 0 {
		return nil, fmt.Errorf("pdfengine: the engine stopped (%v): %s", res.Exit, res.Stderr)
	}
	if !rep.OK {
		for _, s := range rep.Steps {
			if s.Status == "error" {
				return &rep, &StepError{Tool: s.Tool, Message: s.Error}
			}
		}
		return &rep, errors.New("pdfengine: the job failed")
	}
	return &rep, nil
}
