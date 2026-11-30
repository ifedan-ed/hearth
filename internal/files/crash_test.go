package files_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7"

	"hearth/internal/db"
	"hearth/internal/files"
	"hearth/internal/kv"
	"hearth/internal/storage"
	"hearth/internal/storage/local"
	"hearth/internal/storage/s3"
)

// The crash tests (docs/sync-server.md section 11, the contract's I4 and
// I11): an operation runs in a child process that kills itself (SIGKILL:
// no deferred function runs, its database session is cut by the kernel)
// at one named point between two steps. The parent then does what a
// restarted server does and checks that the tree is wholly as before or
// wholly as after, and that the invariants hold.
//
// A test that cannot fail proves nothing: TestCrashCheckSeesTheMiddle
// runs the same checks on the state a kill leaves BEFORE recovery and
// must find the fault (a row that no longer describes its bytes).

// crashStore says which primary store a crash test runs on, so the child
// can open the same one.
type crashStore struct {
	Kind   string `json:"kind"` // "local" or "s3"
	Dir    string `json:"dir,omitempty"`
	Prefix string `json:"prefix,omitempty"`
}

func (c crashStore) open(tb testing.TB) storage.Backend {
	tb.Helper()
	if c.Kind == "local" {
		b, err := local.New(c.Dir)
		if err != nil {
			tb.Fatal(err)
		}
		return b
	}
	b, err := s3.New(s3.Config{Endpoint: os.Getenv("TEST_S3_ENDPOINT"), Bucket: os.Getenv("TEST_S3_BUCKET"),
		AccessKey: os.Getenv("TEST_S3_ACCESS_KEY"), SecretKey: os.Getenv("TEST_S3_SECRET_KEY"), Prefix: c.Prefix, PathStyle: true})
	if err != nil {
		tb.Fatal(err)
	}
	ctx := context.Background()
	if ok, err := b.Client().BucketExists(ctx, os.Getenv("TEST_S3_BUCKET")); err != nil {
		tb.Fatal(err)
	} else if !ok {
		if err := b.Client().MakeBucket(ctx, os.Getenv("TEST_S3_BUCKET"), minio.MakeBucketOptions{}); err != nil {
			tb.Fatal(err)
		}
	}
	return b
}

// crashKinds are the kinds of store the crash tests run on: local disk
// always, S3 when the test environment has one.
func crashKinds() []string {
	if os.Getenv("TEST_S3_ENDPOINT") != "" {
		return []string{"local", "s3"}
	}
	return []string{"local"}
}

// newCrashStore is a fresh, empty store of a kind: every world gets its
// own, because the database is emptied between worlds and a new person
// with an old id would find the last world's files.
func newCrashStore(t *testing.T, kind string) crashStore {
	if kind == "local" {
		return crashStore{Kind: "local", Dir: t.TempDir()}
	}
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	return crashStore{Kind: "s3", Prefix: "crash-" + hex.EncodeToString(buf[:])}
}

// crashJob is what the child is told.
type crashJob struct {
	Store  crashStore `json:"store"`
	UserID int64      `json:"userId"`
	User   string     `json:"user"`
	Op     string     `json:"op"`
	At     string     `json:"at"`
	Item   int64      `json:"item,omitempty"` // the trash item of "untrash"
	// FailPublish makes the child's store refuse to publish, so the write
	// is undone (TestCrashWhenAWriteIsUndone).
	FailPublish bool `json:"failPublish,omitempty"`
	// Lease, when set, is the lease of an upload session's finish
	// (sessions_crash_test.go): short, so the parent sees it run out.
	Lease time.Duration `json:"lease,omitempty"`
}

// crashService opens a files service as a (re)started server would.
func crashService(tb testing.TB, pool *pgxpool.Pool, st crashStore) *files.Service {
	tb.Helper()
	return crashServiceOn(tb, pool, st.open(tb))
}

