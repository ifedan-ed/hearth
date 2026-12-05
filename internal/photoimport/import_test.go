package photoimport_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/app"
	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/files"
	"hearth/internal/importkit"
	"hearth/internal/photoimport"
	"hearth/internal/photos/meta/metatest"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

// fake is a photo library in memory with the readers a real one has, and
// a count of the originals read (to prove a rerun downloads nothing it
// has) and of the listings asked (incremental or whole).
// scripts/test-photoimport.sh does the same against a real Immich.
type fake struct {
	mu      sync.Mutex
	assets  map[string]*fakeAsset
	albums  []photoimport.Album
	members map[string][]string
	people  map[string]photoimport.Person
	faces   map[string][]photoimport.Face
	opens   int
	sinces  []time.Time
}

type fakeAsset struct {
	a       photoimport.Asset
	data    []byte
	updated time.Time
}

func (f *fake) ID() string { return "https://photos.test owner-1" }

func (f *fake) List(_ context.Context, since time.Time) (photoimport.Listing, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sinces = append(f.sinces, since)
	ls := photoimport.Listing{Counted: -1, Left: []importkit.Item{{Kind: "photo", Name: "old.jpg", Reason: "in Immich's trash"}}}
	for _, x := range f.assets {
		if since.IsZero() || x.updated.After(since) {
			ls.Assets = append(ls.Assets, x.a)
		}
	}
	return ls, nil
}

func (f *fake) Get(_ context.Context, id string) (photoimport.Asset, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	x, ok := f.assets[id]
	if !ok {
		return photoimport.Asset{}, false, nil
	}
	return x.a, true, nil
}

func (f *fake) Open(_ context.Context, a photoimport.Asset) io.ReadCloser {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opens++
	return io.NopCloser(bytes.NewReader(f.assets[a.ID].data))
}

func (f *fake) Albums(context.Context) ([]photoimport.Album, []importkit.Item, error) {
	return f.albums, []importkit.Item{{Kind: "album", Name: "Theirs", Reason: "another Immich account's album, shared with this one"}}, nil
}

func (f *fake) Members(_ context.Context, a photoimport.Album) ([]string, error) {
	return f.members[a.ID], nil
}

func (f *fake) WithPeople(context.Context) ([]photoimport.Asset, map[string]photoimport.Person, error) {
	var out []photoimport.Asset
	for _, x := range f.assets {
		if len(x.a.People) > 0 {
			out = append(out, x.a)
		}
	}
	return out, f.people, nil
}

func (f *fake) Faces(_ context.Context, id string) ([]photoimport.Face, error) {
	return f.faces[id], nil
}

// put adds or changes an asset with these bytes, now.
func (f *fake) put(a photoimport.Asset, data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := sha1.Sum(data)
	a.SHA1, a.Size = s[:], int64(len(data))
	if a.Placed.IsZero() {
		a.Placed = a.Local
	}
	if a.FileTime.IsZero() {
		a.FileTime = a.Taken
	}
	f.assets[a.ID] = &fakeAsset{a: a, data: data, updated: time.Now()}
}

// touch changes an asset's details now.
func (f *fake) touch(id string, edit func(*photoimport.Asset)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	edit(&f.assets[id].a)
	f.assets[id].updated = time.Now()
}

func jpeg(seed uint64, taken time.Time) []byte {
	return metatest.Photo{W: 64, H: 48, Seed: seed, Taken: taken, Offset: "+02:00"}.JPEG()
}

func at(y int, m time.Month, d, h int) time.Time { return time.Date(y, m, d, h, 0, 0, 0, time.UTC) }

type world struct {
	t    *testing.T
	ctx  context.Context
	a    *app.App
	acct photoimport.Account
	u    files.User
	src  *fake
}

