package restic_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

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
