package copilot

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"hearth/internal/testenv"
)

// Two folders moved into each other at the same moment never both go: a
// loop would take them, and all they hold, out of the tree. Where there is
// one already, asking about it ends.
func TestFoldersNeverLoop(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	s := New(Deps{Pool: pool, Log: slog.New(slog.DiscardHandler)})
	var uid int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('tess', 'x', decode(repeat('cd', 32), 'hex')) RETURNING id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	folder := func(name string) int64 {
		t.Helper()
		f, err := s.CreateFolder(ctx, uid, name, 0)
		if err != nil {
			t.Fatal(err)
		}
		return f.ID
	}
	move := func(id, to int64) error {
		_, err := s.ChangeFolder(ctx, uid, id, FolderChange{Parent: &to})
		return err
	}
	for i := range 20 {
		a, b := folder(fmt.Sprint("a", i)), folder(fmt.Sprint("b", i))
		errs := make(chan error, 2)
		go func() { errs <- move(a, b) }()
		go func() { errs <- move(b, a) }()
		moved := 0
		for range 2 {
			if err := <-errs; err == nil {
				moved++
			} else if err != errFolderLoop {
				t.Fatal(err)
			}
		}
		if moved != 1 {
			t.Fatalf("%d of two moves into each other were made", moved)
		}
	}
	a, b, c := folder("a"), folder("b"), folder("c")
	if _, err := pool.Exec(ctx, "UPDATE copilot_folders SET parent_id = CASE id WHEN $1 THEN $2::bigint ELSE $1::bigint END WHERE id IN ($1, $2)", a, b); err != nil {
		t.Fatal(err)
	}
	if err := move(c, a); err != nil {
		t.Fatalf("a move into an old loop: %v", err)
	}
}
