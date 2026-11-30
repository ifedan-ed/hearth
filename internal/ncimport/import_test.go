package ncimport

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/importkit"
	"hearth/internal/notes"
	"hearth/internal/pim"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

// fake is a Nextcloud account in memory: the same readers as the real
// one, and a count of the file contents read (to prove a rerun reads
// nothing unchanged). scripts/test-ncimport.sh does the same against a
// real Nextcloud.
type fake struct {
	mu    sync.Mutex
	cals  map[string]map[string]Object // calendar uri -> name -> object
	books map[string]map[string]Object
	notes []Note
	files map[string]fakeFile
	opens int
}

type fakeFile struct {
	e        Entry
	data     string
	versions []fakeVersion
}

type fakeVersion struct {
	v    Version
	data string
}

func (f *fake) ID() string                     { return "https://cloud.test nora" }
func (f *fake) Calendars() CollectionReader    { return fakeColls{f, f.cals, true} }
func (f *fake) AddressBooks() CollectionReader { return fakeColls{f, f.books, false} }
func (f *fake) Notes() NoteReader              { return fakeNotes{f} }
func (f *fake) Files() FileReader              { return f }

// fakeNotes reads the fake's notes (a type of its own: Source has a
// Notes method too).
type fakeNotes struct{ f *fake }

func (n fakeNotes) Notes(context.Context) ([]Note, error) { return n.f.notes, nil }

func (fakeNotes) Attachment(context.Context, Note, string) ([]byte, error) { return nil, ErrNotFound }

type fakeColls struct {
	f    *fake
	m    map[string]map[string]Object
	cals bool
}

func (c fakeColls) Collections(context.Context) ([]Collection, []Left, error) {
	var out []Collection
	for uri := range c.m {
		coll := Collection{URI: uri, Name: strings.ToUpper(uri[:1]) + uri[1:]}
		if c.cals {
			coll.Color, coll.Components = "#0082c9", []string{"VEVENT", "VTODO"}
		}
		out = append(out, coll)
	}
	return out, []Left{{Name: "Birthdays", Reason: "generated"}}, nil
}

func (c fakeColls) Objects(_ context.Context, coll Collection) ([]ObjectRef, error) {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	var out []ObjectRef
	for _, o := range c.m[coll.URI] {
		out = append(out, o.ObjectRef)
	}
	return out, nil
}

func (c fakeColls) Fetch(_ context.Context, coll Collection, names []string) ([]Object, error) {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	var out []Object
	for _, n := range names {
		out = append(out, c.m[coll.URI][n])
	}
	return out, nil
}

func (f *fake) List(_ context.Context, dir string) ([]Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Entry
	for p, ff := range f.files {
		if parent := p[:strings.LastIndex(p, "/")]; parent == strings.TrimSuffix(dir, "/") || (dir == "/" && parent == "") {
			out = append(out, ff.e)
		}
	}
	return out, nil
}

func (f *fake) Open(_ context.Context, e Entry) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opens++
	return io.NopCloser(strings.NewReader(f.files[e.Path].data)), nil
}

func (f *fake) Versions(_ context.Context, e Entry) ([]Version, error) {
	var out []Version
	for _, v := range f.files[e.Path].versions {
		out = append(out, v.v)
	}
	return out, nil
}

func (f *fake) OpenVersion(_ context.Context, e Entry, v Version) (io.ReadCloser, error) {
	for _, fv := range f.files[e.Path].versions {
		if fv.v.ID == v.ID {
			return io.NopCloser(strings.NewReader(fv.data)), nil
		}
	}
	return nil, ErrNotFound
}

// put sets a file's content (a new etag each time).
func (f *fake) put(p, data string, at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ff := f.files[p]
	ff.e = Entry{Path: p, Size: int64(len(data)), ETag: fmt.Sprintf("e%d", time.Now().UnixNano()), MTime: at.UTC().Truncate(time.Second),
		FileID: p, Favorite: ff.e.Favorite, Tags: ff.e.Tags}
	ff.data = data
	f.files[p] = ff
}

