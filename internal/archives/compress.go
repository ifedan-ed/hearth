package archives

import (
	"context"
	"errors"
	"io"
	"path"
	"sort"
	"strings"

	"hearth/internal/archive"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// Compressing: files and folders of one folder become "Name.zip" in that
// folder (numbered when the name is taken), streamed: each file is read
// as the person and written into the zip as it goes, and the zip is
// written to Files as one upload whose size is learnt at its end.

// CompressRequest is what to put in a zip and how.
type CompressRequest struct {
	Paths []string `json:"paths" minItems:"1" maxItems:"1000" doc:"Files and folders, all in one folder"`
	Name  string   `json:"name" maxLength:"255" doc:"The zip's name (.zip is added when missing)"`
	// Password encrypts every file with AES-256; sealed in the job, never
	// stored.
	Password string `json:"password,omitempty" maxLength:"1024" writeOnly:"true"`
	// Store: no compression (fastest; media and archives are stored
	// anyway).
	Store bool `json:"store,omitempty"`
}

// ErrNoName refuses a zip without a name.
var ErrNoName = fault.Invalid("archive_name", "Name the zip")

// zipName is the name asked for, with ".zip" at its end.
func zipName(n string) (string, error) {
	n = strings.TrimSpace(n)
	if n == "" || n == ".zip" {
		return "", ErrNoName
	}
	if !strings.HasSuffix(strings.ToLower(n), ".zip") {
		n += ".zip"
	}
	return n, nil
}

// Compress checks the items and the folder and queues the zip.
func (s *Service) Compress(ctx context.Context, u files.User, req CompressRequest) (ArchiveJob, error) {
	name, err := zipName(req.Name)
	if err != nil {
		return ArchiveJob{}, err
	}
	dir, nodes, err := s.sources(ctx, u, req.Paths)
	if err != nil {
		return ArchiveJob{}, err
	}
	if err := s.writableHere(ctx, u, dir); err != nil {
		return ArchiveJob{}, err
	}
	var total int64
	for _, n := range nodes {
		// A folder in a zip is read whole: the audit names it.
		s.opened(ctx, u.ID, n)
		total += n.Size
	}
	pw := req.Password
	req.Password, req.Name = "", name
	return s.queue(ctx, u, "compress", name, total, pw, func(p *payload) { p.Compress = &req })
}

// sources checks the items to compress (readable, one folder, none end
// to end) and answers their folder and them.
func (s *Service) sources(ctx context.Context, u files.User, paths []string) (string, []files.Node, error) {
	dir := path.Dir(paths[0])
	nodes := make([]files.Node, 0, len(paths))
	for _, p := range paths {
		if path.Dir(p) != dir {
			return "", nil, ErrMixedFolders
		}
		n, err := s.files.Stat(ctx, u, p)
		if err != nil {
			return "", nil, err
		}
		if !n.Perm.Has(files.PermRead) {
			return "", nil, files.ErrForbidden
		}
		if err := s.endToEnd(ctx, u, p); err != nil {
			return "", nil, err
		}
		nodes = append(nodes, n)
	}
	return dir, nodes, nil
}

// item is one file or folder going into the zip.
type item struct {
	path, rel string
	node      files.Node
}

// gather walks the items to compress, folders in name order, refusing an
// end-to-end folder met inside and more than limit items.
func (r *runner) gather(ctx context.Context, paths []string, limit int) ([]item, error) {
	var out []item
	var walk func(p, rel string, depth int) error
	walk = func(p, rel string, depth int) error {
		n, kids, err := r.s.files.List(ctx, r.u, p)
		if errors.Is(err, files.ErrNotDir) {
			n, err = r.s.files.Stat(ctx, r.u, p)
			if err != nil {
				return err
			}
			out = append(out, item{path: p, rel: rel, node: n})
			return nil
		}
		if err != nil {
			return err
		}
		if n.Crypt != nil && n.Crypt.Mode == files.CryptE2EE {
			return ErrEndToEnd
		}
		if depth > 64 {
			return archive.ErrDamaged // a loop of mounts, or a tree no zip should hold
		}
		out = append(out, item{path: p, rel: rel, node: n})
		sort.Slice(kids, func(i, j int) bool { return kids[i].Name < kids[j].Name })
		for _, k := range kids {
			if len(out) > limit {
				return archive.ErrTooMuch
			}
			if k.IsDir {
				if err := walk(path.Join(p, k.Name), rel+"/"+k.Name, depth+1); err != nil {
					return err
				}
				continue
			}
			out = append(out, item{path: path.Join(p, k.Name), rel: rel + "/" + k.Name, node: k})
		}
		return nil
	}
	for _, p := range paths {
		if err := walk(p, path.Base(p), 0); err != nil {
			return nil, err
		}
	}
	if len(out) > limit {
		return nil, archive.ErrTooMuch
	}
	return out, nil
}

// compress runs a compress: the zip streams into Files through a pipe.
func (r *runner) compress(ctx context.Context, req CompressRequest) (string, error) {
	s, u := r.s, r.u
	dir, _, err := s.sources(ctx, u, req.Paths)
	if err != nil {
		return "", err
	}
	if err := s.writableHere(ctx, u, dir); err != nil {
		return "", err
	}
	set, err := s.Settings(ctx)
	if err != nil {
		return "", err
	}
	items, err := r.gather(ctx, req.Paths, set.MaxFiles)
	if err != nil {
		return "", err
	}
	r.total = 0
	for _, it := range items {
		if !it.node.IsDir {
			r.total += it.node.Size
		}
	}
	free, err := r.free(ctx, dir)
	if err != nil {
		return "", err
	}
	name, err := s.files.FreeName(ctx, u, dir, req.Name)
	if err != nil {
		return "", err
	}
	dest := path.Join(dir, name)

	pr, pw := io.Pipe()
	wrote := make(chan error, 1)
	go func() {
		err := r.writeZip(ctx, &capped{w: pw, left: free}, items, archive.WriteOptions{Password: r.password, Store: req.Store})
		pw.CloseWithError(err)
		wrote <- err
	}()
	_, _, werr := s.files.Write(ctx, u, dest, pr, -1, files.WriteOptions{IfNoneMatch: "*"})
	pr.CloseWithError(errors.Join(werr, io.ErrClosedPipe)) // the writer stops if the upload did
	zerr := <-wrote
	switch {
	case zerr != nil && !errors.Is(zerr, io.ErrClosedPipe):
		return "", zerr // what went wrong making the zip (the quota, a file gone)
	case werr != nil:
		return "", werr
	}
	r.files = len(items)
	r.done = r.total
	r.progress(ctx, true)
	return dest, nil
}

// writeZip writes the items as a zip, reading each file as the person.
func (r *runner) writeZip(ctx context.Context, w io.Writer, items []item, opt archive.WriteOptions) error {
	zw := archive.NewWriter(w, opt)
	for i, it := range items {
		if it.node.IsDir {
			if err := zw.Dir(it.rel, it.node.MTime); err != nil {
				return err
			}
			continue
		}
		rc, _, err := r.s.files.Read(ctx, r.u, it.path, 0, -1)
		if err != nil {
			return err
		}
		_, err = zw.File(it.rel, it.node.MTime, counter{r: rc, run: r, ctx: ctx})
		rc.Close()
		if err != nil {
			return err
		}
		r.files = i + 1
	}
	return zw.Close()
}

// free is the room left in one's own files for a zip made in dir (-1:
// no limit there, or not one's own files, whose writes judge).
func (r *runner) free(ctx context.Context, dir string) (int64, error) {
	n, err := r.s.files.Stat(ctx, r.u, dir)
	if err != nil {
		return 0, err
	}
	if n.MountKind != "" {
		return -1, nil
	}
	q, err := r.s.files.QuotaOf(ctx, r.u)
	if err != nil || q.Limit < 0 {
		return -1, err
	}
	return max(q.Limit-q.Used, 0), nil
}

// capped stops a zip that outgrows the room left (left < 0: no limit),
// as it is written rather than once it is whole.
type capped struct {
	w    io.Writer
	left int64
}

func (c *capped) Write(p []byte) (int, error) {
	if c.left >= 0 {
		if int64(len(p)) > c.left {
			return 0, files.ErrQuota
		}
		c.left -= int64(len(p))
	}
	return c.w.Write(p)
}
