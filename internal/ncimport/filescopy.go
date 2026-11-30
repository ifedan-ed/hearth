package ncimport

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"

	"hearth/internal/files"
	"hearth/internal/importkit"
)

// Files: the folders named with --files, each to the same path in the
// Hearth account, with everything in them. Each file streams from
// Nextcloud into Hearth's store (never whole in memory; a large one in
// pieces, importkit's ranged reader), keeps its time, its star and its
// tags, and its earlier versions where Nextcloud's versions API gives
// them, oldest first, as Hearth versions with their dates. Every copy is checked: its
// size, the checksum Nextcloud keeps if any, and a hash of what Hearth
// stored against a hash of what was read. Empty folders come too.

// fileJob is one file to copy.
type fileJob struct {
	e   Entry
	rec *importkit.Record
	d   importkit.Decision
}

// filePlan is what the walk found to do.
type filePlan struct {
	dirs  []Entry // to make, parents first
	jobs  []fileJob
	bytes int64
}

// fileTag is what the ledger keeps of a source file: unchanged etag, size
// and time mean the same content, so it is not read again.
func fileTag(e Entry) string {
	return e.ETag + "|" + strconv.FormatInt(e.Size, 10) + "|" + strconv.FormatInt(e.MTime.Unix(), 10)
}

func (r *run) files(ctx context.Context) error {
	dk, k := r.rep.Kind("folders"), r.rep.Kind("files")
	defer dk.Done()
	defer k.Done()
	fr, u := r.src.Files(), r.acct.files()
	drecs, err := r.led.All(ctx, kindFolder)
	if err != nil {
		return err
	}
	recs, err := r.led.All(ctx, kindFile)
	if err != nil {
		return err
	}
	w := walker{r: r, fr: fr, u: u, drecs: drecs, recs: recs, dk: dk, k: k, seen: map[string]bool{}, parents: map[string]bool{}}
	for _, root := range r.opt.Files {
		if err := w.root(ctx, cleanPath(root)); err != nil {
			return err
		}
	}
	p := w.plan
	sort.SliceStable(p.dirs, func(i, j int) bool { return p.dirs[i].Path < p.dirs[j].Path })
	// A folder both above one root and itself walked is made once, with
	// what the source says of it (its star, its tags).
	dirs := p.dirs[:0]
	for _, d := range p.dirs {
		if n := len(dirs); n > 0 && dirs[n-1].Path == d.Path {
			if d.FileID != "" {
				dirs[n-1] = d
			}
			continue
		}
		dirs = append(dirs, d)
	}
	p.dirs = dirs
	sort.Slice(p.jobs, func(i, j int) bool { return p.jobs[i].e.Path < p.jobs[j].e.Path })
	need := p.bytes
	if r.opt.MaxBytes > 0 {
		need = min(need, r.opt.MaxBytes)
	}
	if err := importkit.RoomFor(ctx, r.d.Files, u, r.d.StorageDir, need); err != nil {
		if r.opt.DryRun {
			k.Fail(kindFile, "everything chosen", err)
			return nil
		}
		return err
	}
	if r.opt.DryRun {
		for range p.dirs {
			dk.Count(importkit.Create, 0)
		}
		for _, j := range p.jobs {
			k.Count(j.d.Action, j.e.Size)
		}
		return nil
	}
	for _, e := range p.dirs {
		if err := r.makeFolder(ctx, u, e); err != nil {
			dk.Fail(kindFolder, e.Path, err)
			continue
		}
		dk.Count(importkit.Create, 0)
	}
	r.copyAll(ctx, fr, u, p.jobs, k)
	return ctx.Err()
}

// walker lists the chosen folders on the source and decides each item.
type walker struct {
	r     *run
	fr    FileReader
	u     files.User
	drecs map[string]importkit.Record
	recs  map[string]importkit.Record
	dk, k *importkit.KindReport
	plan  filePlan
	// seen: roots given twice, or one inside another, are walked once.
	seen map[string]bool
	// parents: folders above a root that Hearth lacks, made once.
	parents map[string]bool
}

