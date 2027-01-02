package archives

import (
	"context"
	"errors"
	"io"
	"path"
	"slices"
	"strings"

	"hearth/internal/archive"
	"hearth/internal/files"
)

// Extracting: "Extract here" puts the archive's top items beside it, each
// with a numbered name ("Report (2).pdf") where the name is taken; "Extract
// to" makes one folder named after the archive (numbered too) and puts
// everything in it. Entries is the items chosen, when only some are.

// ExtractRequest is what to extract and where.
type ExtractRequest struct {
	Path string `json:"path" maxLength:"4096" doc:"The archive"`
	// Into is "here" (beside the archive) or "folder" (a new folder named
	// after it).
	Into string `json:"into" enum:"here,folder"`
	// Entries, when given, are the items to extract (paths as Contents
	// lists them; a folder takes everything in it).
	Entries []string `json:"entries,omitempty" maxItems:"10000"`
	// Password, for an encrypted archive; sealed in the job, never stored.
	Password string `json:"password,omitempty" maxLength:"1024" writeOnly:"true"`
}

// Extract checks what can be checked at once and queues the extraction.
func (s *Service) Extract(ctx context.Context, u files.User, req ExtractRequest) (ArchiveJob, error) {
	o, err := s.open(ctx, u, req.Path)
	if err != nil {
		return ArchiveJob{}, err
	}
	defer o.src.Close()
	dir := path.Dir(req.Path)
	if err := s.writableHere(ctx, u, dir); err != nil {
		return ArchiveJob{}, err
	}
	set, err := s.Settings(ctx)
	if err != nil {
		return ArchiveJob{}, err
	}
	if err := s.checkPassword(ctx, o, req.Password, set.MaxFiles); err != nil {
		return ArchiveJob{}, err
	}
	s.opened(ctx, u.ID, o.node)
	pw := req.Password
	req.Password = ""
	return s.queue(ctx, u, "extract", o.node.Name, o.node.Size, pw, func(p *payload) { p.Extract = &req })
}

// skipped says whether an entry is left out of an extraction: a link, an
// unsafe name, or one that Files gives no file (".htaccess", a name too
// long).
func skipped(e archive.Entry) bool {
	return e.Skipped() || slices.ContainsFunc(strings.Split(e.Path, "/"), func(n string) bool { return !files.ValidName(n) })
}

// writableHere refuses a folder the person cannot add to, or an
// end-to-end one.
func (s *Service) writableHere(ctx context.Context, u files.User, dir string) error {
	n, err := s.files.Stat(ctx, u, dir)
	if err != nil {
		return err
	}
	if !n.IsDir {
		return files.ErrNotDir
	}
	if !n.Perm.Has(files.PermCreate) {
		return files.ErrForbidden
	}
	return s.endToEnd(ctx, u, dir)
}

// extract runs an extraction.
func (r *runner) extract(ctx context.Context, req ExtractRequest) (string, error) {
	s, u := r.s, r.u
	o, err := s.open(ctx, u, req.Path)
	if err != nil {
		return "", err
	}
	defer o.src.Close()
	dir := path.Dir(req.Path)
	if err := s.writableHere(ctx, u, dir); err != nil {
		return "", err
	}
	set, err := s.Settings(ctx)
	if err != nil {
		return "", err
	}
	// The quota, before: what the archive says it holds (a zip's or RAR's
	// sizes; a tar's are known only as it is read), against the room in
	// one's own files. Each file's write checks again as it lands.
	if err := r.room(ctx, o, set, dir); err != nil {
		return "", err
	}
	r.total = o.node.Size
	// Asked as the archive is read, so Cancel and the job's time end it
	// inside an entry too, one that is stepped over included.
	check := func() error {
		r.done = o.read.n
		r.progress(ctx, false)
		return ctx.Err()
	}
	ar, err := archive.Open(o.kind, o.src, archive.Options{Password: r.password, MaxEntries: set.MaxFiles, Check: check})
	if err != nil {
		return "", err
	}
	defer ar.Close()
	x := &extraction{r: r, dir: dir, tops: map[string]string{}, made: map[string]bool{}, chosen: req.Entries}
	if req.Into == "folder" {
		name, err := s.files.FreeName(ctx, u, dir, archive.Base(o.node.Name))
		if err != nil {
			return "", err
		}
		x.root = path.Join(dir, name)
		if err := x.mkdir(ctx, x.root); err != nil {
			return "", err
		}
	}
	guard := archive.NewGuard(set.limits(), o.node.Size)
	for {
		e, err := ar.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		if err := check(); err != nil {
			return "", err
		}
		if skipped(e) || !x.wanted(e.Path) {
			if o.kind != archive.KindZip && o.kind != archive.KindRar {
				// A tar has to be unpacked to be stepped over: under the
				// ratio too, or a bomb nobody chose holds the lane.
				body, err := ar.Open()
				if err == nil {
					_, err = io.Copy(io.Discard, guard.Dropped(body))
				}
				if err != nil {
					return "", err
				}
			}
			continue
		}
		if err := guard.Entry(); err != nil {
			return "", err
		}
		if err := x.entry(ctx, ar, e, guard); err != nil {
			return "", err
		}
		r.files++
	}
	r.done = o.node.Size
	r.progress(ctx, true)
	if x.root != "" {
		return x.root, nil
	}
	return dir, nil
}

