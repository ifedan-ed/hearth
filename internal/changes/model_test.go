package changes

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/files"
	"hearth/internal/storage"
)

// The feed's model test (docs/sync.md 7.4, docs/sync-api.md 18.6): random
// sequences of changes made through the files service by two people
// (their own files, a share between them, a team folder they both see),
// with changes on the disk behind Hearth's back, the background hashing,
// concurrent writers, a server restart, dropped markers and new epochs;
// clients that start listing at random moments and read the feed at
// random moments in random page sizes. At each quiet point every client's
// tree, built only from listings and the feed, must equal what the
// person sees through files.List and files.Read (ids, kinds, sizes,
// etags, every known hash that of the bytes: F5, B5), and the paths and
// contents an in-test reference of the tree expects.
//
// Every run prints its seed. SYNC_MODEL_SEED=<n> replays one seed;
// SYNC_MODEL_SEEDS (default 8) and SYNC_MODEL_STEPS (default 150) set how
// many and how long. The order in which the concurrent writers of a burst
// interleave is the one thing a seed does not fix.
func TestFeedModel(t *testing.T) {
	runModel(t, envInt("SYNC_MODEL_SEEDS", 8), envInt("SYNC_MODEL_STEPS", 150))
}

func envInt(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return v
	}
	return def
}

func runModel(t *testing.T, seeds, steps int) {
	list := []uint64{}
	if s, err := strconv.ParseUint(os.Getenv("SYNC_MODEL_SEED"), 10, 64); err == nil {
		list = append(list, s)
	} else {
		base := uint64(time.Now().UnixNano())
		for i := 0; i < seeds; i++ {
			list = append(list, base+uint64(i)*7919)
		}
	}
	for _, seed := range list {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			t.Logf("replay with SYNC_MODEL_SEED=%d SYNC_MODEL_STEPS=%d", seed, steps)
			m := newModel(t, seed)
			m.run(steps)
		})
	}
}

// ------------------------------------------------------- the reference --

// refNode is one entry of the reference tree: a folder, or a file's bytes.
type refNode struct {
	dir  bool
	body string
}

// space is one storage of the model with the reference of its tree, by
// path inside the storage ("" its root).
type space struct {
	key   string // "home:1"
	disk  string // its folder in the primary store
	nodes map[string]refNode
}

// view is how one person sees one space through one mount: their path of
// the mount's top, and which part of the space it shows.
type mview struct {
	u     files.User
	mount string // the feed's mount id
	point string // in the person's tree, without a slash ("" for home)
	sp    *space
	root  string // the part of the space it shows ("" all)
}

type model struct {
	t     *testing.T
	w     *world
	rng   *rand.Rand
	seed  uint64
	ada   files.User
	bob   files.User
	views []*mview
	// clients follow mounts; each started with a listing at some step.
	clients []*modelClient
	// trash is what the reference trashed, in the order it was deleted.
	trash []trashedRef
	mu    sync.Mutex // guards the reference during bursts
	// sharedAt is where the folder ada shares with bob is in her home
	// now, and shared bob's view of it: ada renames and moves it (and the
	// folders above it) like any folder of hers, and the share follows
	// (R30). She never deletes it nor moves it to another storage, which
	// would end the share (the reference does not model a share ending).
	sharedAt string
	shared   *mview
	home     *space // ada's home
}

type modelClient struct {
	*client
	v *mview
	// behind: it read part of the feed and stopped before more was false;
	// it is checked only once caught up.
	behind bool
}

