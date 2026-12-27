package files

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"

	"hearth/internal/db/store"
)

// A space's library that is not in a person's Files (the library's Show in
// Files is off) is still theirs to open from the space, in the same
// viewers and editors as any file. Those work on a path or an id, so such
// a library is reached under a reserved place of its own, as shares not
// yet added are under PendingRoot: "/:spaces/lib-12/Plans/a.docx". It is
// asked for only by that path or by an entry's id, never listed: not in a
// folder, a search, Recent, WebDAV's top or the sync API. Whoever keeps
// the storage (internal/spaces) is asked each time what the person may do
// there, so a level taken away ends at once.

// SpaceRoot is the top of those places. Nobody can make a name ":spaces"
// (ValidName), so nothing of one's own is ever under it.
const SpaceRoot = ":spaces"

// SpacePoint is where a library's storage ("lib:12") is reached.
func SpacePoint(key string) string { return SpaceRoot + "/" + strings.Replace(key, ":", "-", 1) }

// SpacePlace takes a user path under SpaceRoot apart: the storage's key
// and the path inside it. ok is false for any other path.
func SpacePlace(userPath string) (key, inner string, ok bool) {
	rest, under := strings.CutPrefix(strings.Trim(userPath, "/"), SpaceRoot+"/")
	if !under {
		return "", "", false
	}
	seg, inner, _ := strings.Cut(rest, "/")
	kind, id, ok := strings.Cut(seg, "-")
	if !ok || kind == "" || id == "" {
		return "", "", false
	}
	return kind + ":" + id, inner, true
}

// underSpaceRoot says whether a path is in the reserved place at all.
func underSpaceRoot(rel string) bool {
	return rel == SpaceRoot || strings.HasPrefix(rel, SpaceRoot+"/")
}

// Reach answers what a person may do in a storage that is not among their
// mounts (ErrNotFound: nothing).
type Reach func(ctx context.Context, u User, key string) (LibraryMount, error)

// SetReach registers who answers for libraries outside a person's Files.
// Set once at start-up, with SetHooks.
func (s *Service) SetReach(fn Reach) { s.reach = fn }

// reached is the mount of a library outside u's Files, or ErrNotFound.
func (s *Service) reached(ctx context.Context, u User, key string) (*mount, error) {
	if s.reach == nil || u.scope != nil || !isLibraryKey(key) {
		return nil, ErrNotFound
	}
	x, err := s.reach(ctx, u, key)
	if err != nil {
		return nil, err
	}
	b, versioned, err := s.backendFor(ctx, key)
	if err != nil {
		return nil, err
	}
	return &mount{point: SpacePoint(key), key: key, backend: b, perm: x.Perm, kind: MountLibrary, versioned: versioned,
		quotaKey: key, limit: x.Limit, ownerKey: key, ownerName: x.Name, space: x.Space, spaceSlug: x.SpaceSlug}, nil
}

func isLibraryKey(key string) bool {
	return strings.HasPrefix(key, "lib:") || strings.HasPrefix(key, "tf:")
}

// reachedNodes are the entries of rows that u reaches only through
// reached; seen are the ids already found among their mounts.
func (s *Service) reachedNodes(ctx context.Context, u User, rows []store.FsEntry, seen []Node) ([]Node, error) {
	if s.reach == nil || u.scope != nil || len(rows) == len(seen) {
		return nil, nil
	}
	mounts := map[string]*mount{}
	var out []Node
	for _, e := range rows {
		if !isLibraryKey(e.StorageKey) || u.hides(e.StorageKey, e.Path) ||
			slices.ContainsFunc(seen, func(n Node) bool { return n.ID == e.ID }) {
			continue
		}
		m, asked := mounts[e.StorageKey]
		if !asked {
			var err error
			if m, err = s.reached(ctx, u, e.StorageKey); err != nil && !errors.Is(err, ErrNotFound) {
				return nil, err
			}
			mounts[e.StorageKey] = m
		}
		if m != nil {
			out = append(out, node(m, e))
		}
	}
	return out, s.markFindings(ctx, out)
}

// Changeable says whether u may change the content of file n now: the
// right to, and what the storage's guard says (a check-out held by
// someone else, a library that asks for one first). An editor asks before
// it opens, so nobody types into a file whose save would be refused; the
// write itself is still guarded.
func (s *Service) Changeable(ctx context.Context, u User, n Node) error {
	if !n.Perm.Has(PermUpdate) {
		return ErrForbidden
	}
	if n.IsDir || n.MountKind == "" {
		return nil
	}
	l, err := s.resolve(ctx, u, n.Path)
	if err != nil {
		return err
	}
	return s.guard(ctx, u, l, n.ID, OpWrite)
}

// CanAddBeside says whether u may make a new file in n's folder, as they
// see it: for one file shared with them that is their own folder it was
// placed in; a guest's, and that of a share not yet added to their files,
// takes none.
func (s *Service) CanAddBeside(ctx context.Context, u User, n Node) bool {
	return s.besideHas(ctx, u, n, PermCreate)
}

// CanWorkBeside: also change that file afterwards. A folder shared to add
// files to and not to change them takes it once and for all.
func (s *Service) CanWorkBeside(ctx context.Context, u User, n Node) bool {
	return s.besideHas(ctx, u, n, PermCreate|PermUpdate)
}

func (s *Service) besideHas(ctx context.Context, u User, n Node, p Perm) bool {
	dir, err := s.Stat(ctx, u, path.Dir(n.Path))
	return err == nil && dir.Perm.Has(p)
}

// shown is a place as the activity feed names it: a library outside one's
// Files by its space and name, never by its number.
func (l loc) shown() string {
	if _, _, ok := SpacePlace(l.user); !ok || l.m.space == "" {
		return l.user
	}
	return "/" + path.Join(l.m.space, l.m.ownerName, l.inner)
}

// ThroughShare says whether u acts through a public link or a share of
// one item, as its owner: what they change is not the owner's own work.
func (u User) ThroughShare() bool { return u.scope != nil && u.scope.kind == MountShare }

type authorsKey struct{}

// WithAuthors names everyone whose changes a write may carry, beside the
// person it is made as: a document edited by several people at once is
// saved by one of them. 0 is someone without an account. An Observer that
// decides by who changed a file (a library's content approval) reads them
// with Authors.
func WithAuthors(ctx context.Context, ids []int64) context.Context {
	return context.WithValue(ctx, authorsKey{}, ids)
}

// Authors are the people WithAuthors named (nil: only the writer).
func Authors(ctx context.Context) []int64 {
	ids, _ := ctx.Value(authorsKey{}).([]int64)
	return ids
}