// crashServiceOn is crashService on a store already opened (and perhaps
// wrapped).
func crashServiceOn(tb testing.TB, pool *pgxpool.Pool, primary storage.Backend) *files.Service {
	tb.Helper()
	kvc, err := kv.Open(context.Background(), os.Getenv("TEST_VALKEY_URL"))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(kvc.Close)
	return files.New(files.Deps{Pool: pool, Primary: primary, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Locks: files.NewLocks(kvc)})
}

// errPublishRefused is the failure publishFails injects: one that comes
// before anything shows, so the write must be undone.
var errPublishRefused = errors.New("injected: publishing refused")

// publishFails is a local store that refuses every Publish (and S3's
// twin below): the write's visible step fails cleanly.
type publishFails struct{ *local.Backend }

func (publishFails) Publish(context.Context, string, string, time.Time) (storage.Info, error) {
	return storage.Info{}, errPublishRefused
}

type publishFailsS3 struct{ *s3.Backend }

func (publishFailsS3) Publish(context.Context, string, string, time.Time) (storage.Info, error) {
	return storage.Info{}, errPublishRefused
}

// failingPublish wraps an opened crash store in its publishFails form.
func failingPublish(tb testing.TB, b storage.Backend) storage.Backend {
	switch b := b.(type) {
	case *local.Backend:
		return publishFails{b}
	case *s3.Backend:
		return publishFailsS3{b}
	}
	tb.Fatalf("no failing form of %T", b)
	return nil
}

// The fixed times the operations use, so "wholly new" can be checked
// exactly.
var (
	crashOld = time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	crashNew = time.Date(2026, 5, 2, 11, 0, 0, 123456000, time.UTC)
)

// crashOps are the operations by name: what the child runs, and what the
// parent runs when it wants the "after" state without a crash.
var crashOps = map[string]func(ctx context.Context, s *files.Service, u files.User, j crashJob) error{
	"create": func(ctx context.Context, s *files.Service, u files.User, _ crashJob) error {
		_, _, err := s.Write(ctx, u, "/new.txt", strings.NewReader("new content"), 11, files.WriteOptions{MTime: crashNew})
		return err
	},
	"replace": func(ctx context.Context, s *files.Service, u files.User, _ crashJob) error {
		_, _, err := s.Write(ctx, u, "/a.txt", strings.NewReader("new content!"), 12, files.WriteOptions{MTime: crashNew})
		return err
	},
	"meta": func(ctx context.Context, s *files.Service, u files.User, _ crashJob) error {
		x := true
		_, err := s.SetMeta(ctx, u, "/a.txt", files.MetaOptions{MTime: &crashNew, Exec: &x})
		return err
	},
	"rename": func(ctx context.Context, s *files.Service, u files.User, _ crashJob) error {
		_, _, err := s.Move(ctx, u, "/a.txt", "/dir/a2.txt", false, nil)
		return err
	},
	"movereplace": func(ctx context.Context, s *files.Service, u files.User, _ crashJob) error {
		_, _, err := s.Move(ctx, u, "/a.txt", "/b.txt", true, nil)
		return err
	},
	"movedir": func(ctx context.Context, s *files.Service, u files.User, _ crashJob) error {
		_, _, err := s.Move(ctx, u, "/dir", "/dir2", false, nil)
		return err
	},
	"trash": func(ctx context.Context, s *files.Service, u files.User, _ crashJob) error {
		return s.Delete(ctx, u, "/a.txt", nil)
	},
	"trashdir": func(ctx context.Context, s *files.Service, u files.User, _ crashJob) error {
		return s.Delete(ctx, u, "/dir", nil)
	},
	"untrash": func(ctx context.Context, s *files.Service, u files.User, j crashJob) error {
		_, err := s.RestoreTrash(ctx, u, j.Item)
		return err
	},
	// The same size as a.txt's "old content": a hash recorded for the
	// wrong bytes would not be caught by a size check.
	"samesize": func(ctx context.Context, s *files.Service, u files.User, _ crashJob) error {
		_, _, err := s.Write(ctx, u, "/a.txt", strings.NewReader("new content"), 11, files.WriteOptions{MTime: crashNew})
		return err
	},
}

