// Package typst runs the Typst compiler on the server: a document from
// Files (its main .typ file and the files it uses) in, a PDF out.
//
// The compiler is typst's own release binary (pinned by version and
// checksum in the Dockerfile; docs/decisions.md, "Typst documents"). The
// browser's preview runs the same compiler version as WebAssembly with
// the same fonts (web/src/screens/files/typst), so the PDF matches what
// the person saw.
//
// A document is hostile input: Typst source can read files by path,
// loop and allocate. So each compile is one confined job
// (internal/confined): its own folder holding only the files the
// document uses, copied in from Files as the person (stage.go); no part
// of Hearth's environment; limits on memory, file size and time;
// a cap on compiles at once with a bounded wait; and the jail
// (confined.Jail): the kernel lets it read only its folder and the
// bundled fonts, and refuses every socket, so no package can be fetched
// and nothing on the network reached. Packages are off besides: the
// package folders point at nothing.
package typst

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"hearth/internal/confined"
	"hearth/internal/fault"
	"hearth/internal/typstpkg"
)

// Config is the engine's deploy settings (config.Typst).
type Config struct {
	// Path to the typst program. Empty: New returns nil (no export; the
	// browser's preview still works).
	Path string
	// Fonts is the folder of bundled fonts (typst/fonts in the repo):
	// the only fonts a document sees, here and in the browser.
	Fonts string
	// Jail is the jail program (cmd/hearth-jail) every compile runs in
	// (internal/confined). Required: without it nothing is compiled.
	Jail string
	// Workers is how many compiles run at once (the slots).
	Workers int
	// Wait is how long a compile waits for a slot before it is refused.
	Wait time.Duration
	// Threads is how many threads one compile uses (typst --jobs).
	Threads int
	// Timeout is one compile's limit.
	Timeout time.Duration
	// MemoryMB is one compile's memory limit (confined.Config.MemoryMB).
	MemoryMB int
	// MaxInput is the most a document and its files may hold, in bytes.
	MaxInput int64
	// MaxFiles is the most files a document may use.
	MaxFiles int
	// MaxOutput is the largest PDF written, in bytes.
	MaxOutput int64
	// WorkDir is where job folders are made ("" the system's temp dir).
	WorkDir string
	// AllFonts lets every compile read every bundled font (no choice per
	// document); for measuring the choice against.
	AllFonts bool
	// SharedFonts is the folder of fonts for everyone an admin added
	// (TYPST_SHARED_FONTS), each in a folder of its own named after it
	// (SharedFonts below); "" for none.
	SharedFonts string
	// Packages is Hearth's mirror of Typst Universe (internal/typstpkg);
	// nil: packages are off. A compile reads the mirror's unpacked folder
	// (the jail lets it read that and nothing else of the mirror); a
	// package not mirrored yet is fetched by the server before the
	// compile, never by the compile.
	Packages *typstpkg.Service
}

// Engine compiles documents. A nil *Engine means export is off: Enabled
// says so and Compile refuses with ErrOff.
type Engine struct {
	cfg    Config
	runner *confined.Runner
	// fonts are the bundled fonts' families and character maps, read once
	// (fonts.go), by family for FontsFor.
	fonts    []fontFile
	families map[string][]fontFile
	// alike is how alike each font is to each other for typst's fallback
	// (docfonts.go), worked out on first use.
	alike     [][]likeness
	alikeOnce sync.Once
	// namedFonts keeps the fonts named symbols and math letters need,
	// per set of kept families (docfonts.go).
	namedFonts sync.Map
}

// Refusals, in words for people. The limits' own figures are filled in
// by the engine (limitErr), so a refusal says which limit and how much.
var (
	ErrOff  = fault.New(503, "typst_off", "Typst export is not set up on this server")
	ErrBusy = fault.New(503, "typst_busy", "Typst is busy with other documents; try again in a moment")
)

