package photos

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/jobs"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
)

// library is a person with a photo library and nothing in it.
type library struct {
	*testing.T
	s  *Service
	lk *files.Locks
	u  files.User
	q  *store.Queries
	in context.Context
}

func newLibrary(t *testing.T) *library {
	t.Helper()
	pool, kv, ctx := testenv.Postgres(t), testenv.Valkey(t), context.Background()
	disk, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hub := events.NewHub(kv, slog.Default())
	lk := files.NewLocks(kv)
	fs := files.New(files.Deps{Pool: pool, Primary: disk, Hub: hub, Log: slog.Default(), Locks: lk})
	var id int64
	if err := pool.QueryRow(ctx, "INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('ana', 'x', decode(md5('ana') || md5('hearth'), 'hex')) RETURNING id").Scan(&id); err != nil {
		t.Fatal(err)
	}
	l := &library{T: t, lk: lk, s: New(Deps{Pool: pool, Files: fs, Jobs: jobs.New(pool, slog.Default(), 1), Hub: hub, Log: slog.Default()}),
		u: files.User{ID: id, Username: "ana"}, q: store.New(pool), in: ctx}
	l.s.Register() // the kinds that what is added queues; nothing runs them
	if _, err := l.q.EnsurePhotoLibrary(ctx, id); err != nil {
		t.Fatal(err)
	}
	return l
}

// put writes a file (its folders first) with a row in the index, and gives
// its id.
func (l *library) put(p string) int64 {
	l.Helper()
	for i := 1; i < len(p); i++ {
		if p[i] != '/' {
			continue
		}
		if _, err := l.s.files.Stat(l.in, l.u, p[:i]); err != nil {
			if _, err := l.s.files.Mkdir(l.in, l.u, p[:i]); err != nil {
				l.Fatal(err)
			}
		}
	}
	n, _, err := l.s.files.Write(l.in, l.u, p, strings.NewReader(p), int64(len(p)), files.WriteOptions{})
	if err != nil {
		l.Fatal(err)
	}
	if _, err := l.q.AddPhotoAssets(l.in, []int64{n.ID}); err != nil {
		l.Fatal(err)
	}
	return n.ID
}

func (l *library) parent(id int64) int64 {
	l.Helper()
	a, err := l.q.PhotoAsset(l.in, id)
	if err != nil {
		l.Fatal(err)
	}
	if a.ParentID == nil {
		return 0
	}
	return *a.ParentID
}

// TestCopiesKeepTheirPairs: with a Live Photo copied to another folder, or
// a picture exported beside a RAW and its JPEG, each video and RAW stays
// under its own photo however often the pairs are made.
func TestCopiesKeepTheirPairs(t *testing.T) {
	l := newLibrary(t)
	stillA, videoA := l.put("/A/IMG_1.HEIC"), l.put("/A/IMG_1.MOV")
	stillB, videoB := l.put("/B/IMG_1.HEIC"), l.put("/B/IMG_1.MOV")
	still2, video2 := l.put("/A/IMG_1 (1).HEIC"), l.put("/A/IMG_1 (1).MOV")
	if _, err := l.s.pool.Exec(l.in, "UPDATE photo_assets SET live_id = 'one'"); err != nil {
		t.Fatal(err)
	}
	jpeg, raw := l.put("/C/DSC1.JPG"), l.put("/C/DSC1.ARW")
	l.put("/C/DSC1.PNG")
	folder, err := l.s.files.Stat(l.in, l.u, "/C")
	if err != nil {
		t.Fatal(err)
	}
	for try := range 3 {
		if _, err := l.q.LinkLivePhoto(l.in, "one"); err != nil {
			t.Fatal(err)
		}
		if _, err := l.q.LinkRawPairs(l.in, store.LinkRawPairsParams{FolderID: folder.ID, RawMimes: rawTypes, StillMimes: stillTypes}); err != nil {
			t.Fatal(err)
		}
		for child, want := range map[int64]int64{videoA: stillA, videoB: stillB, video2: still2, raw: jpeg} {
			if got := l.parent(child); got != want {
				t.Errorf("run %d: %d is under %d, want %d", try, child, got, want)
			}
		}
	}
}