func newModel(t *testing.T, seed uint64) *model {
	w := newWorld(t)
	m := &model{t: t, w: w, rng: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)), seed: seed}
	m.ada, m.bob = w.user("ada"), w.user("bob")
	ah := &space{key: fmt.Sprintf("home:%d", m.ada.ID), disk: fmt.Sprintf("users/%d/files", m.ada.ID), nodes: map[string]refNode{"": {dir: true}}}
	bh := &space{key: fmt.Sprintf("home:%d", m.bob.ID), disk: fmt.Sprintf("users/%d/files", m.bob.ID), nodes: map[string]refNode{"": {dir: true}}}
	tf := w.teamFolder("Team", m.ada, m.bob)
	team := &space{key: fmt.Sprintf("tf:%d", tf), disk: fmt.Sprintf("teamfolders/%d/files", tf), nodes: map[string]refNode{"": {dir: true}}}
	w.mkdir(m.ada, "/Shared")
	ah.nodes["Shared"] = refNode{dir: true}
	share := w.share(m.ada, "/Shared", m.bob)
	// Bob sees it once now, which fixes where it sits in his tree
	// ("Shared"): a share first seen after ada renamed it would take its
	// new name, and the reference keeps his view's point fixed.
	if _, err := w.files.Stat(w.ctx, m.bob, "/Shared"); err != nil {
		t.Fatal(err)
	}
	m.views = []*mview{
		{u: m.ada, mount: "home", sp: ah},
		{u: m.ada, mount: fmt.Sprintf("team:%d", tf), point: "Team", sp: team},
		{u: m.bob, mount: "home", sp: bh},
		{u: m.bob, mount: fmt.Sprintf("share:%d", share), point: "Shared", sp: ah, root: "Shared"},
		{u: m.bob, mount: fmt.Sprintf("team:%d", tf), point: "Team", sp: team},
	}
	m.sharedAt, m.shared, m.home = "Shared", m.views[3], ah
	return m
}

// userPath is where storage path p of v's space is in v's person's tree.
func (v *mview) userPath(p string) string {
	rel := p
	if v.root != "" {
		rel = strings.TrimPrefix(strings.TrimPrefix(p, v.root), "/")
	}
	return "/" + strings.Trim(v.point+"/"+rel, "/")
}

// shows: storage path p is inside v (at or below its root).
func (v *mview) shows(p string) bool { return within(p, v.root) }