// New checks the program and the fonts and returns the engine, or nil
// when cfg.Path is empty.
func New(cfg Config) (*Engine, error) {
	if cfg.Path == "" {
		return nil, nil
	}
	if st, err := os.Stat(cfg.Fonts); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("typst: the fonts folder %q is required", cfg.Fonts)
	}
	if cfg.MaxInput <= 0 || cfg.MaxOutput <= 0 || cfg.MaxFiles <= 0 || cfg.Threads <= 0 || cfg.MemoryMB <= 0 {
		return nil, errors.New("typst: MaxInput, MaxOutput, MaxFiles, Threads and MemoryMB are required")
	}
	// Which fonts a compile may read is the compile's (CompileWith): all
	// of the folder, or the files Options.Fonts names.
	r, err := confined.New(confined.Config{Path: cfg.Path, Workers: cfg.Workers, Wait: cfg.Wait, Timeout: cfg.Timeout,
		MemoryMB: cfg.MemoryMB, FileMB: int((cfg.MaxOutput + cfg.MaxInput) >> 20), WorkDir: cfg.WorkDir, Prefix: "hearth-typst-",
		Jail: &confined.Jail{Program: cfg.Jail}})
	if err != nil {
		return nil, fmt.Errorf("typst: %w", err)
	}
	if cfg.SharedFonts != "" {
		if err := os.MkdirAll(cfg.SharedFonts, 0o755); err != nil {
			return nil, fmt.Errorf("typst: %w", err)
		}
	}
	fonts, err := loadFonts(cfg.Fonts)
	if err != nil {
		return nil, err
	}
	fams := map[string][]fontFile{}
	for _, f := range fonts {
		fams[f.family] = append(fams[f.family], f)
	}
	e := &Engine{cfg: cfg, runner: r, fonts: fonts, families: fams}
	// The choice for the common case (the default fonts, math and named
	// symbols) is worked out now, not in a person's first export.
	e.FontsForDocument([]string{"$x$"})
	return e, nil
}

// bundled says whether name is a font file of the bundled folder.
func (e *Engine) bundled(name string) bool {
	for _, f := range e.fonts {
		if f.name == name {
			return true
		}
	}
	return false
}

// sharedFontDirs are the folders of the fonts for everyone, in the order
// of their names (each holds one font: typst reads a font folder's files
// in no fixed order, the folders in the order given).
func (e *Engine) sharedFontDirs() []string {
	names := e.SharedFonts()
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = filepath.Join(e.cfg.SharedFonts, n)
	}
	return out
}

// SharedFonts names the fonts for everyone, in name order.
func (e *Engine) SharedFonts() []string {
	if e == nil || e.cfg.SharedFonts == "" {
		return nil
	}
	ents, err := os.ReadDir(e.cfg.SharedFonts)
	if err != nil {
		return nil
	}
	var out []string
	for _, d := range ents {
		if d.IsDir() && IsFontFile(d.Name()) {
			if _, err := os.Stat(filepath.Join(e.cfg.SharedFonts, d.Name(), d.Name())); err == nil {
				out = append(out, d.Name())
			}
		}
	}
	return out
}

// FontOrder is the bundled fonts' file names in the order typst finds
// them (loadFonts), for the preview's font book.
func (e *Engine) FontOrder() []string {
	out := make([]string, len(e.fonts))
	for i, f := range e.fonts {
		out[i] = f.name
	}
	return out
}

// Enabled reports whether export is available.
func (e *Engine) Enabled() bool { return e != nil }

// Limits are the engine's limits, for docs/features.md's and the screens'
// figures.
func (e *Engine) Limits() Config { return e.cfg }

// Diagnostic is one error or warning, at its place in the source.
type Diagnostic struct {
	// File is the path inside the document's folder ("main.typ").
	File     string `json:"file"`
	Line     int    `json:"line" doc:"1-based"`
	Column   int    `json:"column" doc:"1-based"`
	Severity string `json:"severity" enum:"error,warning"`
	Message  string `json:"message"`
}

// CompileError is a document typst refused: its diagnostics say where
// and why.
type CompileError struct{ Diagnostics []Diagnostic }

func (e *CompileError) Error() string {
	if len(e.Diagnostics) == 0 {
		return "typst: the document did not compile"
	}
	d := e.Diagnostics[0]
	return fmt.Sprintf("typst: %s:%d:%d: %s", d.File, d.Line, d.Column, d.Message)
}

// Fault turns it into the API's 422, with the diagnostics as details.
func (e *CompileError) Fault() error {
	msg := "The document has errors"
	if len(e.Diagnostics) > 0 {
		d := e.Diagnostics[0]
		msg = fmt.Sprintf("%s, line %d: %s", d.File, d.Line, d.Message)
	}
	return fault.Invalid("typst_error", msg).With(e.Diagnostics)
}

// Result is a compiled PDF.
type Result struct {
	PDF []byte
	// Files are an export's other files: a PNG or SVG a page, or the one
	// HTML file, in page order (Options.Format).
	Files    []Page
	Pages    int
	Warnings []Diagnostic
	// Staged is how many files the document used; Input their bytes.
	Staged int
	Input  int64
	// Took is the compiler's own time (staging excluded).
	Took time.Duration
}

