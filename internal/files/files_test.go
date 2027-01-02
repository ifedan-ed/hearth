package files_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

type env struct {
	t    *testing.T
	pool *pgxpool.Pool
	svc  *files.Service
	ctx  context.Context
	q    *store.Queries
	us   *users.Service
	// root is the primary store's folder on disk.
	root string
}

type noSessions struct{}

func (noSessions) EndSessions(context.Context, int64, string) error { return nil }
func (noSessions) EndSyncDevices(context.Context, int64) error      { return nil }

func newEnv(t *testing.T, scanner files.Scanner) *env {
	return newEnvOpts(t, scanner, files.Options{})
}

// newEnvOpts is newEnv with the service's options.
func newEnvOpts(t *testing.T, scanner files.Scanner, opt files.Options) *env {
	pool := testenv.Postgres(t)
	kv := testenv.Valkey(t)
	root := t.TempDir()
	b, err := local.New(root)
	if err != nil {
		t.Fatal(err)
	}
	hub := events.NewHub(kv, slog.Default())
	svc := files.New(files.Deps{Pool: pool, Primary: b, Hub: hub, Log: slog.Default(), Scanner: scanner, Locks: files.NewLocks(kv), Options: opt})
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	us := users.New(pool, password.NewHasher(fast, 2, ""), noSessions{}, nil)
	return &env{t: t, pool: pool, svc: svc, ctx: context.Background(), q: store.New(pool), us: us, root: root}
}

func (e *env) user(name string) files.User {
	u, err := e.us.Create(e.ctx, audit.Actor{}, users.NewUser{Username: name, Password: "long enough password"})
	if err != nil {
		e.t.Fatal(err)
	}
	return files.User{ID: u.ID, Username: name}
}

func (e *env) write(u files.User, p, body string) files.Node {
	e.t.Helper()
	n, _, err := e.svc.Write(e.ctx, u, p, strings.NewReader(body), int64(len(body)), files.WriteOptions{})
	if err != nil {
		e.t.Fatalf("write %s: %v", p, err)
	}
	return n
}

func (e *env) read(u files.User, p string) string {
	e.t.Helper()
	r, _, err := e.svc.Read(e.ctx, u, p, 0, -1)
	if err != nil {
		e.t.Fatalf("read %s: %v", p, err)
	}
	defer r.Close()
	b, _ := io.ReadAll(r)
	return string(b)
}

func is(err, want error) bool { return errors.Is(err, want) }

