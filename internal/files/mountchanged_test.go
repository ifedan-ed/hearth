package files_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/storage"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
)

// A mount another process changed (the web, while the jobs have it open)
// is used as it is now: what is written next goes to its new place, and
// one made read only takes no more.
func TestMountChangedByAnotherProcess(t *testing.T) {
	plain := newEnv(t, nil)
	kv := testenv.Valkey(t)
	primary, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, second := t.TempDir(), t.TempDir()
	svc := files.New(files.Deps{Pool: plain.pool, Primary: primary, Hub: events.NewHub(kv, slog.Default()), Log: slog.Default(), Locks: files.NewLocks(kv),
		External: func(_ context.Context, m files.ExternalMount) (storage.Backend, error) {
			b, err := local.New(m.Params["path"])
			if err == nil && m.ReadOnly {
				return storage.ReadOnly(b), nil
			}
			return b, err
		}})
	e := &env{t: t, pool: plain.pool, svc: svc, ctx: context.Background(), q: plain.q, us: plain.us}
	dan := e.user("dan")
	ext, err := e.q.CreateExternalMount(e.ctx, store.CreateExternalMountParams{OwnerID: &dan.ID, Name: "Far", Kind: "local",
		Params: []byte(`{"path":"` + first + `"}`), GroupIds: []int64{}})
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	e.write(dan, "/Far/one.txt", "one")
	if _, err := os.Stat(filepath.Join(first, "one.txt")); err != nil {
		t.Fatal(err)
	}
	// Changed in the database alone, as another process leaves it.
	change := func(path string, readOnly bool) {
		t.Helper()
		if err := e.q.UpdateExternalMount(e.ctx, store.UpdateExternalMountParams{ID: ext.ID, Name: "Far",
			Params: []byte(`{"path":"` + path + `"}`), ReadOnly: readOnly, GroupIds: []int64{}}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3200 * time.Millisecond) // mountTTL
		e.svc.Invalidate()
	}
	change(second, false)
	e.write(dan, "/Far/two.txt", "two")
	if _, err := os.Stat(filepath.Join(second, "two.txt")); err != nil {
		t.Errorf("written to the old place: %v", err)
	}
	change(second, true)
	if _, _, err := e.svc.Write(e.ctx, dan, "/Far/three.txt", strings.NewReader("three"), 5, files.WriteOptions{}); err == nil {
		t.Error("written to a mount that is read only now")
	}
}
