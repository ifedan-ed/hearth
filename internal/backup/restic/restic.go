// Package restic runs the restic program for Hearth's backups
// (internal/backup): encrypted, deduplicated snapshots in a repository on
// local disk, S3 (MinIO, Backblaze B2, Scaleway) or, through
// internal/backup/restserver, SFTP.
//
// restic is a separate static binary in the image (BACKUP_RESTIC). Every
// call names the repository, its password and the cache folder through
// the environment of that one process, never on a command line (where
// another process could read it), and with a fixed host name, so the
// parent snapshot of a folder is found again however often the container
// is replaced (restic picks the parent by host and path; a new host each
// deploy would read every file again every night).
//
// It runs gently: at the lowest CPU priority Linux gives an unprivileged
// process (nice 19) and the idle I/O class, with its own processor count
// and upload limit, so a backup never takes the server from the people
// using it (Run's comment says how the priorities reach the process).
package restic

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"hearth/internal/netguard"
)

// Host is the host name every snapshot is made under.
const Host = "hearth"

// Repo is one repository and how to reach it.
type Repo struct {
	// Bin is the restic program.
	Bin string
	// URL is restic's repository address: a folder, "s3:https://host/bucket/prefix",
	// or "rest:http://user:pass@127.0.0.1:port/" for the SFTP bridge.
	URL string
	// Password unlocks the repository.
	Password string
	// Env adds the backend's own settings (AWS_ACCESS_KEY_ID...).
	Env []string
	// Cache is restic's cache folder (on disk, kept between runs: without
	// it every run downloads the repository's index again).
	Cache string
	// Threads is GOMAXPROCS for restic (default 2).
	Threads int
	// UploadKiB and DownloadKiB limit the bandwidth (0: none).
	UploadKiB, DownloadKiB int
	// Options are -o settings (s3.connections=4).
	Options []string
}

// Error is restic failing: its exit code and the end of what it said.
type Error struct {
	Args   []string
	Code   int
	Stderr string
}

func (e *Error) Error() string {
	return fmt.Sprintf("restic %s: exit %d: %s", e.Args[0], e.Code, e.Stderr)
}

// ErrNoRepository: there is no repository at the address (restic's exit
// code 10).
var ErrNoRepository = errors.New("restic: no repository at this address")

// ErrLocked: another restic holds the repository (exit code 11).
var ErrLocked = errors.New("restic: the repository is locked by another run")

func (r Repo) env() []string {
	threads := r.Threads
	if threads <= 0 {
		threads = 2
	}
	env := []string{
		"RESTIC_REPOSITORY=" + r.URL,
		"RESTIC_PASSWORD=" + r.Password,
		"RESTIC_CACHE_DIR=" + r.Cache,
		"GOMAXPROCS=" + strconv.Itoa(threads),
		// restic writes its temporary pack files here; never /tmp, which is
		// memory on some servers (and a container's small layer on others).
		"TMPDIR=" + r.Cache,
		"HOME=" + r.Cache,
		"RESTIC_PROGRESS_FPS=0.2",
	}
	return append(env, r.Env...)
}

// args is a command with the options every call takes: wait up to two
// minutes for another run's lock, the bandwidth limits, the backend's -o
// settings.
func (r Repo) args(cmd string, extra ...string) []string {
	a := []string{cmd, "--retry-lock", "2m"}
	if r.UploadKiB > 0 {
		a = append(a, "--limit-upload", strconv.Itoa(r.UploadKiB))
	}
	if r.DownloadKiB > 0 {
		a = append(a, "--limit-download", strconv.Itoa(r.DownloadKiB))
	}
	for _, o := range r.Options {
		a = append(a, "-o", o)
	}
	return append(a, extra...)
}

// Run runs restic with args, stdin as its input (nil for none) and
// stdout taking its output (nil to discard).
//
// The priorities: Linux keeps a niceness and an I/O class per thread, and
// a child inherits them from the thread that starts it. So the child is
// started from a goroutine locked to its own thread, which lowers its own
// priority first and is then thrown away (a goroutine that ends locked
// takes its thread with it), never the server's other threads.
func (r Repo) Run(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	if r.Bin == "" {
		return errors.New("restic: BACKUP_RESTIC is not set")
	}
	// restic dials by itself, so it does not pass netguard's dialers.
	if netguard.Closed() {
		return netguard.ErrClosed
	}
	if err := os.MkdirAll(r.Cache, 0o700); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, r.Bin, args...)
	cmd.Env = r.env()
	cmd.Stdin = stdin
	if stdout == nil {
		stdout = io.Discard
	}
	cmd.Stdout = stdout
	var stderr tail
	cmd.Stderr = &stderr
	// On cancel restic gets SIGINT first: it removes its lock and stops
	// cleanly; the kill comes only if it has not after 30 s.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 30 * time.Second
	started := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		// No UnlockOSThread: this thread's priority is lowered for good,
		// so it ends with the goroutine.
		lowerThreadPriority()
		started <- cmd.Start()
	}()
	if err := <-started; err != nil {
		return err
	}
	err := cmd.Wait()
	if err == nil {
		return nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if ctx.Err() != nil {
			if why := stderr.retried(); why != "" && errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return errors.New("the storage does not answer: " + why)
			}
			return ctx.Err()
		}
		e := &Error{Args: args, Code: exit.ExitCode(), Stderr: stderr.String()}
		switch e.Code {
		case 10:
			return fmt.Errorf("%w (%s)", ErrNoRepository, e.Stderr)
		case 11:
			return fmt.Errorf("%w (%s)", ErrLocked, e.Stderr)
		}
		return e
	}
	return err
}

