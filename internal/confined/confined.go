// Package confined runs Hearth's native engines (hearth-pdf for PDFs,
// hearth-image for pictures): one short-lived process per job, in a
// folder of its own, with no part of Hearth's environment (so no
// secrets), its own process group, limits on time, memory and file size
// (in force before the program's first instruction), and a cap on how
// many run at once.
//
// The files a job needs are copied into its folder (Dir.Put), the
// engine is told what to do on stdin, its answer comes back on stdout,
// and the folder is removed when the job is closed. A crash or a hostile
// file costs one job, never the server. hearth-image also confines itself
// from inside (Landlock and seccomp); hearth-pdf does not: it is safe
// Rust that opens only paths inside the job's folder, and it needs the
// network for signing (timestamps, revocation lists). This package is the
// part both share, so the two cannot drift apart.
package confined

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Config is one engine's settings.
type Config struct {
	// Path to the program; it must exist and be executable.
	Path string
	// Workers is how many jobs run at once (at least 1).
	Workers int
	// Timeout is one job's limit.
	Timeout time.Duration
	// MemoryMB is one job's memory limit, RLIMIT_DATA (0: none; jail.go,
	// setLimits, says why not the address space).
	MemoryMB int
	// FileMB is the largest file a job may write (0: none).
	FileMB int
	// Env is the whole environment the program gets (besides PATH, TZ,
	// HOME and TMPDIR, which point at nothing of Hearth's).
	Env []string
	// WorkDir is where job folders are made ("" the system's temp dir).
	WorkDir string
	// Prefix names the job folders ("hearth-pdf-").
	Prefix string
	// Wait is how long a job waits for a free slot before it is refused
	// with ErrBusy (0: as long as its context lasts). Typst's export sets
	// it, so a person is told the server is busy instead of waiting on.
	Wait time.Duration
	// Jail confines a program that does not confine itself (jail.go);
	// nil for hearth-image, which does, and hearth-pdf (above).
	Jail *Jail
	// Limiter is the jail program (cmd/hearth-jail) for an engine that
	// confines itself (Jail nil): run in its limits-only mode, it sets
	// MemoryMB and FileMB on itself and becomes the engine, so the limits
	// hold from the engine's first instruction (limitsArgs says why a
	// program in between). Required when Jail is nil and either limit is
	// set, or Idle; with a Jail, Jail.Program sets them.
	Limiter string
	// Idle runs every job at the lowest processor priority there is
	// (SCHED_IDLE, and nice 19 for what reads only nice): it gets a
	// processor only when nothing else wants one. For background work
	// nobody waits on (the index's text recognition), so it never
	// slows a person's request however long it runs.
	Idle bool
}

// Runner runs jobs for one engine.
type Runner struct {
	cfg   Config
	slots chan struct{}
}

// Errors a caller turns into its own words.
var (
	// ErrBusy: a job waited for a free slot past its context.
	ErrBusy = errors.New("confined: busy")
	// ErrTimeout: the job ran past its limit and was stopped.
	ErrTimeout = errors.New("confined: timed out")
	// ErrTooLarge: a file put into the folder was over its limit.
	ErrTooLarge = errors.New("confined: file too large")
)

// New checks the program and returns the runner.
func New(cfg Config) (*Runner, error) {
	st, err := os.Stat(cfg.Path)
	if err != nil {
		return nil, fmt.Errorf("confined: %w", err)
	}
	if st.IsDir() || st.Mode()&0o111 == 0 {
		return nil, fmt.Errorf("confined: %s is not a program", cfg.Path)
	}
	cfg.Workers = max(cfg.Workers, 1)
	if cfg.Timeout <= 0 {
		return nil, errors.New("confined: a timeout is required")
	}
	switch {
	case cfg.Jail != nil:
		if !isProgram(cfg.Jail.Program) {
			return nil, fmt.Errorf("confined: the jail program (hearth-jail) is missing at %q", cfg.Jail.Program)
		}
	case cfg.MemoryMB > 0 || cfg.FileMB > 0 || cfg.Idle:
		if !isProgram(cfg.Limiter) {
			return nil, fmt.Errorf("confined: the limits need the jail program (hearth-jail), missing at %q", cfg.Limiter)
		}
	}
	return &Runner{cfg: cfg, slots: make(chan struct{}, cfg.Workers)}, nil
}