func newWorld(t *testing.T) *world {
	testenv.Postgres(t)
	testenv.Valkey(t)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	pub, _ := url.Parse("http://localhost:1")
	cfg := &config.Config{PublicURL: pub, DatabaseURL: os.Getenv("TEST_DATABASE_URL"), DatabaseMaxConns: 10, ValkeyURL: os.Getenv("TEST_VALKEY_URL"),
		MasterKey: key, LogLevel: "error", Storage: config.Storage{Kind: "local", Dir: t.TempDir()},
		Files:  config.Files{SyncGoneDays: 90, SyncHashRate: 16 << 20, SyncRestoreGuard: config.RestoreGuardFolder, SyncLineageDir: t.TempDir()},
		Photos: config.Photos{Enabled: true, RateDay: 1000, RateNight: 1000},
		Jobs:   config.Jobs{PauseMemory: 100, PauseCPU: 100, TimeZone: time.UTC}}
	ctx, cancel := context.WithCancel(context.Background())
	a, err := app.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	go a.Hub.Run(ctx)
	go func() { _ = a.Jobs.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		a.Close()
	})
	u, err := a.Users.Create(ctx, audit.Actor{Name: "test"}, users.NewUser{Username: "nora", Password: "long enough password"})
	if err != nil {
		t.Fatal(err)
	}
	src := &fake{assets: map[string]*fakeAsset{}, members: map[string][]string{}, people: map[string]photoimport.Person{},
		faces: map[string][]photoimport.Face{}}
	off := int16(120)
	plain := func(id, name string, seed uint64, taken time.Time) photoimport.Asset {
		return photoimport.Asset{ID: id, Name: name, HasDate: true, Taken: taken.Add(-2 * time.Hour), Local: taken, Offset: &off}
	}
	src.put(plain("a1", "IMG_0001.JPG", 1, at(2024, 6, 1, 10)), jpeg(1, at(2024, 6, 1, 10)))
	// The same name in the same month, other bytes: a camera counting
	// again. The first in time keeps the name.
	src.put(plain("a2", "IMG_0001.JPG", 2, at(2024, 6, 20, 10)), jpeg(2, at(2024, 6, 20, 10)))
	// Details: a corrected date and place, a description, a rating, a
	// favourite, archived, in a stack.
	lat, lon := 52.52, 13.405
	d := plain("a3", "IMG_0003.JPG", 3, at(2023, 12, 31, 23))
	d.Lat, d.Lon, d.Description, d.Rating, d.Favourite, d.Archived, d.Stack, d.StackPrimary = &lat, &lon, "New year", 4, true, true, "s1", true
	src.put(d, jpeg(3, at(2020, 1, 1, 0)))
	// A Live Photo whose files carry no identifier: paired by the source.
	live := plain("l1", "LIVE_0001.JPG", 4, at(2025, 8, 14, 9))
	live.LiveVideo = "l2"
	src.put(live, jpeg(4, at(2025, 8, 14, 9)))
	src.put(photoimport.Asset{ID: "l2", Name: "LIVE_0001.MOV", Video: true, HasDate: true, Taken: live.Taken, Local: live.Local},
		metatest.Movie{W: 64, H: 48, Duration: 2 * time.Second}.MOV())
	// A RAW with its JPEG.
	src.put(plain("r1", "DSC_0001.JPG", 5, at(2025, 8, 15, 9)), jpeg(5, at(2025, 8, 15, 9)))
	src.put(plain("r2", "DSC_0001.NEF", 5, at(2025, 8, 15, 9)), metatest.Photo{W: 64, H: 48, Seed: 5, Taken: at(2025, 8, 15, 9)}.RAW())
	// No date at all: placed by the file's date.
	src.put(photoimport.Asset{ID: "n1", Name: "scan.png", Placed: at(2022, 2, 2, 2), FileTime: at(2022, 2, 2, 2)}, jpeg(6, time.Time{}))
	return &world{t: t, ctx: ctx, a: a, acct: photoimport.Account{ID: u.ID, Username: "nora"},
		u: files.User{ID: u.ID, Username: "nora"}, src: src}
}

func (w *world) run(opt photoimport.Options) *photoimport.Report {
	w.t.Helper()
	rep, err := w.a.PhotoImporter.Run(w.ctx, w.src, w.acct, opt)
	if err != nil {
		w.t.Fatal(err)
	}
	return rep
}

func (w *world) read(p string) []byte {
	w.t.Helper()
	r, _, err := w.a.Files.Read(w.ctx, w.u, p, 0, -1)
	if err != nil {
		w.t.Fatalf("%s: %v", p, err)
	}
	defer r.Close()
	b, _ := io.ReadAll(r)
	return b
}

