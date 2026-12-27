package files

import (
	"context"
	"errors"
	"io"
	"path"
	"strconv"
	"strings"

	"hearth/internal/db/store"
	"hearth/internal/storage"
)

// Stat describes one file or folder.
func (s *Service) Stat(ctx context.Context, u User, p string) (Node, error) {
	if dir, _, ok, err := s.pendingDir(ctx, u, p); ok {
		return dir, err
	}
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return Node{}, err
	}
	if l.unseen() {
		return Node{}, ErrForbidden
	}
	return s.statAt(ctx, l)
}

// statAt is Stat once the place is known and may be looked at.
func (s *Service) statAt(ctx context.Context, l loc) (Node, error) {
	e, err := s.ensure(ctx, l.m.key, l.m.backend, l.inner)
	if err != nil {
		return Node{}, err
	}
	return s.markFinding(ctx, node(l.m, e))
}

// List gives a folder and what is in it, including the shares, team
// folders and external storage that appear in it.
func (s *Service) List(ctx context.Context, u User, p string) (Node, []Node, error) {
	if dir, children, ok, err := s.pendingDir(ctx, u, p); ok {
		if err == nil {
			err = s.markFindings(ctx, children)
		}
		return dir, children, err
	}
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return Node{}, nil, err
	}
	if !l.m.perm.Has(PermRead) {
		// An upload-only folder (a drop link) cannot be looked into.
		return Node{}, nil, ErrForbidden
	}
	dir, err := s.ensure(ctx, l.m.key, l.m.backend, l.inner)
	if err != nil {
		return Node{}, nil, err
	}
	if !dir.IsDir {
		return Node{}, nil, ErrNotDir
	}
	infos, err := l.m.backend.List(ctx, l.inner)
	if err != nil {
		return Node{}, nil, mapStorageErr(err)
	}
	children, err := s.reconcile(ctx, l.m.key, l.m.backend, dir, infos, true)
	if err != nil {
		return Node{}, nil, err
	}
	// The folder's own entry may have changed in reconcile.
	if e, err := s.entry(ctx, l.m.key, l.inner); err == nil && e != nil {
		dir = *e
	}
	out := make([]Node, 0, len(children))
	seen := map[string]bool{}
	for _, c := range children {
		if u.hides(c.StorageKey, c.Path) {
			continue // kept from this user (Hiding): the folder is listed without it
		}
		n := node(l.m, c)
		out = append(out, n)
		seen[strings.ToLower(n.Name)] = true
	}
	ms, err := s.mountsOf(ctx, u)
	if err != nil {
		return Node{}, nil, err
	}
	ms = s.childMounts(ms, l.user)
	known, unknown, err := s.firstLooks(ctx, u, ms)
	if err != nil {
		return Node{}, nil, err
	}
	for _, m := range ms {
		if unknown[m.key] || u.hides(m.key, m.root) {
			continue
		}
		var mn Node
		if e, ok := known[m.key]; ok && m.perm.Has(PermRead) {
			mn = node(m, e)
		} else if mn, err = s.Stat(ctx, u, "/"+m.point); err != nil {
			// One broken external storage must not break the folder.
			s.log.WarnContext(ctx, "mount unavailable", "mount", m.key, "err", err)
			continue
		}
		if seen[strings.ToLower(mn.Name)] {
			continue
		}
		out = append(out, mn)
	}
	dn := node(l.m, dir)
	if err := s.annotate(ctx, l, &dn, out); err != nil {
		return Node{}, nil, err
	}
	if err := s.markFindings(ctx, out); err != nil {
		return Node{}, nil, err
	}
	return dn, out, nil
}

// ReadSelected opens a library entry only if it still matches the
// representation checked by Spaces. Open under the path hold: a replacement
// publishes its bytes before committing its entry, so comparing two
// unlocked stats alone is insufficient. Release before streaming.
func (s *Service) ReadSelected(ctx context.Context, u User, n Node) (io.ReadCloser, error) {
	l, err := s.resolve(ctx, u, n.Path)
	if err != nil {
		return nil, err
	}
	return s.openSelection(ctx, l, n, 0)
}