// room refuses an extraction into one's own files that the archive says
// will not fit.
func (r *runner) room(ctx context.Context, o *opened, set ArchiveSettings, dir string) error {
	if o.kind != archive.KindZip && o.kind != archive.KindRar {
		return nil
	}
	n, err := r.s.files.Stat(ctx, r.u, dir)
	if err != nil || n.MountKind != "" {
		return err // a share, space or external storage: its own writes judge
	}
	q, err := r.s.files.QuotaOf(ctx, r.u)
	if err != nil || q.Limit < 0 {
		return err
	}
	ar, err := archive.Open(o.kind, o.src, archive.Options{Password: r.password, MaxEntries: set.MaxFiles})
	if err != nil {
		return err
	}
	defer ar.Close()
	var need int64
	for {
		e, err := ar.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if e.Size > 0 && !skipped(e) {
			need += e.Size
		}
		if o.kind == archive.KindRar {
			break // a stream: its sizes come only as it is read, so trust the writes
		}
	}
	if q.Used+need > q.Limit {
		return files.ErrQuota.With(files.QuotaShort{Needed: need, Free: max(q.Limit-q.Used, 0)})
	}
	return nil
}

// extraction is one run's places: where the top items went, which
// folders are made.
type extraction struct {
	r    *runner
	dir  string // the archive's folder
	root string // "Extract to": the new folder; "" for here
	// tops maps an archive's top name to the name it got here (here
	// only); made is every folder made or found.
	tops   map[string]string
	made   map[string]bool
	chosen []string
}

// wanted says whether an entry is among those chosen (all when none
// were): the entry itself, or inside a chosen folder.
func (x *extraction) wanted(p string) bool {
	if len(x.chosen) == 0 {
		return true
	}
	for _, c := range x.chosen {
		if p == c || strings.HasPrefix(p, c+"/") {
			return true
		}
	}
	return false
}

// place is where an entry's path lands: under the new folder, or here
// with its top name made free on first sight.
func (x *extraction) place(ctx context.Context, p string) (string, error) {
	if x.root != "" {
		return path.Join(x.root, p), nil
	}
	top, rest, _ := strings.Cut(p, "/")
	name, ok := x.tops[top]
	if !ok {
		var err error
		if name, err = x.r.s.files.FreeName(ctx, x.r.u, x.dir, top); err != nil {
			return "", err
		}
		x.tops[top] = name
	}
	return path.Join(x.dir, name, rest), nil
}

// mkdir makes a folder, and those above it up to the archive's folder,
// once each; one made beside the archive is a top item of the run.
func (x *extraction) mkdir(ctx context.Context, p string) error {
	if p == x.dir || x.made[p] {
		return nil
	}
	if err := x.mkdir(ctx, path.Dir(p)); err != nil {
		return err
	}
	_, err := x.r.s.files.MkdirPerson(ctx, x.r.u, p, false)
	switch {
	case errors.Is(err, files.ErrExists):
		err = nil // the same folder twice in an archive
	case err == nil && path.Dir(p) == x.dir:
		err = x.r.madeTop(ctx, p)
	}
	if err == nil {
		x.made[p] = true
	}
	return err
}

// entry extracts one entry through the guard: a folder made, a file
// written as an upload is (scanned, indexed, counted).
func (x *extraction) entry(ctx context.Context, ar archive.Reader, e archive.Entry, guard *archive.Guard) error {
	dest, err := x.place(ctx, e.Path)
	if err != nil {
		return err
	}
	if e.Dir {
		return x.mkdir(ctx, dest)
	}
	if err := x.mkdir(ctx, path.Dir(dest)); err != nil {
		return err
	}
	if err := guard.Room(e.Size); err != nil {
		return err
	}
	body, err := ar.Open()
	if err != nil {
		return err
	}
	in := &readBytes{r: guard.Reader(body, e)}
	for try := 0; ; try++ {
		_, _, err = x.r.s.files.Write(ctx, x.r.u, dest, in, e.Size, files.WriteOptions{IfNoneMatch: "*", MTime: e.MTime})
		// Two entries of one name in an archive: the second is numbered,
		// as long as nothing of its body was read (a write refuses a taken
		// name before it reads, but not one taken while it read).
		if !taken(err) || in.n > 0 || try == 2 {
			break
		}
		name, ferr := x.r.s.files.FreeName(ctx, x.r.u, path.Dir(dest), path.Base(dest))
		if ferr != nil {
			return ferr
		}
		dest = path.Join(path.Dir(dest), name)
	}
	if err != nil {
		return err
	}
	if path.Dir(dest) == x.dir {
		return x.r.madeTop(ctx, dest)
	}
	return nil
}

// taken says whether a write was refused because the name is in use.
func taken(err error) bool {
	if errors.Is(err, files.ErrIsDir) {
		return true
	}
	r, ok := files.RefusedOf(err)
	return ok && r.Failed == files.FailedIfNoneMatch
}

// readBytes counts what was read of an entry's body.
type readBytes struct {
	r io.Reader
	n int64
}

func (b *readBytes) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.n += int64(n)
	return n, err
}