// limitErr is a refusal naming a limit and its figure.
func limitErr(status int, code, format string, a ...any) error {
	return fault.New(status, code, fmt.Sprintf(format, a...))
}

func (e *Engine) timeoutErr() error {
	return limitErr(504, "typst_timeout", "The document took longer than %d s to compile", int(e.cfg.Timeout.Seconds()))
}
func (e *Engine) memoryErr() error {
	return limitErr(422, "typst_memory", "The document needs more than %d MB of memory", e.cfg.MemoryMB)
}
func (e *Engine) inputErr() error {
	return limitErr(413, "typst_input", "The document and the files it uses are over %d MB", e.cfg.MaxInput>>20)
}
func (e *Engine) filesErr() error {
	return limitErr(413, "typst_files", "The document uses more than %d files", e.cfg.MaxFiles)
}
func (e *Engine) outputErr() error {
	return limitErr(413, "typst_output", "The PDF would be over %d MB", e.cfg.MaxOutput>>20)
}

// Where a job keeps things, inside its folder: the document's files
// under doc/ (typst's root), the PDF beside it, and an empty folder for
// packages so none is ever found.
const (
	docDir   = "doc"
	outName  = "out.pdf"
	noneDir  = "none"
	maxRound = 4
)

// Options are a compile's choices beyond the document itself.
type Options struct {
	// Standards are the PDF standards typst enforces (its --pdf-standard:
	// "a-3u", "ua-1"...); typst refuses a document that cannot meet them.
	// Hearth's own records ask for PDF/A; people's documents ask for none.
	Standards []string
	// Fonts, when not nil, are the only bundled font files (names in the
	// fonts folder, from FontsFor) the compile can read: typst finds the
	// rest unreadable and skips them, which saves reading them. nil: all.
	// People's documents use all; their text is not known beforehand.
	Fonts []string
	// Format is what typst writes: "pdf" (or ""), "png", "svg" or "html"
	// (typst's own exports only, Maintainer 2026-11-25; HTML is typst's
	// experimental feature, turned on for that export alone). PNG and
	// SVG are one file a page.
	Format string
	// PPI is the PNG's pixels per inch (typst's default 144 when 0).
	PPI int
}

// Page is one file of an export in pictures: its name and bytes.
type Page struct {
	Name string
	Data []byte
}

// Compile compiles the document main (a path inside src's folder) to a
// PDF. Files the document uses are copied in as it is found to need them
// (stage.go); a file it names that was not there yet is fetched and the
// compile run again, at most a few times.
func (e *Engine) Compile(ctx context.Context, src Source, main string) (*Result, error) {
	return e.CompileWith(ctx, src, main, Options{})
}

// standard is a PDF standard's name as typst takes it: a few letters,
// digits and hyphens, so a name can never be read as another argument.
var standard = regexp.MustCompile(`^[a-z0-9.-]{1,8}$`)

