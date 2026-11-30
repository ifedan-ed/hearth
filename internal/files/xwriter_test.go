package files_test

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/files"
)

// TestXWriter (docs/sync-api.md 18.7, X-writer; docs/sync.md R41): a
// write that arrives between a move's backend rename and its rows waits
// for the move and never records the new place itself. The move is held
// at its commit, with the bytes already at the new place; a writer then
// makes a file there. It must not be answered while the move is held,
// and once the move commits its file must be in the moved folder (the
// same id), not in a folder recorded anew.
func TestXWriter(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	if _, err := e.svc.Mkdir(e.ctx, dan, "/dir"); err != nil {
		t.Fatal(err)
	}
	e.write(dan, "/dir/f.txt", "content")
	dir, _ := e.svc.Stat(e.ctx, dan, "/dir")

	atCommit, release := make(chan struct{}), make(chan struct{})
	e.svc.FailRowsAt(func(p string) error {
		if p == "commit" {
			close(atCommit)
			<-release
		}
		return nil
	})
	moved := make(chan error, 1)
	go func() {
		_, _, err := e.svc.Move(e.ctx, dan, "/dir", "/moved", false, nil)
		moved <- err
	}()
	<-atCommit
	e.svc.FailRowsAt(nil)
	// The bytes are at the new place, the rows not yet committed.
	wrote := make(chan error, 1)
	var n files.Node
	go func() {
		var err error
		n, _, err = e.svc.Write(e.ctx, dan, "/moved/new.txt", strings.NewReader("x"), 1, files.WriteOptions{})
		wrote <- err
	}()
	select {
	case err := <-wrote:
		t.Fatalf("the writer was answered while the move was between its steps: %v", err)
	case <-time.After(700 * time.Millisecond):
	}
	close(release)
	if err := <-moved; err != nil {
		t.Fatalf("the move: %v", err)
	}
	if err := <-wrote; err != nil {
		t.Fatalf("the writer, after the move: %v", err)
	}
	if now, err := e.svc.Stat(e.ctx, dan, "/moved"); err != nil || now.ID != dir.ID {
		t.Fatalf("the moved folder is not the entry it was: %+v %v", now, err)
	}
	if rows := e.one(`SELECT count(*) FROM fs_entries WHERE name = 'moved'`); rows != 1 {
		t.Fatalf("%d entries are named for the new place", rows)
	}
	if parent := e.one(`SELECT parent_id FROM fs_entries WHERE id = $1`, n.ID); parent != dir.ID {
		t.Fatalf("the new file's folder is entry %d, not the moved folder %d", parent, dir.ID)
	}
	if e.read(dan, "/moved/f.txt") != "content" || e.read(dan, "/moved/new.txt") != "x" {
		t.Fatal("the files are not readable at the new place")
	}
}