// crashPoints are each operation's points, in order (hold.go's crash).
var crashPoints = map[string][]string{
	"create":      {"write:judged", "write:intent", "write:shown", "write:recorded"},
	"replace":     {"write:judged", "write:intent", "write:kept", "write:shown", "write:recorded"},
	"meta":        {"meta:judged", "meta:intent", "meta:shown", "meta:recorded"},
	"rename":      {"move:judged", "move:intent", "move:shown", "move:recorded"},
	"movereplace": {"move:judged", "move:intent", "move:kept", "move:shown", "move:recorded"},
	"movedir":     {"move:judged", "move:intent", "move:shown", "move:recorded"},
	"trash":       {"trash:judged", "trash:intent", "trash:shown", "trash:recorded"},
	"trashdir":    {"trash:judged", "trash:intent", "trash:shown", "trash:recorded"},
	"untrash":     {"untrash:judged", "untrash:intent", "untrash:shown", "untrash:recorded"},
}

// TestCrashChild is the child: it runs one operation and kills itself at
// the point named. It does nothing unless the parent started it.
func TestCrashChild(t *testing.T) {
	raw := os.Getenv("HEARTH_CRASH_JOB")
	if raw == "" {
		t.Skip("the crash tests' child process")
	}
	var j crashJob
	if err := json.Unmarshal([]byte(raw), &j); err != nil {
		t.Fatal(err)
	}
	// Its own pool: the child must not empty the database as the shared
	// test pool does.
	pool, err := db.Open(context.Background(), os.Getenv("TEST_DATABASE_URL"), 6)
	if err != nil {
		t.Fatal(err)
	}
	primary := j.Store.open(t)
	if j.FailPublish {
		primary = failingPublish(t, primary)
	}
	s := crashServiceOn(t, pool, primary)
	if j.Lease > 0 {
		s.SetSessionTiming(j.Lease, 50*time.Second, nil)
	}
	s.SetCrashHook(func(point string) {
		if point == j.At {
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {} // never past the point
		}
	})
	err = crashOps[j.Op](context.Background(), s, files.User{ID: j.UserID, Username: j.User}, j)
	// Reached only if the point was never passed: the parent must hear.
	fmt.Fprintf(os.Stderr, "crash point %q of %q was not reached (err: %v)\n", j.At, j.Op, err)
	os.Exit(3)
}

// crashWorld is a tree to crash in: a person with a few files, a folder
// and one trashed file, on one store.
type crashWorld struct {
	t     *testing.T
	pool  *pgxpool.Pool
	store crashStore
	raw   storage.Backend
	svc   *files.Service
	u     files.User
	item  int64
	ctx   context.Context
}

func newCrashWorld(t *testing.T, kind string) *crashWorld {
	t.Helper()
	st := newCrashStore(t, kind)
	e := newEnv(t, nil) // empties the database; its own service is not used
	w := &crashWorld{t: t, pool: e.pool, store: st, raw: st.open(t), ctx: context.Background(), u: e.user("dan" + strconv.FormatInt(time.Now().UnixNano()%1e9, 10))}
	w.svc = crashService(t, w.pool, st)
	put := func(p, body string) {
		if _, _, err := w.svc.Write(w.ctx, w.u, p, strings.NewReader(body), int64(len(body)), files.WriteOptions{MTime: crashOld}); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	put("/keep.txt", "keep")
	put("/a.txt", "old content")
	put("/b.txt", "occupant")
	if _, err := w.svc.Mkdir(w.ctx, w.u, "/dir"); err != nil {
		t.Fatal(err)
	}
	put("/dir/inner.txt", "inner")
	put("/t.txt", "trashed")
	if err := w.svc.Delete(w.ctx, w.u, "/t.txt", nil); err != nil {
		t.Fatal(err)
	}
	items, err := w.svc.Trash(w.ctx, w.u)
	if err != nil || len(items) != 1 {
		t.Fatalf("trash: %v %v", items, err)
	}
	w.item = items[0].ID
	return w
}

// kill runs op in a child that kills itself at the point.
func (w *crashWorld) kill(op, at string) {
	w.t.Helper()
	w.killJob(crashJob{Op: op, At: at})
}

// killJob is kill with the rest of the job given.
func (w *crashWorld) killJob(j crashJob) {
	w.t.Helper()
	op, at := j.Op, j.At
	j.Store, j.UserID, j.User, j.Item = w.store, w.u.ID, w.u.Username, w.item
	job, _ := json.Marshal(j)
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashChild$", "-test.count=1")
	cmd.Env = append(os.Environ(), "HEARTH_CRASH_JOB="+string(job))
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		w.t.Fatalf("the child did not die at %s of %s: %v\n%s", at, op, err, out)
	}
	w.untilReleased()
}