// CompileWith is Compile with options.
func (e *Engine) CompileWith(ctx context.Context, src Source, main string, opt Options) (*Result, error) {
	if e == nil {
		return nil, ErrOff
	}
	d, err := e.runner.NewDir()
	if err != nil {
		return nil, err
	}
	defer d.Close()
	st := &stager{e: e, dir: d, src: src, staged: map[string]bool{}, missing: map[typstpkg.Spec]error{}, root: d.Root()}
	if err := st.stageMain(ctx, main); err != nil {
		return nil, err
	}
	// The person's own fonts (fonts.go, OwnFonts): each in a folder of its
	// own, read after the bundled ones in the order of their names, as the
	// preview adds them.
	own, err := st.stageFonts(ctx)
	if err != nil {
		return nil, err
	}
	// Fonts for everyone: after the bundled ones, before the person's.
	shared := e.sharedFontDirs()
	if len(shared) > 0 {
		d.AllowRead(e.cfg.SharedFonts)
		own = append(shared, own...)
	}
	// Which fonts the compile may read: those named, or (a person's
	// document) those its files could need (docfonts.go), all of them
	// when that cannot be told. typst skips the files it cannot open.
	allowed := map[string]bool{}
	allFonts := false
	allow := func(names []string) error {
		if allFonts {
			return nil
		}
		if names == nil {
			allFonts = true
			d.AllowRead(e.cfg.Fonts)
			return nil
		}
		d.AllowList(e.cfg.Fonts)
		for _, f := range names {
			if !e.bundled(f) {
				return fmt.Errorf("typst: %q is not a bundled font", f)
			}
			if !allowed[f] {
				allowed[f] = true
				d.AllowRead(filepath.Join(e.cfg.Fonts, f))
			}
		}
		return nil
	}
	chooseFonts := func() []string {
		if opt.Fonts != nil {
			return opt.Fonts
		}
		// With the person's fonts, typst may fall back to one of them or to
		// any bundled font: all of them.
		if st.unread || e.cfg.AllFonts || len(own) > 0 {
			return nil
		}
		return e.FontsForDocument(st.texts)
	}
	if err := allow(chooseFonts()); err != nil {
		return nil, err
	}
	root := d.Root() + "/" + docDir
	pkgs := d.Root() + "/" + noneDir
	if e.cfg.Packages.Enabled() {
		// The packages the document imports are mirrored before the
		// compile; the compile only reads them.
		for _, sp := range st.packages {
			if err := e.cfg.Packages.Ensure(ctx, sp); err != nil {
				st.missing[sp] = err
			}
		}
		pkgs = e.cfg.Packages.Root()
		d.AllowRead(pkgs)
	}
	args := []string{"compile", "--root", root, "--font-path", e.cfg.Fonts}
	for _, dir := range own {
		args = append(args, "--font-path", dir)
	}
	args = append(args, "--ignore-system-fonts", "--ignore-embedded-fonts",
		"--package-path", pkgs, "--package-cache-path", d.Root()+"/"+noneDir,
		"--diagnostic-format", "short", "--jobs", strconv.Itoa(e.cfg.Threads))
	if len(opt.Standards) > 0 {
		for _, st := range opt.Standards {
			if !standard.MatchString(st) {
				return nil, fmt.Errorf("typst: %q is not a PDF standard's name", st)
			}
		}
		args = append(args, "--pdf-standard", strings.Join(opt.Standards, ","))
	}
	out := outName
	switch opt.Format {
	case "", "pdf":
	case "png", "svg":
		// One file a page, numbered (typst's template).
		out = "page-{0p}." + opt.Format
		args = append(args, "--format", opt.Format)
		if opt.Format == "png" && opt.PPI > 0 {
			args = append(args, "--ppi", strconv.Itoa(min(max(opt.PPI, 36), 600)))
		}
	case "html":
		out = "out.html"
		args = append(args, "--format", "html", "--features", "html")
	default:
		return nil, fmt.Errorf("typst: %q is not an export typst makes", opt.Format)
	}
	args = append(args, root+"/"+main, d.Root()+"/"+out)
	start := time.Now()
	for round := 1; ; round++ {
		res, err := e.runner.Run(ctx, d, args, nil, 1<<10)
		switch {
		case errors.Is(err, confined.ErrBusy):
			return nil, ErrBusy
		case errors.Is(err, confined.ErrTimeout):
			return nil, e.timeoutErr()
		case err != nil:
			return nil, err
		}
		diags := parseDiagnostics(res.Stderr, root, st.packageNote)
		// A bundled family the compile could not find was named at run
		// time: compile again with every font (docfonts.go).
		if !allFonts && opt.Fonts == nil && e.unknownBundled(diags) {
			_ = allow(nil)
			continue
		}
		if res.Exit == nil && opt.Format != "" && opt.Format != "pdf" {
			return e.collect(d, opt.Format, diags, st, start)
		}
		if res.Exit == nil {
			pdf, err := d.ReadFile(outName)
			if err != nil {
				return nil, err
			}
			if int64(len(pdf)) > e.cfg.MaxOutput {
				return nil, e.outputErr()
			}
			return &Result{PDF: pdf, Pages: PageCount(pdf), Warnings: diags, Staged: len(st.staged), Input: st.total, Took: time.Since(start)}, nil
		}
		if err := e.killed(res); err != nil {
			return nil, err
		}
		// Files it looked for and did not find, and packages it could not
		// find: fetch the ones that exist and try again.
		if round < maxRound {
			more, err := st.stageMissing(ctx, res.Stderr, root)
			if err != nil {
				return nil, err
			}
			if st.ensureMissing(ctx, res.Stderr) {
				more = true
			}
			if more {
				// Files staged now may hold characters the fonts chosen
				// so far lack.
				if err := allow(chooseFonts()); err != nil {
					return nil, err
				}
				continue
			}
		}
		if len(diags) == 0 {
			return nil, fmt.Errorf("typst: exited (%v): %s", res.Exit, firstLine(res.Stderr))
		}
		return nil, &CompileError{Diagnostics: errorsOnly(diags)}
	}
}