// lowerThreadPriority sets the calling thread to nice 19 and the idle I/O
// class. Errors are ignored: a kernel or scheduler without them runs the
// backup at normal priority, still held by its thread and bandwidth caps.
func lowerThreadPriority() {
	tid := unix.Gettid()
	_ = unix.Setpriority(unix.PRIO_PROCESS, tid, 19)
	const ioprioWhoProcess, ioprioClassIdle, ioprioClassShift = 1, 3, 13
	_, _, _ = unix.Syscall(unix.SYS_IOPRIO_SET, ioprioWhoProcess, uintptr(tid), ioprioClassIdle<<ioprioClassShift)
}

// tail keeps the last few kilobytes restic wrote to its error output, for
// the error and the report.
type tail struct{ b []byte }

const tailMax = 4096

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > tailMax {
		t.b = t.b[len(t.b)-tailMax:]
	}
	return len(p), nil
}

func (t *tail) String() string { return strings.TrimSpace(string(t.b)) }

// retried is what the storage said when restic last tried again; "" when it
// never had to.
func (t *tail) retried() string {
	all := retryLine.FindAllStringSubmatch(t.String(), -1)
	if len(all) == 0 {
		return ""
	}
	return all[len(all)-1][1]
}

var retryLine = regexp.MustCompile(`(?m)returned error, retrying after [^:]+: (.+)$`)

// Exists reports whether the repository is there (and opens with the
// password).
func (r Repo) Exists(ctx context.Context) (bool, error) {
	err := r.Run(ctx, r.args("cat", "config"), nil, nil)
	if errors.Is(err, ErrNoRepository) {
		return false, nil
	}
	return err == nil, err
}

// OpenWait bounds the first look at a repository: restic itself tries a
// storage that does not answer for a quarter of an hour, and the places
// after it would wait as long.
var OpenWait = 45 * time.Second

// initWait bounds the making of a repository: its 256 data folders are
// made one after another, some minutes' work on a storage far away.
const initWait = 15 * time.Minute

// Init makes the repository unless it is there already.
func (r Repo) Init(ctx context.Context) error {
	look, cancel := context.WithTimeout(ctx, OpenWait)
	defer cancel()
	ok, err := r.Exists(look)
	if err != nil || ok {
		return err
	}
	ctx, cancel = context.WithTimeout(ctx, initWait)
	defer cancel()
	return r.Run(ctx, r.args("init"), nil, nil)
}

// Summary is what one backup command reports.
type Summary struct {
	SnapshotID     string  `json:"snapshot_id"`
	FilesNew       int64   `json:"files_new"`
	FilesChanged   int64   `json:"files_changed"`
	FilesUnchanged int64   `json:"files_unmodified"`
	DataAdded      int64   `json:"data_added"`
	DataAddedPack  int64   `json:"data_added_packed"`
	TotalFiles     int64   `json:"total_files_processed"`
	TotalBytes     int64   `json:"total_bytes_processed"`
	Duration       float64 `json:"total_duration"`
}

// Backup makes one snapshot. With stdin it is that stream, named file;
// otherwise the paths, with excludes (restic's --exclude patterns).
func (r Repo) Backup(ctx context.Context, tags []string, file string, stdin io.Reader, paths, excludes []string) (Summary, error) {
	extra := []string{"--json", "--host", Host}
	for _, t := range tags {
		extra = append(extra, "--tag", t)
	}
	if stdin != nil {
		extra = append(extra, "--stdin", "--stdin-filename", file)
	} else {
		for _, e := range excludes {
			extra = append(extra, "--exclude", e)
		}
		// Change detection by size and time (not inode: a restored or
		// moved store keeps its contents and gets new inodes).
		extra = append(extra, "--ignore-inode")
		extra = append(extra, paths...)
	}
	var out bytes.Buffer
	err := r.Run(ctx, r.args("backup", extra...), stdin, &out)
	var sum Summary
	sc := bufio.NewScanner(&out)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var msg struct {
			Type string `json:"message_type"`
		}
		if json.Unmarshal(sc.Bytes(), &msg) == nil && msg.Type == "summary" {
			_ = json.Unmarshal(sc.Bytes(), &sum)
		}
	}
	if err != nil {
		return sum, err
	}
	if sum.SnapshotID == "" {
		return sum, errors.New("restic backup: no snapshot reported")
	}
	return sum, nil
}

