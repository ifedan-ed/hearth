// Package onenote reads OneNote's own files (.one sections, .onepkg
// packages, OneDrive's notebook folders) by running hearth-onenote, the
// Rust program in the repository's onenote/ folder built to WebAssembly,
// inside wazero (docs/decisions.md, "OneNote's own files").
//
// The parser is a large body of code reading an undocumented-in-places
// binary format, fed with files from anyone with an account. So it runs
// confined: no file system, no network, no clock or environment worth the
// name; it sees only the bytes handed to it on standard input and can only
// write to standard output and standard error. Its memory, its running
// time and the size of what it writes are capped here, and one parse runs
// at a time, so a hostile or broken file costs at most one bounded run and
// ends in an error, never a crash or a hang of the server.
//
// The .wasm file is embedded from wasm/, where scripts/build-onenote.sh
// (or the Dockerfile's onenote stage) puts it. A server built without it
// says so when asked to read a OneNote file (ErrNotBuilt).
package onenote

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
)

//go:embed all:wasm
var wasmDir embed.FS

// wasmName is the built program inside wasm/.
const wasmName = "wasm/hearth-onenote.wasm"

// The sandbox's limits. They are properties of the importer, not
// settings: MaxInput is what one OneNote file may be (the parser holds it
// whole), the memory limit leaves room for that file unpacked (the Rust
// side refuses more than 512 MiB unpacked) and the parser's own
// structures, and MaxOutput bounds what comes back (the pictures and
// files the notebook holds, plus its text).
const (
	MaxInput  = 256 << 20
	MaxOutput = 640 << 20
	Timeout   = 2 * time.Minute
	maxStderr = 16 << 10
)

// limits are one engine's caps (tests make engines with small ones).
type limits struct {
	memory  uint32 // bytes, a multiple of 64 KiB
	timeout time.Duration
	output  int64
}

var defaultLimits = limits{memory: 1 << 30, timeout: Timeout, output: MaxOutput}

// Modes say what the input is.
const (
	ModeSection = "one"    // one .one file
	ModePackage = "onepkg" // a .onepkg cabinet
	ModeFolder  = "folder" // a notebook folder's files, framed (Frame)
)

var (
	// ErrNotBuilt: this server was built without the WebAssembly program.
	ErrNotBuilt = errors.New("this server was built without OneNote's file reader")
	// ErrTimeout: the parse ran out of time.
	ErrTimeout = errors.New("the file took too long to read")
	// ErrOutputTooLarge: the notebook holds more than MaxOutput.
	ErrOutputTooLarge = errors.New("the notebook holds too much to import at once")
)

// Error is a file the program refused, with its reason code (fail.rs:
// not_onenote, encrypted, package, too_large, empty, damaged).
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

// engine is the compiled program, made on first use: compiling takes
// about a second and some memory a server that never sees a OneNote file
// should not pay.
type engine struct {
	limits limits
	once   sync.Once
	rt     wazero.Runtime
	mod    wazero.CompiledModule
	err    error
	single chan struct{} // one parse at a time
}

var shared = newEngine(defaultLimits)

func newEngine(l limits) *engine {
	return &engine{limits: l, single: make(chan struct{}, 1)}
}

func (e *engine) start() error {
	e.once.Do(func() {
		bin, err := fs.ReadFile(wasmDir, wasmName)
		if err != nil {
			e.err = ErrNotBuilt
			return
		}
		ctx := context.Background()
		cfg := wazero.NewRuntimeConfig().
			WithMemoryLimitPages(e.limits.memory / 65536).
			// A run whose context ends (Timeout) is stopped where it is.
			WithCloseOnContextDone(true)
		rt := wazero.NewRuntimeWithConfig(ctx, cfg)
		if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
			e.err = fmt.Errorf("onenote: wasi: %w", err)
			return
		}
		mod, err := rt.CompileModule(ctx, bin)
		if err != nil {
			e.err = fmt.Errorf("onenote: compile: %w", err)
			return
		}
		e.rt, e.mod = rt, mod
	})
	return e.err
}

// Built says whether this server carries the program.
func Built() bool {
	_, err := fs.Stat(wasmDir, wasmName)
	return err == nil
}

// Read runs the program on one input of size bytes (at most MaxInput)
// and returns what it found. name is the file's name (a section is named
// after it). The caller closes the Result.
func Read(ctx context.Context, mode, name string, input io.Reader, size int64) (*Result, error) {
	return shared.read(ctx, mode, name, input, size)
}

func (e *engine) read(ctx context.Context, mode, name string, input io.Reader, size int64) (*Result, error) {
	if size > MaxInput {
		return nil, &Error{Code: "too_large", Message: fmt.Sprintf("the file is larger than %d MB", MaxInput>>20)}
	}
	if err := e.start(); err != nil {
		return nil, err
	}
	select {
	case e.single <- struct{}{}:
		defer func() { <-e.single }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	out, err := os.CreateTemp("", "hearth-onenote-*")
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			out.Close()
			os.Remove(out.Name())
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, e.limits.timeout)
	defer cancel()
	stdout := &capped{w: out, left: e.limits.output}
	var stderr bytes.Buffer
	cfg := wazero.NewModuleConfig().
		// Unnamed, so runs never clash on a module name.
		WithName("").
		WithArgs("hearth-onenote", mode, strconv.FormatInt(size, 10), name).
		WithStdin(io.LimitReader(input, size)).
		WithStdout(stdout).
		WithStderr(&capped{w: &stderr, left: maxStderr})
	mod, err := e.rt.InstantiateModule(ctx, e.mod, cfg)
	if mod != nil {
		mod.Close(context.Background())
	}
	if err := runError(err, stdout, stderr.String()); err != nil {
		return nil, err
	}
	res, err := open(out)
	if err != nil {
		return nil, err
	}
	keep = true
	return res, nil
}

// runError turns how the run ended into the error the importer shows.
func runError(err error, stdout *capped, stderr string) error {
	if stdout.over {
		return ErrOutputTooLarge
	}
	if err == nil {
		return nil
	}
	var exit *sys.ExitError
	if errors.As(err, &exit) {
		switch exit.ExitCode() {
		case 0:
			return nil
		case sys.ExitCodeDeadlineExceeded:
			return ErrTimeout
		case sys.ExitCodeContextCanceled:
			return context.Canceled
		case 2:
			code, msg, _ := strings.Cut(strings.TrimSpace(firstLine(stderr)), " ")
			return &Error{Code: code, Message: msg}
		}
	}
	// A trap: the program panicked (its hook wrote why) or ran out of
	// memory. Either way the file is one it cannot read.
	why := strings.TrimPrefix(strings.TrimSpace(firstLine(stderr)), "damaged ")
	if why == "" {
		why = err.Error()
	}
	return &Error{Code: "damaged", Message: why}
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// capped passes writes on until its budget is spent, then fails them
// (the program stops at its next write) and remembers it.
type capped struct {
	w    io.Writer
	left int64
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if int64(len(p)) > c.left {
		c.over = true
		return 0, errors.New("output limit reached")
	}
	c.left -= int64(len(p))
	return c.w.Write(p)
}