// unknownFamily is typst's warning for a family it has no font of.
var unknownFamily = regexp.MustCompile(`^unknown font family: (.+)$`)

// unknownBundled says whether typst missed a family the fonts folder has
// (it was not among the fonts chosen for the compile).
func (e *Engine) unknownBundled(ds []Diagnostic) bool {
	for _, d := range ds {
		if m := unknownFamily.FindStringSubmatch(d.Message); m != nil && len(e.families[strings.ToLower(strings.TrimSpace(m[1]))]) > 0 {
			return true
		}
	}
	return false
}

// collect reads an export's files (a picture a page, or the HTML), held
// together to the output limit.
func (e *Engine) collect(d *confined.Dir, format string, diags []Diagnostic, st *stager, start time.Time) (*Result, error) {
	prefix := "page-"
	if format == "html" {
		prefix = "out.html"
	}
	names, err := d.List(prefix)
	if err != nil {
		return nil, err
	}
	res := &Result{Warnings: diags, Staged: len(st.staged), Input: st.total}
	var total int64
	for _, n := range names {
		data, err := d.ReadFile(n)
		if err != nil {
			return nil, err
		}
		if total += int64(len(data)); total > e.cfg.MaxOutput {
			return nil, e.outputErr()
		}
		res.Files = append(res.Files, Page{Name: n, Data: data})
	}
	if format != "html" {
		res.Pages = len(res.Files)
	}
	res.Took = time.Since(start)
	return res, nil
}

// killed names the limit that stopped a compile, if one did: the address
// space (an allocation failed: Rust aborts), the file size (SIGXFSZ) or
// the jail itself failing to start.
func (e *Engine) killed(res *confined.Result) error {
	var ee interface{ Sys() any }
	if errors.As(res.Exit, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			switch ws.Signal() {
			case syscall.SIGXFSZ:
				return e.outputErr()
			case syscall.SIGABRT, syscall.SIGSEGV, syscall.SIGBUS:
				if strings.Contains(res.Stderr, "memory allocation") || ws.Signal() != syscall.SIGABRT {
					return e.memoryErr()
				}
			}
		}
	}
	if strings.Contains(res.Stderr, "memory allocation of") {
		return e.memoryErr()
	}
	if strings.HasPrefix(res.Stderr, "hearth-jail:") {
		return fmt.Errorf("typst: %s", firstLine(res.Stderr))
	}
	return nil
}

// diagLine is one line of typst's short diagnostics:
// "path:line:col: error: message".
var diagLine = regexp.MustCompile(`^(.+?):(\d+):(\d+): (error|warning): (.*)$`)

// parseDiagnostics reads typst's short diagnostics, with paths made
// relative to the document's folder. A package that could not be had is
// said plainly (note: packages off, not in Typst Universe, or why the
// mirror could not fetch it), never as typst's own download error (a
// TLS library's, refused by the jail), which says nothing to a person.
func parseDiagnostics(stderr, root string, note func(string) string) []Diagnostic {
	var out []Diagnostic
	for _, l := range strings.Split(stderr, "\n") {
		m := diagLine.FindStringSubmatch(strings.TrimSpace(l))
		if m == nil {
			continue
		}
		line, _ := strconv.Atoi(m[2])
		col, _ := strconv.Atoi(m[3])
		file := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(m[1], root), "/"), docDir+"/")
		msg := strings.ReplaceAll(m[5], root+"/", "")
		msg = strings.ReplaceAll(msg, root, "")
		if strings.Contains(msg, "package") && (strings.Contains(msg, "download") || strings.Contains(msg, "not found")) {
			msg = note(msg)
		}
		// typst counts columns from 0; people (and the API) from 1.
		out = append(out, Diagnostic{File: file, Line: line, Column: col + 1, Severity: m[4], Message: msg})
	}
	return out
}

func errorsOnly(ds []Diagnostic) []Diagnostic {
	var out []Diagnostic
	for _, d := range ds {
		if d.Severity == "error" {
			out = append(out, d)
		}
	}
	return out
}

// pagesTag is where typst writes the page count (its XMP metadata).
var pagesTag = regexp.MustCompile(`<xmpTPg:NPages>(\d+)</xmpTPg:NPages>`)

// PageCount is the number of pages typst wrote into pdf (its XMP
// metadata), 0 when it says none.
func PageCount(pdf []byte) int {
	if m := pagesTag.FindSubmatch(pdf); m != nil {
		n, _ := strconv.Atoi(string(m[1]))
		return n
	}
	return 0
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}
