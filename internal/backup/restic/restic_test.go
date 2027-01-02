package restic_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"hearth/internal/backup/restic"
	"hearth/internal/backup/restserver"
	"hearth/internal/storage/local"
)

func bin(t *testing.T) string {
	t.Helper()
	b := os.Getenv("TEST_RESTIC")
	if b == "" {
		t.Skip("TEST_RESTIC not set (the restic program)")
	}
	return b
}

// TestPriority: what restic runs as is at nice 19 in the idle I/O class,
// and the test's own thread is not.
func TestPriority(t *testing.T) {
	for prog, want := range map[string]string{"nice": "19", "ionice": "idle"} {
		p, err := exec.LookPath(prog)
		if err != nil {
			t.Skipf("%s not installed", prog)
		}
		var out bytes.Buffer
		r := restic.Repo{Bin: p, Cache: t.TempDir()}
		if err := r.Run(context.Background(), []string{}, nil, &out); err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(out.String()); got != want {
			t.Fatalf("%s: %q, want %q", prog, got, want)
		}
	}
	self, _ := exec.Command("nice").Output()
	if strings.TrimSpace(string(self)) == "19" {
		t.Fatal("the test's own processes run at 19: the priority leaked out of its thread")
	}
}

// TestThroughTheBridge: a repository made through the REST bridge over a
// storage backend takes stream and folder snapshots, lists, dumps and
// restores them, and opens with plain restic at the same place.
func TestThroughTheBridge(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	b, err := local.New(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := restserver.Start(b)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	r := restic.Repo{Bin: bin(t), URL: srv.URL, Password: "pw", Cache: t.TempDir()}
	if ok, err := r.Exists(ctx); err != nil || ok {
		t.Fatalf("exists before init: %v %v", ok, err)
	}
	if err := r.Init(ctx); err != nil {
		t.Fatal(err)
	}
	stream := strings.Repeat("database rows\n", 10000)
	sum, err := r.Backup(ctx, []string{"run=1", "part=db"}, "db.copy", strings.NewReader(stream), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	_ = os.MkdirAll(filepath.Join(src, "a", "skip"), 0o755)
	_ = os.WriteFile(filepath.Join(src, "a", "f.txt"), []byte("hello"), 0o644)
	_ = os.WriteFile(filepath.Join(src, "a", "skip", "x"), []byte("no"), 0o644)
	if _, err := r.Backup(ctx, []string{"run=1", "part=files"}, "", nil, []string{src}, []string{filepath.Join(src, "a", "skip")}); err != nil {
		t.Fatal(err)
	}
	snaps, err := r.Snapshots(ctx, "run=1")
	if err != nil || len(snaps) != 2 {
		t.Fatalf("snapshots: %v %v", snaps, err)
	}
	var out bytes.Buffer
	if err := r.Dump(ctx, sum.SnapshotID, "/db.copy", &out); err != nil || out.String() != stream {
		t.Fatalf("dump: %v (%d bytes)", err, out.Len())
	}
	var files restic.Snapshot
	for _, s := range snaps {
		if s.Tag("part") == "files" {
			files = s
		}
	}
	nodes, err := r.List(ctx, files.ID, filepath.Join(src, "a"))
	if err != nil || len(nodes) != 1 || nodes[0].Name != "f.txt" {
		t.Fatalf("list: %+v %v", nodes, err)
	}
	target := t.TempDir()
	if err := r.Restore(ctx, files.ID, target, []string{filepath.Join(src, "a", "f.txt")}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(target, src, "a", "f.txt")); err != nil || string(b) != "hello" {
		t.Fatalf("restored: %q %v", b, err)
	}
	// Names that read as patterns are restored as the names they are.
	odd := []string{"Invoices [2024]", "what*", "why?", `back\slash`, "open[", "**"}
	src = t.TempDir()
	for _, n := range append(odd, "Invoices 2", "whatever") {
		if err := os.MkdirAll(filepath.Join(src, n), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, n, "scan[1].pdf"), []byte(n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sum, err = r.Backup(ctx, []string{"run=1", "part=odd"}, "", nil, []string{src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, n := range odd {
		want = append(want, filepath.Join(src, n, "scan[1].pdf"))
	}
	target = t.TempDir()
	if err := r.Restore(ctx, sum.SnapshotID, target, want); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadDir(filepath.Join(target, src))
	if err != nil || len(got) != len(odd) {
		t.Fatalf("restored %v, want %v: %v", got, odd, err)
	}
	for _, p := range want {
		if _, err := os.ReadFile(filepath.Join(target, p)); err != nil {
			t.Error(err)
		}
	}
	if err := r.Forget(ctx, []string{sum.SnapshotID}); err != nil {
		t.Fatal(err)
	}
	// Plain restic opens the same folder as its own local repository.
	plain := restic.Repo{Bin: r.Bin, URL: repoDir, Password: "pw", Cache: t.TempDir()}
	if got, err := plain.Snapshots(ctx); err != nil || len(got) != 2 {
		t.Fatalf("plain restic: %v %v", got, err)
	}
	if err := plain.Check(ctx, "1/1"); err != nil {
		t.Fatal(err)
	}
	if err := r.Forget(ctx, []string{files.ID}); err != nil {
		t.Fatal(err)
	}
	if err := r.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.Snapshots(ctx); len(got) != 1 {
		t.Fatalf("after forget: %d snapshots", len(got))
	}
}

// TestReadsWaitingForALock: what is read while another run holds the
// repository is the data alone. restic says that it waits, and a dump
// carried the sentence ahead of the file: a restore beside a backup's
// clean-up called the backup damaged (2026-12-25).
func TestReadsWaitingForALock(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	r := restic.Repo{Bin: bin(t), URL: filepath.Join(dir, "repo"), Password: "p", Cache: filepath.Join(dir, "cache")}
	if err := r.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Backup(ctx, []string{"hearth"}, "/data", strings.NewReader("the data"), nil, nil); err != nil {
		t.Fatal(err)
	}
	// check locks the repository for itself alone; stopped, it keeps it. It
	// is quick, so it may be gone before it is stopped: then once more.
	waited := false
	for try := 0; try < 20 && !waited; try++ {
		hold := exec.Command(r.Bin, "check")
		hold.Env = append(os.Environ(), "RESTIC_REPOSITORY="+r.URL, "RESTIC_PASSWORD=p", "RESTIC_CACHE_DIR="+filepath.Join(dir, "other"))
		if err := hold.Start(); err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
			// A lock still being written has -tmp- in its name.
			if locks, _ := os.ReadDir(filepath.Join(r.URL, "locks")); len(locks) > 0 && !strings.Contains(locks[0].Name(), "-tmp-") {
				break
			}
		}
		_ = hold.Process.Signal(syscall.SIGSTOP)
		time.AfterFunc(3*time.Second, func() { _ = hold.Process.Signal(syscall.SIGCONT) })
		start := time.Now()
		var out bytes.Buffer
		if err := r.Dump(ctx, "latest", "/data", &out); err != nil || out.String() != "the data" {
			t.Fatalf("dump: %q, %v", out.String(), err)
		}
		waited = time.Since(start) > 2*time.Second
		_ = hold.Wait()
	}
	if !waited {
		t.Fatal("no dump waited: nothing was tried")
	}
}

// TestInitTakesItsTime: the wait for a first answer does not end the
// making of a repository on a slow storage. A stand-in for restic finds
// none and takes longer than that wait to make one.
func TestInitTakesItsTime(t *testing.T) {
	wait := restic.OpenWait
	restic.OpenWait = time.Second
	defer func() { restic.OpenWait = wait }()
	dir := t.TempDir()
	prog, made := filepath.Join(dir, "restic"), filepath.Join(dir, "made")
	script := "#!/bin/sh\nfor a in \"$@\"; do\n  case $a in\n  cat) exit 10 ;;\n  init) sleep 2; echo yes > '" + made + "'; exit 0 ;;\n  esac\ndone\n"
	if err := os.WriteFile(prog, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r := restic.Repo{Bin: prog, URL: "rest:http://127.0.0.1:1/", Password: "pw", Cache: filepath.Join(dir, "cache")}
	if err := r.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(made); err != nil {
		t.Fatal(err)
	}
}