// untilReleased waits until Postgres has ended the dead child's session
// and so released its holds (section H3). The kernel closes the socket at
// once, but the server notices a moment later; a restarted server that
// looks in that moment finds the places held, takes the intent for a live
// operation's and leaves it to the next look (a minute later in
// production). The test is about what recovery does, not about that
// moment, so it waits it out.
func (w *crashWorld) untilReleased() {
	w.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var held int
		if err := w.pool.QueryRow(w.ctx, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND classid = $1::bigint::oid`,
			int64(0x48465345)).Scan(&held); err != nil {
			w.t.Fatal(err)
		}
		if held == 0 {
			return
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("the dead child's holds were not released: %d locks", held)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// fileState is one file as the tree shows it.
type fileState struct {
	ID    int64
	ETag  string
	Hash  string
	Size  int64
	MTime time.Time
	Exec  bool
	Seq   int64
	Body  string
}

// treeState is everything a crash test compares: every file by path, the
// folders, the feed's head, the versions and the trash.
type treeState struct {
	Files    map[string]fileState
	Dirs     map[string]int64
	Head     int64
	Versions int
	Trash    int
	Gone     int
}

func (w *crashWorld) key() string { return "home:" + strconv.FormatInt(w.u.ID, 10) }

func (w *crashWorld) full(p string) string {
	return "users/" + strconv.FormatInt(w.u.ID, 10) + "/files/" + p
}

func (w *crashWorld) bytesAt(full string) ([]byte, error) {
	r, err := w.raw.Read(w.ctx, full, 0, -1)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}

// state reads the tree and checks the invariants on the way; what it
// finds wrong it returns, so a test can also demand that something IS
// wrong (the state a kill leaves before recovery).
func (w *crashWorld) state() (treeState, []string) {
	w.t.Helper()
	var wrong []string
	bad := func(f string, a ...any) { wrong = append(wrong, fmt.Sprintf(f, a...)) }
	st := treeState{Files: map[string]fileState{}, Dirs: map[string]int64{}}
	rows, err := w.pool.Query(w.ctx, `SELECT id, path, is_dir, size, mtime, etag, content_hash, exec, change_seq FROM fs_entries WHERE storage_key = $1 AND path <> ''`, w.key())
	if err != nil {
		w.t.Fatal(err)
	}
	var maxSeq int64
	for rows.Next() {
		var f fileState
		var p string
		var dir bool
		var hash []byte
		if err := rows.Scan(&f.ID, &p, &dir, &f.Size, &f.MTime, &f.ETag, &hash, &f.Exec, &f.Seq); err != nil {
			w.t.Fatal(err)
		}
		maxSeq = max(maxSeq, f.Seq)
		if dir {
			st.Dirs[p] = f.ID
			continue
		}
		f.Hash = hex.EncodeToString(hash)
		st.Files[p] = f
	}
	rows.Close()
	// S1: every file row describes the bytes at its place.
	for p, f := range st.Files {
		body, err := w.bytesAt(w.full(p))
		if err != nil {
			bad("S1: %s has a row and no bytes: %v", p, err)
			continue
		}
		f.Body = string(body)
		st.Files[p] = f
		if int64(len(body)) != f.Size {
			bad("S1: %s: row says %d bytes, the store has %d", p, f.Size, len(body))
		}
		if sum := sha256.Sum256(body); f.Hash != "" && f.Hash != hex.EncodeToString(sum[:]) {
			bad("S1: %s: the row's hash is not the hash of its bytes (%q)", p, body)
		}
	}
	// S4: no intent is left. S10: no number without a change that shows it.
	var intents int
	_ = w.pool.QueryRow(w.ctx, `SELECT count(*) FROM fs_intents`).Scan(&intents)
	if intents != 0 {
		bad("S4: %d intents left", intents)
	}
	var goneMax int64
	_ = w.pool.QueryRow(w.ctx, `SELECT coalesce((SELECT seq FROM fs_feed_heads WHERE storage_key = $1), 0), (SELECT count(*) FROM fs_gone WHERE storage_key = $1),
		coalesce((SELECT max(seq) FROM fs_gone WHERE storage_key = $1), 0)`, w.key()).Scan(&st.Head, &st.Gone, &goneMax)
	if st.Head != max(maxSeq, goneMax) {
		bad("S10: the head is at %d, the last number any entry or marker carries is %d", st.Head, max(maxSeq, goneMax))
	}
	// S8: every version and every trash item has its bytes, and a
	// version's hash is the hash of them.
	vrows, err := w.pool.Query(w.ctx, `SELECT v.file_id, v.version_id, v.size, v.content_hash FROM file_versions v`)
	if err != nil {
		w.t.Fatal(err)
	}
	for vrows.Next() {
		var fid, vid, size int64
		var hash []byte
		_ = vrows.Scan(&fid, &vid, &size, &hash)
		st.Versions++
		body, err := w.bytesAt(fmt.Sprintf("versions/%d/%d", fid, vid))
		if err != nil {
			bad("S8: version %d of file %d has a row and no bytes", vid, fid)
			continue
		}
		if sum := sha256.Sum256(body); int64(len(body)) != size || (hash != nil && !bytes.Equal(hash, sum[:])) {
			bad("S8: version %d of file %d: the row does not describe its bytes", vid, fid)
		}
	}
	vrows.Close()
	trows, err := w.pool.Query(w.ctx, `SELECT id FROM trash_items`)
	if err != nil {
		w.t.Fatal(err)
	}
	for trows.Next() {
		var id int64
		_ = trows.Scan(&id)
		st.Trash++
		if _, err := w.raw.Stat(w.ctx, "trash/"+strconv.FormatInt(id, 10)); err != nil {
			bad("S8: trash item %d has a row and no bytes", id)
		}
	}
	trows.Close()
	return st, wrong
}

// mustState is state with every invariant holding.
func (w *crashWorld) mustState(when string) treeState {
	w.t.Helper()
	st, wrong := w.state()
	for _, m := range wrong {
		w.t.Errorf("%s: %s", when, m)
	}
	return st
}

// sameTree compares two states: exactly (etags, times, ids and numbers
// included), or, for the "after" of a run without a crash against the
// "after" of a recovered one, without what differs between two runs by
// design: the random etags, and on a store that keeps its own times
// (times false: S3) the times.
func sameTree(t *testing.T, what string, got, want treeState, exact, times bool) {
	t.Helper()
	strip := func(s treeState) treeState {
		if exact {
			return s
		}
		out := treeState{Files: map[string]fileState{}, Dirs: map[string]int64{}, Head: s.Head, Versions: s.Versions, Trash: s.Trash, Gone: s.Gone}
		for p, f := range s.Files {
			f.ETag = ""
			if !times {
				f.MTime = time.Time{}
			}
			out.Files[p] = f
		}
		for p := range s.Dirs {
			out.Dirs[p] = 0
		}
		return out
	}
	g, _ := json.MarshalIndent(strip(got), "", " ")
	x, _ := json.MarshalIndent(strip(want), "", " ")
	if !bytes.Equal(g, x) {
		t.Errorf("%s:\n got %s\nwant %s", what, g, x)
	}
}

// TestCrashAtEveryPoint kills each operation at each of its points, on
// each store, and recovers in two ways: as a restarted server does
// (Recover), and by a next writer arriving at the same file before any
// recovery ran (it must finish the dead operation first, S5). After
// either, the tree must be wholly as before (a kill before the intent) or
// wholly as the operation would have left it, every invariant must hold,
// and a second recovery must find nothing to do.
func TestCrashAtEveryPoint(t *testing.T) {
	for _, kind := range crashKinds() {
		for op, points := range crashPoints {
			// The state the operation leaves when nothing kills it.
			ref := newCrashWorld(t, kind)
			if err := crashOps[op](ref.ctx, ref.svc, ref.u, crashJob{Item: ref.item}); err != nil {
				t.Fatalf("%s: %v", op, err)
			}
			after := ref.mustState(op + " without a crash")
			for _, at := range points {
				for _, how := range []string{"restart", "next writer"} {
					t.Run(kind+"/"+op+"/"+at+"/"+how, func(t *testing.T) {
						w := newCrashWorld(t, kind)
						before := w.mustState("before")
						w.kill(op, at)
						restarted := crashService(t, w.pool, w.store)
						if how == "restart" {
							if _, err := restarted.Recover(w.ctx); err != nil {
								t.Fatalf("recover: %v", err)
							}
						} else {
							// A change that changes nothing (no time, no bit)
							// still takes the hold of its place, and that is
							// all a next writer needs to do to meet the dead
							// operation's intent. Every place an operation
							// here touches is asked once.
							for _, p := range []string{"/a.txt", "/b.txt", "/new.txt", "/dir", "/dir2", "/dir/a2.txt", "/t.txt"} {
								_, err := restarted.SetMeta(w.ctx, w.u, p, files.MetaOptions{})
								if err != nil && !errors.Is(err, files.ErrNotFound) && !errors.Is(err, files.ErrIsDir) {
									t.Fatalf("the next writer at %s: %v", p, err)
								}
							}
						}
						got := w.mustState("after " + how)
						if strings.HasSuffix(at, ":judged") {
							sameTree(t, "killed before the intent: the tree must be as before", got, before, true, true)
						} else {
							sameTree(t, "killed after the intent: the tree must be as the operation leaves it", got, after, false, kind == "local")
						}
						if n, err := restarted.Recover(w.ctx); err != nil || n != 0 {
							t.Errorf("a second recovery finished %d operations (%v): the first left something", n, err)
						}
						if again := w.mustState("after a second recovery"); !strings.HasSuffix(at, ":judged") {
							sameTree(t, "a second recovery changed the tree", again, got, true, true)
						}
					})
				}
			}
		}
	}
}

// TestCrashCheckSeesTheMiddle: the checks of TestCrashAtEveryPoint, run
// on what a kill leaves when nobody recovers, must find the fault that
// recovery repairs. Without this the test above could pass on a checker
// that sees nothing.
func TestCrashCheckSeesTheMiddle(t *testing.T) {
	for _, c := range []struct{ op, at, want string }{
		{"replace", "write:shown", "S1: a.txt"},
		{"rename", "move:shown", "S1: a.txt has a row and no bytes"},
		{"trash", "trash:shown", "S1: a.txt has a row and no bytes"},
		{"replace", "write:intent", "S4: 1 intents left"},
	} {
		w := newCrashWorld(t, "local")
		w.kill(c.op, c.at)
		_, wrong := w.state()
		found := false
		for _, m := range wrong {
			found = found || strings.HasPrefix(m, c.want)
		}
		if !found {
			t.Errorf("%s killed at %s and not recovered: the checks found %q, not %q", c.op, c.at, wrong, c.want)
		}
	}
}

// TestCrashWhenAWriteIsUndone: a write whose visible step fails is undone
// (hold.go, perform), and a kill anywhere in that leaves no record that
// is not true. Before the undo the intent stands and recovery carries the
// write out (the store works again after the restart); once the intent is
// withdrawn nothing is recorded and the file is as before. The content is
// of the old one's size, so a hash recorded for bytes that are not its
// own is caught by S1's hash check, not only by the size.
//
// Shown to fail: with the undo made before the intent's deletion (the
// order this file was written against), a kill between the two left an
// intent whose staged bytes were gone, and recovery recorded the new
// hash over the old bytes ("S1: a.txt: the row's hash is not the hash
// of its bytes").
func TestCrashWhenAWriteIsUndone(t *testing.T) {
	for _, kind := range crashKinds() {
		ref := newCrashWorld(t, kind)
		if err := crashOps["samesize"](ref.ctx, ref.svc, ref.u, crashJob{}); err != nil {
			t.Fatal(err)
		}
		after := ref.mustState("samesize without a crash")
		for _, at := range []string{"write:intent", "write:kept", "write:withdrawn"} {
			t.Run(kind+"/"+at, func(t *testing.T) {
				w := newCrashWorld(t, kind)
				before := w.mustState("before")
				w.killJob(crashJob{Op: "samesize", At: at, FailPublish: true})
				restarted := crashService(t, w.pool, w.store)
				if _, err := restarted.Recover(w.ctx); err != nil {
					t.Fatalf("recover: %v", err)
				}
				got := w.mustState("after the restart")
				if at == "write:withdrawn" {
					sameTree(t, "killed once the intent was withdrawn: the tree must be as before", got, before, true, true)
				} else {
					sameTree(t, "killed while the intent stood: recovery carries the write out", got, after, false, kind == "local")
				}
			})
		}
	}
}

// TestRecoveryOverHandMade: a process dies after an operation's visible
// step, and before anything recovers it, a file is put by hand at the
// place the operation took its bytes from. Recovery must not take that
// file for the source still waiting to be moved: it would put it over
// the moved (or trashed, or restored) content, which would then be
// nowhere. It refuses instead (the intent stays, the log says why), and
// both the operation's bytes and the hand-made file are kept.
//
// Shown to fail before intents marked their source (found by the second
// review of merge 2): on local disk a move over a file put the hand-made
// file over the moved one; on S3 that, and a plain move and a delete,
// lost the moved or trashed content. The folder cases failed on S3 until
// a resumed S3 move refused to overwrite a target object that is not a
// copy of its source object (third review).
func TestRecoveryOverHandMade(t *testing.T) {
	cases := []struct {
		op, at string
		source func(w *crashWorld) string // where the hand-made file goes
		kept   func(w *crashWorld) string // where the operation's bytes are
		body   string
	}{
		{"movereplace", "move:shown", func(w *crashWorld) string { return w.full("a.txt") }, func(w *crashWorld) string { return w.full("b.txt") }, "old content"},
		{"rename", "move:shown", func(w *crashWorld) string { return w.full("a.txt") }, func(w *crashWorld) string { return w.full("dir/a2.txt") }, "old content"},
		{"trash", "trash:shown", func(w *crashWorld) string { return w.full("a.txt") }, nil, "old content"},
		{"untrash", "untrash:shown", func(w *crashWorld) string { return "trash/" + strconv.FormatInt(w.item, 10) }, func(w *crashWorld) string { return w.full("t.txt") }, "trashed"},
		// Folders: a file put back by hand inside the old folder (found by
		// the third review on S3, where resuming the move copied it over
		// the moved one).
		{"movedir", "move:shown", func(w *crashWorld) string { return w.full("dir/inner.txt") }, func(w *crashWorld) string { return w.full("dir2/inner.txt") }, "inner"},
		{"trashdir", "trash:shown", func(w *crashWorld) string { return w.full("dir/inner.txt") }, nil, "inner"},
	}
	for _, kind := range crashKinds() {
		for _, c := range cases {
			t.Run(kind+"/"+c.op, func(t *testing.T) {
				w := newCrashWorld(t, kind)
				w.kill(c.op, c.at)
				hand := "made by hand"
				if err := w.raw.MakeDir(w.ctx, storage.Parent(c.source(w))); err != nil {
					t.Fatal(err)
				}
				if _, err := w.raw.Write(w.ctx, c.source(w), strings.NewReader(hand), int64(len(hand))); err != nil {
					t.Fatal(err)
				}
				restarted := crashService(t, w.pool, w.store)
				if n, err := restarted.Recover(w.ctx); err == nil || n != 0 {
					t.Fatalf("recovery finished %d (%v): want it to refuse", n, err)
				}
				if n := w.count(`SELECT count(*) FROM fs_intents`); n != 1 {
					t.Fatalf("%d intents, want the one kept", n)
				}
				keptAt := ""
				if c.kept != nil {
					keptAt = c.kept(w)
				} else {
					keptAt = "trash/" + strconv.FormatInt(w.intentItem(), 10)
					if c.op == "trashdir" {
						keptAt += "/inner.txt"
					}
				}
				if got, err := w.bytesAt(keptAt); err != nil || string(got) != c.body {
					t.Fatalf("the operation's bytes at %s: %q %v, want %q", keptAt, got, err, c.body)
				}
				if got, err := w.bytesAt(c.source(w)); err != nil || string(got) != hand {
					t.Fatalf("the hand-made file: %q %v", got, err)
				}
			})
		}
	}
}

// count is one number from the database.
func (w *crashWorld) count(sql string) int64 {
	w.t.Helper()
	var n int64
	if err := w.pool.QueryRow(w.ctx, sql).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// intentItem is the trash item the one intent left names (a dead
// delete's).
func (w *crashWorld) intentItem() int64 {
	w.t.Helper()
	var body []byte
	if err := w.pool.QueryRow(w.ctx, `SELECT body FROM fs_intents LIMIT 1`).Scan(&body); err != nil {
		w.t.Fatal(err)
	}
	var op struct {
		Item int64 `json:"item"`
	}
	if err := json.Unmarshal(body, &op); err != nil {
		w.t.Fatal(err)
	}
	return op.Item
}

// TestRecoveryAfterCopyCutShort: a move of a file over a file on S3 is a
// copy onto the name, then the source's removal; cut short between the
// two (a kill, or a removal that failed), the name holds the source's
// copy. Recovery finishes it (the source removed, the move recorded) and
// the tree is as the move leaves it. On local disk a rename is one step,
// so the same state can only be a hand's work, and recovery leaves it.
//
// Shown to fail (fourth review of merge 2): before a copy of the source
// was told from a hand-made file, S3 answered 503 for good here.
func TestRecoveryAfterCopyCutShort(t *testing.T) {
	for _, kind := range crashKinds() {
		t.Run(kind, func(t *testing.T) {
			ref := newCrashWorld(t, kind)
			if err := crashOps["movereplace"](ref.ctx, ref.svc, ref.u, crashJob{}); err != nil {
				t.Fatal(err)
			}
			after := ref.mustState("movereplace without a crash")

			w := newCrashWorld(t, kind)
			w.kill("movereplace", "move:kept")
			src := "old content"
			if _, err := w.raw.Write(w.ctx, w.full("b.txt"), strings.NewReader(src), int64(len(src))); err != nil {
				t.Fatal(err)
			}
			restarted := crashService(t, w.pool, w.store)
			n, err := restarted.Recover(w.ctx)
			if kind == "local" {
				if err == nil || n != 0 {
					t.Fatalf("local: recovery finished %d (%v): want it to leave a state no rename leaves", n, err)
				}
				return
			}
			if err != nil || n != 1 {
				t.Fatalf("recovery finished %d (%v), want the move finished", n, err)
			}
			got := w.mustState("after recovery")
			sameTree(t, "the move, finished", got, after, false, false)
		})
	}
}
