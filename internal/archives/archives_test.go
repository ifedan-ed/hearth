package archives

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/archive"
	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/secretbox"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

// The tests run the jobs' handler themselves (the fake queue keeps what
// was queued), against a real Postgres and a files service on a local
// folder, with a scanner that calls anything holding "EICAR" infected.

type env struct {
	t     *testing.T
	ctx   context.Context
	files *files.Service
	s     *Service
	q     *fakeQueue
	hub   *fakeHub
	seen  *watcher
	us    *users.Service
}

type fakeQueue struct {
	mu       sync.Mutex
	queued   map[string]json.RawMessage
	canceled []string
}

func (f *fakeQueue) EnqueueAt(_ context.Context, kind, key string, payload any, _ time.Time, _ int) (int64, error) {
	raw, err := json.Marshal(payload)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queued[key] = raw
	return 1, err
}

func (f *fakeQueue) Cancel(_ context.Context, _, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.canceled = append(f.canceled, key)
	return true, nil
}

// fakeHub keeps the events and calls hook on each (a test's Cancel).
type fakeHub struct {
	mu     sync.Mutex
	events []ArchiveJob
	hook   func(ArchiveJob)
}

func (h *fakeHub) Publish(_ context.Context, _ []int64, _ []string, typ string, data any) error {
	if typ != ArchiveEvent {
		return nil
	}
	j := data.(ArchiveJob)
	h.mu.Lock()
	h.events = append(h.events, j)
	hook := h.hook
	h.mu.Unlock()
	if hook != nil {
		hook(j)
	}
	return nil
}

// watcher is what the content index and the rest hear of writes.
type watcher struct {
	mu      sync.Mutex
	created []string
}

func (w *watcher) Changed(_ context.Context, _ files.User, _, inner, action string, _ *store.FsEntry) {
	if action == "created" {
		w.mu.Lock()
		w.created = append(w.created, inner)
		w.mu.Unlock()
	}
}

type scanner struct{}

func (scanner) Scan(_ context.Context, r io.Reader) (files.Verdict, error) {
	b, _ := io.ReadAll(r)
	return files.Verdict{Infected: bytes.Contains(b, []byte("EICAR")), Signature: "Eicar-Test"}, nil
}
func (scanner) Down() bool                             { return false }
func (scanner) DBVersion(context.Context) (int, error) { return 1, nil }

type noSessions struct{}

func (noSessions) EndSessions(context.Context, int64, string) error { return nil }
func (noSessions) EndSyncDevices(context.Context, int64) error      { return nil }

func newEnv(t *testing.T) *env {
	pool := testenv.Postgres(t)
	kv := testenv.Valkey(t)
	b, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	fs := files.New(files.Deps{Pool: pool, Primary: b, Hub: events.NewHub(kv, log), Log: log, Scanner: scanner{}, Locks: files.NewLocks(kv)})
	ctx := context.Background()
	if err := fs.SetScanSettings(ctx, files.ScanSettings{Mode: files.ScanStrict, MaxBytes: 100 << 20}); err != nil {
		t.Fatal(err)
	}
	w := &watcher{}
	fs.AddWatcher(w)
	key := make([]byte, 32)
	rand.Read(key)
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	q, hub := &fakeQueue{queued: map[string]json.RawMessage{}}, &fakeHub{}
	s := New(Deps{Pool: pool, Files: fs, Jobs: q, Hub: hub, Box: box, Log: log})
	if err := s.SetSettings(ctx, ArchiveSettings{MaxBytes: 10 << 30, MaxFiles: 100000, MaxRatio: 200}); err != nil {
		t.Fatal(err)
	}
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	us := users.New(pool, password.NewHasher(fast, 2, ""), noSessions{}, nil)
	old := progressEvery
	progressEvery = time.Millisecond
	t.Cleanup(func() { progressEvery = old })
	return &env{t: t, ctx: ctx, files: fs, s: s, q: q, hub: hub, seen: w, us: us}
}

var userSeq int

func (e *env) user() files.User {
	userSeq++
	name := "arch" + string(rune('a'+userSeq%26)) + time.Now().Format("150405.000000")
	name = strings.ReplaceAll(name, ".", "")
	u, err := e.us.Create(e.ctx, audit.Actor{}, users.NewUser{Username: name, Password: "long enough password"})
	if err != nil {
		e.t.Fatal(err)
	}
	return files.User{ID: u.ID, Username: name}
}