// isProgram reports whether path is an executable file.
func isProgram(path string) bool {
	st, err := os.Stat(path)
	return path != "" && err == nil && !st.IsDir() && st.Mode()&0o111 != 0
}

// Dir is one job's folder, and what else its jailed job may read.
type Dir struct {
	dir string
	// read and list are this job's own additions to Jail.Read (AllowRead,
	// AllowList).
	read, list []string
	// input, when set, is the program's stdin in place of Run's bytes
	// (Input).
	input *os.File
}

// Input makes an open file the job's stdin instead of the bytes given to
// Run. The program gets the descriptor itself, so it can seek in it and
// read only the parts it needs (ffmpeg's fd: protocol), while the jail
// still refuses it every path outside its folder: a descriptor opened
// before the confinement is not a path the kernel checks again. The
// caller keeps the file and closes it; it is read from its current offset.
func (d *Dir) Input(f *os.File) { d.input = f }

// AllowRead lets this job's jailed program read these files or folders
// (absolute paths), besides Jail.Read. Without a jail it changes nothing.
func (d *Dir) AllowRead(paths ...string) { d.read = append(d.read, paths...) }

// AllowList lets this job's jailed program list these folders' names
// without reading the files in them (AllowRead names the ones it may).
func (d *Dir) AllowList(dirs ...string) { d.list = append(d.list, dirs...) }

// NewDir makes an empty job folder; Close removes it.
func (r *Runner) NewDir() (*Dir, error) {
	dir, err := os.MkdirTemp(r.cfg.WorkDir, r.cfg.Prefix)
	if err != nil {
		return nil, fmt.Errorf("confined: %w", err)
	}
	return &Dir{dir: dir}, nil
}

// Close removes the folder and everything in it.
func (d *Dir) Close() error { return os.RemoveAll(d.dir) }

// Root is the folder's path, for the engine's --root.
func (d *Dir) Root() string { return d.dir }

// path is name inside the folder; names are plain (no folders, no "..").
func (d *Dir) path(name string) (string, error) {
	if name == "" || name != filepath.Base(name) || name == "." || name == ".." {
		return "", fmt.Errorf("confined: %q is not a plain file name", name)
	}
	return filepath.Join(d.dir, name), nil
}

// Put writes r to name in the folder (at most limit bytes; -1 none).
func (d *Dir) Put(name string, r io.Reader, limit int64) error {
	p, err := d.path(name)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if limit >= 0 {
		r = io.LimitReader(r, limit+1)
	}
	n, err := io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && limit >= 0 && n > limit {
		err = ErrTooLarge
	}
	return err
}

// PutPath writes r to rel, a slash-separated path inside the folder
// ("img/logo.png"), making its folders. Every part must be a plain name:
// no "..", no empty part, no absolute path, no NUL or backslash; and no
// part may already be a link (the folder is the job's own, so none can
// be, unless something went wrong). At most limit bytes (-1: none).
func (d *Dir) PutPath(rel string, r io.Reader, limit int64) error {
	parts := strings.Split(rel, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || strings.ContainsAny(p, "\\\x00") {
			return fmt.Errorf("confined: %q is not a plain path", rel)
		}
	}
	dir := d.dir
	for _, p := range parts[:len(parts)-1] {
		dir = filepath.Join(dir, p)
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
			return fmt.Errorf("confined: %q is not a folder", rel)
		}
	}
	f, err := os.OpenFile(filepath.Join(dir, parts[len(parts)-1]), os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	if limit >= 0 {
		r = io.LimitReader(r, limit+1)
	}
	n, err := io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && limit >= 0 && n > limit {
		err = ErrTooLarge
	}
	return err
}

// PutBytes writes data to name.
func (d *Dir) PutBytes(name string, data []byte) error {
	return d.Put(name, bytes.NewReader(data), -1)
}

