package dircopy_test

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/backup/dircopy"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestTarUntar: files and folders come back, excluded names and -shm stay
// out.
func TestTarUntar(t *testing.T) {
	src := t.TempDir()
	write(t, filepath.Join(src, "db.sqlite3"), "db")
	write(t, filepath.Join(src, "db.sqlite3-wal"), "wal")
	write(t, filepath.Join(src, "db.sqlite3-shm"), "shm")
	write(t, filepath.Join(src, "rsa_key.pem"), "key")
	write(t, filepath.Join(src, "attachments", "a", "b"), "attachment")
	write(t, filepath.Join(src, "tmp", "x"), "temp")
	var buf bytes.Buffer
	sum, err := dircopy.Tar(context.Background(), src, &buf, dircopy.Options{Exclude: []string{"tmp"}, Stage: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if sum.Files != 4 {
		t.Fatalf("%d files", sum.Files)
	}
	dst := filepath.Join(t.TempDir(), "out")
	if _, err := dircopy.Untar(&buf, dst); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"db.sqlite3": "db", "db.sqlite3-wal": "wal", "rsa_key.pem": "key", "attachments/a/b": "attachment"} {
		b, err := os.ReadFile(filepath.Join(dst, name))
		if err != nil || string(b) != want {
			t.Fatalf("%s: %q %v", name, b, err)
		}
	}
	for _, gone := range []string{"db.sqlite3-shm", "tmp/x"} {
		if _, err := os.Stat(filepath.Join(dst, gone)); err == nil {
			t.Fatalf("%s was copied", gone)
		}
	}
}

// TestConsistentGroup: a writer keeps rewriting the database and then its
// log in place with a counter, front to back. As SQLite's files on disk,
// every state the writer passes through is one a crash could leave, the
// moments between its pieces included, and SQLite recovers from those.
// Every copy taken meanwhile must be one of those states: each file a
// counter whole or overwritten by the next from the front (never a mix
// that was not on disk at once, such as the old front and the new back),
// and the two files at one moment of the writer's order (the database is
// written before the log, so while one is part written the other is
// whole). The check accepts exactly the writer's states, so it holds
// however the writer and the copies are scheduled. Shown to fail with the
// checks taken out of stageGroup: with none, and with the sizes and times
// alone (the second read removed), copies mix two writes within a few
// rounds. The writer sets each file's change time back after every piece:
// a write in place within one tick of the file system's clock leaves the
// size and time as they were, and this makes every write such a one, so
// only the second read can see it, whatever the clock's tick.
func TestConsistentGroup(t *testing.T) {
	src := t.TempDir()
	db, wal := filepath.Join(src, "db.sqlite3"), filepath.Join(src, "db.sqlite3-wal")
	first := strings.Repeat(fmt.Sprintf("%08d", 0), reps)
	write(t, db, first)
	write(t, wal, first)
	stamp := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, p := range []string{db, wal} {
		if err := os.Chtimes(p, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	var stop atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		// Rewritten in place (no truncation, as SQLite writes its pages):
		// a copy read during a write would mix two counters.
		// Each file is written in eight pieces a millisecond apart, then
		// the writer rests: there are quiet moments to copy in, and copies
		// that do not wait for one catch a write half done.
		put := func(p, s string) {
			f, err := os.OpenFile(p, os.O_WRONLY, 0o644)
			if err != nil {
				return
			}
			step := len(s) / 8
			for off := 0; off < len(s); off += step {
				_, _ = f.WriteAt([]byte(s[off:off+step]), int64(off))
				_ = os.Chtimes(p, stamp, stamp)
				time.Sleep(time.Millisecond)
			}
			f.Close()
		}
		for i := 1; !stop.Load(); i++ {
			s := strings.Repeat(fmt.Sprintf("%08d", i), reps)
			put(db, s)
			time.Sleep(2 * time.Millisecond)
			put(wal, s)
			time.Sleep(30 * time.Millisecond)
		}
	}()
	defer func() { stop.Store(true); wg.Wait() }()
	for round := range 30 {
		var buf bytes.Buffer
		if _, err := dircopy.Tar(context.Background(), src, &buf, dircopy.Options{Stage: t.TempDir(), Attempts: 200, Pause: time.Millisecond}); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		tr := tar.NewReader(&buf)
		for {
			h, err := tr.Next()
			if err != nil {
				break
			}
			var b bytes.Buffer
			_, _ = b.ReadFrom(tr)
			got[h.Name] = b.String()
		}
		d, w := progress(t, got["db.sqlite3"]), progress(t, got["db.sqlite3-wal"])
		if !d.sameMoment(w) {
			t.Fatalf("round %d: database at %v, log at %v: not one moment of the writer", round, d, w)
		}
	}
}

// TestUntarRefusesEscapes: a name climbing out of the folder is refused.
func TestUntarRefusesEscapes(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "../evil", Size: 1, Mode: 0o644})
	_, _ = tw.Write([]byte("x"))
	_ = tw.Close()
	if _, err := dircopy.Untar(&buf, filepath.Join(t.TempDir(), "out")); err == nil {
		t.Fatal("../evil was unpacked")
	}
}

// position is how far the writer had got with one file: counter whole,
// overwritten from the front by counter+1 for next records (0 when whole).
type position struct{ counter, next int }

func (p position) String() string {
	return fmt.Sprintf("%d (+%d records of the next)", p.counter, p.next)
}

// sameMoment: the database at d and the log at w are one state the writer
// passed through. It writes the database to n, then the log to n: while
// the database is part written (or whole at either end) the log is whole
// at n-1, and while the log is part written the database is whole at n.
func (d position) sameMoment(w position) bool {
	if w.next == 0 && (d.counter == w.counter || (d.counter == w.counter+1 && d.next == 0)) {
		return true
	}
	return d.next == 0 && w.counter == d.counter-1
}

// progress reads a file the writer wrote: reps eight-digit records, the
// first ones possibly one higher than the rest (a write in progress, front
// to back). Anything else fails the test: a torn copy.
func progress(t *testing.T, s string) position {
	t.Helper()
	if len(s) != 8*reps {
		t.Fatalf("a torn copy: %d bytes", len(s))
	}
	last, err := strconv.Atoi(s[len(s)-8:])
	if err != nil {
		t.Fatalf("a torn copy: %q", s[len(s)-8:])
	}
	ahead := fmt.Sprintf("%08d", last+1)
	next := 0
	for next < reps && s[8*next:8*next+8] == ahead {
		next++
	}
	if s[8*next:] != strings.Repeat(fmt.Sprintf("%08d", last), reps-next) {
		t.Fatalf("a torn copy: two writes mixed in a way never on disk")
	}
	return position{counter: last, next: next}
}

// reps makes each file 2 MB: large enough that its writes and reads take
// long enough to meet.
const reps = 250000