func (w *world) write(p string, b []byte) files.Node {
	w.t.Helper()
	for _, d := range parents(p) {
		_, _ = w.a.Files.Mkdir(w.ctx, w.u, d)
	}
	n, _, err := w.a.Files.Write(w.ctx, w.u, p, bytes.NewReader(b), int64(len(b)), files.WriteOptions{})
	if err != nil {
		w.t.Fatal(err)
	}
	return n
}

func parents(p string) []string {
	var out []string
	for d := path.Dir(p); d != "/"; d = path.Dir(d) {
		out = append([]string{d}, out...)
	}
	return out
}

func kindOf(r *photoimport.Report, k string) *importkit.KindReport {
	for _, x := range r.Kinds {
		if x.Kind == k {
			return x
		}
	}
	return importkit.NewKind(k)
}

// indexed waits until Photos has read every file of the account
// (the meta stage, which lays the import's facts over the file's).
func (w *world) indexed() {
	w.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		var waiting int
		_ = w.a.Pool.QueryRow(w.ctx, `SELECT count(*) FROM photo_stages WHERE stage = 'meta' AND state = 'waiting'`).Scan(&waiting)
		var unread int
		_ = w.a.Pool.QueryRow(w.ctx, `SELECT count(*) FROM photo_assets WHERE indexed_at IS NULL`).Scan(&unread)
		if waiting == 0 && unread == 0 {
			return
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("not indexed: %d meta stages waiting, %d assets unread", waiting, unread)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func sha256hex(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

var copyAll = photoimport.Options{Copy: true, Albums: true, People: true}

// The whole life of an import against real Postgres, files and Photos:
// a dry run that writes nothing; the first copy (placed by month, the
// clash rule, pairs, details, a photo the account had already found by
// hash); a rerun that reads nothing; changes at the source followed;
// changes in Hearth kept; a removed photo not brought back; an
// interrupted copy finished; --max-bytes.
func TestImportRuns(t *testing.T) {
	w := newWorld(t)
	// The account has one of the photos already, outside Photos' folders.
	had := w.src.assets["r1"].data
	mine := w.write("/Camera/mine.jpg", had)

	dry := w.run(photoimport.Options{Copy: true, DryRun: true})
	if k := kindOf(dry, "photos"); k.Created != 6 || k.Present != 1 {
		t.Errorf("dry run photos %+v", k)
	}
	if _, err := w.a.Files.Stat(w.ctx, w.u, "/Photos"); err == nil {
		t.Errorf("the dry run made /Photos")
	}
	if len(w.src.sinces) != 1 || w.src.opens != 0 {
		t.Errorf("the dry run read %d originals", w.src.opens)
	}

	r1 := w.run(copyAll)
	if k := kindOf(r1, "photos"); k.Created != 6 || k.Present != 1 || len(k.Failed) != 0 {
		t.Fatalf("photos %+v", k)
	}
	if k := kindOf(r1, "videos"); k.Created != 1 {
		t.Errorf("videos %+v", k)
	}
	// Placed by month, names kept; the later same-named photo takes its
	// hash's first six characters.
	a2 := w.src.assets["a2"].data
	for p, want := range map[string][]byte{
		"/Photos/2024/2024-06/IMG_0001.JPG":                             w.src.assets["a1"].data,
		"/Photos/2024/2024-06/IMG_0001 (" + sha256hex(a2)[:6] + ").JPG": a2,
		"/Photos/2023/2023-12/IMG_0003.JPG":                             w.src.assets["a3"].data,
		"/Photos/2025/2025-08/LIVE_0001.JPG":                            w.src.assets["l1"].data,
		"/Photos/2025/2025-08/LIVE_0001.MOV":                            w.src.assets["l2"].data,
		"/Photos/2025/2025-08/DSC_0001.NEF":                             w.src.assets["r2"].data,
		"/Photos/2022/2022-02/scan.png":                                 w.src.assets["n1"].data,
	} {
		if got := w.read(p); !bytes.Equal(got, want) {
			t.Errorf("%s: %d bytes, want %d", p, len(got), len(want))
		}
	}
	// The JPEG of the RAW pair was the account's already: not copied.
	if _, err := w.a.Files.Stat(w.ctx, w.u, "/Photos/2025/2025-08/DSC_0001.JPG"); err == nil {
		t.Errorf("a photo the account had was copied again")
	}
	n, _ := w.a.Files.Stat(w.ctx, w.u, "/Photos/2023/2023-12/IMG_0003.JPG")
	if !n.MTime.Equal(w.src.assets["a3"].a.Taken) {
		t.Errorf("time %v", n.MTime)
	}
	w.indexed()
	// The source's corrected date, zone and place, its description and
	// rating, over what the file says (2020); archived; a favourite.
	var taken time.Time
	var local time.Time
	var offset int16
	var source, desc string
	var rating int16
	var la float64
	if err := w.a.Pool.QueryRow(w.ctx, `SELECT taken_at, taken_local, tz_offset, date_source, description, rating, latitude FROM photo_assets WHERE file_id = $1`, n.ID).
		Scan(&taken, &local, &offset, &source, &desc, &rating, &la); err != nil {
		t.Fatal(err)
	}
	if !taken.Equal(w.src.assets["a3"].a.Taken) || local.Year() != 2023 || offset != 120 || source != "import" || desc != "New year" || rating != 4 || la != 52.52 {
		t.Errorf("details %v %v %d %s %q %d %v", taken, local, offset, source, desc, rating, la)
	}
	var archived bool
	_ = w.a.Pool.QueryRow(w.ctx, `SELECT archived FROM photo_items WHERE user_id = $1 AND file_id = $2`, w.acct.ID, n.ID).Scan(&archived)
	ex, _ := w.a.Files.ExtrasOf(w.ctx, w.u, []int64{n.ID})
	if !archived || !ex.Favourite[n.ID] {
		t.Errorf("archived %v, favourite %v", archived, ex.Favourite[n.ID])
	}
	// The Live Photo's video under its still, though neither file names
	// the other.
	still, _ := w.a.Files.Stat(w.ctx, w.u, "/Photos/2025/2025-08/LIVE_0001.JPG")
	video, _ := w.a.Files.Stat(w.ctx, w.u, "/Photos/2025/2025-08/LIVE_0001.MOV")
	var parent *int64
	var role string
	_ = w.a.Pool.QueryRow(w.ctx, `SELECT parent_id, role FROM photo_assets WHERE file_id = $1`, video.ID).Scan(&parent, &role)
	if parent == nil || *parent != still.ID || role != "live" {
		t.Errorf("live video parent %v role %q", parent, role)
	}
	// The present photo carries the source's details.
	var factsFile int64
	_ = w.a.Pool.QueryRow(w.ctx, `SELECT file_id FROM photo_import_assets WHERE source_asset = 'r1'`).Scan(&factsFile)
	if factsFile != mine.ID {
		t.Errorf("the present photo's details on %d, want %d", factsFile, mine.ID)
	}

	// Again: nothing read, nothing written, and only what changed asked
	// for.
	opens := w.src.opens
	r2 := w.run(copyAll)
	for _, k := range r2.Kinds {
		if k.Created+k.Updated != 0 || len(k.Failed) != 0 {
			t.Errorf("rerun %s: %+v", k.Kind, k)
		}
	}
	if w.src.opens != opens {
		t.Errorf("the rerun read %d originals", w.src.opens-opens)
	}
	if last := w.src.sinces[len(w.src.sinces)-1]; last.IsZero() || !r2.Incremental {
		t.Errorf("the rerun listed everything (since %v)", last)
	}

	// Changed at the source: a description, a favourite taken away, a new
	// original for a1, a new photo.
	time.Sleep(10 * time.Millisecond)
	w.src.touch("a3", func(a *photoimport.Asset) { a.Description, a.Favourite = "New year's eve", false })
	w.src.put(w.src.assets["a1"].a, jpeg(11, at(2024, 6, 1, 10)))
	w.src.put(photoimport.Asset{ID: "a9", Name: "IMG_0009.JPG", HasDate: true, Taken: at(2024, 7, 1, 8), Local: at(2024, 7, 1, 10)}, jpeg(9, at(2024, 7, 1, 10)))
	r3 := w.run(copyAll)
	if k := kindOf(r3, "photos"); k.Created != 1 || k.Updated != 1 {
		t.Errorf("third run photos %+v", k)
	}
	if !bytes.Equal(w.read("/Photos/2024/2024-06/IMG_0001.JPG"), w.src.assets["a1"].data) {
		t.Errorf("a1 not updated")
	}
	w.indexed()
	_ = w.a.Pool.QueryRow(w.ctx, `SELECT description FROM photo_assets WHERE file_id = $1`, n.ID).Scan(&desc)
	ex, _ = w.a.Files.ExtrasOf(w.ctx, w.u, []int64{n.ID})
	if desc != "New year's eve" || ex.Favourite[n.ID] {
		t.Errorf("source changes: %q, favourite %v", desc, ex.Favourite[n.ID])
	}

	// Changed in Hearth: archive undone here; then the source archives it
	// again and changes the favourite; Hearth's archive is kept. A photo
	// deleted in Hearth is not brought back. A copy edited in Hearth is
	// kept when its original changes.
	if _, err := w.a.Photos.Mark(w.ctx, w.u, []int64{n.ID}, ptr(false), nil); err != nil {
		t.Fatal(err)
	}
	if err := w.a.Files.Delete(w.ctx, w.u, "/Photos/2024/2024-07/IMG_0009.JPG", nil); err != nil {
		t.Fatal(err)
	}
	w.write("/Photos/2022/2022-02/scan.png", []byte("edited in Hearth"))
	time.Sleep(10 * time.Millisecond)
	w.src.touch("a3", func(a *photoimport.Asset) { a.Archived, a.Favourite = false, true })
	w.src.touch("a3", func(a *photoimport.Asset) { a.Archived = true })
	w.src.touch("a9", func(a *photoimport.Asset) { a.Description = "again" })
	w.src.put(w.src.assets["n1"].a, jpeg(66, time.Time{}))
	r4 := w.run(copyAll)
	_ = w.a.Pool.QueryRow(w.ctx, `SELECT archived FROM photo_items WHERE user_id = $1 AND file_id = $2`, w.acct.ID, n.ID).Scan(&archived)
	if archived {
		t.Errorf("the archive undone in Hearth was redone")
	}
	reasons := map[string]bool{}
	for _, k := range r4.Kinds {
		for _, s := range k.Skipped {
			reasons[s.Name+": "+s.Reason] = true
		}
	}
	for _, want := range []string{"IMG_0003.JPG: archive changed in Hearth since it was copied; kept",
		"IMG_0009.JPG: " + importkit.ReasonRemovedHere, "scan.png: " + importkit.ReasonChangedHere} {
		if !reasons[want] {
			t.Errorf("not reported: %s (%v)", want, reasons)
		}
	}
	if _, err := w.a.Files.Stat(w.ctx, w.u, "/Photos/2024/2024-07/IMG_0009.JPG"); err == nil {
		t.Errorf("the deleted photo was brought back")
	}
	if string(w.read("/Photos/2022/2022-02/scan.png")) != "edited in Hearth" {
		t.Errorf("Hearth's edit overwritten")
	}

	// Interrupted: begun (recorded) and half written; the next run
	// finishes it.
	w.src.put(photoimport.Asset{ID: "i1", Name: "HALF.JPG", HasDate: true, Taken: at(2021, 3, 3, 3), Local: at(2021, 3, 3, 3)}, jpeg(12, at(2021, 3, 3, 3)))
	if err := importkit.NewLedger(w.a.Pool, photoimport.LedgerName, w.acct.ID, w.src.ID()).Put(w.ctx, "asset",
		importkit.Record{SourceID: "i1", Target: "/Photos/2021/2021-03/HALF.JPG"}); err != nil {
		t.Fatal(err)
	}
	w.write("/Photos/2021/2021-03/HALF.JPG", w.src.assets["i1"].data[:10])
	r5 := w.run(photoimport.Options{Copy: true})
	if k := kindOf(r5, "photos"); k.Created != 1 || len(k.Failed) != 0 {
		t.Errorf("resumed %+v", k)
	}
	if !bytes.Equal(w.read("/Photos/2021/2021-03/HALF.JPG"), w.src.assets["i1"].data) {
		t.Errorf("the interrupted copy not finished")
	}

	// --max-bytes stops before the limit; the run after finishes.
	w.src.put(photoimport.Asset{ID: "m1", Name: "M1.JPG", HasDate: true, Taken: at(2021, 4, 1, 1), Local: at(2021, 4, 1, 1)}, jpeg(13, at(2021, 4, 1, 1)))
	w.src.put(photoimport.Asset{ID: "m2", Name: "M2.JPG", HasDate: true, Taken: at(2021, 4, 2, 1), Local: at(2021, 4, 2, 1)}, jpeg(14, at(2021, 4, 2, 1)))
	limit := w.src.assets["m1"].a.Size + 10
	r6 := w.run(photoimport.Options{Copy: true, MaxBytes: limit})
	if !r6.LimitReached || r6.LeftFiles != 1 || kindOf(r6, "photos").Bytes > limit {
		t.Errorf("limit: reached %v, left %d, bytes %d", r6.LimitReached, r6.LeftFiles, kindOf(r6, "photos").Bytes)
	}
	r7 := w.run(photoimport.Options{Copy: true})
	if k := kindOf(r7, "photos"); k.Created != 1 {
		t.Errorf("after the limit %+v", k)
	}
}

// Albums and people are kept as rows for Photos' later steps; a photo not
// copied is missing from its album, said in the report; faces are read
// again only when the people on a photo change.
func TestAlbumsAndPeople(t *testing.T) {
	w := newWorld(t)
	birth := time.Date(1990, 5, 1, 0, 0, 0, 0, time.UTC)
	w.src.people["p1"] = photoimport.Person{ID: "p1", Name: "Ada", Birth: &birth, Updated: at(2025, 1, 1, 0)}
	w.src.touch("a1", func(a *photoimport.Asset) { a.People = []string{"p1"} })
	w.src.faces["a1"] = []photoimport.Face{{ID: "f1", Person: "p1", X1: 10, Y1: 20, X2: 30, Y2: 40, W: 64, H: 48},
		{ID: "f2", Person: "p9", P: photoimport.Person{ID: "p9", Name: "Hidden one", Hidden: true}, X1: 1, Y1: 1, X2: 5, Y2: 5, W: 64, H: 48}}
	w.src.albums = []photoimport.Album{{ID: "al1", Name: "Holiday", Description: "Sea", Order: "asc", Cover: "a3", Tag: "t1",
		Created: at(2025, 1, 1, 0), Updated: at(2025, 1, 2, 0), SharedWith: []string{"Bea"}}}
	w.src.members["al1"] = []string{"a3", "a1", "gone"}
	r := w.run(copyAll)
	if k := kindOf(r, "albums"); k.Created != 1 || len(k.Skipped) != 1 {
		t.Errorf("albums %+v", k)
	}
	if len(r.Shared) != 1 || r.Shared[0].With[0] != "Bea" {
		t.Errorf("shared %+v", r.Shared)
	}
	if !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, `"Holiday": 1 of its 3 photos`) }) {
		t.Errorf("the missing member not reported: %v", r.Notes)
	}
	var name, order string
	var members int
	_ = w.a.Pool.QueryRow(w.ctx, `SELECT a.name, a.sort_order, (SELECT count(*) FROM photo_import_album_assets m WHERE m.album = a.album)
		FROM photo_import_albums a WHERE album = 'al1'`).Scan(&name, &order, &members)
	if name != "Holiday" || order != "asc" || members != 2 {
		t.Errorf("album %q %q %d", name, order, members)
	}
	var faces int
	var who string
	_ = w.a.Pool.QueryRow(w.ctx, `SELECT count(*) FROM photo_import_faces`).Scan(&faces)
	_ = w.a.Pool.QueryRow(w.ctx, `SELECT string_agg(name, ',' ORDER BY name) FROM photo_import_people`).Scan(&who)
	if faces != 2 || who != "Ada,Hidden one" {
		t.Errorf("faces %d people %q", faces, who)
	}
	// Again: nothing changed, no faces read.
	w.src.faces["a1"] = nil
	r2 := w.run(copyAll)
	if k := kindOf(r2, "faces"); k.Created+k.Updated != 0 || k.Unchanged != 1 {
		t.Errorf("faces read again %+v", k)
	}
	if k := kindOf(r2, "albums"); k.Updated != 1 {
		// Not whole (a member is missing): read again each run.
		t.Errorf("albums on the rerun %+v", k)
	}
}

func ptr[T any](v T) *T { return &v }
