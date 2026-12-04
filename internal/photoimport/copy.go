package photoimport

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/importkit"
	"hearth/internal/photos/place"
)

// assets is the photos and videos: listed, planned, copied, their details
// kept; or, with nothing chosen, only counted.
func (r *run) assets(ctx context.Context) error {
	since, err := r.since(ctx)
	if err != nil {
		return err
	}
	started := time.Now()
	ls, err := r.src.List(ctx, since)
	if err != nil {
		return err
	}
	r.rep.Incremental = !since.IsZero()
	r.rep.Left = append(r.rep.Left, ls.Left...)
	r.rep.Counted, r.rep.Listed, r.rep.Notes = ls.Counted, ls.Listed, ls.Notes
	if r.opt.Nothing() {
		r.listing(ls)
		return r.listAlbums(ctx)
	}
	all, err := r.withPending(ctx, ls.Assets)
	if err != nil {
		return err
	}
	pk, vk := r.rep.Kind("photos"), r.rep.Kind("videos")
	defer pk.Done()
	defer vk.Done()
	kindOf := func(a Asset) *importkit.KindReport {
		if a.Video {
			return vk
		}
		return pk
	}
	us := units(all, files.TypeOf)
	if err := r.plan(ctx, us); err != nil {
		return err
	}
	var need int64
	for _, u := range us {
		need += u.bytes()
	}
	if r.opt.MaxBytes > 0 {
		need = min(need, r.opt.MaxBytes)
	}
	if err := importkit.RoomFor(ctx, r.d.Files, r.acct.files(), r.d.StorageDir, need); err != nil {
		if r.opt.DryRun {
			pk.Fail("photos", "everything chosen", err)
			return nil
		}
		return err
	}
	if r.opt.DryRun {
		for _, u := range us {
			for _, m := range u.members {
				r.count(kindOf(m.a), m, m.a.Size)
			}
		}
		return nil
	}
	r.copyUnits(ctx, us, kindOf)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := r.details(ctx, us); err != nil {
		return err
	}
	// The next run asks only for what changed since this one began, if
	// this one left nothing behind.
	if r.rep.Failures() == 0 && !r.rep.LimitReached {
		return r.led.Put(ctx, kindCursor, importkit.Record{SourceID: "assets", SourceTag: started.UTC().Format(time.RFC3339Nano),
			Target: "-", TargetTag: "done"})
	}
	return nil
}

// since is when the last complete run began, less the margin; zero when
// there was none (every asset is listed).
func (r *run) since(ctx context.Context) (time.Time, error) {
	cur, err := r.led.All(ctx, kindCursor)
	if err != nil {
		return time.Time{}, err
	}
	rec, ok := cur["assets"]
	if !ok {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, rec.SourceTag)
	if err != nil {
		return time.Time{}, nil
	}
	return t.Add(-Margin), nil
}

// withPending adds the assets an interrupted run began that an
// incremental listing does not hold (they did not change since), read
// again one by one; one the source no longer has is reported.
func (r *run) withPending(ctx context.Context, as []Asset) ([]Asset, error) {
	recs, err := r.led.All(ctx, kindAsset)
	if err != nil {
		return nil, err
	}
	listed := make(map[string]bool, len(as))
	for _, a := range as {
		listed[a.ID] = true
	}
	for id, rec := range recs {
		if !rec.Pending() || listed[id] {
			continue
		}
		a, found, err := r.src.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		if !found {
			r.rep.Left = append(r.rep.Left, importkit.Item{Kind: "asset", Name: id, Reason: "gone from the source before its copy was finished"})
			continue
		}
		as = append(as, a)
	}
	return as, nil
}

// count reports one member's outcome (or, in a dry run, what it would be).
func (r *run) count(k *importkit.KindReport, m *member, n int64) {
	switch m.step {
	case stepCreate:
		k.Count(importkit.Create, n)
	case stepUpdate:
		k.Count(importkit.Update, n)
	case stepUnchanged:
		k.Count(importkit.Unchanged, 0)
	case stepPresent:
		k.CountPresent(m.a.Size)
	case stepSkip:
		k.Skip(kindAsset, m.a.Name, m.reason)
	}
}

