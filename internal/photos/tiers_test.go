package photos

import (
	"bytes"
	"context"
	"errors"
	"image"
	"io"
	"log/slog"
	"testing"

	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/photos/meta"
	"hearth/internal/photos/meta/metatest"
	"hearth/internal/storage"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
)

// The local writer renames the complete result, flushes the directory,
// then stats it. Observe that same stat at any removal of its new name.
type tierStore struct {
	*local.Backend
	published string
	statErr   error
	recheck   func()
	failPath  string
	stream    bool
}

// Hide the local file descriptor to exercise a range-backed source.
func (b *tierStore) Read(ctx context.Context, path string, off, length int64) (io.ReadCloser, error) {
	r, err := b.Backend.Read(ctx, path, off, length)
	if err != nil || !b.stream {
		return r, err
	}
	return struct{ io.ReadCloser }{r}, nil
}

func (b *tierStore) Stat(ctx context.Context, path string) (storage.Info, error) {
	info, err := b.Backend.Stat(ctx, path)
	if err == nil && path == b.published && b.recheck != nil {
		run := b.recheck
		b.recheck = nil
		run()
	}
	return info, err
}

func (b *tierStore) Write(ctx context.Context, path string, r io.Reader, n int64) (storage.Info, error) {
	if path == b.failPath {
		return storage.Info{}, errors.New("test cache write failure")
	}
	return b.Backend.Write(ctx, path, r, n)
}

func (b *tierStore) Remove(ctx context.Context, path string) error {
	err := b.Backend.Remove(ctx, path)
	if path == b.published {
		_, b.statErr = b.Stat(ctx, path)
	}
	return err
}

// The generated JPEG already fits both boxes. Interleave another render
// or a replacement at a precise point without sleeps or goroutines.
type tierRenderer struct {
	calls       int
	after       func()
	beforeRead  func()
	readChanged bool
}

func (*tierRenderer) Supported(mime string) bool { return mime == "image/jpeg" }

func (p *tierRenderer) Generate(ctx context.Context, _ string, src files.PreviewSource, _, _ int) ([]byte, string, error) {
	p.calls++
	r, err := src.Open(ctx)
	if err != nil {
		return nil, "", err
	}
	defer r.Close()
	if p.beforeRead != nil {
		p.beforeRead()
	}
	b, err := io.ReadAll(r)
	if p.beforeRead != nil && len(b) != 0 {
		p.readChanged = true
	}
	if err != nil {
		return nil, "", err
	}
	if after := p.after; after != nil {
		p.after = nil
		after()
	}
	return b, "image/jpeg", nil
}

