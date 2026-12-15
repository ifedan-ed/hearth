package confined

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
)

// probe builds testdata/probe as a static program (the jail allows no
// dynamic loader: it may read nothing outside its folders).
func probe(t *testing.T) string {
	t.Helper()
	return buildStatic(t, "./testdata/probe")
}

// buildStatic builds the test program in pkg as a static binary.
func buildStatic(t *testing.T, pkg string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), filepath.Base(pkg))
	cmd := exec.Command("go", "build", "-o", out, pkg)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", pkg, err, b)
	}
	return out
}

// The jail lets a program read and write its own folder and read the
// folders it is given, and refuses everything else: other files, writing
// elsewhere, the network, starting programs, other processes.
func TestJailHoldsAProgramIn(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("someone else's"), 0o600); err != nil {
		t.Fatal(err)
	}
	fonts := t.TempDir()
	font := filepath.Join(fonts, "font.otf")
	if err := os.WriteFile(font, []byte("font"), 0o600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var hits atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			hits.Add(1)
			c.Close()
		}
	}()
	// A second folder of which this job may list the names and read one
	// file only, as a compile that needs some of the fonts.
	some := t.TempDir()
	named, unnamed := filepath.Join(some, "needed.ttf"), filepath.Join(some, "other.otf")
	for _, f := range []string{named, unnamed} {
		if err := os.WriteFile(f, []byte("font"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := runner(t, Config{Path: probe(t), Jail: &Jail{Program: jailtest.Program(t), Read: []string{fonts}}})
	d := dir(t, r)
	d.AllowList(some)
	d.AllowRead(named)
	res, err := r.Run(context.Background(), d, []string{secret, font, ln.Addr().String(), some, named, unnamed}, nil, 1<<16)
	if err != nil {
		t.Fatal(err)
	}
	out := string(res.Stdout)
	t.Logf("probe:\n%s%s", out, res.Stderr)
	want := map[string]bool{"read-outside": false, "read-allowed": true, "write-inside": true, "write-outside": false,
		"connect": false, "run": false, "read-proc": false, "list-folder": true, "read-named-file": true, "read-unnamed-file": false}
	for name, ok := range want {
		got := strings.Contains(out, name+" ok")
		if got != ok || (!ok && !strings.Contains(out, name+" refused")) {
			t.Errorf("%s: allowed=%v, want %v", name, got, ok)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if hits.Load() != 0 {
		t.Errorf("the program reached the network %d times", hits.Load())
	}
	if _, err := os.Stat(secret + ".new"); err == nil {
		t.Error("the program wrote outside its folder")
	}
}

// A path inside the folder takes plain parts only.
func TestPutPathStaysInside(t *testing.T) {
	d := dir(t, runner(t, Config{Path: script(t, "true")}))
	for _, bad := range []string{"../x", "/etc/x", "a//b", "a/../b", "a/./b", `a\b`, "a/\x00", ""} {
		if err := d.PutPath(bad, strings.NewReader("x"), -1); err == nil {
			t.Errorf("PutPath(%q) accepted", bad)
		}
	}
	if err := d.PutPath("img/sub/a.png", strings.NewReader("x"), -1); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc", filepath.Join(d.Root(), "link")); err != nil {
		t.Fatal(err)
	}
	if err := d.PutPath("link/passwd", strings.NewReader("x"), -1); err == nil {
		t.Error("a path through a link was accepted")
	}
}

// Wait bounds how long a job waits for a slot.
func TestWaitForASlotIsBounded(t *testing.T) {
	r := runner(t, Config{Path: script(t, `sleep 1`), Workers: 1, Wait: 50 * time.Millisecond})
	go func() { _, _ = r.Run(context.Background(), dir(t, r), nil, nil, 10) }()
	time.Sleep(100 * time.Millisecond)
	start := time.Now()
	if _, err := r.Run(context.Background(), dir(t, r), nil, nil, 10); err != ErrBusy {
		t.Fatalf("busy: %v", err)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatal("waited past Wait")
	}
}

// Without its jail program the runner refuses to start, saying which.
func TestJailProgramRequired(t *testing.T) {
	_, err := New(Config{Path: script(t, "true"), Timeout: time.Second, Jail: &Jail{Program: filepath.Join(t.TempDir(), "hearth-jail")}})
	if err == nil || !strings.Contains(err.Error(), "hearth-jail") {
		t.Fatalf("missing jail program: %v", err)
	}
}

// TestInputIsTheOpenFile: a file given with Dir.Input is the jailed
// program's stdin as the descriptor itself, so it seeks in it (ffmpeg's
// fd: protocol does), while the same file by its path stays refused.
func TestInputIsTheOpenFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "video.mp4")
	if err := os.WriteFile(p, []byte("start:the rest"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := runner(t, Config{Path: buildStatic(t, "./testdata/seekin"), Jail: &Jail{Program: jailtest.Program(t)}})
	d := dir(t, r)
	d.Input(f)
	res, err := r.Run(context.Background(), d, []string{p}, []byte("ignored"), 1<<10)
	if err != nil || res.Exit != nil {
		t.Fatalf("%v %v %s", err, res.Exit, res.Stderr)
	}
	if out := string(res.Stdout); out != "read \"the rest\" <nil>\npath refused\n" {
		t.Fatalf("got %q", out)
	}
}