// Snapshot is one snapshot in the repository.
type Snapshot struct {
	ID    string    `json:"id"`
	Short string    `json:"short_id"`
	Time  time.Time `json:"time"`
	Paths []string  `json:"paths"`
	Tags  []string  `json:"tags"`
	Host  string    `json:"hostname"`
}

// Tag gives the value of a "name=value" tag, or "".
func (s Snapshot) Tag(name string) string {
	for _, t := range s.Tags {
		if v, ok := strings.CutPrefix(t, name+"="); ok {
			return v
		}
	}
	return ""
}

// Snapshots lists the snapshots that carry every one of tags.
func (r Repo) Snapshots(ctx context.Context, tags ...string) ([]Snapshot, error) {
	extra := []string{"--json", "--host", Host}
	if len(tags) > 0 {
		extra = append(extra, "--tag", strings.Join(tags, ","))
	}
	var out bytes.Buffer
	if err := r.Run(ctx, r.args("snapshots", extra...), nil, &out); err != nil {
		return nil, err
	}
	var list []Snapshot
	if err := json.Unmarshal(out.Bytes(), &list); err != nil {
		return nil, fmt.Errorf("restic snapshots: %w", err)
	}
	return list, nil
}

// Dump writes one file of a snapshot (a stream part) to w. Quiet: waiting
// for another run's lock, restic would say so on stdout, inside the file.
func (r Repo) Dump(ctx context.Context, snapshot, file string, w io.Writer) error {
	return r.Run(ctx, r.args("dump", "--quiet", snapshot, file), nil, w)
}

// literal is a path as the restic pattern that matches it alone.
var literal = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)

// Restore puts a snapshot's files under target, only those at or under
// the paths in includes when given.
func (r Repo) Restore(ctx context.Context, snapshot, target string, includes []string) error {
	extra := []string{snapshot, "--target", target}
	for _, i := range includes {
		extra = append(extra, "--include", literal.Replace(i))
	}
	return r.Run(ctx, r.args("restore", extra...), nil, nil)
}

// Node is one entry restic ls lists.
type Node struct {
	Name  string    `json:"name"`
	Type  string    `json:"type"`
	Path  string    `json:"path"`
	Size  int64     `json:"size"`
	MTime time.Time `json:"mtime"`
}

// List gives the entries directly inside dir in a snapshot.
func (r Repo) List(ctx context.Context, snapshot, dir string) ([]Node, error) {
	var out bytes.Buffer
	if err := r.Run(ctx, r.args("ls", "--json", snapshot, dir), nil, &out); err != nil {
		return nil, err
	}
	var nodes []Node
	sc := bufio.NewScanner(&out)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var n struct {
			Node
			StructType string `json:"struct_type"`
		}
		if json.Unmarshal(sc.Bytes(), &n) != nil || n.StructType != "node" {
			continue
		}
		if n.Path == dir {
			continue
		}
		nodes = append(nodes, n.Node)
	}
	return nodes, nil
}

// Forget removes snapshots by id (their data goes at the next Prune).
func (r Repo) Forget(ctx context.Context, ids []string) error {
	for len(ids) > 0 {
		n := min(len(ids), 100)
		if err := r.Run(ctx, r.args("forget", ids[:n]...), nil, nil); err != nil {
			return err
		}
		ids = ids[n:]
	}
	return nil
}

// Prune frees the space of forgotten snapshots, leaving up to a tenth of
// the repository unused rather than rewriting packs for every byte.
func (r Repo) Prune(ctx context.Context) error {
	return r.Run(ctx, r.args("prune", "--max-unused", "10%"), nil, nil)
}

// Check verifies the repository's structure and reads subset of its data
// ("1/12": a twelfth, a different one each time; "" none).
func (r Repo) Check(ctx context.Context, subset string) error {
	extra := []string{}
	if subset != "" {
		extra = append(extra, "--read-data-subset", subset)
	}
	return r.Run(ctx, r.args("check", extra...), nil, nil)
}

// Unlock removes stale locks (a run killed with the server).
func (r Repo) Unlock(ctx context.Context) error {
	return r.Run(ctx, r.args("unlock"), nil, nil)
}