func (e *env) write(u files.User, p string, body []byte) {
	e.t.Helper()
	if _, _, err := e.files.Write(e.ctx, u, p, bytes.NewReader(body), int64(len(body)), files.WriteOptions{}); err != nil {
		e.t.Fatalf("write %s: %v", p, err)
	}
}

func (e *env) mkdir(u files.User, p string) {
	e.t.Helper()
	if _, err := e.files.Mkdir(e.ctx, u, p); err != nil {
		e.t.Fatalf("mkdir %s: %v", p, err)
	}
}

func (e *env) read(u files.User, p string) string {
	e.t.Helper()
	rc, _, err := e.files.Read(e.ctx, u, p, 0, -1)
	if err != nil {
		e.t.Fatalf("read %s: %v", p, err)
	}
	defer rc.Close()
	b, _ := io.ReadAll(rc)
	return string(b)
}

func (e *env) names(u files.User, dir string) []string {
	e.t.Helper()
	_, kids, err := e.files.List(e.ctx, u, dir)
	if err != nil {
		e.t.Fatalf("list %s: %v", dir, err)
	}
	var out []string
	for _, k := range kids {
		out = append(out, k.Name)
	}
	return out
}

// runJob runs the job queued for j as the jobs process would, and
// answers its row after.
func (e *env) runJob(ctx context.Context, j ArchiveJob) (ArchiveJob, error) {
	e.t.Helper()
	e.q.mu.Lock()
	raw := e.q.queued[jobKey(j.ID)]
	e.q.mu.Unlock()
	if raw == nil {
		e.t.Fatalf("job %d not queued", j.ID)
	}
	err := e.s.run(ctx, raw)
	r, qerr := store.New(e.s.pool).ArchiveJob(e.ctx, j.ID)
	if qerr != nil {
		e.t.Fatal(qerr)
	}
	return jobOf(r), err
}

func (e *env) must(j ArchiveJob, err error) ArchiveJob {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
	got, err := e.runJob(e.ctx, j)
	if err != nil || got.State != "done" {
		e.t.Fatalf("job %+v: %v", got, err)
	}
	return got
}

