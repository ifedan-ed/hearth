package changes

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/atrest"
	"hearth/internal/audit"
	"hearth/internal/auth/password"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/kube/kubetest"
	"hearth/internal/storage"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

// world is a Hearth for the feed's tests: a real Postgres and Valkey, a
// file store in a temporary folder, the files service and the feed, as
// internal/app wires them.
type world struct {
	t      testing.TB
	ctx    context.Context
	pool   *pgxpool.Pool
	kv     valkey.Client
	disk   storage.Backend
	hub    *events.Hub
	master []byte
	// outside makes the restore guard's outside place for each start of
	// the feed; what it holds is kept across restarts, as the host's
	// folder or the cluster's ConfigMap is (outside.go). loseOutside
	// empties it, as a lost folder or a deleted ConfigMap would.
	outside     func() Outside
	loseOutside func()
	// keys: the at-rest keyring when disk is wrapped for it (TestB4).
	keys  *atrest.Keyring
	files *files.Service
	feed  *Feed
	users *users.Service
	// libs counts the libraries teamFolder made; sources are their mount
	// sources, given again to a restarted files service.
	libs    int64
	sources []files.MountSource
}

type noSessions struct{}

func (noSessions) EndSessions(context.Context, int64, string) error { return nil }
func (noSessions) EndSyncDevices(context.Context, int64) error      { return nil }

func newWorld(t testing.TB) *world {
	t.Helper()
	disk, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return newWorldOn(t, disk, nil)
}

// newWorldOn is newWorld on a given primary store (one wrapped for
// encryption at rest).
func newWorldOn(t testing.TB, disk storage.Backend, keys *atrest.Keyring) *world {
	t.Helper()
	pool := testenv.Postgres(t)
	kv := testenv.Valkey(t)
	master := make([]byte, 32)
	rand.Read(master)
	w := &world{t: t, ctx: context.Background(), pool: pool, kv: kv, disk: disk, keys: keys, hub: events.NewHub(kv, slog.Default()), master: master}
	w.outside, w.loseOutside = folderPlace(t)
	t.Cleanup(func() {
		// The next test empties this database: nothing of this one may
		// still be writing to it.
		w.files.WaitCounts()
	})
	fast := password.Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	w.users = users.New(pool, password.NewHasher(fast, 2, ""), noSessions{}, nil)
	w.restart()
	return w
}

// newWorldIn is newWorld with the restore guard's outside value kept in
// the place named (guardPlaces).
func newWorldIn(t testing.TB, place string) *world {
	t.Helper()
	w := newWorld(t)
	w.placeIn(place)
	return w
}

// placeIn moves the restore guard's outside value to a new, empty place
// of the kind named and restarts the feed on it.
func (w *world) placeIn(place string) {
	w.t.Helper()
	w.outside, w.loseOutside = guardPlaces[place](w.t, w.pool)
	w.restart()
}

// guardPlaces makes each place the restore guard can keep its outside
// value in: the folder, and the cluster's ConfigMap behind the stand-in
// Kubernetes API (internal/kube/kubetest). The guard's tests run in both.
var guardPlaces = map[string]func(testing.TB, *pgxpool.Pool) (func() Outside, func()){
	"folder": func(t testing.TB, _ *pgxpool.Pool) (func() Outside, func()) { return folderPlace(t) },
	"kubernetes": func(t testing.TB, pool *pgxpool.Pool) (func() Outside, func()) {
		if os.Getenv("HEARTH_TEST_KUBE_REAL") != "" {
			return realKubePlace(t, pool)
		}
		api := kubetest.New(t, "hearth")
		return func() Outside { return KubeOutside(api.Client(t), "hearth-sync-guard", pool) },
			func() { api.Delete("hearth-sync-guard") }
	},
}