// paths of v's space that v shows, of one kind ("" any), sorted.
func (m *model) pathsIn(v *mview, kind string) []string {
	var out []string
	for p, n := range v.sp.nodes {
		if !v.shows(p) || (kind == "dir" && !n.dir) || (kind == "file" && n.dir) {
			continue
		}
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func (m *model) pick(list []string) string { return list[m.rng.IntN(len(list))] }

// names: few, so names collide and replace each other often. None is a
// mount's name ("Shared", "Team"), which the person's top folder holds.
var names = []string{"a", "b", "c.txt", "d.txt", "e.md", "F", "g h", "é.txt"}

func joinRel(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// subtree is p and everything below it.
func subtree(nodes map[string]refNode, p string) []string {
	var out []string
	for k := range nodes {
		if k == p || strings.HasPrefix(k, p+"/") {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func (m *model) body() string {
	return fmt.Sprintf("content %d %s", m.rng.IntN(1000), strings.Repeat("x", m.rng.IntN(40)))
}

// -------------------------------------------------------------- the run --

func (m *model) run(steps int) {
	for step := 1; step <= steps; step++ {
		m.op(step)
		// Clients appear and read at random moments.
		if m.rng.IntN(6) == 0 && len(m.clients) < 14 {
			v := m.views[m.rng.IntN(len(m.views))]
			m.clients = append(m.clients, &modelClient{client: m.w.client(v.u, v.mount), v: v})
		}
		for _, c := range m.clients {
			switch m.rng.IntN(10) {
			case 0:
				c.catchUp(m.pageSize())
				c.behind = false
			case 1:
				c.readOnePage(m.pageSize())
				c.behind = true
			}
		}
		if step%25 == 0 || step == steps {
			m.quiet()
		}
	}
}

func (m *model) pageSize() int { return []int{1, 2, 3, 5, 8, 1000}[m.rng.IntN(6)] }

// readOnePage reads one page and stops there, whatever more says: a
// client between two pages, its tree unfinished until it reads on.
func (c *modelClient) readOnePage(size int) { c.step(size) }

// quiet catches every client up and compares, for each, its tree with the
// person's view and with the reference.
func (m *model) quiet() {
	m.t.Helper()
	for _, c := range m.clients {
		c.catchUp(m.pageSize())
		c.behind = false
		c.check(c.v.point)
		m.checkReference(c)
	}
}

// checkReference compares a client's paths and contents with what the
// reference expects of its view.
func (m *model) checkReference(c *modelClient) {
	m.t.Helper()
	got := c.paths()
	var problems []string
	for p, n := range c.v.sp.nodes {
		if !c.v.shows(p) {
			continue
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(p, c.v.root), "/")
		e, ok := got[rel]
		switch {
		case !ok:
			problems = append(problems, "missing "+rel)
		case (e.Type == "folder") != n.dir:
			problems = append(problems, "other kind at "+rel)
		case !n.dir && *e.Size != int64(len(n.body)):
			problems = append(problems, "other size at "+rel)
		case !n.dir && e.Hash != nil && *e.Hash != HashText(sum(n.body)):
			problems = append(problems, "other content at "+rel)
		}
	}
	for rel := range got {
		p := joinRel(c.v.root, rel)
		if rel == "" {
			p = c.v.root
		}
		if _, ok := c.v.sp.nodes[p]; !ok {
			problems = append(problems, "extra "+rel)
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		m.t.Fatalf("seed %d: %s %s differs from the reference: %s", m.seed, c.u.Username, c.mount, strings.Join(problems, "; "))
	}
}

func sum(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

// op makes one random change and records it in the reference.
func (m *model) op(step int) {
	v := m.views[m.rng.IntN(len(m.views))]
	switch r := m.rng.IntN(100); {
	case r < 28:
		m.write(v)
	case r < 38:
		m.mkdir(v)
	case r < 52:
		m.moveWithin(v)
	case r < 58:
		m.moveAcross(v)
	case r < 63:
		m.copy(v)
	case r < 73:
		m.delete(v)
	case r < 79:
		m.restore(v)
	case r < 85:
		m.behindTheBack(v)
	case r < 89:
		m.hash()
	case r < 91:
		m.burst()
	case r < 92:
		m.moveSharedTop()
	case r < 94:
		m.w.restart()
		m.must(nil, "restart")
	case r < 96:
		m.must(m.w.feed.NewEpoch(m.w.ctx), "new epoch")
	default:
		m.dropMarkers()
	}
}

// must stops the run on an unexpected error; with SYNC_MODEL_TRACE=1 it
// also logs every step it is given, so a failing seed's replay shows what
// led to it.
func (m *model) must(err error, what string) {
	m.t.Helper()
	if err != nil {
		m.t.Fatalf("seed %d: %s: %v", m.seed, what, err)
	}
	if os.Getenv("SYNC_MODEL_TRACE") == "1" {
		m.t.Log(what)
	}
}

func (m *model) write(v *mview) {
	dir := m.pick(m.pathsIn(v, "dir"))
	p := joinRel(dir, m.pick(names))
	if n, ok := v.sp.nodes[p]; ok && n.dir {
		return
	}
	body := m.body()
	_, _, err := m.w.files.Write(m.w.ctx, v.u, v.userPath(p), strings.NewReader(body), int64(len(body)), files.WriteOptions{})
	m.must(err, v.u.Username+" write "+v.userPath(p))
	v.sp.nodes[p] = refNode{body: body}
}

func (m *model) mkdir(v *mview) {
	dir := m.pick(m.pathsIn(v, "dir"))
	p := joinRel(dir, m.pick(names))
	if _, ok := v.sp.nodes[p]; ok {
		return
	}
	_, err := m.w.files.Mkdir(m.w.ctx, v.u, v.userPath(p))
	m.must(err, v.u.Username+" mkdir "+v.userPath(p))
	v.sp.nodes[p] = refNode{dir: true}
}

// movable: entries of v that are not its top, nor the shared folder or a
// folder above it (which may only be renamed or moved inside ada's home:
// renamable).
func (m *model) movable(v *mview) []string {
	var out []string
	for _, p := range m.pathsIn(v, "") {
		if p != v.root && !m.holdsShare(v, p) {
			out = append(out, p)
		}
	}
	return out
}

// renamable: entries of v that are not its top.
func (m *model) renamable(v *mview) []string {
	var out []string
	for _, p := range m.pathsIn(v, "") {
		if p != v.root {
			out = append(out, p)
		}
	}
	return out
}

// holdsShare: p of v's space is the shared folder or a folder above it.
func (m *model) holdsShare(v *mview, p string) bool {
	return v.sp == m.home && within(m.sharedAt, p)
}

// followShare moves the share's place in the reference after src of
// ada's home moved to dst.
func (m *model) followShare(sp *space, src, dst string) {
	if sp == m.home && within(m.sharedAt, src) {
		m.sharedAt = dst + strings.TrimPrefix(m.sharedAt, src)
		m.shared.root = m.sharedAt
	}
}

// moveSharedTop renames the shared folder, or moves it into another of
// ada's folders, as its owner (R30: the recipients' devices must follow
// it without missing a change).
func (m *model) moveSharedTop() {
	var dirs []string
	for _, d := range m.pathsIn(m.views[0], "dir") {
		if !within(d, m.sharedAt) {
			dirs = append(dirs, d)
		}
	}
	dst := joinRel(m.pick(dirs), m.pick([]string{"Shared", "Shared 2"}))
	if _, ok := m.home.nodes[dst]; ok {
		return
	}
	_, _, err := m.w.files.Move(m.w.ctx, m.ada, "/"+m.sharedAt, "/"+dst, false, nil)
	m.must(err, "ada moves the shared folder /"+m.sharedAt+" /"+dst)
	moveRef(m.home, m.sharedAt, m.home, dst)
	m.followShare(m.home, m.sharedAt, dst)
}

func (m *model) moveWithin(v *mview) {
	from := m.renamable(v)
	if len(from) == 0 {
		return
	}
	src := m.pick(from)
	var dirs []string
	for _, d := range m.pathsIn(v, "dir") {
		if !within(d, src) {
			dirs = append(dirs, d)
		}
	}
	dst := joinRel(m.pick(dirs), m.pick(names))
	if _, ok := v.sp.nodes[dst]; ok {
		return
	}
	_, _, err := m.w.files.Move(m.w.ctx, v.u, v.userPath(src), v.userPath(dst), false, nil)
	m.must(err, v.u.Username+" move "+v.userPath(src)+" "+v.userPath(dst))
	moveRef(v.sp, src, v.sp, dst)
	m.followShare(v.sp, src, dst)
}

// moveAcross moves an entry to another of the person's views (another
// storage, or out of and into the share).
func (m *model) moveAcross(v *mview) {
	var others []*mview
	for _, o := range m.views {
		if o.u.ID == v.u.ID && o != v {
			others = append(others, o)
		}
	}
	from := m.movable(v)
	if len(from) == 0 || len(others) == 0 {
		return
	}
	o := others[m.rng.IntN(len(others))]
	src := m.pick(from)
	if o.sp == v.sp && within(o.root, src) {
		return // into itself
	}
	var dirs []string
	for _, d := range m.pathsIn(o, "dir") {
		if !(o.sp == v.sp && within(d, src)) {
			dirs = append(dirs, d)
		}
	}
	dst := joinRel(m.pick(dirs), m.pick(names))
	if _, ok := o.sp.nodes[dst]; ok {
		return
	}
	_, _, err := m.w.files.Move(m.w.ctx, v.u, v.userPath(src), o.userPath(dst), false, nil)
	m.must(err, v.u.Username+" move across "+v.userPath(src)+" "+o.userPath(dst))
	moveRef(v.sp, src, o.sp, dst)
}

func moveRef(from *space, src string, to *space, dst string) {
	moved := map[string]refNode{}
	for _, k := range subtree(from.nodes, src) {
		moved[dst+strings.TrimPrefix(k, src)] = from.nodes[k]
		delete(from.nodes, k)
	}
	for k, n := range moved {
		to.nodes[k] = n
	}
}

func (m *model) copy(v *mview) {
	from := m.movable(v)
	if len(from) == 0 {
		return
	}
	src := m.pick(from)
	var dirs []string
	for _, d := range m.pathsIn(v, "dir") {
		if !within(d, src) {
			dirs = append(dirs, d)
		}
	}
	dst := joinRel(m.pick(dirs), m.pick(names))
	if _, ok := v.sp.nodes[dst]; ok {
		return
	}
	_, _, err := m.w.files.Copy(m.w.ctx, v.u, v.userPath(src), v.userPath(dst), false, nil)
	m.must(err, v.u.Username+" copy "+v.userPath(src)+" "+v.userPath(dst))
	for _, k := range subtree(v.sp.nodes, src) {
		v.sp.nodes[dst+strings.TrimPrefix(k, src)] = v.sp.nodes[k]
	}
}

func (m *model) delete(v *mview) {
	from := m.movable(v)
	if len(from) == 0 {
		return
	}
	p := m.pick(from)
	m.must(m.w.files.Delete(m.w.ctx, v.u, v.userPath(p), nil), v.u.Username+" delete "+v.userPath(p))
	trashed := map[string]refNode{}
	for _, k := range subtree(v.sp.nodes, p) {
		trashed[strings.TrimPrefix(k, p)] = v.sp.nodes[k]
		delete(v.sp.nodes, k)
	}
	m.trash = append(m.trash, trashedRef{sp: v.sp, path: p, nodes: trashed})
}

// trashedRef is what the reference keeps of a trashed item, by path
// relative to the item ("" the item itself).
type trashedRef struct {
	sp    *space
	path  string
	nodes map[string]refNode
}

func (m *model) restore(v *mview) {
	items, err := m.w.files.Trash(m.w.ctx, v.u)
	m.must(err, "trash")
	if len(items) == 0 {
		return
	}
	it := items[m.rng.IntN(len(items))]
	// The reference's item: the k-th deleted from that place, as the
	// server's is the k-th (by id) of its items from there.
	k := 0
	for _, o := range items {
		if o.OriginalPath == it.OriginalPath && o.ID < it.ID {
			k++
		}
	}
	idx := -1
	for i := range m.trash {
		tr := m.trash[i]
		for _, o := range m.views {
			if o.u.ID == v.u.ID && o.sp == tr.sp && o.userPath(tr.path) == it.OriginalPath {
				if k == 0 && idx < 0 {
					idx = i
				}
				k--
				break
			}
		}
	}
	if idx < 0 {
		m.t.Fatalf("seed %d: the server's trash has %s, which the reference did not trash", m.seed, it.OriginalPath)
	}
	ref := m.trash[idx]
	// A file where a folder above it must be made: not restorable (the
	// server says so); left in the trash.
	for d := storage.Parent(ref.path); ; d = storage.Parent(d) {
		if n, ok := ref.sp.nodes[d]; ok && !n.dir {
			return
		}
		if d == "" {
			break
		}
	}
	n, err := m.w.files.RestoreTrash(m.w.ctx, v.u, it.ID)
	if errors.Is(err, files.ErrExists) {
		// Its place taken, and so the "(restored <minute>)" name beside it
		// (two restores of one name in one minute): left in the trash.
		return
	}
	m.must(err, v.u.Username+" restore "+it.OriginalPath)
	m.trash = append(m.trash[:idx], m.trash[idx+1:]...)
	back, ok := "", false
	for _, o := range m.views {
		if o.u.ID == v.u.ID && o.sp == ref.sp {
			if back, ok = o.storagePath(n.Path); ok {
				break
			}
		}
	}
	if !ok {
		m.t.Fatalf("seed %d: restored to %s, outside the person's views of its storage", m.seed, n.Path)
	}
	// Folders above it come back too, when they went meanwhile.
	for d := storage.Parent(back); ; d = storage.Parent(d) {
		if _, ok := ref.sp.nodes[d]; !ok {
			ref.sp.nodes[d] = refNode{dir: true}
		}
		if d == "" {
			break
		}
	}
	for rel, node := range ref.nodes {
		ref.sp.nodes[back+rel] = node
	}
}

// storagePath is where a path of the person's tree is in v's space; false
// when v does not show it.
func (v *mview) storagePath(userPath string) (string, bool) {
	rel := strings.TrimPrefix(userPath, "/")
	if v.point != "" {
		switch {
		case rel == v.point:
			rel = ""
		case strings.HasPrefix(rel, v.point+"/"):
			rel = strings.TrimPrefix(rel, v.point+"/")
		default:
			return "", false
		}
	}
	if rel == "" {
		return v.root, true
	}
	return joinRel(v.root, rel), true
}

// behindTheBack changes the disk directly, then the scanner runs.
func (m *model) behindTheBack(v *mview) {
	ctx := m.w.ctx
	if m.rng.IntN(2) == 0 {
		dir := m.pick(m.pathsIn(v, "dir"))
		p := joinRel(dir, m.pick(names))
		if n, ok := v.sp.nodes[p]; ok && n.dir {
			return
		}
		body := m.body() + " (on disk)"
		// A storage nobody wrote to has no folder on the disk yet.
		m.must(m.w.disk.MakeDir(ctx, storage.Parent(v.sp.disk+"/"+p)), "disk mkdir")
		_, err := m.w.disk.Write(ctx, v.sp.disk+"/"+p, strings.NewReader(body), int64(len(body)))
		m.must(err, "disk write "+v.sp.key+" "+p)
		v.sp.nodes[p] = refNode{body: body}
	} else {
		from := m.movable(v)
		if len(from) == 0 {
			return
		}
		p := m.pick(from)
		m.must(m.w.disk.Remove(ctx, v.sp.disk+"/"+p), "disk remove "+v.sp.key+" "+p)
		for _, k := range subtree(v.sp.nodes, p) {
			delete(v.sp.nodes, k)
		}
	}
	_, err := m.w.files.Scan(ctx, v.sp.key)
	m.must(err, "scan")
}

func (m *model) hash() {
	run, err := m.w.files.NewHasher(0, func() bool { return false }).Run(m.w.ctx, time.Minute)
	m.must(err, fmt.Sprintf("hashing: %d files", run.Files))
}

// burst runs four writers at once, each in a folder of its own of ada's
// home, and all of them on one file, while a client reads the feed.
func (m *model) burst() {
	v := m.views[0]
	var wg sync.WaitGroup
	var errs []error
	var errMu sync.Mutex
	fail := func(err error) {
		errMu.Lock()
		errs = append(errs, err)
		errMu.Unlock()
	}
	bodies := map[string]bool{}
	for g := 0; g < 4; g++ {
		dir := fmt.Sprintf("burst%d", g)
		m.mu.Lock()
		n, ok := v.sp.nodes[dir]
		_, there := v.sp.nodes[dir]
		m.mu.Unlock()
		if ok && !n.dir {
			continue
		}
		if !there {
			_, err := m.w.files.Mkdir(m.w.ctx, v.u, v.userPath(dir))
			m.must(err, v.u.Username+" mkdir "+dir)
			m.mu.Lock() // the writers started before this one use the reference
			v.sp.nodes[dir] = refNode{dir: true}
			m.mu.Unlock()
		}
		local := rand.New(rand.NewPCG(m.rng.Uint64(), uint64(g)))
		for i := 0; i < 6; i++ {
			bodies[fmt.Sprintf("hot from %d.%d", g, i)] = true
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 6; i++ {
				p := joinRel(dir, names[local.IntN(len(names))])
				body := fmt.Sprintf("burst %d %d", local.IntN(100), i)
				m.mu.Lock()
				n, ok := v.sp.nodes[p]
				m.mu.Unlock()
				if ok && n.dir {
					continue
				}
				if _, _, err := m.w.files.Write(m.w.ctx, v.u, v.userPath(p), strings.NewReader(body), int64(len(body)), files.WriteOptions{}); err != nil {
					fail(fmt.Errorf("write %s: %w", v.userPath(p), err))
					return
				}
				m.mu.Lock()
				v.sp.nodes[p] = refNode{body: body}
				m.mu.Unlock()
				hb := fmt.Sprintf("hot from %d.%d", g, i)
				if _, _, err := m.w.files.Write(m.w.ctx, v.u, "/hot.txt", strings.NewReader(hb), int64(len(hb)), files.WriteOptions{}); err != nil {
					fail(fmt.Errorf("write /hot.txt: %w", err))
					return
				}
			}
		}()
	}
	// A reader during the burst.
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	if len(m.clients) > 0 {
		c := m.clients[m.rng.IntN(len(m.clients))]
		for {
			select {
			case <-done:
			default:
				c.catchUp(3)
				continue
			}
			break
		}
	}
	<-done
	if len(errs) > 0 {
		m.t.Fatalf("seed %d: burst: %v", m.seed, errs[0])
	}
	// The hot file holds one of the contents written, whole.
	got := string(m.w.read(v.u, "/hot.txt"))
	if !bodies[got] {
		m.t.Fatalf("seed %d: the hot file holds %q, none of the contents written", m.seed, got)
	}
	v.sp.nodes["hot.txt"] = refNode{body: got}
}

// dropMarkers ages every marker past SYNC_GONE_DAYS and drops them:
// clients behind them list again ("expired, retention").
func (m *model) dropMarkers() {
	_, err := m.w.pool.Exec(m.w.ctx, "UPDATE fs_gone SET at = now() - interval '100 days'")
	m.must(err, "age markers")
	n, err := m.w.feed.Prune(m.w.ctx)
	m.must(err, fmt.Sprintf("prune: %d storages", n))
}