// Open opens a file the job wrote: a plain file only. A link the program
// left there would be followed with the server's rights, out of the
// folder it was kept in, and a pipe would never answer.
func (d *Dir) Open(name string) (*os.File, error) {
	p, err := d.path(name)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err == nil && !st.Mode().IsRegular() {
		err = fmt.Errorf("confined: %q is not a plain file", name)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// ReadFile reads a (small) file the job wrote.
func (d *Dir) ReadFile(name string) ([]byte, error) {
	f, err := d.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// List names the files in the folder whose names start with prefix, in
// name order.
func (d *Dir) List(prefix string) ([]string, error) {
	ents, err := os.ReadDir(d.dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() && strings.HasPrefix(e.Name(), prefix) {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// Result is what a finished process left: its stdout (at most the
// caller's limit), the start of its stderr, and its exit error (nil for a
// clean exit).
type Result struct {
	Stdout []byte
	Stderr string
	Exit   error
}

// Run runs the program with args in d, feeding it stdin (or the file
// given to d.Input, when there is one). It returns
// ErrBusy, ErrTimeout or the context's error when the job did not run to
// its end; otherwise the Result, whatever the exit status.
func (r *Runner) Run(ctx context.Context, d *Dir, args []string, stdin []byte, maxStdout int) (*Result, error) {
	// A nil channel never fires: without Wait, only the context ends the
	// wait for a slot.
	var waited <-chan time.Time
	if r.cfg.Wait > 0 {
		t := time.NewTimer(r.cfg.Wait)
		defer t.Stop()
		waited = t.C
	}
	select {
	case r.slots <- struct{}{}:
		defer func() { <-r.slots }()
	case <-ctx.Done():
		return nil, ErrBusy
	case <-waited:
		return nil, ErrBusy
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.Timeout)
	defer cancel()
	cmd := r.Command(ctx, d, args)
	// An open file as stdin is handed over as the descriptor (os/exec
	// passes an *os.File as it is); otherwise the bytes go through a pipe.
	var in io.WriteCloser
	if d.input != nil {
		cmd.Stdin = d.input
	} else {
		p, err := cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		in = p
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitWriter{w: &stdout, n: maxStdout}
	cmd.Stderr = &limitWriter{w: &stderr, n: 64 << 10}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("confined: start: %w", err)
	}
	var werr error
	if in != nil {
		_, werr = in.Write(stdin)
		_ = in.Close()
	}
	err := cmd.Wait()
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return nil, ErrTimeout
	case context.Canceled:
		// The person left (the request ended): stopped on purpose.
		return nil, context.Canceled
	}
	res := &Result{Stdout: stdout.Bytes(), Stderr: strings.TrimSpace(stderr.String()), Exit: err}
	if res.Stderr == "" && werr != nil {
		res.Stderr = werr.Error()
	}
	return res, nil
}

// Command is the program with args in d, as Run starts it: confined, under
// its limits, with none of Hearth's environment, its whole group killed when
// ctx ends. For a caller that keeps the program running over many jobs (the
// PDF reader, internal/preview); the slots and the time are then its own.
func (r *Runner) Command(ctx context.Context, d *Dir, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, r.cfg.Path, args...)
	switch {
	case r.cfg.Jail != nil:
		// The jail program confines itself, sets the limits and becomes
		// the program (jail.go).
		cmd = exec.CommandContext(ctx, r.cfg.Jail.Program)
		read := append(append([]string{}, r.cfg.Jail.Read...), d.read...)
		cmd.Args = jailArgs(d.dir, read, d.list, r.limits(), r.cfg.Path, args)
	case r.cfg.MemoryMB > 0 || r.cfg.FileMB > 0 || r.cfg.Idle:
		// The same program only sets the limits and becomes the engine:
		// never prlimit after Start, which raced the engine (limitsArgs).
		cmd = exec.CommandContext(ctx, r.cfg.Limiter)
		cmd.Args = limitsArgs(r.limits(), r.cfg.Path, args)
	}
	// HOME and TMPDIR are the job's folder: a program's caches and its own
	// temporary files stay inside the job (and its Landlock rules) and go
	// with it, never to the server's TMPDIR (SCRATCH_DIR, shared by every
	// job) or a small in-memory /tmp.
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", "TZ=UTC", "HOME=" + d.dir, "TMPDIR=" + d.dir}, r.cfg.Env...)
	cmd.Dir = d.dir
	// Its own process group, so a timeout ends any threads' children too.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	return cmd
}

// limits are what the jail program sets on itself before the execve.
func (r *Runner) limits() limits {
	return limits{memMB: r.cfg.MemoryMB, fileMB: r.cfg.FileMB, idle: r.cfg.Idle}
}

// limitWriter keeps at most n bytes and drops the rest.
type limitWriter struct {
	w io.Writer
	n int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if l.n <= 0 {
		return len(p), nil
	}
	k := min(len(p), l.n)
	l.n -= k
	_, err := l.w.Write(p[:k])
	return len(p), err
}