// root starts at one --files path: a folder, or a single file.
func (w *walker) root(ctx context.Context, p string) error {
	if w.seen[p] {
		return nil
	}
	w.seen[p] = true
	if p == "/" {
		// The account's root is always there and always copied into.
		return w.children(ctx, p, true)
	}
	// Read from its folder's listing, as everything else: Nextcloud
	// refuses to describe an end-to-end encrypted folder to anything but
	// its own clients, yet says in the listing that it is one.
	siblings, err := w.fr.List(ctx, path.Dir(p))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	var e Entry
	found := false
	for _, s := range siblings {
		if s.Path == p {
			e, found = s, true
		}
	}
	if !found {
		w.k.Fail(kindFile, p, errors.New("not in Nextcloud"))
		return nil
	}
	// Its parents must be in Hearth for it to land at the same path: they
	// are made like any folder (and skipped like any, if Hearth has a file
	// there).
	parentOK := true
	for _, parent := range parentsOf(p) {
		n, err := w.r.d.Files.Stat(ctx, w.u, parent)
		switch {
		case err == nil && !n.IsDir:
			w.dk.Skip(kindFolder, parent, importkit.ReasonExists)
			parentOK = false
		case err == nil:
		case isNotFound(err) && !w.parents[parent]:
			w.parents[parent] = true
			w.plan.dirs = append(w.plan.dirs, Entry{Path: parent, IsDir: true})
		case isNotFound(err):
		default:
			return err
		}
	}
	if !parentOK {
		return nil
	}
	n, err := w.r.d.Files.Stat(ctx, w.u, p)
	var here *files.Node
	if err == nil {
		here = &n
	} else if !isNotFound(err) {
		return err
	}
	return w.item(ctx, e, here)
}

// parentsOf lists p's folders from the top, without "/" and p itself.
func parentsOf(p string) []string {
	var out []string
	for d := path.Dir(p); d != "/" && d != "."; d = path.Dir(d) {
		out = append([]string{d}, out...)
	}
	return out
}

// item decides one entry, given what Hearth has at its path (nil: nothing).
func (w *walker) item(ctx context.Context, e Entry, here *files.Node) error {
	if e.Left != "" {
		kind, k := kindFile, w.k
		if e.IsDir {
			kind, k = kindFolder, w.dk
		}
		k.Skip(kind, e.Path, e.Left)
		return nil
	}
	if !e.IsDir {
		var rec *importkit.Record
		if x, ok := w.recs[e.Path]; ok {
			rec = &x
		}
		dest := importkit.Dest{Exists: here != nil}
		if here != nil {
			dest.Tag = here.ETag
			if here.IsDir {
				dest.Tag = "a folder"
			}
		}
		d := importkit.Decide(fileTag(e), rec, dest)
		switch d.Action {
		case importkit.Skip:
			w.k.Skip(kindFile, e.Path, d.Reason)
		case importkit.Unchanged:
			w.k.Count(importkit.Unchanged, 0)
		default:
			w.plan.jobs = append(w.plan.jobs, fileJob{e: e, rec: rec, d: d})
			w.plan.bytes += e.Size
		}
		return nil
	}
	var rec *importkit.Record
	if x, ok := w.drecs[e.Path]; ok {
		rec = &x
	}
	// A folder's etag changes with everything in it: one the importer
	// made counts as its own while it is there.
	dest := importkit.Dest{Exists: here != nil}
	if rec != nil {
		dest.Tag = rec.TargetTag
	}
	if here != nil && !here.IsDir {
		dest.Tag = "a file"
	}
	d := importkit.Decide("", rec, dest)
	switch d.Action {
	case importkit.Skip:
		w.dk.Skip(kindFolder, e.Path, d.Reason)
		return nil
	case importkit.Create:
		w.plan.dirs = append(w.plan.dirs, e)
	default:
		w.dk.Count(importkit.Unchanged, 0)
	}
	return w.children(ctx, e.Path, here != nil)
}

// children walks a folder's contents. inHearth says whether the folder
// is already in Hearth (a new one has nothing in it to compare with).
func (w *walker) children(ctx context.Context, dir string, inHearth bool) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	es, err := w.fr.List(ctx, dir)
	if err != nil {
		return fmt.Errorf("listing %s in Nextcloud: %w", dir, err)
	}
	have := map[string]files.Node{}
	if inHearth {
		_, kids, err := w.r.d.Files.List(ctx, w.u, dir)
		if err != nil {
			return err
		}
		for _, n := range kids {
			have[n.Name] = n
		}
	}
	for _, e := range es {
		if w.seen[e.Path] {
			continue
		}
		w.seen[e.Path] = true
		var here *files.Node
		if n, ok := have[path.Base(e.Path)]; ok {
			here = &n
		}
		if err := w.item(ctx, e, here); err != nil {
			return err
		}
	}
	return nil
}