func (f *fake) dir(p string) { f.files[p] = fakeFile{e: Entry{Path: p, IsDir: true}} }

func event(uid, summary string) Object {
	data := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20250101T000000Z\r\n" +
		"DTSTART:20250301T090000Z\r\nDURATION:PT1H\r\nSUMMARY:" + summary + "\r\nORGANIZER:mailto:nora@example.org\r\n" +
		"ATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:bob@example.org\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	return Object{ObjectRef: ObjectRef{Name: uid + ".ics", ETag: fmt.Sprintf("%x", len(data)+len(summary)*7)}, Data: []byte(data)}
}

type world struct {
	t     *testing.T
	ctx   context.Context
	im    *Importer
	acct  Account
	files *files.Service
	pim   *pim.Service
	src   *fake
}

func newWorld(t *testing.T) *world {
	pool := testenv.Postgres(t)
	kv := testenv.Valkey(t)
	b, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hub := events.NewHub(kv, slog.Default())
	fs := files.New(files.Deps{Pool: pool, Primary: b, Hub: hub, Log: slog.Default(), Locks: files.NewLocks(kv),
		Options: files.Options{MaxVersions: 50}})
	ps := pim.New(pim.Deps{Pool: pool, Log: slog.Default()})
	ns := notes.New(notes.Deps{Pool: pool, Files: fs, Hub: hub, KV: kv, Log: slog.Default()})
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	us := users.New(pool, password.NewHasher(fast, 2, ""), noSessions{}, nil)
	u, err := us.Create(context.Background(), audit.Actor{}, users.NewUser{Username: "nora", Password: "long enough password", Email: "nora@example.org"})
	if err != nil {
		t.Fatal(err)
	}
	old := time.Date(2024, 5, 1, 8, 0, 0, 0, time.UTC)
	src := &fake{cals: map[string]map[string]Object{"personal": {}}, books: map[string]map[string]Object{"contacts": {}}, files: map[string]fakeFile{}}
	for _, e := range []Object{event("ev-1", "Planning"), event("ev-2", "Review")} {
		src.cals["personal"][e.Name] = e
	}
	card := "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:card-1\r\nFN:Ada\r\nCATEGORIES:Friends\r\nEND:VCARD\r\n"
	src.books["contacts"]["ada.vcf"] = Object{ObjectRef: ObjectRef{Name: "ada.vcf", ETag: "c1"}, Data: []byte(card)}
	src.notes = []Note{{ID: 7, ETag: "n1", Title: "Ward round", Category: "Work", Content: "# Ward round\n\nbed 4\n", Favorite: true, Modified: old}}
	src.dir("/Docs")
	src.dir("/Docs/Empty")
	src.put("/Docs/a.txt", "third", old.AddDate(0, 2, 0))
	ff := src.files["/Docs/a.txt"]
	ff.e.Favorite, ff.e.Tags = true, []string{"Project X"}
	ff.versions = []fakeVersion{{Version{ID: "1", Size: 5, MTime: old}, "first"}, {Version{ID: "2", Size: 6, MTime: old.AddDate(0, 1, 0)}, "second"}}
	src.files["/Docs/a.txt"] = ff
	src.put("/top.txt", "from nextcloud", old)
	return &world{t: t, ctx: context.Background(), im: New(Deps{Pool: pool, PIM: ps, Files: fs, Notes: ns, Log: slog.Default()}),
		acct: Account{ID: u.ID, Username: "nora", Email: "nora@example.org"}, files: fs, pim: ps, src: src}
}

type noSessions struct{}

func (noSessions) EndSessions(context.Context, int64, string) error { return nil }
func (noSessions) EndSyncDevices(context.Context, int64) error      { return nil }

func (w *world) run(opt Options) *Report {
	w.t.Helper()
	rep, err := w.im.Run(w.ctx, w.src, w.acct, opt)
	if err != nil {
		w.t.Fatal(err)
	}
	return rep
}

