package files_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/storage"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
)

// errFarDown is what a far side that does not answer gives.
var errFarDown = errors.New("the far side does not answer")

// downBackend is a far side that stops answering when down is set: every
// read, listing and write fails as a network does.
type downBackend struct {
	storage.Backend
	down *atomic.Bool
	// hang: every request fails as one that timed out against a far side
	// that does not answer (its own deadline, not the caller's).
	hang *atomic.Bool
}

// errFarHung is what a far side that hangs gives: a request's own timeout.
var errFarHung = fmt.Errorf("the far side did not answer in time: %w", context.DeadlineExceeded)

func (b downBackend) Stat(ctx context.Context, p string) (storage.Info, error) {
	if b.down.Load() {
		return storage.Info{}, errFarDown
	}
	if b.hang.Load() {
		return storage.Info{}, errFarHung
	}
	return b.Backend.Stat(ctx, p)
}

func (b downBackend) List(ctx context.Context, p string) ([]storage.Info, error) {
	if b.down.Load() {
		return nil, errFarDown
	}
	return b.Backend.List(ctx, p)
}

func (b downBackend) Read(ctx context.Context, p string, off, n int64) (io.ReadCloser, error) {
	if b.down.Load() {
		return nil, errFarDown
	}
	if b.hang.Load() {
		return nil, errFarHung
	}
	return b.Backend.Read(ctx, p, off, n)
}

// TestMDown (R31): an external mount's far side fails, and separately one
// mount's root lookup fails once: the mounts are either all listed, as
// they were, or the answer is an error (503); a content read in the mount
// that is down answers 503 `unavailable` naming the mount. Seen failing
// before R31: the external mount was left out of the list while its
// storage could not be opened, a share whose root lookup failed was left
// out, and the read answered the far side's raw error (500); and later,
// when any failure in such a mount, a database's too, was named as the
// mount being down.
func TestMDown(t *testing.T) {
	plain := newEnv(t, nil)
	kv := testenv.Valkey(t)
	primary, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	farDisk, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var down, hang atomic.Bool
	far := downBackend{Backend: farDisk, down: &down, hang: &hang}
	svc := files.New(files.Deps{Pool: plain.pool, Primary: primary, Hub: events.NewHub(kv, slog.Default()), Log: slog.Default(), Locks: files.NewLocks(kv),
		External: func(context.Context, files.ExternalMount) (storage.Backend, error) {
			if down.Load() {
				return nil, errFarDown // the storage cannot even be opened (a sign-in to it fails)
			}
			return far, nil
		}})
	e := &env{t: t, pool: plain.pool, svc: svc, ctx: context.Background(), q: plain.q, us: plain.us}
	dan, ada := e.user("dan"), e.user("ada")
	ext, err := e.q.CreateExternalMount(e.ctx, store.CreateExternalMountParams{OwnerID: &dan.ID, Name: "Far", Kind: "local", Params: []byte(`{}`), GroupIds: []int64{}})
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	f := e.write(dan, "/Far/f.txt", "far bytes")
	if _, err := e.svc.Mkdir(e.ctx, ada, "/shared"); err != nil {
		t.Fatal(err)
	}
	item, _ := e.svc.Stat(e.ctx, ada, "/shared")
	if _, err := e.q.CreateShareRow(e.ctx, store.CreateShareRowParams{AutoPlace: true, OwnerID: ada.ID, FileID: item.ID, ShareType: "user",
		WithUserID: &dan.ID, Permissions: int32(files.PermAll)}); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	before, err := e.svc.SyncMounts(e.ctx, dan, false)
	if err != nil || len(before) != 3 {
		t.Fatalf("mounts %+v, %v", before, err)
	}

	// The far side goes down: the list stays as it was.
	down.Store(true)
	e.svc.ForgetExternal(ext.ID)
	e.svc.Invalidate()
	after, err := e.svc.SyncMounts(e.ctx, dan, false)
	if err != nil {
		t.Fatalf("mounts while a far side is down: %v", err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("the mounts changed while a far side was down:\n%+v\n%+v", before, after)
	}
	// A read in it: 503, naming the mount.
	_, _, err = e.svc.ReadEntry(e.ctx, dan, f.ID, "", 0, -1)
	want := "external:" + strconv.FormatInt(ext.ID, 10)
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Status != 503 || fe.Code != "unavailable" {
		t.Fatalf("a read where the far side is down: %v", err)
	}
	if d, ok := fe.Details.(files.MountDown); !ok || d.Mount != want {
		t.Fatalf("details %#v, want mount %s", fe.Details, want)
	}
	down.Store(false)
	e.svc.ForgetExternal(ext.ID)

	// A far side that hangs (its requests time out by themselves) is down
	// too: 503 naming the mount, never the raw timeout. Seen failing while
	// every error wrapping context.DeadlineExceeded passed unchanged.
	hang.Store(true)
	_, _, err = e.svc.ReadEntry(e.ctx, dan, f.ID, "", 0, -1)
	if !errors.As(err, &fe) || fe.Status != 503 {
		t.Fatalf("a read where the far side hangs: %v", err)
	}
	if d, ok := fe.Details.(files.MountDown); !ok || d.Mount != want {
		t.Fatalf("details %#v, want mount %s", fe.Details, want)
	}
	hang.Store(false)

	// A failure of Hearth's own (its database) in that mount while the far
	// side answers is not the mount's: it passes as it is, never 503
	// naming the mount.
	far1, _ := e.svc.Stat(e.ctx, dan, "/Far")
	dbDown := errors.New("the database did not answer")
	e.svc.FailRowsAt(func(point string) error {
		if point == "rows" {
			return dbDown
		}
		return nil
	})
	_, err = e.svc.WriteTo(e.ctx, dan, files.Target{Parent: far1.ID, Name: "new.txt"}, strings.NewReader("x"), 1, files.WriteOptions{})
	e.svc.FailRowsAt(nil)
	if !errors.Is(err, dbDown) {
		t.Fatalf("a database failure in a mount whose far side answers: %v", err)
	}

	// One root lookup fails, once: an error, never a shorter list.
	failed := false
	e.svc.FailRowsAt(func(point string) error {
		if point == "mount root" && !failed {
			failed = true
			return errors.New("the database did not answer")
		}
		return nil
	})
	got, err := e.svc.SyncMounts(e.ctx, dan, false)
	e.svc.FailRowsAt(nil)
	if !failed {
		t.Fatal("no root lookup was made")
	}
	if err == nil && !reflect.DeepEqual(got, before) {
		t.Fatalf("a failed root lookup left a mount out: %+v", got)
	}
	if got, err := e.svc.SyncMounts(e.ctx, dan, false); err != nil || !reflect.DeepEqual(got, before) {
		t.Fatalf("after the failure: %+v, %v", got, err)
	}
}