func TestWriteListMoveCopyAndEtags(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	if _, err := e.svc.Mkdir(e.ctx, dan, "/Docs"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Mkdir(e.ctx, dan, "/Docs"); !is(err, files.ErrExists) {
		t.Fatalf("mkdir twice: %v", err)
	}
	root0, _ := e.svc.Stat(e.ctx, dan, "/")
	a := e.write(dan, "/Docs/a.txt", "hello")
	root1, _ := e.svc.Stat(e.ctx, dan, "/")
	docs1, _ := e.svc.Stat(e.ctx, dan, "/Docs")
	if root1.ETag == root0.ETag || root1.Size != 5 || docs1.Size != 5 {
		t.Fatalf("folder above did not change: %+v %+v", root1, docs1)
	}
	if a.Mime != "text/plain" || a.Perm != files.PermAll&^files.PermCreate {
		t.Fatalf("node: %+v", a)
	}
	// Overwrite: same id, new etag.
	a2 := e.write(dan, "/Docs/a.txt", "hello there")
	if a2.ID != a.ID || a2.ETag == a.ETag {
		t.Fatalf("overwrite: %+v vs %+v", a2, a)
	}
	if d, _ := e.svc.Stat(e.ctx, dan, "/Docs"); d.Size != 11 {
		t.Fatalf("size after overwrite %d", d.Size)
	}
	// Move keeps the id; copy makes a new one.
	m, _, err := e.svc.Move(e.ctx, dan, "/Docs/a.txt", "/b.txt", false, nil)
	if err != nil || m.ID != a.ID {
		t.Fatalf("move: %+v %v", m, err)
	}
	c, _, err := e.svc.Copy(e.ctx, dan, "/b.txt", "/Docs/c.txt", false, nil)
	if err != nil || c.ID == a.ID || e.read(dan, "/Docs/c.txt") != "hello there" {
		t.Fatalf("copy: %+v %v", c, err)
	}
	if _, _, err := e.svc.Move(e.ctx, dan, "/b.txt", "/Docs/c.txt", false, nil); !is(err, files.ErrExists) {
		t.Fatalf("move onto existing without overwrite: %v", err)
	}
	if _, _, err := e.svc.Move(e.ctx, dan, "/Docs", "/Docs/inner", false, nil); err == nil {
		t.Fatal("moved a folder into itself")
	}
	// Moving a folder moves its contents, ids kept.
	if _, _, err := e.svc.Move(e.ctx, dan, "/Docs", "/Papers", false, nil); err != nil {
		t.Fatal(err)
	}
	if n, err := e.svc.Stat(e.ctx, dan, "/Papers/c.txt"); err != nil || n.ID != c.ID {
		t.Fatalf("contents after folder move: %+v %v", n, err)
	}
	dir, list, err := e.svc.List(e.ctx, dan, "/")
	if err != nil || len(list) != 2 || dir.Size != 22 {
		t.Fatalf("root: %+v %+v %v", dir, list, err)
	}
	if _, err := e.svc.Stat(e.ctx, dan, "/../etc/passwd"); !is(err, files.ErrInvalid) {
		t.Fatalf("path escape: %v", err)
	}
}

func TestOutsideChangesAreFound(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	e.write(dan, "/a.txt", "x")
	// Write behind Hearth's back, straight into the person's folder.
	b := e.svc.Primary()
	if err := b.MakeDir(e.ctx, "users/1/files/Outside"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write(e.ctx, "users/1/files/Outside/n.txt", strings.NewReader("1234"), 4); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Scan(e.ctx, "home:1"); err != nil {
		t.Fatal(err)
	}
	root, _ := e.svc.Stat(e.ctx, dan, "/")
	if root.Size != 5 {
		t.Fatalf("scan did not count the outside file: %d", root.Size)
	}
	if hits, _ := e.svc.Search(e.ctx, dan, "n.tx", 10); len(hits) != 1 || hits[0].Path != "/Outside/n.txt" {
		t.Fatalf("search: %+v", hits)
	}
}

// A folder copied onto the disk is counted after a listing, without
// waiting for the periodic scan.
func TestCopiedFolderIsCounted(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	b := e.svc.Primary()
	for _, d := range []string{"users/1/files/In", "users/1/files/In/Deep"} {
		if err := b.MakeDir(e.ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"users/1/files/In/a.bin", "users/1/files/In/Deep/b.bin"} {
		if _, err := b.Write(e.ctx, f, strings.NewReader("12345"), 5); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := e.svc.List(e.ctx, dan, "/"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		root, _ := e.svc.Stat(e.ctx, dan, "/")
		in, _ := e.svc.Stat(e.ctx, dan, "/In")
		if root.Size == 10 && in.Size == 10 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("sizes: root %d, In %d; want 10 and 10", root.Size, in.Size)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestTrashAndVersions(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	e.write(dan, "/v.txt", "one")
	e.write(dan, "/v.txt", "two")
	e.write(dan, "/v.txt", "three")
	vs, err := e.svc.Versions(e.ctx, dan, "/v.txt")
	if err != nil || len(vs) < 1 {
		t.Fatalf("versions: %+v %v", vs, err)
	}
	if _, err := e.svc.RestoreVersion(e.ctx, dan, "/v.txt", vs[len(vs)-1].ID); err != nil {
		t.Fatal(err)
	}
	if got := e.read(dan, "/v.txt"); got != "one" && got != "two" {
		t.Fatalf("restored %q", got)
	}
	before, _ := e.svc.Stat(e.ctx, dan, "/v.txt")
	if _, err := e.svc.SetFavourite(e.ctx, dan, "/v.txt", true); err != nil {
		t.Fatal(err)
	}
	nVersions := len(vs)
	if err := e.svc.Delete(e.ctx, dan, "/v.txt", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Stat(e.ctx, dan, "/v.txt"); !is(err, files.ErrNotFound) {
		t.Fatalf("still there: %v", err)
	}
	if root, _ := e.svc.Stat(e.ctx, dan, "/"); root.Size != 0 {
		t.Fatalf("size after delete %d", root.Size)
	}
	trash, err := e.svc.Trash(e.ctx, dan)
	if err != nil || len(trash) != 1 || trash[0].OriginalPath != "/v.txt" {
		t.Fatalf("trash: %+v %v", trash, err)
	}
	// Something new took the place: the restored one gets another name.
	e.write(dan, "/v.txt", "new")
	n, err := e.svc.RestoreTrash(e.ctx, dan, trash[0].ID)
	if err != nil || !strings.HasPrefix(n.Name, "v (restored") {
		t.Fatalf("restore: %+v %v", n, err)
	}
	// It comes back as itself: the same id, still a favourite, its
	// versions still there.
	if n.ID != before.ID {
		t.Fatalf("restored with a new id %d (was %d)", n.ID, before.ID)
	}
	if favs, _ := e.svc.Favourites(e.ctx, dan); len(favs) != 1 || favs[0].ID != n.ID {
		t.Fatalf("favourite lost: %+v", favs)
	}
	if vs2, _ := e.svc.Versions(e.ctx, dan, n.Path); len(vs2) < nVersions {
		t.Fatalf("versions lost: %d < %d", len(vs2), nVersions)
	}
	other := e.user("eve")
	if _, err := e.svc.RestoreTrash(e.ctx, other, trash[0].ID); !is(err, files.ErrNotFound) {
		t.Fatalf("someone else restored it: %v", err)
	}
	if err := e.svc.Delete(e.ctx, dan, "/v.txt", nil); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteTrash(e.ctx, dan, 0); err != nil {
		t.Fatal(err)
	}
	if trash, _ := e.svc.Trash(e.ctx, dan); len(trash) != 0 {
		t.Fatalf("trash not empty: %+v", trash)
	}
}

func TestQuotaAndLocks(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	limit := int64(10)
	if _, err := e.q.SetUserQuota(e.ctx, store.SetUserQuotaParams{ID: dan.ID, QuotaBytes: &limit}); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	e.write(dan, "/a", "12345678")
	if _, _, err := e.svc.Write(e.ctx, dan, "/b", strings.NewReader("123"), 3, files.WriteOptions{}); !is(err, files.ErrQuota) {
		t.Fatalf("over quota: %v", err)
	}
	q, _ := e.svc.QuotaOf(e.ctx, dan)
	if q.Used != 8 || q.Limit != 10 {
		t.Fatalf("quota %+v", q)
	}
	lk, err := e.svc.Locks().Acquire(e.ctx, dan.ID, "home:1", "a", false, false, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Write(e.ctx, dan, "/a", strings.NewReader("x"), 1, files.WriteOptions{}); !is(err, files.ErrLocked) {
		t.Fatalf("locked write: %v", err)
	}
	if _, _, err := e.svc.Write(e.ctx, dan, "/a", strings.NewReader("x"), 1, files.WriteOptions{LockTokens: []string{lk.Token}}); err != nil {
		t.Fatalf("write with token: %v", err)
	}
	if err := e.svc.Delete(e.ctx, dan, "/a", nil); !is(err, files.ErrLocked) {
		t.Fatalf("locked delete: %v", err)
	}
	if err := e.svc.Locks().Release(e.ctx, lk.Token); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Delete(e.ctx, dan, "/a", nil); err != nil {
		t.Fatal(err)
	}
}

func TestSharesAndTeamFolders(t *testing.T) {
	e := newEnv(t, nil)
	dan, eve := e.user("dan"), e.user("eve")
	if _, err := e.svc.Mkdir(e.ctx, dan, "/Holiday"); err != nil {
		t.Fatal(err)
	}
	e.write(dan, "/Holiday/plan.txt", "go")
	h, _ := e.svc.Stat(e.ctx, dan, "/Holiday")
	// A read-only share to eve.
	if _, err := e.q.CreateShareRow(e.ctx, store.CreateShareRowParams{AutoPlace: true, OwnerID: dan.ID, FileID: h.ID, ShareType: "user", WithUserID: &eve.ID, Permissions: int32(files.PermRead)}); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	_, list, err := e.svc.List(e.ctx, eve, "/")
	if err != nil || len(list) != 1 || list[0].Name != "Holiday" || list[0].Mount != files.MountShare || list[0].Owner == "" {
		t.Fatalf("eve's root: %+v %v", list, err)
	}
	if e.read(eve, "/Holiday/plan.txt") != "go" {
		t.Fatal("cannot read the share")
	}
	if _, _, err := e.svc.Write(e.ctx, eve, "/Holiday/x.txt", strings.NewReader("x"), 1, files.WriteOptions{}); !is(err, files.ErrForbidden) {
		t.Fatalf("wrote into a read-only share: %v", err)
	}
	// Same ids for both.
	if p, _ := e.svc.Stat(e.ctx, eve, "/Holiday/plan.txt"); p.ID == 0 {
		t.Fatal("no id")
	}
	// Eve may move it in her tree, and leave it.
	if _, err := e.svc.Mkdir(e.ctx, eve, "/From others"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Move(e.ctx, eve, "/Holiday", "/From others/Holiday", false, nil); err != nil {
		t.Fatal(err)
	}
	if e.read(eve, "/From others/Holiday/plan.txt") != "go" {
		t.Fatal("moved share unreadable")
	}
	if err := e.svc.Delete(e.ctx, eve, "/From others/Holiday", nil); err != nil {
		t.Fatal(err)
	}
	if e.read(dan, "/Holiday/plan.txt") != "go" {
		t.Fatal("leaving the share deleted the owner's files")
	}
	if _, err := e.svc.Stat(e.ctx, eve, "/From others/Holiday"); !is(err, files.ErrNotFound) {
		t.Fatalf("share still shown: %v", err)
	}

	// A team folder for a team both are in, writable.
	spaceLibrary(t, e.svc, "Family", 1, dan.ID, eve.ID)
	e.write(eve, "/Family/list.txt", "milk")
	if e.read(dan, "/Family/list.txt") != "milk" {
		t.Fatal("team folder not shared")
	}
	// Moving from one's own files into the team folder keeps the id.
	p, _ := e.svc.Stat(e.ctx, dan, "/Holiday/plan.txt")
	m, _, err := e.svc.Move(e.ctx, dan, "/Holiday/plan.txt", "/Family/plan.txt", false, nil)
	if err != nil || m.ID != p.ID {
		t.Fatalf("move into team folder: %+v %v", m, err)
	}
	if err := e.svc.Delete(e.ctx, dan, "/Family", nil); !is(err, files.ErrForbidden) {
		t.Fatalf("deleted a team folder: %v", err)
	}
	// Activity reached eve.
	acts, _ := e.svc.Activities(e.ctx, eve, 0, 0, 50)
	if len(acts) == 0 {
		t.Fatal("no activity for the team folder's member")
	}
}

// The feed names an item by the reader's own path: the folders above a
// shared file are its owner's, and so is where it was moved from.
func TestActivityKeepsFoldersPrivate(t *testing.T) {
	e := newEnv(t, nil)
	dan, eve := e.user("dan"), e.user("eve")
	for _, p := range []string{"/Secret", "/Secret/Plans"} {
		if _, err := e.svc.Mkdir(e.ctx, dan, p); err != nil {
			t.Fatal(err)
		}
	}
	e.write(dan, "/Secret/letter.txt", "one")
	n, _ := e.svc.Stat(e.ctx, dan, "/Secret/letter.txt")
	if _, err := e.q.CreateShareRow(e.ctx, store.CreateShareRowParams{AutoPlace: true, OwnerID: dan.ID, FileID: n.ID, ShareType: "user", WithUserID: &eve.ID, Permissions: int32(files.PermRead)}); err != nil {
		t.Fatal(err)
	}
	e.svc.Invalidate()
	if _, err := e.svc.Mkdir(e.ctx, eve, "/Mine"); err != nil {
		t.Fatal(err)
	}
	e.write(dan, "/Secret/letter.txt", "two")
	if _, _, err := e.svc.Move(e.ctx, dan, "/Secret/letter.txt", "/Secret/Plans/letter.txt", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Move(e.ctx, eve, "/letter.txt", "/Mine/letter.txt", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AddComment(e.ctx, eve, "/Mine/letter.txt", "read"); err != nil {
		t.Fatal(err)
	}
	// of is the feed's paths by action, and all it says as text.
	of := func(u files.User) (map[string]string, string) {
		acts, err := e.svc.Activities(e.ctx, u, 0, n.ID, 50)
		if err != nil {
			t.Fatal(err)
		}
		paths := map[string]string{}
		for _, a := range acts {
			paths[a.Actor+" "+a.Action] = a.Path
		}
		raw, _ := json.Marshal(acts)
		return paths, string(raw)
	}
	hers, raw := of(eve)
	if hers["dan changed"] != "/Mine/letter.txt" || hers["dan moved"] != "/Mine/letter.txt" || strings.Contains(raw, "Secret") {
		t.Fatalf("eve reads %s", raw)
	}
	his, raw := of(dan)
	if his["dan moved"] != "/Secret/Plans/letter.txt" || his["eve commented"] != "/Secret/Plans/letter.txt" || strings.Contains(raw, "Mine") {
		t.Fatalf("dan reads %s", raw)
	}
	// Gone from her tree: the name alone.
	if err := e.svc.Delete(e.ctx, eve, "/Mine/letter.txt", nil); err != nil {
		t.Fatal(err)
	}
	if hers, _ = of(eve); hers["dan moved"] != "letter.txt" {
		t.Fatalf("without the share eve reads %q", hers["dan moved"])
	}
}

func TestUploadsZipAndExtras(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	if _, err := e.svc.StartUpload(e.ctx, dan, "up-1", "/big.bin", 9); err != nil {
		t.Fatal(err)
	}
	// Chunks arrive out of order and one is sent twice.
	for _, c := range []struct {
		n    int
		body string
	}{{2, "def"}, {1, "abc"}, {3, "XXX"}, {3, "ghi"}} {
		if err := e.svc.PutChunk(e.ctx, dan, "up-1", c.n, strings.NewReader(c.body), 3); err != nil {
			t.Fatal(err)
		}
	}
	st, err := e.svc.UploadStatus(e.ctx, dan, "up-1")
	if err != nil || len(st.Chunks) != 3 {
		t.Fatalf("status: %+v %v", st, err)
	}
	if _, _, err := e.svc.FinishUpload(e.ctx, dan, "up-1", "", -1, files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := e.read(dan, "/big.bin"); got != "abcdefghi" {
		t.Fatalf("joined %q", got)
	}
	if _, err := e.svc.UploadStatus(e.ctx, dan, "up-1"); !is(err, files.ErrNotFound) {
		t.Fatal("upload left behind")
	}
	if _, err := e.svc.StartUpload(e.ctx, dan, "../x", "", -1); err == nil {
		t.Fatal("bad upload id accepted")
	}

	e.svc.Mkdir(e.ctx, dan, "/Z")
	e.write(dan, "/Z/one.txt", "1")
	e.write(dan, "/Z/photo.jpg", "jpg")
	var buf bytes.Buffer
	if err := e.svc.Zip(e.ctx, dan, []string{"/Z", "/big.bin"}, &buf, nil); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if strings.Join(names, ",") != "Z/,Z/one.txt,Z/photo.jpg,big.bin" {
		t.Fatalf("zip: %v", names)
	}

	n, _ := e.svc.SetFavourite(e.ctx, dan, "/Z/one.txt", true)
	if favs, _ := e.svc.Favourites(e.ctx, dan); len(favs) != 1 || favs[0].ID != n.ID {
		t.Fatalf("favourites: %+v", favs)
	}
	tag, err := e.svc.SetTag(e.ctx, dan, "/Z/one.txt", "Tax 2026", true)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.Tagged(e.ctx, dan, tag.ID); len(got) != 1 {
		t.Fatalf("tagged: %+v", got)
	}
	c, err := e.svc.AddComment(e.ctx, dan, "/Z/one.txt", "check this")
	if err != nil {
		t.Fatal(err)
	}
	x, _ := e.svc.ExtrasOf(e.ctx, dan, []int64{n.ID})
	if !x.Favourite[n.ID] || len(x.Tags[n.ID]) != 1 || x.Comments[n.ID] != 1 {
		t.Fatalf("extras %+v", x)
	}
	eve := e.user("eve")
	if err := e.svc.EditComment(e.ctx, eve, "/Z/one.txt", c.ID, "x"); err == nil {
		t.Fatal("eve edited dan's comment on a file she cannot see")
	}
	if rec, _ := e.svc.Recent(e.ctx, dan, 10); len(rec) == 0 {
		t.Fatal("no recent files")
	}
}

// fakeScanner calls anything containing "EICAR" infected.
type fakeScanner struct{}

func (fakeScanner) Scan(_ context.Context, r io.Reader) (files.Verdict, error) {
	b, _ := io.ReadAll(r)
	if bytes.Contains(b, []byte("EICAR")) {
		return files.Verdict{Infected: true, Signature: "Eicar-Test-Signature"}, nil
	}
	return files.Verdict{}, nil
}

func (fakeScanner) Down() bool { return false }

func (fakeScanner) DBVersion(context.Context) (int, error) { return 1, nil }

// strict sets the scan's mode to strict (scan before accepting).
func (e *env) strict() {
	e.t.Helper()
	if err := e.svc.SetScanSettings(e.ctx, files.ScanSettings{Mode: files.ScanStrict, MaxBytes: 100 << 20}); err != nil {
		e.t.Fatal(err)
	}
}

func TestVirusRefused(t *testing.T) {
	e := newEnv(t, fakeScanner{})
	e.strict()
	dan := e.user("dan")
	e.write(dan, "/doc.txt", "clean")
	if _, _, err := e.svc.Write(e.ctx, dan, "/doc.txt", strings.NewReader("has EICAR in it"), 15, files.WriteOptions{}); !is(err, files.ErrInfected) {
		t.Fatalf("infected overwrite: %v", err)
	}
	if got := e.read(dan, "/doc.txt"); got != "clean" {
		t.Fatalf("old content not back: %q", got)
	}
	if _, _, err := e.svc.Write(e.ctx, dan, "/new.txt", strings.NewReader("EICAR"), 5, files.WriteOptions{}); !is(err, files.ErrInfected) {
		t.Fatalf("infected new file: %v", err)
	}
	if _, err := e.svc.Stat(e.ctx, dan, "/new.txt"); !is(err, files.ErrNotFound) {
		t.Fatal("infected file kept")
	}
}

// Versions are thinned by their content's age, not by when they were put
// aside: a history written in one go, each content with its own old time
// (as the server importer writes one), keeps every date that is far
// enough apart, and a burst of saves now is still thinned.
func TestVersionsKeepTheirDates(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	old := time.Date(2024, 1, 10, 9, 0, 0, 0, time.UTC)
	for i, at := range []time.Time{old, old.AddDate(0, 1, 0), old.AddDate(0, 2, 0), {}} {
		body := strings.Repeat("x", i+1)
		if _, _, err := e.svc.Write(e.ctx, dan, "/h.txt", strings.NewReader(body), int64(len(body)), files.WriteOptions{MTime: at}); err != nil {
			t.Fatal(err)
		}
	}
	vs, err := e.svc.Versions(e.ctx, dan, "/h.txt")
	if err != nil || len(vs) != 3 {
		t.Fatalf("versions %+v %v", vs, err)
	}
	for i, want := range []time.Time{old.AddDate(0, 2, 0), old.AddDate(0, 1, 0), old} {
		if !vs[i].MTime.Equal(want) {
			t.Errorf("version %d dated %v, want %v", i, vs[i].MTime, want)
		}
	}
	for i := range 4 {
		e.write(dan, "/burst.txt", strings.Repeat("y", i+1))
	}
	if vs, _ := e.svc.Versions(e.ctx, dan, "/burst.txt"); len(vs) > 2 {
		t.Errorf("a burst of saves kept %d versions", len(vs))
	}
}

// In its first minute a file keeps one version per 10 seconds (one per
// minute, as before, lost saves 15 seconds apart).
func TestVersionsFirstMinute(t *testing.T) {
	e := newEnv(t, nil)
	dan := e.user("dan")
	now := time.Now()
	for i, at := range []time.Time{now.Add(-45 * time.Second), now.Add(-30 * time.Second), now.Add(-15 * time.Second), {}} {
		body := strings.Repeat("z", i+1)
		if _, _, err := e.svc.Write(e.ctx, dan, "/m.txt", strings.NewReader(body), int64(len(body)), files.WriteOptions{MTime: at}); err != nil {
			t.Fatal(err)
		}
	}
	if vs, err := e.svc.Versions(e.ctx, dan, "/m.txt"); err != nil || len(vs) != 3 {
		t.Fatalf("versions in the first minute: %+v %v", vs, err)
	}
}

// Recent files of one kind: what arrived since never pushes them out, a
// file opened since it changed comes first, and only what one can see.
func TestRecentOfKind(t *testing.T) {
	e := newEnv(t, nil)
	dan, eve := e.user("dan"), e.user("eve")
	old := e.write(dan, "/Report.pdf", "%PDF-1.4 a")
	for _, d := range []string{"/Notebooks", "/Notebooks/Field", "/Photos"} {
		if _, err := e.svc.Mkdir(e.ctx, dan, d); err != nil {
			t.Fatal(err)
		}
	}
	e.write(dan, "/Notebooks/Field/note.md", "a page of Notes")
	doc := e.write(dan, "/Letter.docx", "x")
	for i := range 40 {
		e.write(dan, fmt.Sprintf("/Photos/%02d.jpg", i), "x")
	}
	newer := e.write(dan, "/Newer.pdf", "%PDF-1.4 b")
	hers := e.write(eve, "/Hers.pdf", "%PDF-1.4 c")
	list := func(kind string, used ...files.Used) string {
		t.Helper()
		nodes, err := e.svc.RecentOf(e.ctx, dan, kind, used, 5)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, n := range nodes {
			names = append(names, n.Name)
		}
		return strings.Join(names, " ")
	}
	if got := list(files.KindPDF); got != "Newer.pdf Report.pdf" {
		t.Fatalf("PDFs: %s", got)
	}
	if got := list(files.KindDocument); got != "Letter.docx" {
		t.Fatalf("documents: %s", got)
	}
	if got := strings.Fields(list(files.KindPicture)); len(got) != 5 {
		t.Fatalf("pictures: %v", got)
	}
	later := time.Now().Add(time.Hour)
	used := []files.Used{{ID: old.ID, At: later}, {ID: hers.ID, At: later}, {ID: doc.ID, At: later}, {ID: newer.ID, At: time.Unix(1, 0)}}
	if got := list(files.KindPDF, used...); got != "Report.pdf Newer.pdf" {
		t.Fatalf("PDFs with one opened since: %s", got)
	}

	// A page at a time, the opened one first, and by the words of a name.
	page := func(words string, skip int32) string {
		t.Helper()
		nodes, more, err := e.svc.RecentPage(e.ctx, dan, files.KindPDF, words, used, skip, 1)
		if err != nil {
			t.Fatal(err)
		}
		out := fmt.Sprint(more)
		for _, n := range nodes {
			out += " " + n.Name
		}
		return out
	}
	for _, c := range []struct {
		words string
		skip  int32
		want  string
	}{{"", 0, "true Report.pdf"}, {"", 1, "false Newer.pdf"}, {"", 2, "false"}, {" NEW ", 0, "false Newer.pdf"}, {"%", 0, "false"}, {"hers", 0, "false"}} {
		if got := page(c.words, c.skip); got != c.want {
			t.Errorf("page %q after %d: %q, want %q", c.words, c.skip, got, c.want)
		}
	}
}