// makeFolder makes one folder and records it.
func (r *run) makeFolder(ctx context.Context, u files.User, e Entry) error {
	if err := r.led.Put(ctx, kindFolder, importkit.Record{SourceID: e.Path, Target: e.Path}); err != nil {
		return err
	}
	if _, err := r.d.Files.Mkdir(ctx, u, e.Path); err != nil && !errors.Is(err, files.ErrExists) {
		return err
	}
	if err := r.marks(ctx, u, e); err != nil {
		return err
	}
	return r.led.Put(ctx, kindFolder, importkit.Record{SourceID: e.Path, Target: e.Path, TargetTag: "made"})
}

// marks gives a copy the source's star and tags (only ever adding).
func (r *run) marks(ctx context.Context, u files.User, e Entry) error {
	if e.Favorite {
		if _, err := r.d.Files.SetFavourite(ctx, u, e.Path, true); err != nil {
			return fmt.Errorf("starring: %w", err)
		}
	}
	for _, t := range e.Tags {
		if _, err := r.d.Files.SetTag(ctx, u, e.Path, t, true); err != nil {
			return fmt.Errorf("tag %q: %w", t, err)
		}
	}
	return nil
}

// copyAll copies the files, twice Parallel at a time: while some write
// into Hearth and check what they wrote, the others read from Nextcloud,
// which the client still never asks more than Parallel requests at once.
func (r *run) copyAll(ctx context.Context, fr FileReader, u files.User, jobs []fileJob, k *importkit.KindReport) {
	b := importkit.NewBudget(r.opt.MaxBytes)
	ch := make(chan fileJob)
	var wg sync.WaitGroup
	for range 2 * Parallel {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				r.copyOne(ctx, fr, u, j, b, k)
			}
		}()
	}
	for _, j := range jobs {
		if ctx.Err() != nil {
			break
		}
		if !b.Take(j.e.Size) {
			b.Leave(0, j.e.Size)
			continue
		}
		ch <- j
	}
	close(ch)
	wg.Wait()
	r.rep.LimitReached, r.rep.LeftFiles, r.rep.LeftBytes = b.Result()
}

// copyOne copies one file: its earlier versions first (a new copy only),
// then its content, then its star and tags; checked, then recorded.
func (r *run) copyOne(ctx context.Context, fr FileReader, u files.User, j fileJob, b *importkit.Budget, k *importkit.KindReport) {
	if ctx.Err() != nil {
		return
	}
	e := j.e
	var versions []Version
	if j.d.Action == importkit.Create && !j.d.Overwrite {
		vs, err := fr.Versions(ctx, e)
		if err != nil {
			k.Fail(kindFile, e.Path, fmt.Errorf("listing its versions: %w", err))
			return
		}
		versions = vs
	}
	var older int64
	for _, v := range versions {
		older += v.Size
	}
	if older > 0 && !b.More(older) {
		b.Leave(e.Size, e.Size+older)
		return
	}
	if err := r.led.Put(ctx, kindFile, importkit.Record{SourceID: e.Path, SourceTag: fileTag(e), Target: e.Path}); err != nil {
		k.Fail(kindFile, e.Path, err)
		return
	}
	n, written, err := r.writeFile(ctx, fr, u, j, versions)
	switch {
	case errors.Is(err, files.ErrPrecondition) && j.d.Action == importkit.Update:
		k.Skip(kindFile, e.Path, importkit.ReasonChangedHere)
		return
	case errors.Is(err, files.ErrPrecondition):
		k.Skip(kindFile, e.Path, importkit.ReasonExists)
		return
	case err != nil:
		k.Fail(kindFile, e.Path, err)
		return
	}
	if err := r.marks(ctx, u, e); err != nil {
		k.Fail(kindFile, e.Path, fmt.Errorf("copied, but %w", err))
		return
	}
	if err := r.led.Put(ctx, kindFile, importkit.Record{SourceID: e.Path, SourceTag: fileTag(e), Target: e.Path, TargetTag: n.ETag}); err != nil {
		k.Fail(kindFile, e.Path, err)
		return
	}
	k.Count(j.d.Action, written)
}