// openSelection uses the same path hold and first-byte check as a sync
// read. A changed selection never reports the replacement's metadata.
func (s *Service) openSelection(ctx context.Context, l loc, n Node, offset int64) (io.ReadCloser, error) {
	if n.ID == 0 || n.ETag == "" || n.IsDir {
		return nil, ErrNotFound
	}
	r, _, err := s.openHeld(ctx, l, n.ID, n.ETag, offset, -1)
	if err != nil {
		if r != nil {
			r.Close()
		}
		if errors.Is(err, errElsewhere) || errors.Is(err, ErrPrecondition) || errors.Is(err, ErrIsDir) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return r, nil
}

// Read opens a file from offset (length -1: to the end).
func (s *Service) Read(ctx context.Context, u User, p string, offset, length int64) (io.ReadCloser, Node, error) {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return nil, Node{}, err
	}
	if !l.m.perm.Has(PermRead) {
		return nil, Node{}, ErrForbidden
	}
	e, err := s.ensure(ctx, l.m.key, l.m.backend, l.inner)
	if err != nil {
		return nil, Node{}, err
	}
	if e.IsDir {
		return nil, Node{}, ErrIsDir
	}
	r, err := l.m.backend.Read(ctx, l.inner, offset, length)
	if err != nil {
		return nil, Node{}, mapStorageErr(err)
	}
	return r, node(l.m, e), nil
}

// recount walks a folder that arrived whole (a copy, a restore) so its
// entries and sizes are known.
func (s *Service) recount(ctx context.Context, key string, b storage.Backend, inner string) error {
	_, err := s.scanTree(ctx, key, b, inner, 0)
	return err
}

// scanTree reconciles a folder and everything below it with the backend,
// returning its size. depth bounds recursion against loops in odd mounts.
func (s *Service) scanTree(ctx context.Context, key string, b storage.Backend, inner string, depth int) (int64, error) {
	if depth > 64 {
		return 0, nil
	}
	dir, err := s.ensure(ctx, key, b, inner)
	if err != nil {
		return 0, err
	}
	if !dir.IsDir {
		return dir.Size, nil
	}
	infos, err := b.List(ctx, inner)
	if err != nil {
		return 0, mapStorageErr(err)
	}
	children, err := s.reconcile(ctx, key, b, dir, infos, false)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, c := range children {
		if c.IsDir {
			n, err := s.scanTree(ctx, key, b, c.Path, depth+1)
			if err != nil {
				return 0, err
			}
			total += n
		} else {
			total += c.Size
		}
	}
	if total != dir.Size {
		if err := store.New(s.pool).SetDirSize(ctx, store.SetDirSizeParams{ID: dir.ID, Size: total}); err != nil {
			return 0, err
		}
	}
	return total, nil
}

// Scan reconciles a person's own files (or all of a storage) with what is
// on disk: changes made outside Hearth, picked up (hearth files scan, and
// periodically).
func (s *Service) Scan(ctx context.Context, key string) (int64, error) {
	b, _, err := s.backendFor(ctx, key)
	if err != nil {
		return 0, err
	}
	return s.scanTree(ctx, key, b, "", 0)
}

// ScanAll reconciles every person's files and every library kept on a
// team folder's storage ("tf:") with the primary store.
func (s *Service) ScanAll(ctx context.Context) error {
	for _, top := range []struct{ dir, kind string }{{"users", "home"}, {"teamfolders", "tf"}} {
		list, err := s.primary.List(ctx, top.dir)
		if err != nil {
			if mapStorageErr(err) == ErrNotFound {
				continue
			}
			return err
		}
		for _, d := range list {
			if !d.IsDir {
				continue
			}
			if _, err := s.Scan(ctx, top.kind+":"+d.Name); err != nil && ctx.Err() == nil {
				s.log.WarnContext(ctx, "scan of one storage failed", "storage", top.kind+":"+d.Name, "err", err)
			}
		}
	}
	return ctx.Err()
}

// FreeName is name, or name with " (2)", " (3)"... before its extension,
// whichever is free in dir: what a new file made next to others is called
// (Office's new documents, the PDF tools' results).
func (s *Service) FreeName(ctx context.Context, u User, dir, name string) (string, error) {
	ext := path.Ext(name)
	base := strings.TrimSuffix(name, ext)
	cand := name
	for i := 2; i < 1000; i++ {
		// Asked of the place itself, not through Stat: an upload-only
		// link's visitor may not look, yet their upload must not take a
		// name that is in use (the name chosen is not told to them).
		l, err := s.resolve(ctx, u, path.Join(dir, cand))
		if err == nil {
			_, err = s.statAt(ctx, l)
		}
		if errors.Is(err, ErrNotFound) {
			return cand, nil
		}
		if err != nil {
			return "", err
		}
		cand = base + " (" + strconv.Itoa(i) + ")" + ext
	}
	return "", ErrExists
}
