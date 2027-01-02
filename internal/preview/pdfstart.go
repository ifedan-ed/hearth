package preview

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"

	"hearth/internal/confined"
)

// pdfStarter knows how PDF processes start on this machine: in the jail or
// not, and with PDFium's compiled code at hand. Found out once, with the
// first PDF, and shared by the Generators of the process that name the same
// jail: compiling PDFium takes a second or more and about 340 MB, which the
// tests paid for each of theirs.
type pdfStarter struct {
	// program is Hearth itself; the tests of the jail name another.
	program, jail string
	users         int

	once  sync.Once
	ready chan struct{}
	ctx   context.Context
	stop  context.CancelFunc

	// What was found out: the runner, the folder processes start in, which
	// stays empty, and the one with the compiled code (nil: there is none,
	// and every process compiles PDFium for itself).
	runner *confined.Runner
	dir    *confined.Dir
	code   *confined.Dir
	err    error
}

var (
	startersMu sync.Mutex
	starters   = map[string]*pdfStarter{}
)

// starterFor is the starter with this jail ("": none), given back with
// release.
func starterFor(jail string) *pdfStarter {
	startersMu.Lock()
	defer startersMu.Unlock()
	s := starters[jail]
	if s == nil {
		self, err := os.Executable()
		s = newStarter(self, jail)
		s.err = err
		starters[jail] = s
	}
	s.users++
	return s
}

func newStarter(program, jail string) *pdfStarter {
	s := &pdfStarter{program: program, jail: jail, ready: make(chan struct{})}
	s.ctx, s.stop = context.WithCancel(context.Background())
	return s
}

// release gives a starter back; the last one removes its folders.
func (s *pdfStarter) release() error {
	startersMu.Lock()
	defer startersMu.Unlock()
	if s.users--; s.users > 0 {
		return nil
	}
	if starters[s.jail] == s {
		delete(starters, s.jail)
	}
	s.stop()
	s.once.Do(func() { close(s.ready) })
	<-s.ready
	for _, d := range []*confined.Dir{s.dir, s.code} {
		if d != nil && d.Root() != "" {
			if err := d.Close(); err != nil {
				return err
			}
		}
	}
	return nil
}

// get waits until the starter knows, which goes on when ctx ends first: a
// small machine may need longer than one thumbnail has.
func (s *pdfStarter) get(ctx context.Context) error {
	s.once.Do(func() {
		go func() {
			defer close(s.ready)
			if s.err == nil {
				s.err = s.find()
			}
		}()
	})
	select {
	case <-s.ready:
		return s.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// command is a PDF process, to be started.
func (s *pdfStarter) command(ctx context.Context) *exec.Cmd {
	code := ""
	if s.code != nil {
		code = s.code.Root()
	}
	return s.runner.Command(ctx, s.dir, []string{workerArg, "serve", code})
}

// find tries the jail first.
func (s *pdfStarter) find() error {
	// Few processors: a PDF is read on one, and in the jail the process
	// cannot see how many it may use.
	// One arena: in a Hearth built with cgo the C library sets 64 MB of
	// addresses aside for every thread, which the bound counts.
	cfg := confined.Config{Path: s.program, Timeout: pdfCompile, Prefix: "hearth-pdfium-",
		Env: []string{"GOMAXPROCS=" + strconv.Itoa(min(runtime.GOMAXPROCS(0), 4)), "MALLOC_ARENA_MAX=1"}}
	if s.jail != "" {
		jailed := cfg
		jailed.Jail = &confined.Jail{Program: s.jail}
		err := s.try(jailed)
		if err == nil || s.ctx.Err() != nil {
			return err
		}
		slog.Warn("PDFs are read in a process without the jail", "err", err)
	}
	return s.try(cfg)
}

// try has a process started as cfg says compile PDFium into a folder among
// the temporary files (SCRATCH_DIR); an error says that the jail cannot
// start one. Never a process that reads PDFs: the others run what is in
// that folder, and may only read it.
func (s *pdfStarter) try(cfg confined.Config) error {
	r, err := confined.New(cfg)
	if err != nil {
		return err
	}
	dir, err := r.NewDir()
	if err != nil {
		if cfg.Jail != nil {
			return err // which needs a folder
		}
		dir = &confined.Dir{}
	}
	code, err := r.NewDir()
	if err == nil {
		var res *confined.Result
		res, err = r.Run(s.ctx, code, []string{workerArg, "compile", code.Root()}, nil, len(workerArg))
		if err == nil && res.Exit != nil {
			err = fmt.Errorf("preview: the PDF process: %w: %s", res.Exit, res.Stderr)
			if cfg.Jail != nil && string(res.Stdout) != workerArg {
				_, _ = code.Close(), dir.Close()
				return err
			}
		}
		if err != nil {
			_ = code.Close()
		}
	}
	s.runner, s.dir = r, dir
	if err != nil {
		if s.ctx.Err() == nil {
			slog.Warn("PDFium is compiled by every PDF process for itself", "err", err)
		}
		return nil
	}
	s.code = code
	dir.AllowRead(code.Root())
	return nil
}