// folderPlace is a folder of the test's as SYNC_LINEAGE_DIR.
func folderPlace(t testing.TB) (func() Outside, func()) {
	dir := t.TempDir()
	return func() Outside { return FolderOutside(dir) }, func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

// eachPlace runs test once for each place of the guard's outside value.
func eachPlace(t *testing.T, test func(t *testing.T, place string)) {
	for _, place := range []string{"folder", "kubernetes"} {
		t.Run(place, func(t *testing.T) { test(t, place) })
	}
}

// restart makes the files service and the feed anew on the same database
// and disk: what a server restart leaves (F9).
func (w *world) restart() {
	w.t.Helper()
	w.files = files.New(files.Deps{Pool: w.pool, Primary: w.disk, Keyring: w.keys, Hub: w.hub, Log: slog.Default(), Locks: files.NewLocks(w.kv)})
	for _, src := range w.sources {
		w.files.SetHooks("tf", nil, nil, src)
	}
	f, err := New(Deps{Pool: w.pool, Files: w.files, Store: w.disk, Hub: w.hub, MasterKey: w.master, GoneDays: 90, Outside: w.outside(), Log: slog.Default()})
	if err != nil {
		w.t.Fatal(err)
	}
	w.feed = f
}

func (w *world) user(name string) files.User {
	w.t.Helper()
	u, err := w.users.Create(w.ctx, audit.Actor{}, users.NewUser{Username: name, Password: "long enough password"})
	if err != nil {
		w.t.Fatal(err)
	}
	return files.User{ID: u.ID, Username: name}
}

func (w *world) write(u files.User, p, body string) files.Node {
	w.t.Helper()
	n, _, err := w.files.Write(w.ctx, u, p, strings.NewReader(body), int64(len(body)), files.WriteOptions{})
	if err != nil {
		w.t.Fatalf("write %s: %v", p, err)
	}
	return n
}

func (w *world) mkdir(u files.User, p string) files.Node {
	w.t.Helper()
	n, err := w.files.Mkdir(w.ctx, u, p)
	if err != nil {
		w.t.Fatalf("mkdir %s: %v", p, err)
	}
	return n
}

func (w *world) move(u files.User, from, to string) files.Node {
	w.t.Helper()
	n, _, err := w.files.Move(w.ctx, u, from, to, false, nil)
	if err != nil {
		w.t.Fatalf("move %s %s: %v", from, to, err)
	}
	return n
}

// share shares path p of owner with u (all rights), as a user share.
func (w *world) share(owner files.User, p string, with files.User) int64 {
	w.t.Helper()
	n, err := w.files.Stat(w.ctx, owner, p)
	if err != nil {
		w.t.Fatal(err)
	}
	id := with.ID
	sh, err := store.New(w.pool).CreateShareRow(w.ctx, store.CreateShareRowParams{AutoPlace: true, OwnerID: owner.ID, FileID: n.ID, ShareType: "user",
		WithUserID: &id, Permissions: int32(files.PermAll)})
	if err != nil {
		w.t.Fatal(err)
	}
	w.files.Invalidate()
	return sh.ID
}

// teamFolder gives the people a space's library on a team folder's storage
// ("tf:<id>", ids from 1), with every right, the way Spaces shows one in
// their files since sharing step S5 (a mount source on the files
// service), and answers its id.
func (w *world) teamFolder(name string, members ...files.User) int64 {
	w.t.Helper()
	w.libs++
	id := w.libs
	key := "tf:" + strconv.FormatInt(id, 10)
	people := map[int64]bool{}
	for _, m := range members {
		people[m.ID] = true
	}
	src := func(_ context.Context, u files.User) ([]files.LibraryMount, error) {
		if !people[u.ID] {
			return nil, nil
		}
		return []files.LibraryMount{{Name: name, Key: key, Perm: files.PermAll, Limit: -1}}, nil
	}
	w.sources = append(w.sources, src)
	w.files.SetHooks("tf", nil, nil, src)
	w.files.Invalidate()
	return id
}

// read is a file's bytes as a person reads them.
func (w *world) read(u files.User, p string) []byte {
	w.t.Helper()
	r, _, err := w.files.Read(w.ctx, u, p, 0, -1)
	if err != nil {
		w.t.Fatalf("read %s: %v", p, err)
	}
	defer r.Close()
	b, _ := io.ReadAll(r)
	return b
}

// entryRow is the cache's row of an entry.
func (w *world) entryRow(id int64) store.FsEntry {
	w.t.Helper()
	e, err := store.New(w.pool).GetEntryByID(w.ctx, id)
	if err != nil {
		w.t.Fatalf("entry %d: %v", id, err)
	}
	return e
}

// ---------------------------------------------------------- a client --

// client is the client's half of the feed (docs/sync-api.md 6.6) for one
// mount: what a sync engine holds of the remote tree, built only from
// listings and the feed.
type client struct {
	w      *world
	u      files.User
	mount  string
	cursor string
	held   map[string]Entry
	// lastSeq is the number of the cursor it holds (read through the
	// feed's own seal, which this test may open): F1's check.
	lastSeq int64
	// resyncs counts listings after an expiry, by reason.
	resyncs map[string]int
	// unsettled counts answers of 503 because the mounts kept changing.
	unsettled int
	// betweenPages, when set, runs once after the first page of the next
	// listing of the mount: what changes while a device lists.
	betweenPages func()
}

func (w *world) client(u files.User, mount string) *client {
	w.t.Helper()
	c := &client{w: w, u: u, mount: mount, resyncs: map[string]int{}}
	c.list()
	return c
}

// list takes a whole listing of the mount (first sync, resync).
func (c *client) list() {
	c.w.t.Helper()
	held := map[string]Entry{}
	cur := ""
	page := ""
	for {
		tp, err := c.w.feed.Tree(c.w.ctx, c.u, c.mount, "", page, 3)
		if err != nil {
			c.w.t.Fatalf("%s %s: tree: %v", c.u.Username, c.mount, err)
		}
		if cur == "" {
			cur = tp.Cursor
		} else if tp.Cursor != cur {
			c.w.t.Fatalf("%s %s: a listing's pages carry different cursors", c.u.Username, c.mount)
		}
		for _, e := range tp.Entries {
			held[e.ID] = e
		}
		if tp.Page == nil {
			break
		}
		page = *tp.Page
		c.parentsHeld(held, tp.Root, "a page of a listing")
		if f := c.betweenPages; f != nil {
			c.betweenPages = nil
			f()
		}
	}
	c.held, c.cursor = held, cur
	c.lastSeq = c.seqOf(cur)
	if os.Getenv("SYNC_MODEL_TRACE") == "2" {
		ids := make([]string, 0, len(held))
		for id, e := range held {
			ids = append(ids, id+"("+e.Name+")")
		}
		sort.Strings(ids)
		c.w.t.Logf("%s %s listed at %d: %v", c.u.Username, c.mount, c.lastSeq, ids)
	}
}

// listFolder lists one folder the client does not hold (an upsert with
// "list"), keeping its own cursor; entries it already holds with a
// higher number stay (F2).
func (c *client) listFolder(id string) {
	c.w.t.Helper()
	page := ""
	for {
		tp, err := c.w.feed.Tree(c.w.ctx, c.u, c.mount, id, page, 4)
		var nf *ExpiredError
		if errors.As(err, &nf) || errors.Is(err, ErrNotFound) {
			return // gone meanwhile: the feed will say so
		}
		if err != nil {
			c.w.t.Fatalf("%s %s: tree of %s: %v", c.u.Username, c.mount, id, err)
		}
		for _, e := range tp.Entries {
			if h, ok := c.held[e.ID]; !ok || e.Seq >= h.Seq {
				c.held[e.ID] = e
			}
		}
		if tp.Page == nil {
			return
		}
		page = *tp.Page
	}
}

func (c *client) seqOf(text string) int64 {
	cur, ok := c.w.feed.openCursor(text, c.mount)
	if !ok {
		c.w.t.Fatalf("a cursor the feed made does not open")
	}
	return cur.Seq
}

// catchUp reads the feed until more is false, pages of the given size,
// applying each page by the rules of 6.6. An expired cursor makes it list
// the mount again, as a client does.
func (c *client) catchUp(pageSize int) {
	c.w.t.Helper()
	for c.step(pageSize) {
	}
}

// step reads and applies one page; it reports whether there is more.
func (c *client) step(pageSize int) bool {
	c.w.t.Helper()
	p, err := c.w.feed.Changes(c.w.ctx, c.u, c.mount, c.cursor, pageSize)
	var exp *ExpiredError
	if errors.As(err, &exp) {
		c.resyncs[exp.Reason]++
		c.resync(exp.Reason)
		return true
	}
	if errors.Is(err, errViewUnsettled) {
		// 503: the person's folders kept changing under every try; a
		// client asks again (docs/sync-api.md 14.1).
		c.unsettled++
		return true
	}
	if errors.Is(err, ErrCursorInvalid) {
		// As "expired, invalid" (docs/sync-api.md 6.3).
		c.resyncs["invalid"]++
		c.resync("invalid")
		return true
	}
	if err != nil {
		c.w.t.Fatalf("%s %s: changes: %v", c.u.Username, c.mount, err)
	}
	next := c.seqOf(p.Cursor)
	if os.Getenv("SYNC_MODEL_TRACE") == "2" {
		var b strings.Builder
		for _, ch := range p.Changes {
			if ch.Upsert != nil {
				fmt.Fprintf(&b, " +%s(%s)@%d", ch.Upsert.ID, ch.Upsert.Name, ch.Upsert.Seq)
				if ch.Upsert.Parent != nil {
					fmt.Fprintf(&b, "<%s", *ch.Upsert.Parent)
				}
				if ch.Upsert.List {
					b.WriteString("[list]")
				}
			} else {
				fmt.Fprintf(&b, " -%s@%d", ch.Gone.ID, ch.Gone.Seq)
			}
		}
		c.w.t.Logf("%s %s page (%d, %d] more=%v:%s", c.u.Username, c.mount, c.lastSeq, next, p.More, b.String())
	}
	var lists []string
	for _, ch := range p.Changes {
		seq := int64(0)
		if ch.Upsert != nil {
			seq = ch.Upsert.Seq
		} else {
			seq = ch.Gone.Seq
		}
		// F1: nothing at or below a cursor handed out comes later, and
		// nothing beyond the page's own cursor is in it.
		if seq <= c.lastSeq || seq > next {
			c.w.t.Fatalf("%s %s: change numbered %d outside (%d, %d]", c.u.Username, c.mount, seq, c.lastSeq, next)
		}
		if ch.Upsert != nil {
			e := *ch.Upsert
			h, ok := c.held[e.ID]
			if !ok || e.Seq > h.Seq {
				c.held[e.ID] = e
			}
			if !ok && e.List {
				lists = append(lists, e.ID)
			}
			continue
		}
		g := ch.Gone
		if h, ok := c.held[g.ID]; ok && h.Seq <= g.Seq {
			c.drop(g.ID)
		} else if !ok {
			// Rule 3's entries kept aside for a parent that has now gone
			// (they reached the client in an earlier page of this batch,
			// the parent never did) went with it: docs/sync-api.md 6.6
			// says to ignore such a marker, which would leave them
			// waiting for good (the model test found this).
			c.dropOrphansUnder(g.ID, g.Seq)
		}
	}
	for _, id := range lists {
		c.listFolder(id)
	}
	c.cursor, c.lastSeq = p.Cursor, next
	c.parentsHeld(c.held, "", fmt.Sprintf("the page to %d", next))
	return p.More
}

// parentsHeld is F3 after every page, not only the last: a client never
// waits for a folder that may leave before the next page. root is the
// listed root, which every page of a listing names and whose own entry may
// come later ("" once the listing is complete and it is held).
func (c *client) parentsHeld(held map[string]Entry, root, after string) {
	c.w.t.Helper()
	for id, e := range held {
		if e.Parent == nil || *e.Parent == root {
			continue
		}
		if _, ok := held[*e.Parent]; !ok {
			c.w.t.Fatalf("%s %s: after %s, entry %s (%s) has a parent %s the client does not hold (F3)%s; parent%s", c.u.Username, c.mount, after,
				id, e.Name, *e.Parent, c.w.explain(e), c.w.explain(Entry{ID: *e.Parent}))
		}
	}
}

// resync lists the mount again after an expiry; what the new listing
// lacks is removed only for "retention" (the server really removed it);
// for the other reasons a real client would upload what it has locally,
// which this remote-only model has nothing of.
func (c *client) resync(reason string) {
	c.list()
}

// dropOrphansUnder removes the held entries below an id the client does
// not hold, numbered at or before the marker that says it went.
func (c *client) dropOrphansUnder(id string, seq int64) {
	for k, e := range c.held {
		if e.Parent != nil && *e.Parent == id && e.Seq <= seq {
			c.drop(k)
		}
	}
}

// drop removes an entry and everything held below it.
func (c *client) drop(id string) {
	below := map[string]bool{id: true}
	for changed := true; changed; {
		changed = false
		for k, e := range c.held {
			if !below[k] && e.Parent != nil && below[*e.Parent] {
				below[k] = true
				changed = true
			}
		}
	}
	for k := range below {
		delete(c.held, k)
	}
}

// paths is the held tree by path from the mount's root ("" for the root),
// checking F3: after more is false every entry's parent is held, or it is
// the root.
func (c *client) paths() map[string]Entry {
	c.w.t.Helper()
	out := map[string]Entry{}
	var walk func(id string) string
	seen := map[string]string{}
	walk = func(id string) string {
		if p, ok := seen[id]; ok {
			return p
		}
		e := c.held[id]
		if e.Parent == nil {
			seen[id] = ""
			return ""
		}
		if _, ok := c.held[*e.Parent]; !ok {
			c.w.t.Fatalf("%s %s: entry %s (%s) has a parent %s the client does not hold (F3)%s; parent%s; resyncs %v", c.u.Username, c.mount, id, e.Name, *e.Parent,
				c.w.explain(e), c.w.explain(Entry{ID: *e.Parent}), c.resyncs)
		}
		p := walk(*e.Parent)
		if p == "" {
			p = e.Name
		} else {
			p += "/" + e.Name
		}
		seen[id] = p
		return p
	}
	for id := range c.held {
		p := walk(id)
		if _, dup := out[p]; dup {
			c.w.t.Fatalf("%s %s: two entries at %q", c.u.Username, c.mount, p)
		}
		out[p] = c.held[id]
	}
	return out
}

// truth is what the person sees of the mount through the ordinary file
// operations (files.List, files.Read): another path through the code
// than the feed's, by path from the mount's point.
type truthEntry struct {
	id    int64
	dir   bool
	size  int64
	etag  string
	sum   [32]byte
	exec  bool
	mount bool
}

func (w *world) truth(u files.User, point string) map[string]truthEntry {
	w.t.Helper()
	out := map[string]truthEntry{}
	var walk func(userPath, rel string)
	walk = func(userPath, rel string) {
		dir, kids, err := w.files.List(w.ctx, u, userPath)
		if err != nil {
			w.t.Fatalf("list %s: %v", userPath, err)
		}
		out[rel] = truthEntry{id: dir.ID, dir: true}
		for _, k := range kids {
			if k.Mount != "" {
				continue // another mount, with its own feed
			}
			r := k.Name
			if rel != "" {
				r = rel + "/" + k.Name
			}
			if k.IsDir {
				walk(strings.TrimSuffix(userPath, "/")+"/"+k.Name, r)
				continue
			}
			body := w.read(u, k.Path)
			out[r] = truthEntry{id: k.ID, size: k.Size, etag: k.ETag, sum: sha256.Sum256(body)}
		}
	}
	walk("/"+point, "")
	return out
}

// check compares what the client holds with the truth: the same paths,
// ids, kinds, sizes and etags, and every hash it holds the hash of what
// a read returns (B5).
func (c *client) check(point string) {
	c.w.t.Helper()
	got := c.paths()
	want := c.w.truth(c.u, point)
	var problems []string
	for p, t := range want {
		e, ok := got[p]
		switch {
		case !ok:
			problems = append(problems, "missing "+p)
		case e.ID != EntryID(t.id):
			problems = append(problems, "other id at "+p)
		case (e.Type == "folder") != t.dir:
			problems = append(problems, "other kind at "+p)
		case !t.dir && (*e.Size != t.size || *e.ETag != t.etag):
			problems = append(problems, "other size or etag at "+p)
		case !t.dir && e.Hash != nil && *e.Hash != HashText(t.sum[:]):
			problems = append(problems, "a known hash that is not the content's at "+p+" (B5)")
		}
	}
	for p, e := range got {
		if _, ok := want[p]; !ok {
			problems = append(problems, "extra "+p+c.w.explain(e))
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		c.w.t.Fatalf("%s %s: the tree built from the feed differs from the person's view: %s", c.u.Username, c.mount, strings.Join(problems, "; "))
	}
}

// explain says, for a failure message, what the database holds of an
// entry a client holds: its row and its markers.
func (w *world) explain(e Entry) string {
	id, _ := ParseEntryID(e.ID)
	out := fmt.Sprintf(" (id %s, held seq %d", e.ID, e.Seq)
	var key, path string
	var seq int64
	if err := w.pool.QueryRow(w.ctx, "SELECT storage_key, path, change_seq FROM fs_entries WHERE id = $1", id).Scan(&key, &path, &seq); err == nil {
		out += fmt.Sprintf("; now %s %q seq %d", key, path, seq)
	} else {
		out += "; no row"
	}
	rows, err := w.pool.Query(w.ctx, "SELECT storage_key, seq, reason, before_chain, after_chain FROM fs_gone WHERE entry_id = $1 ORDER BY seq", id)
	if err == nil {
		for rows.Next() {
			var k, r string
			var s int64
			var b, a []int64
			if rows.Scan(&k, &s, &r, &b, &a) == nil {
				out += fmt.Sprintf("; marker %s %d %s %v -> %v", k, s, r, b, a)
			}
		}
		rows.Close()
	}
	return out + ")"
}