// copyUnits copies the units, Parallel at a time, in their order, the
// budget let through one unit at a time.
func (r *run) copyUnits(ctx context.Context, us []*unit, kindOf func(Asset) *importkit.KindReport) {
	b := importkit.NewBudget(r.opt.MaxBytes)
	c := &copier{r: r, dirs: map[string]bool{}}
	ch := make(chan *unit)
	var wg sync.WaitGroup
	for range Parallel {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for u := range ch {
				c.unit(ctx, u, kindOf)
			}
		}()
	}
	for _, u := range us {
		if ctx.Err() != nil {
			break
		}
		if n := u.bytes(); n > 0 && !b.Take(n) {
			b.Leave(0, n)
			for _, m := range u.members {
				if m.step == stepCreate || m.step == stepUpdate {
					m.step, m.reason = stepSkip, "left for the next run (--max-bytes)"
				}
			}
			continue
		}
		ch <- u
	}
	close(ch)
	wg.Wait()
	r.rep.LimitReached, r.rep.LeftFiles, r.rep.LeftBytes = b.Result()
}

// copier copies units; dirs are the month folders made so far.
type copier struct {
	r    *run
	mu   sync.Mutex
	dirs map[string]bool
}

// unit copies one unit's members in order (the still first).
func (c *copier) unit(ctx context.Context, u *unit, kindOf func(Asset) *importkit.KindReport) {
	var stillHash string
	for i, m := range u.members {
		if ctx.Err() != nil {
			return
		}
		k := kindOf(m.a)
		var err error
		switch m.step {
		case stepCreate:
			err = c.create(ctx, m, i > 0, stillHash, u)
		case stepUpdate:
			err = c.update(ctx, m)
		case stepPresent:
			err = c.r.led.Put(ctx, kindAsset, importkit.Record{SourceID: m.a.ID, SourceTag: sourceTag(m.a),
				Target: strconv.FormatInt(m.file, 10), TargetTag: m.etag})
		}
		if errors.Is(err, errChangedHere) {
			m.step, m.reason = stepSkip, importkit.ReasonChangedHere
			err = nil
		}
		if err != nil {
			k.Fail(kindAsset, m.a.Name, err)
			m.step, m.file = stepSkip, 0
			m.reason = "failed"
			continue
		}
		c.r.count(k, m, m.a.Size)
		if i == 0 && m.file != 0 {
			stillHash = c.r.contentHash(ctx, m.file)
		}
	}
}

// errChangedHere is an earlier copy changed in Hearth while this run
// planned to write over it.
var errChangedHere = errors.New("changed in Hearth")

// create writes a new copy (or finishes an unfinished one).
func (c *copier) create(ctx context.Context, m *member, partner bool, stillHash string, u *unit) error {
	r := c.r
	final := m.path
	if partner && stillHash != "" && u.members[0].clashed {
		// The still took a clash name: its partner takes the same.
		final, m.clash = place.Clash(m.path, stillHash), false
	}
	if err := c.folder(ctx, path.Dir(final)); err != nil {
		return err
	}
	// A taken place is first written beside it under a name of the
	// import's own, then renamed to the clash name its hash gives.
	write := final
	if m.clash {
		write = tempPath(final, m.a.ID)
	}
	if m.rec == nil || m.rec.Target != write {
		if err := r.led.Put(ctx, kindAsset, importkit.Record{SourceID: m.a.ID, SourceTag: sourceTag(m.a), Target: write}); err != nil {
			return err
		}
	}
	opt := files.WriteOptions{MTime: m.a.FileTime}
	if !m.overwrite {
		opt.IfNoneMatch = "*"
	}
	n, sum, err := c.write(ctx, m.a, write, opt)
	if errors.Is(err, files.ErrPrecondition) {
		return errors.New("a file appeared at its place meanwhile; run again")
	}
	if err != nil {
		return err
	}
	if m.clash {
		hash := sum
		if partner && stillHash != "" {
			hash = stillHash
		}
		final, m.clashed = place.Clash(final, hash), true
		moved, _, err := r.d.Files.Move(ctx, r.acct.files(), write, final, false, nil)
		if err != nil {
			return fmt.Errorf("naming it %s: %w", path.Base(final), err)
		}
		n = moved
	}
	m.file, m.etag, m.path = n.ID, n.ETag, final
	return r.led.Put(ctx, kindAsset, importkit.Record{SourceID: m.a.ID, SourceTag: sourceTag(m.a),
		Target: strconv.FormatInt(n.ID, 10), TargetTag: n.ETag})
}