// writeFile writes the versions and the content and checks the result. It
// returns the stored file and the bytes written.
func (r *run) writeFile(ctx context.Context, fr FileReader, u files.User, j fileJob, versions []Version) (files.Node, int64, error) {
	e := j.e
	var written int64
	opt := files.WriteOptions{}
	switch {
	case j.d.Action == importkit.Update:
		opt.IfMatch = j.rec.TargetTag
	case !j.d.Overwrite:
		opt.IfNoneMatch = "*"
	}
	for _, v := range versions {
		rc, err := fr.OpenVersion(ctx, e, v)
		if err != nil {
			return files.Node{}, written, err
		}
		n, _, err := r.d.Files.Write(ctx, u, e.Path, rc, v.Size, files.WriteOptions{MTime: v.MTime, IfMatch: opt.IfMatch, IfNoneMatch: opt.IfNoneMatch})
		rc.Close()
		if err != nil {
			return files.Node{}, written, fmt.Errorf("version of %s: %w", v.MTime.Format("2006-01-02 15:04"), err)
		}
		written += v.Size
		// Each next content goes over this one, which becomes a version.
		opt = files.WriteOptions{IfMatch: n.ETag}
	}
	rc, err := fr.Open(ctx, e)
	if err != nil {
		return files.Node{}, written, err
	}
	sum := newSums(e.Checksums)
	opt.MTime = e.MTime
	n, _, err := r.d.Files.Write(ctx, u, e.Path, io.TeeReader(rc, sum), e.Size, opt)
	rc.Close()
	if err != nil {
		return files.Node{}, written, err
	}
	written += e.Size
	if err := r.verify(ctx, u, e, n, sum); err != nil {
		return files.Node{}, written, err
	}
	return n, written, nil
}

// verify checks a copy: its size, the checksums Nextcloud keeps, and the
// stored bytes read back against what was read from Nextcloud.
func (r *run) verify(ctx context.Context, u files.User, e Entry, n files.Node, sum *sums) error {
	if n.Size != e.Size {
		return fmt.Errorf("copied %d bytes of %d", n.Size, e.Size)
	}
	if err := sum.check(); err != nil {
		return err
	}
	rc, _, err := r.d.Files.Read(ctx, u, e.Path, 0, -1)
	if err != nil {
		return fmt.Errorf("reading the copy back: %w", err)
	}
	defer rc.Close()
	h := sha256.New()
	if _, err := io.Copy(h, rc); err != nil {
		return fmt.Errorf("reading the copy back: %w", err)
	}
	if hex.EncodeToString(h.Sum(nil)) != sum.read() {
		return errors.New("the stored copy differs from what was read")
	}
	return nil
}

// sums hashes a file as it streams past: SHA-256 always (to compare with
// the stored copy), and whatever checksums Nextcloud keeps for it.
type sums struct {
	own  hash.Hash
	want map[string]string // algorithm -> expected hex
	got  map[string]hash.Hash
}

func newSums(checksums []string) *sums {
	s := &sums{own: sha256.New(), want: map[string]string{}, got: map[string]hash.Hash{}}
	for _, c := range checksums {
		algo, val, ok := strings.Cut(c, ":")
		if !ok {
			continue
		}
		var h hash.Hash
		switch strings.ToUpper(algo) {
		case "SHA1":
			h = sha1.New()
		case "MD5":
			h = md5.New()
		case "SHA256":
			h = sha256.New()
		default:
			continue // ADLER32 and others: the SHA-256 check covers it
		}
		s.want[strings.ToUpper(algo)] = strings.ToLower(val)
		s.got[strings.ToUpper(algo)] = h
	}
	return s
}

func (s *sums) Write(p []byte) (int, error) {
	s.own.Write(p)
	for _, h := range s.got {
		h.Write(p)
	}
	return len(p), nil
}

func (s *sums) read() string { return hex.EncodeToString(s.own.Sum(nil)) }

func (s *sums) check() error {
	for algo, want := range s.want {
		if got := hex.EncodeToString(s.got[algo].Sum(nil)); got != want {
			return fmt.Errorf("%s checksum %s, Nextcloud has %s", algo, got, want)
		}
	}
	return nil
}