func TestTierConcurrentPublication(t *testing.T) {
	ctx := t.Context()
	pool := testenv.Postgres(t)
	q := store.New(pool)
	kv := testenv.Valkey(t)
	disk, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	b := &tierStore{Backend: disk}
	log := slog.Default()
	fs := files.New(files.Deps{Pool: pool, Primary: b, Hub: events.NewHub(kv, log), Log: log, Locks: files.NewLocks(kv)})
	u := files.User{Username: "viewer"}
	if err := pool.QueryRow(ctx, "INSERT INTO users (username, password_hash, webauthn_handle) VALUES ($1, 'x', $2) RETURNING id",
		u.Username, make([]byte, 32)).Scan(&u.ID); err != nil {
		t.Fatal(err)
	}
	original := metatest.Photo{W: 40, H: 30, Seed: 1}.JPEG()
	replacement := metatest.Photo{W: 30, H: 40, Seed: 2}.JPEG()
	for _, tier := range []Tier{tierGrid, tierPreview} {
		for _, action := range []string{"same", "replace", "before-read", "retry"} {
			t.Run(string(tier)+"/"+action, func(t *testing.T) {
				p := &tierRenderer{}
				s := New(Deps{Pool: pool, Files: fs, Log: log, Previewer: p})
				b.published, b.statErr, b.recheck, b.failPath = "", nil, nil, ""
				path := "/" + string(tier) + "-" + action + ".jpg"
				put := func(data []byte) files.Node {
					t.Helper()
					n, _, err := fs.Write(ctx, u, path, bytes.NewReader(data), int64(len(data)), files.WriteOptions{})
					if err != nil {
						t.Fatal(err)
					}
					return n
				}
				first := put(original)
				if _, err := q.AddPhotoAssets(ctx, []int64{first.ID}); err != nil {
					t.Fatal(err)
				}
				current, want := first, original
				replace := func() {
					current, want = put(replacement), replacement
					if current.ID != first.ID || current.ETag == first.ETag {
						t.Fatal("expected a replacement at the same file ID")
					}
				}
				if action == "retry" {
					if _, err := s.TierOf(ctx, first.ID, tier); err != nil {
						t.Fatal(err)
					}
					stage := t2stage(tier)
					if err := q.SetPhotoStages(ctx, store.SetPhotoStagesParams{Ids: []int64{first.ID}, Stage: stage}); err != nil {
						t.Fatal(err)
					}
					// The job saw its old cache file just as the edit landed.
					old := tierDir(first.ID) + "/" + tierName(tier, first.ETag, ".jpg")
					b.published, b.recheck = old, replace
					if err := s.ensureTier(ctx, first.ID, tier); !errors.Is(err, errPhotoChanged) {
						t.Fatalf("job did not notice the edit: %v", err)
					}
					b.published = ""
					b.failPath = tierDir(current.ID) + "/" + tierName(tier, current.ETag, ".jpg")
					s.log = slog.New(slog.DiscardHandler)
					pic, err := s.TierOf(ctx, current.ID, tier)
					if err != nil || !bytes.Equal(pic.Data, replacement) {
						t.Fatalf("cache failure prevented viewing: %v", err)
					}
					if err := s.ensureTier(ctx, current.ID, tier); err == nil {
						t.Fatal("job succeeded without a cache file")
					}
					waiting, err := q.PhotoStage(ctx, store.PhotoStageParams{FileID: current.ID, Stage: stage})
					if err != nil || waiting.State != "waiting" || waiting.Attempts != 1 {
						t.Fatalf("missing tier marked done: %+v %v", waiting, err)
					}
					if _, err := b.Stat(ctx, old); err != nil {
						t.Fatalf("pruned before successful publication: %v", err)
					}
					b.failPath = ""
					if err := s.ensureTier(ctx, current.ID, tier); err != nil {
						t.Fatal(err)
					}
					if _, err := b.Stat(ctx, old); !errors.Is(err, storage.ErrNotFound) {
						t.Fatalf("did not prune obsolete tier: %v", err)
					}
					done, err := q.PhotoStage(ctx, store.PhotoStageParams{FileID: current.ID, Stage: stage})
					if err != nil || done.State != "done" || done.Attempts != 2 {
						t.Fatalf("retry failed: %+v %v", done, err)
					}
					pic, err = s.TierOf(ctx, current.ID, tier)
					if err != nil || !bytes.Equal(pic.Data, replacement) || p.calls != 4 {
						t.Fatalf("retry did not populate cache: %v, %d renders", err, p.calls)
					}
					return
				}
				if action == "before-read" {
					p.beforeRead = replace
					pic, err := s.TierOf(ctx, first.ID, tier)
					if err == nil || len(pic.Data) != 0 || p.readChanged {
						t.Fatal("the renderer could read replacement bytes through the previous selection")
					}
					return
				}
				p.after = func() {
					if action == "replace" {
						replace()
					}
					pic, err := s.TierOf(ctx, current.ID, tier)
					if err != nil || pic.ETag != current.ETag || !bytes.Equal(pic.Data, want) {
						t.Fatalf("interleaved viewer got the wrong picture: %v", err)
					}
					b.published = tierDir(current.ID) + "/" + tierName(tier, current.ETag, ".jpg")
				}
				outer, err := s.TierOf(ctx, first.ID, tier)
				if b.statErr != nil {
					t.Errorf("a second writer removed the published picture: %v", b.statErr)
				}
				if action == "same" && (err != nil || !bytes.Equal(outer.Data, want)) {
					t.Errorf("same version failed: %v", err)
				}
				if action == "replace" {
					if err == nil || len(outer.Data) != 0 {
						t.Error("served a superseded render")
					}
					old := tierDir(first.ID) + "/" + tierName(tier, first.ETag, ".jpg")
					if _, err := b.Stat(ctx, old); !errors.Is(err, storage.ErrNotFound) {
						t.Errorf("obsolete render kept: %v", err)
					}
					stage, err := q.PhotoStage(ctx, store.PhotoStageParams{FileID: current.ID, Stage: t2stage(tier)})
					if err != nil || stage.Attempts != 1 || stage.State != "done" {
						t.Errorf("obsolete render completed the replacement's stage: %+v %v", stage, err)
					}
				}
				if tier == tierGrid {
					a, err := q.PhotoAsset(ctx, current.ID)
					img, _, decErr := image.Decode(bytes.NewReader(want))
					if err != nil || decErr != nil || !bytes.Equal(a.Thumbhash, Thumbhash(img)) {
						t.Errorf("wrong grid placeholder: %v %v", err, decErr)
					}
				}
				pic, err := s.TierOf(ctx, current.ID, tier)
				if err != nil || pic.ETag != current.ETag || !bytes.Equal(pic.Data, want) || p.calls != 2 {
					t.Errorf("latest picture was not a cache hit: %v, %d renders", err, p.calls)
				}
			})
		}
	}
	t.Run("replacement-placeholder", func(t *testing.T) {
		s := New(Deps{Pool: pool, Files: fs, Log: log, Previewer: &tierRenderer{}})
		put := func(data []byte) files.Node {
			t.Helper()
			n, _, err := fs.Write(ctx, u, "/item.jpg", bytes.NewReader(data), int64(len(data)), files.WriteOptions{})
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		first := put(original)
		ids := []int64{first.ID}
		if _, err := q.AddPhotoAssets(ctx, ids); err != nil {
			t.Fatal(err)
		}
		src, err := q.AddPhotoSource(ctx, store.AddPhotoSourceParams{UserID: u.ID, Path: "/", Kind: "folder", StorageKey: files.HomeKey(u.ID)})
		if err != nil {
			t.Fatal(err)
		}
		if err := q.SetPhotoItems(ctx, store.SetPhotoItemsParams{Users: []int64{u.ID}, Files: ids, Sources: []int64{src.ID}, AllFiles: ids}); err != nil {
			t.Fatal(err)
		}
		save := func(n files.Node) {
			t.Helper()
			if _, err := q.SavePhotoMeta(ctx, store.SavePhotoMetaParams{FileID: n.ID, Etag: n.ETag, Kind: "photo", Mime: n.Mime,
				TakenAt: n.MTime, TakenLocal: n.MTime, DateSource: "file", Orientation: 1, Exif: []byte("{}")}); err != nil {
				t.Fatal(err)
			}
		}
		check := func(n files.Node, present bool) {
			t.Helper()
			rows, err := q.PhotoWindow(ctx, store.PhotoWindowParams{UserID: u.ID, Ids: ids})
			if err != nil || len(rows) != 1 || (len(rows[0].Thumbhash) != 0) != present {
				t.Errorf("timeline placeholder, want present=%v: %v", present, err)
			}
			detail, err := s.AssetOf(ctx, u, n)
			if err != nil || (detail.Thumbhash != "") != present {
				t.Errorf("detail placeholder, want present=%v: %v", present, err)
			}
		}
		save(first)
		if _, err := s.TierOf(ctx, first.ID, tierGrid); err != nil {
			t.Fatal(err)
		}
		check(first, true)
		before, err := q.GetEntryByID(ctx, first.ID)
		if err != nil {
			t.Fatal(err)
		}
		r, err := fs.OpenMetadata(ctx, before)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		b.stream = true
		stream, err := fs.OpenMetadata(ctx, before)
		b.stream = false
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		head := make([]byte, 12)
		if _, err := io.ReadFull(stream, head); err != nil || !bytes.Equal(head, original[:len(head)]) {
			t.Fatalf("opening original range: %v", err)
		}
		next := put(replacement)
		if _, err := stream.Seek(0, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		if n, err := stream.Read(head); n != 0 || !errors.Is(err, files.ErrNotFound) {
			t.Fatalf("changed range reopened: %d bytes, %v", n, err)
		}
		check(next, false)
		save(next)
		check(next, false)
		if _, err := s.TierOf(ctx, next.ID, tierGrid); err != nil {
			t.Fatal(err)
		}
		check(next, true)
		save(next)
		check(next, true)
		// A local metadata worker already had the first version open.
		data, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(data, original) {
			t.Fatalf("metadata changed mid-read: %v", err)
		}
		info, err := meta.Read(&readerAt{r: r}, before.Size)
		if err != nil || info.Width != 40 || info.Height != 30 {
			t.Fatalf("metadata mixed versions: %dx%d %v", info.Width, info.Height, err)
		}
		if err := q.SetPhotoStages(ctx, store.SetPhotoStagesParams{Ids: ids, Stage: "meta"}); err != nil {
			t.Fatal(err)
		}
		if err := s.saveHeader(ctx, before.StorageKey, before, info); !errors.Is(err, errPhotoChanged) {
			t.Fatalf("older headers replaced the latest photo's shape: %v", err)
		}
		if err := s.saveMeta(ctx, 0, before, info, nil, nil); !errors.Is(err, errPhotoChanged) {
			t.Fatalf("old metadata did not ask for a retry: %v", err)
		}
		if err := s.finishCurrent(ctx, before, "meta", metaTool, nil); !errors.Is(err, errPhotoChanged) {
			t.Fatalf("old metadata finished the replacement's job: %v", err)
		}
		stage, err := q.PhotoStage(ctx, store.PhotoStageParams{FileID: next.ID, Stage: "meta"})
		if err != nil || stage.State != "waiting" || stage.Attempts != 0 {
			t.Fatalf("replacement's stage changed: %+v %v", stage, err)
		}
		if _, err := s.readHeader(ctx, before); !errors.Is(err, files.ErrNotFound) {
			t.Errorf("a late header read picked up replacement bytes: %v", err)
		}
		check(next, true)
	})
}