// update writes the source's new content over the earlier copy, unless
// the person changed that copy meanwhile.
func (c *copier) update(ctx context.Context, m *member) error {
	r := c.r
	if err := r.led.Put(ctx, kindAsset, importkit.Record{SourceID: m.a.ID, SourceTag: m.rec.SourceTag,
		Target: m.rec.Target, TargetTag: m.rec.TargetTag}); err != nil {
		return err
	}
	n, _, err := c.write(ctx, m.a, m.path, files.WriteOptions{MTime: m.a.FileTime, IfMatch: m.etag})
	if errors.Is(err, files.ErrPrecondition) {
		return errChangedHere
	}
	if err != nil {
		return err
	}
	m.file, m.etag = n.ID, n.ETag
	return r.led.Put(ctx, kindAsset, importkit.Record{SourceID: m.a.ID, SourceTag: sourceTag(m.a),
		Target: strconv.FormatInt(n.ID, 10), TargetTag: n.ETag})
}

// write streams an original into Hearth at p and checks the copy: its
// size, the source's SHA-1 of the bytes read, and the SHA-256 Files
// stored against the SHA-256 of the bytes read. It returns the file and
// the SHA-256 (hex).
func (c *copier) write(ctx context.Context, a Asset, p string, opt files.WriteOptions) (files.Node, string, error) {
	r := c.r
	rc := r.src.Open(ctx, a)
	defer rc.Close()
	h1, h256 := sha1.New(), sha256.New()
	n, _, err := r.d.Files.Write(ctx, r.acct.files(), p, io.TeeReader(rc, io.MultiWriter(h1, h256)), a.Size, opt)
	if err != nil {
		return files.Node{}, "", err
	}
	sum := hex.EncodeToString(h256.Sum(nil))
	switch {
	case n.Size != a.Size:
		return files.Node{}, "", fmt.Errorf("copied %d bytes of %d", n.Size, a.Size)
	case len(a.SHA1) == 20 && !bytes.Equal(h1.Sum(nil), a.SHA1):
		return files.Node{}, "", fmt.Errorf("SHA-1 %x, the source has %x", h1.Sum(nil), a.SHA1)
	}
	if stored := r.contentHash(ctx, n.ID); stored != sum {
		return files.Node{}, "", fmt.Errorf("the stored copy's SHA-256 %q differs from what was read", stored)
	}
	return n, sum, nil
}

// contentHash is the SHA-256 Files keeps of a file's content (hex), or,
// where a write could not vouch for one, the stored bytes read back and
// hashed.
func (r *run) contentHash(ctx context.Context, id int64) string {
	rows, err := store.New(r.d.Pool).ImportEntries(ctx, store.ImportEntriesParams{StorageKey: r.acct.home(), Ids: []int64{id}})
	if err != nil || len(rows) != 1 {
		return ""
	}
	if len(rows[0].ContentHash) == 32 {
		return hex.EncodeToString(rows[0].ContentHash)
	}
	src, _, err := r.d.Files.OpenEntry(ctx, id)
	if err != nil {
		return ""
	}
	rc, err := src.Open(ctx)
	if err != nil {
		return ""
	}
	defer rc.Close()
	h := sha256.New()
	if _, err := io.Copy(h, rc); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// folder makes a month folder, and any folder above it that is missing,
// once per run.
func (c *copier) folder(ctx context.Context, dir string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dirs[dir] {
		return nil
	}
	// Every folder down from the top (/Photos itself may not exist yet:
	// nothing makes it but the import), each made once per run.
	var chain []string
	for d := dir; d != "/" && d != "." && !c.dirs[d]; d = path.Dir(d) {
		chain = append(chain, d)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		if _, err := c.r.d.Files.Mkdir(ctx, c.r.acct.files(), chain[i]); err != nil && !errors.Is(err, files.ErrExists) {
			return err
		}
		c.dirs[chain[i]] = true
	}
	return nil
}

// tempPath is where a copy whose place is taken is written first: beside
// its place, under a dot name of the import's own (not a picture to
// Photos), until its hash gives its clash name.
func tempPath(at, id string) string { return path.Join(path.Dir(at), "."+id+".hearth-import") }

// isTemp says whether an unfinished copy was being written to its
// temporary name.
func isTemp(p string) bool {
	return strings.HasPrefix(path.Base(p), ".") && strings.HasSuffix(p, ".hearth-import")
}