func (w *world) read(p string) string {
	w.t.Helper()
	r, _, err := w.files.Read(w.ctx, w.acct.files(), p, 0, -1)
	if err != nil {
		w.t.Fatalf("%s: %v", p, err)
	}
	defer r.Close()
	b, _ := io.ReadAll(r)
	return string(b)
}

func (w *world) write(p, body string) {
	w.t.Helper()
	if _, _, err := w.files.Write(w.ctx, w.acct.files(), p, strings.NewReader(body), int64(len(body)), files.WriteOptions{}); err != nil {
		w.t.Fatal(err)
	}
}

func kindOf(r *Report, k string) *importkit.KindReport {
	for _, x := range r.Kinds {
		if x.Kind == k {
			return x
		}
	}
	return importkit.NewKind(k)
}

var everything = Options{Calendars: true, Contacts: true, Notes: true, Files: []string{"/Docs", "/top.txt"}}

// The whole life of a copy against real Postgres and files: the first
// run, a rerun that reads nothing, a change in Nextcloud, a change in
// Hearth (kept), something removed in Hearth (not brought back), and an
// interrupted copy finished by the next run.
func TestCopyRuns(t *testing.T) {
	w := newWorld(t)
	w.write("/top.txt", "Hearth's own")

	// A dry run writes nothing.
	dry := w.run(Options{Calendars: true, Files: []string{"/Docs"}, DryRun: true})
	if k := kindOf(dry, "files"); k.Created != 1 {
		t.Errorf("dry run files %+v", k)
	}
	if _, err := w.files.Stat(w.ctx, w.acct.files(), "/Docs"); !isNotFound(err) {
		t.Fatalf("the dry run wrote /Docs: %v", err)
	}

	r1 := w.run(everything)
	if k := kindOf(r1, "events"); k.Created != 2 {
		t.Errorf("events %+v", k)
	}
	if k := kindOf(r1, "contacts"); k.Created != 1 {
		t.Errorf("contacts %+v", k)
	}
	if k := kindOf(r1, "notes"); k.Created != 1 {
		t.Errorf("notes %+v", k)
	}
	if k := kindOf(r1, "files"); k.Created != 1 || len(k.Skipped) != 1 || k.Skipped[0].Reason != importkit.ReasonExists {
		t.Errorf("files %+v", k)
	}
	if k := kindOf(r1, "calendars"); len(k.Skipped) != 1 || k.Skipped[0].Reason != "generated" {
		t.Errorf("calendars %+v", k)
	}
	if got := w.read("/top.txt"); got != "Hearth's own" {
		t.Errorf("Hearth's file overwritten: %q", got)
	}
	if got := w.read("/Docs/a.txt"); got != "third" {
		t.Errorf("a.txt %q", got)
	}
	n, _ := w.files.Stat(w.ctx, w.acct.files(), "/Docs/a.txt")
	if !n.MTime.Equal(w.src.files["/Docs/a.txt"].e.MTime) {
		t.Errorf("time %v, want %v", n.MTime, w.src.files["/Docs/a.txt"].e.MTime)
	}
	vs, _ := w.files.Versions(w.ctx, w.acct.files(), "/Docs/a.txt")
	if len(vs) != 2 || !vs[1].MTime.Equal(w.src.files["/Docs/a.txt"].versions[0].v.MTime) {
		t.Errorf("versions %+v", vs)
	}
	x, _ := w.files.ExtrasOf(w.ctx, w.acct.files(), []int64{n.ID})
	if !x.Favourite[n.ID] || len(x.Tags[n.ID]) != 1 || x.Tags[n.ID][0].Name != "Project X" {
		t.Errorf("star and tags %+v", x)
	}
	if _, err := w.files.Stat(w.ctx, w.acct.files(), "/Docs/Empty"); err != nil {
		t.Errorf("empty folder: %v", err)
	}
	cal, err := w.pim.CollectionAt(w.ctx, w.acct.pim(), w.acct.ID, pim.KindCalendar, "nextcloud-personal")
	if err != nil {
		t.Fatal(err)
	}
	o, err := w.pim.Object(w.ctx, w.acct.pim(), cal, "ev-1.ics")
	if err != nil || o.Data != string(w.src.cals["personal"]["ev-1.ics"].Data) {
		t.Errorf("event stored as %q (%v)", o.Data, err)
	}

	// Again: nothing new, nothing read.
	opens := w.src.opens
	r2 := w.run(everything)
	for _, k := range r2.Kinds {
		if k.Created+k.Updated != 0 || len(k.Failed) != 0 {
			t.Errorf("rerun %s: %+v", k.Kind, k)
		}
	}
	if w.src.opens != opens {
		t.Errorf("the rerun read %d files", w.src.opens-opens)
	}

	// Changed in Nextcloud: updated; Hearth keeps the old content as a version.
	w.src.put("/Docs/a.txt", "fourth", time.Now())
	ev := event("ev-1", "Planning, moved")
	w.src.cals["personal"]["ev-1.ics"] = ev
	w.src.notes[0].ETag, w.src.notes[0].Content = "n2", "# Ward round\n\nbed 5\n"
	r3 := w.run(everything)
	if kindOf(r3, "files").Updated != 1 || kindOf(r3, "events").Updated != 1 || kindOf(r3, "notes").Updated != 1 {
		t.Errorf("third run %+v %+v %+v", kindOf(r3, "files"), kindOf(r3, "events"), kindOf(r3, "notes"))
	}
	if got := w.read("/Docs/a.txt"); got != "fourth" {
		t.Errorf("a.txt %q", got)
	}

	// Changed in Hearth and in Nextcloud: Hearth's kept.
	w.write("/Docs/a.txt", "mine")
	w.src.put("/Docs/a.txt", "fifth", time.Now())
	if err := w.pim.DeleteObject(w.ctx, w.acct.pim(), cal, "ev-2.ics", pim.Put{}); err != nil {
		t.Fatal(err)
	}
	w.src.cals["personal"]["ev-2.ics"] = event("ev-2", "Review, later")
	r4 := w.run(everything)
	if k := kindOf(r4, "files"); len(k.Skipped) != 2 || k.Updated != 0 {
		t.Errorf("fourth run files %+v", k)
	}
	if got := w.read("/Docs/a.txt"); got != "mine" {
		t.Errorf("Hearth's change overwritten: %q", got)
	}
	if k := kindOf(r4, "events"); len(k.Skipped) != 1 || k.Skipped[0].Reason != importkit.ReasonRemovedHere {
		t.Errorf("an event removed in Hearth: %+v", k)
	}

	// Interrupted: begun (recorded) and half written; the next run finishes it.
	w.src.put("/Docs/b.txt", "complete content", time.Now())
	if err := importkit.NewLedger(w.im.d.Pool, LedgerName, w.acct.ID, w.src.ID()).Put(w.ctx, kindFile, importkit.Record{SourceID: "/Docs/b.txt", Target: "/Docs/b.txt"}); err != nil {
		t.Fatal(err)
	}
	w.write("/Docs/b.txt", "compl")
	r5 := w.run(Options{Files: []string{"/Docs"}})
	if k := kindOf(r5, "files"); k.Created != 1 || len(k.Failed) != 0 {
		t.Errorf("resumed %+v", k)
	}
	if got := w.read("/Docs/b.txt"); got != "complete content" {
		t.Errorf("b.txt %q", got)
	}

	// --max-bytes stops before the limit.
	w.src.put("/Docs/c.txt", strings.Repeat("c", 100), time.Now())
	w.src.put("/Docs/d.txt", strings.Repeat("d", 100), time.Now())
	r6 := w.run(Options{Files: []string{"/Docs"}, MaxBytes: 150})
	if !r6.LimitReached || r6.LeftFiles != 1 || kindOf(r6, "files").Bytes > 150 {
		t.Errorf("limit: reached %v, left %d, bytes %d", r6.LimitReached, r6.LeftFiles, kindOf(r6, "files").Bytes)
	}
}