// TestSourceTakesOverWithMarks: a folder above one that is shown takes its
// place, and a photo hidden there stays hidden; a path that comes to show
// another storage keeps none of the first one's photos.
func TestSourceTakesOverWithMarks(t *testing.T) {
	l := newLibrary(t)
	id := l.put("/Trip/Day/a.jpg")
	key, inner, _, err := l.s.files.Where(l.in, l.u, "/Trip/Day")
	if err != nil {
		t.Fatal(err)
	}
	add := func(a area) store.PhotoSource {
		t.Helper()
		have, err := l.q.PhotoSources(l.in, l.u.ID)
		if err != nil {
			t.Fatal(err)
		}
		r, err := l.s.addArea(l.in, l.u, a, have)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	add(area{key: key, inner: inner, point: "/Shared/Day"})
	if err := l.s.syncTree(l.in, key, inner, jobs.PriorityNormal); err != nil {
		t.Fatal(err)
	}
	if _, err := l.s.pool.Exec(l.in, "UPDATE photo_items SET hidden = true"); err != nil {
		t.Fatal(err)
	}
	above := add(area{key: key, inner: parentOf(inner), point: "/Shared"})
	it, err := l.q.PhotoItem(l.in, store.PhotoItemParams{UserID: l.u.ID, FileID: id})
	if err != nil || !it.Hidden || it.SourceID != above.ID {
		t.Fatalf("under the folder above: %+v %v", it, err)
	}
	if have, _ := l.q.PhotoSources(l.in, l.u.ID); len(have) != 1 {
		t.Errorf("sources: %+v", have)
	}
	add(area{key: "home:999999", inner: "", point: "/Shared"})
	if left, err := l.q.PhotoItemsOf(l.in, store.PhotoItemsOfParams{UserID: l.u.ID, Ids: []int64{id}}); err != nil || len(left) != 0 {
		t.Errorf("another storage's photos stay at its old path: %v %v", left, err)
	}
}

// pair puts a JPEG and its RAW in /C, stacked and in the timeline.
func (l *library) pair() (jpeg, raw int64) {
	l.Helper()
	jpeg, raw = l.put("/C/DSC1.JPG"), l.put("/C/DSC1.ARW")
	key, _, _, err := l.s.files.Where(l.in, l.u, "/C")
	if err != nil {
		l.Fatal(err)
	}
	if _, err := l.s.addArea(l.in, l.u, area{key: key, point: Root}, nil); err != nil {
		l.Fatal(err)
	}
	l.sync(raw)
	l.sync(jpeg)
	if l.parent(raw) != jpeg {
		l.Fatal("the RAW is not under its picture")
	}
	return jpeg, raw
}

// sync runs the job a change of the file queues.
func (l *library) sync(id int64) {
	l.Helper()
	if err := l.s.runSync(l.in, json.RawMessage(`{"entry":`+itoa(id)+`}`)); err != nil {
		l.Fatal(err)
	}
}

func (l *library) move(id int64, from, to string) {
	l.Helper()
	if _, _, err := l.s.files.Move(l.in, l.u, from, to, false, nil); err != nil {
		l.Fatal(err)
	}
	l.sync(id)
}

func (l *library) has(p string) bool {
	_, err := l.s.files.Stat(l.in, l.u, p)
	return err == nil
}

// TestMovedRawIsItsOwn: a RAW moved away from its JPEG shows by itself and
// stays when the JPEG is deleted; both moved, one after the other, are a
// pair again.
func TestMovedRawIsItsOwn(t *testing.T) {
	l := newLibrary(t)
	jpeg, raw := l.pair()
	l.put("/D/x.jpg")
	l.move(raw, "/C/DSC1.ARW", "/D/DSC1.ARW")
	if p := l.parent(raw); p != 0 {
		t.Errorf("the moved RAW is under %d", p)
	}
	if it, err := l.q.PhotoItem(l.in, store.PhotoItemParams{UserID: l.u.ID, FileID: raw}); err != nil || !it.Shown {
		t.Errorf("the moved RAW is not shown: %+v %v", it, err)
	}
	l.move(jpeg, "/C/DSC1.JPG", "/D/DSC1.JPG")
	if l.parent(raw) != jpeg {
		t.Error("moved after each other, they are no pair")
	}
	l.move(raw, "/D/DSC1.ARW", "/D/other.ARW")
	if n, err := l.s.Delete(l.in, l.u, []int64{jpeg}); err != nil || n != 1 {
		t.Fatalf("deleted %d, %v", n, err)
	}
	if l.has("/D/DSC1.JPG") || !l.has("/D/other.ARW") {
		t.Error("the JPEG stayed, or the RAW went with it")
	}
}

// TestRefusedPictureKeepsItsPair: a picture that cannot be deleted keeps
// its RAW.
func TestRefusedPictureKeepsItsPair(t *testing.T) {
	l := newLibrary(t)
	jpeg, raw := l.pair()
	key, inner, _, err := l.s.files.Where(l.in, l.u, "/C/DSC1.JPG")
	if err != nil {
		t.Fatal(err)
	}
	lock, err := l.lk.Acquire(l.in, l.u.ID, key, inner, false, false, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := l.s.Delete(l.in, l.u, []int64{jpeg}); err != nil || n != 0 || !l.has("/C/DSC1.ARW") || l.parent(raw) != jpeg {
		t.Errorf("deleted %d, %v; the RAW is there: %v", n, err, l.has("/C/DSC1.ARW"))
	}
	if err := l.lk.Release(l.in, lock.Token); err != nil {
		t.Fatal(err)
	}
	if n, err := l.s.Delete(l.in, l.u, []int64{jpeg}); err != nil || n != 1 || l.has("/C/DSC1.JPG") || l.has("/C/DSC1.ARW") {
		t.Errorf("unlocked: deleted %d, %v", n, err)
	}
}

// TestStorageStateRaisesTheVersion: a storage that stops or starts
// answering is a change of the library, which the open pages take; and its
// source follows a new name.
func TestStorageStateRaisesTheVersion(t *testing.T) {
	l := newLibrary(t)
	var id int64
	if err := l.s.pool.QueryRow(l.in, `INSERT INTO external_mounts (owner_id, name, kind) VALUES ($1, 'Media', 'local') RETURNING id`, l.u.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	key := "ext:" + itoa(id)
	if err := l.q.IncludePhotoMount(l.in, store.IncludePhotoMountParams{UserID: l.u.ID, StorageKey: key}); err != nil {
		t.Fatal(err)
	}
	src, err := l.s.addArea(l.in, l.u, area{key: key, point: "/Media"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	version := func() int64 {
		t.Helper()
		v, err := l.q.PhotoLibraryVersion(l.in, l.u.ID)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	scan := func(want string) {
		t.Helper()
		before := version()
		if err := l.s.runScan(l.in, json.RawMessage(`{"source":`+itoa(src.ID)+`,"user":`+itoa(l.u.ID)+`}`)); err != nil {
			t.Fatal(err)
		}
		if r, err := l.q.PhotoSource(l.in, store.PhotoSourceParams{ID: src.ID, UserID: l.u.ID}); err != nil || r.State != want {
			t.Fatalf("%+v %v, want %s", r, err, want)
		}
		if version() == before {
			t.Errorf("%s: the version did not move", want)
		}
	}
	scan("offline") // no such storage is set up here
	if _, err := l.s.pool.Exec(l.in, "UPDATE mount_points SET path = 'Pictures' WHERE user_id = $1 AND storage_key = $2", l.u.ID, key); err != nil {
		t.Fatal(err)
	}
	l.s.files.Invalidate()
	if _, err := l.s.validate(l.in, l.u); err != nil {
		t.Fatal(err)
	}
	if r, err := l.q.PhotoSource(l.in, store.PhotoSourceParams{ID: src.ID, UserID: l.u.ID}); err != nil || r.Path != "/Pictures" {
		t.Errorf("after the new name: %+v %v", r, err)
	}
	// A folder that can be read stands in for the storage that is back.
	l.put("/Back/a.jpg")
	if _, err := l.s.pool.Exec(l.in, "UPDATE photo_sources SET path = '/Back' WHERE id = $1", src.ID); err != nil {
		t.Fatal(err)
	}
	scan("ok")
}