func fixture(t *testing.T, name string) []byte {
	b, err := os.ReadFile(filepath.Join("..", "archive", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// TestCompressAndExtractWithPassword: a folder and a file become an
// AES zip; the listing says it is encrypted; extracting asks for the
// password, refuses a wrong one, and with the right one gives back the
// same files under free names; everything written is heard as an upload.
func TestCompressAndExtractWithPassword(t *testing.T) {
	e := newEnv(t)
	u := e.user()
	e.mkdir(u, "/Docs")
	e.mkdir(u, "/Docs/Inner")
	e.write(u, "/Docs/a.txt", []byte("alpha"))
	e.write(u, "/Docs/Inner/b.txt", []byte(strings.Repeat("beta ", 1000)))
	e.write(u, "/top.txt", []byte("top"))

	got := e.must(e.s.Compress(e.ctx, u, CompressRequest{Paths: []string{"/Docs", "/top.txt"}, Name: "Bundle", Password: "pw-1234"}))
	if got.Result != "/Bundle.zip" || got.Files != 5 {
		t.Fatalf("compress: %+v", got)
	}
	// Never the password in a row or an event.
	for _, ev := range e.hub.events {
		if strings.Contains(ev.Name+ev.Result+ev.Error, "pw-1234") {
			t.Fatal("password in an event")
		}
	}
	list, err := e.s.Contents(e.ctx, u, "/Bundle.zip", "")
	if err != nil || !list.Encrypted || len(list.Items) != 5 {
		t.Fatalf("contents: %+v %v", list, err)
	}
	if _, err := e.s.Extract(e.ctx, u, ExtractRequest{Path: "/Bundle.zip", Into: "here"}); !errors.Is(err, archive.ErrPassword) {
		t.Fatalf("no password: %v", err)
	}
	if _, err := e.s.Extract(e.ctx, u, ExtractRequest{Path: "/Bundle.zip", Into: "here", Password: "nope"}); !errors.Is(err, archive.ErrWrongPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	e.seen.created = nil
	e.must(e.s.Extract(e.ctx, u, ExtractRequest{Path: "/Bundle.zip", Into: "here", Password: "pw-1234"}))
	root := e.names(u, "/")
	if !has(root, "Docs (2)") || !has(root, "top (2).txt") {
		t.Fatalf("here: %v", root)
	}
	if e.read(u, "/Docs (2)/Inner/b.txt") != strings.Repeat("beta ", 1000) || e.read(u, "/top (2).txt") != "top" {
		t.Fatal("contents differ")
	}
	if len(e.seen.created) < 3 {
		t.Fatalf("writes not heard as uploads: %v", e.seen.created)
	}
	// Into a folder of its name, and only the items chosen.
	e.must(e.s.Extract(e.ctx, u, ExtractRequest{Path: "/Bundle.zip", Into: "folder", Password: "pw-1234", Entries: []string{"Docs/Inner"}}))
	if got := e.names(u, "/Bundle"); len(got) != 1 || got[0] != "Docs" {
		t.Fatalf("chosen: %v", got)
	}
	if got := e.names(u, "/Bundle/Docs"); len(got) != 1 || got[0] != "Inner" {
		t.Fatalf("chosen inside: %v", got)
	}
}

// TestFixturesExtract: archives other tools made extract through Files.
func TestFixturesExtract(t *testing.T) {
	e := newEnv(t)
	u := e.user()
	for _, c := range []struct{ file, pw string }{
		{"7zip-zipcrypto.zip", "Secret123"}, {"7zip-aes256.zip", "Secret123"}, {"winxp.zip", ""},
		{"made.tar.xz", ""}, {"made.tar.bz2", ""}, {"rar5-pass.rar", "Secret123"}, {"rar5-headers.rar", "Secret123"},
	} {
		e.write(u, "/"+c.file, fixture(t, c.file))
		dir := e.must(e.s.Extract(e.ctx, u, ExtractRequest{Path: "/" + c.file, Into: "folder", Password: c.pw})).Result
		if c.file == "winxp.zip" {
			if e.read(u, dir+"/hello") != "world \r\n" {
				t.Fatalf("%s", c.file)
			}
			continue
		}
		if e.read(u, dir+"/Folder/notes.txt") != "Notes inside a folder.\nSecond line.\n" {
			t.Fatalf("%s: %v", c.file, e.names(u, dir))
		}
	}
	// A RAR whose names are encrypted lists nothing without its password.
	l, err := e.s.Contents(e.ctx, u, "/rar5-headers.rar", "")
	if err != nil || !l.NeedsPassword || len(l.Items) != 0 {
		t.Fatalf("rar names: %+v %v", l, err)
	}
	if l, err = e.s.Contents(e.ctx, u, "/rar5-headers.rar", "Secret123"); err != nil || len(l.Items) != 3 {
		t.Fatalf("rar names with password: %+v %v", l, err)
	}
}

// slipZip is a zip whose entries climb out, are absolute or are links,
// with one plain file.
func slipZip(t *testing.T) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range []string{"../../escape.txt", "/etc/abs.txt", "fine/ok.txt", `..\win.txt`} {
		w, _ := zw.Create(n)
		w.Write([]byte("x"))
	}
	link := &zip.FileHeader{Name: "fine/link"}
	link.SetMode(os.ModeSymlink | 0o777)
	w, _ := zw.CreateHeader(link)
	w.Write([]byte("../../.."))
	zw.Close()
	return buf.Bytes()
}

// TestZipSlip: only the safe entry lands, inside the folder; nothing
// beside or above it.
func TestZipSlip(t *testing.T) {
	e := newEnv(t)
	u := e.user()
	e.mkdir(u, "/In")
	e.write(u, "/In/slip.zip", slipZip(t))
	e.must(e.s.Extract(e.ctx, u, ExtractRequest{Path: "/In/slip.zip", Into: "here"}))
	if got := e.names(u, "/In"); len(got) != 2 || !has(got, "fine") {
		t.Fatalf("In: %v", got)
	}
	if got := e.names(u, "/In/fine"); len(got) != 1 || got[0] != "ok.txt" {
		t.Fatalf("fine: %v", got)
	}
	if got := e.names(u, "/"); len(got) != 1 {
		t.Fatalf("root: %v", got)
	}
}

// bombZip is 300 MB of zeros in one deflated entry (about 300 KB).
func bombZip(t *testing.T) []byte {
	var buf bytes.Buffer
	w := archive.NewWriter(&buf, archive.WriteOptions{})
	w.Dir("first", time.Now())
	w.File("first/small.txt", time.Now(), strings.NewReader("made before the bomb"))
	if _, err := w.File("zeros.bin", time.Now(), io.LimitReader(zeroReader{}, 300<<20)); err != nil {
		t.Fatal(err)
	}
	w.Close()
	return buf.Bytes()
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// TestBombStoppedAndCleaned: the ratio stops the bomb mid-stream, the job
// fails with the reason, and what it had made is taken away.
func TestBombStoppedAndCleaned(t *testing.T) {
	e := newEnv(t)
	u := e.user()
	e.write(u, "/bomb.zip", bombZip(t))
	j, err := e.s.Extract(e.ctx, u, ExtractRequest{Path: "/bomb.zip", Into: "here"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.runJob(e.ctx, j)
	if err != nil || got.State != "failed" || got.Code != "archive_ratio" {
		t.Fatalf("bomb: %+v %v", got, err)
	}
	if names := e.names(u, "/"); len(names) != 1 {
		t.Fatalf("left behind: %v", names)
	}
	// Too many files, by the admins' setting.
	if err := e.s.SetSettings(e.ctx, ArchiveSettings{MaxBytes: 10 << 30, MaxFiles: 2, MaxRatio: 100000}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Extract(e.ctx, u, ExtractRequest{Path: "/bomb.zip", Into: "here"}); !errors.Is(err, archive.ErrTooManyEntries) {
		t.Fatalf("files: %v", err)
	}
	// Too many bytes, by the admins' setting.
	if err := e.s.SetSettings(e.ctx, ArchiveSettings{MaxBytes: 50 << 20, MaxFiles: 100, MaxRatio: 100000}); err != nil {
		t.Fatal(err)
	}
	j, _ = e.s.Extract(e.ctx, u, ExtractRequest{Path: "/bomb.zip", Into: "folder"})
	if got, _ := e.runJob(e.ctx, j); got.State != "failed" || got.Code != "archive_too_large" {
		t.Fatalf("bytes: %+v", got)
	}
	if names := e.names(u, "/"); len(names) != 1 {
		t.Fatalf("left behind: %v", names)
	}
}

// TestBombNotChosen: a tar is unpacked to step over what was not chosen,
// so the ratio holds for that too. Before, the job was done after
// unpacking all of it.
func TestBombNotChosen(t *testing.T) {
	e := newEnv(t)
	u := e.user()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "zeros.bin", Size: 40 << 20, Mode: 0o644, Typeflag: tar.TypeReg})
	io.Copy(tw, io.LimitReader(zeroReader{}, 40<<20))
	tw.WriteHeader(&tar.Header{Name: "small.txt", Size: 5, Mode: 0o644, Typeflag: tar.TypeReg})
	io.WriteString(tw, "small")
	tw.Close()
	gz.Close()
	e.write(u, "/bomb.tar.gz", buf.Bytes())
	j, err := e.s.Extract(e.ctx, u, ExtractRequest{Path: "/bomb.tar.gz", Into: "here", Entries: []string{"small.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.runJob(e.ctx, j); err != nil || got.State != "failed" || got.Code != "archive_ratio" {
		t.Fatalf("%+v %v", got, err)
	}
	if l, err := e.s.Contents(e.ctx, u, "/bomb.tar.gz", ""); err != nil || len(l.Items) != 2 || l.Partial {
		t.Fatalf("its contents: %+v %v", l, err)
	}
}

// TestQuota: an extraction that will not fit is refused before it
// starts, one whose sizes are learnt as it goes stops at the quota, and a
// zip that outgrows the room stops as it is written; nothing is left.
func TestQuota(t *testing.T) {
	e := newEnv(t)
	u := e.user()
	e.write(u, "/bomb.zip", bombZip(t))
	if err := e.files.SetUserQuota(e.ctx, audit.Actor{}, u.ID, 20<<20); err != nil {
		t.Fatal(err)
	}
	j, _ := e.s.Extract(e.ctx, u, ExtractRequest{Path: "/bomb.zip", Into: "here"})
	if got, _ := e.runJob(e.ctx, j); got.State != "failed" || got.Code != "quota" {
		t.Fatalf("before: %+v", got)
	}
	// 15 MB of noise does not shrink: its zip will not fit beside it.
	noise := make([]byte, 15<<20)
	rand.Read(noise)
	e.write(u, "/noise.bin", noise)
	j, _ = e.s.Compress(e.ctx, u, CompressRequest{Paths: []string{"/noise.bin"}, Name: "noise"})
	if got, _ := e.runJob(e.ctx, j); got.State != "failed" || got.Code != "quota" {
		t.Fatalf("compress: %+v", got)
	}
	if names := e.names(u, "/"); len(names) != 2 {
		t.Fatalf("left: %v", names)
	}
}

// TestCancel: a waiting job ends at once; a running one stops at its next
// progress and takes away what it made.
func TestCancel(t *testing.T) {
	e := newEnv(t)
	u := e.user()
	var buf bytes.Buffer
	w := archive.NewWriter(&buf, archive.WriteOptions{Store: true})
	for _, n := range []string{"a", "b", "c", "d"} {
		blob := make([]byte, 4<<20)
		rand.Read(blob)
		w.File(n+".bin", time.Now(), bytes.NewReader(blob))
	}
	w.Close()
	e.write(u, "/many.zip", buf.Bytes())

	j, _ := e.s.Extract(e.ctx, u, ExtractRequest{Path: "/many.zip", Into: "here"})
	if got, _ := e.s.Cancel(e.ctx, u, j.ID); got.State != "cancelled" {
		t.Fatalf("waiting: %+v", got)
	}
	if got, err := e.runJob(e.ctx, j); err != nil || got.State != "cancelled" || len(e.names(u, "/")) != 1 {
		t.Fatalf("ran after cancel: %+v %v", got, err)
	}

	j, _ = e.s.Extract(e.ctx, u, ExtractRequest{Path: "/many.zip", Into: "here"})
	var once sync.Once
	e.hub.hook = func(ev ArchiveJob) {
		if ev.ID == j.ID && ev.State == "running" && ev.Files >= 1 {
			once.Do(func() { e.s.Cancel(e.ctx, u, j.ID) })
		}
	}
	got, err := e.runJob(e.ctx, j)
	if err != nil || got.State != "cancelled" {
		t.Fatalf("running: %+v %v", got, err)
	}
	if names := e.names(u, "/"); len(names) != 1 {
		t.Fatalf("left after cancel: %v", names)
	}
	// Someone else's job is not theirs to cancel.
	other := e.user()
	if _, err := e.s.Cancel(e.ctx, other, j.ID); err == nil {
		t.Fatal("cancelled another's job")
	}
}

// TestRestart: a run cut short by a restart leaves its files; the next
// run takes them away and makes them again under the same names.
func TestRestart(t *testing.T) {
	e := newEnv(t)
	u := e.user()
	var buf bytes.Buffer
	w := archive.NewWriter(&buf, archive.WriteOptions{Store: true})
	for _, n := range []string{"one", "two", "three"} {
		blob := make([]byte, 2<<20)
		rand.Read(blob)
		w.File(n+".bin", time.Now(), bytes.NewReader(blob))
	}
	w.Close()
	e.write(u, "/r.zip", buf.Bytes())
	j, _ := e.s.Extract(e.ctx, u, ExtractRequest{Path: "/r.zip", Into: "here"})
	ctx, cut := context.WithCancel(e.ctx)
	e.hub.hook = func(ev ArchiveJob) {
		if ev.ID == j.ID && ev.Files >= 1 {
			cut()
		}
	}
	if _, err := e.runJob(ctx, j); err == nil {
		t.Fatal("the cut run ended well")
	}
	e.hub.hook = nil
	got, err := e.runJob(e.ctx, j)
	if err != nil || got.State != "done" {
		t.Fatalf("second run: %+v %v", got, err)
	}
	names := e.names(u, "/")
	if len(names) != 4 || !has(names, "one.bin") || !has(names, "three.bin") {
		t.Fatalf("after restart: %v", names)
	}
}

// TestLastRunCutShort: when no run follows one that was cut short, the
// job's failure takes away what that one made.
func TestLastRunCutShort(t *testing.T) {
	e := newEnv(t)
	u := e.user()
	var buf bytes.Buffer
	w := archive.NewWriter(&buf, archive.WriteOptions{Store: true})
	for _, n := range []string{"one", "two", "three"} {
		blob := make([]byte, 2<<20)
		rand.Read(blob)
		w.File(n+".bin", time.Now(), bytes.NewReader(blob))
	}
	w.Close()
	e.write(u, "/r.zip", buf.Bytes())
	j, _ := e.s.Extract(e.ctx, u, ExtractRequest{Path: "/r.zip", Into: "here"})
	ctx, cut := context.WithCancel(e.ctx)
	e.hub.hook = func(ev ArchiveJob) {
		if ev.ID == j.ID && ev.Files >= 1 {
			cut()
		}
	}
	_, err := e.runJob(ctx, j)
	if err == nil {
		t.Fatal("the cut run ended well")
	}
	e.hub.hook = nil
	if len(e.names(u, "/")) < 2 {
		t.Fatal("the cut run left nothing: the test shows nothing")
	}
	e.s.Kinds()[0].OnFail(e.ctx, e.q.queued[jobKey(j.ID)], err)
	if names := e.names(u, "/"); len(names) != 1 {
		t.Fatalf("left behind: %v", names)
	}
	if l, err := e.s.Jobs(e.ctx, u); err != nil || l[0].State != "failed" {
		t.Fatalf("the job: %+v %v", l, err)
	}
}

// TestNamesFilesRefuses: an entry whose name Files gives no file is left
// out and said so; the rest is extracted.
func TestNamesFilesRefuses(t *testing.T) {
	e := newEnv(t)
	u := e.user()
	var buf bytes.Buffer
	w := archive.NewWriter(&buf, archive.WriteOptions{})
	for _, n := range []string{"site/.htaccess", "site/" + strings.Repeat("long", 70) + ".txt", "site/index.html"} {
		w.File(n, time.Now(), strings.NewReader("x"))
	}
	w.Close()
	e.write(u, "/site.zip", buf.Bytes())
	l, err := e.s.Contents(e.ctx, u, "/site.zip", "")
	if err != nil || len(l.Items) != 3 || !l.Items[0].Skipped || !l.Items[1].Skipped || l.Items[2].Skipped {
		t.Fatalf("contents: %+v %v", l, err)
	}
	e.must(e.s.Extract(e.ctx, u, ExtractRequest{Path: "/site.zip", Into: "here"}))
	if names := e.names(u, "/site"); len(names) != 1 || names[0] != "index.html" {
		t.Fatalf("extracted: %v", names)
	}
}

// TestScannedAsUploads: a file the virus scan refuses stops the
// extraction (strict mode), as it would stop an upload.
func TestScannedAsUploads(t *testing.T) {
	e := newEnv(t)
	u := e.user()
	var buf bytes.Buffer
	// Encrypted, so the archive itself passes the scan: its files are
	// judged once they are out.
	w := archive.NewWriter(&buf, archive.WriteOptions{Password: "pw"})
	w.File("clean.txt", time.Now(), strings.NewReader("clean"))
	w.File("bad.txt", time.Now(), strings.NewReader("X5O!P%@AP EICAR test"))
	w.Close()
	e.write(u, "/v.zip", buf.Bytes())
	j, _ := e.s.Extract(e.ctx, u, ExtractRequest{Path: "/v.zip", Into: "here", Password: "pw"})
	if got, _ := e.runJob(e.ctx, j); got.State != "failed" || got.Code != "infected" {
		t.Fatalf("infected: %+v", got)
	}
	if names := e.names(u, "/"); len(names) != 1 {
		t.Fatalf("left: %v", names)
	}
}

// TestEndToEnd: an end-to-end folder is refused as a source and inside
// a folder compressed.
func TestEndToEnd(t *testing.T) {
	e := newEnv(t)
	u := e.user()
	if _, err := e.files.MkdirPerson(e.ctx, u, "/Sealed", true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Compress(e.ctx, u, CompressRequest{Paths: []string{"/Sealed"}, Name: "s"}); !errors.Is(err, ErrEndToEnd) {
		t.Fatalf("source: %v", err)
	}
	e.mkdir(u, "/Outer")
	if _, err := e.files.MkdirPerson(e.ctx, u, "/Outer/Sealed", true); err != nil {
		t.Fatal(err)
	}
	j, err := e.s.Compress(e.ctx, u, CompressRequest{Paths: []string{"/Outer"}, Name: "o"})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := e.runJob(e.ctx, j); got.State != "failed" || got.Code != "archive_e2ee" {
		t.Fatalf("inside: %+v", got)
	}
	if _, err := e.s.Compress(e.ctx, u, CompressRequest{Paths: []string{"/Outer", "/Sealed/x"}, Name: "o"}); !errors.Is(err, ErrMixedFolders) {
		t.Fatalf("mixed: %v", err)
	}
}
