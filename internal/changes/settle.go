package changes

import (
	"context"
	"errors"
	"sort"
	"strconv"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// One answer, one instant (docs/sync-api.md 4, 6.3 and 6.9 F10; the
// ruling R30 of docs/sync.md 3.17).
//
// A person's mounts are built by internal/files from shares, libraries
// and mounted storage, which needs the files service (opening backends,
// adopting a root that has no row yet) and so cannot run inside the
// read-only snapshot a page is read in. Which entries a mount holds,
// though, must be decided in that snapshot: a share's root is the shared
// folder's path in its owner's storage, and a rename of that folder, or
// of one above it, moves every path below it in one transaction. A root
// path read before the snapshot would ask for entries under a path that
// is empty by then (a page without the share's changes, with a cursor
// past them), or under another folder that took the old name (a share
// showing what was never shared).
//
// So a view is built first (fresh, never from the files service's cached
// mount table) and then settled as the snapshot's first step: each
// mount's root is read again by its entry id, and its path, the nested
// mounts' paths and the storages' epochs are taken from that read; the
// shares and mounted storages the person has are read
// again too and must still include the ones the view was built from. A
// view the snapshot contradicts (a share withdrawn or now of another
// entry, a root gone or moved to another storage meanwhile) is built
// again; the reader never answers from it.
//
// Invariant: every decision of a page, a listing, a lookup, a wait's look
// or a mounts answer about which entries are a mount's is made on paths
// read in the same snapshot as the entries themselves. Within one
// snapshot paths agree with the parents' ids (a move changes both in one
// transaction), so membership by path there is membership by id.

// errViewChanged: the snapshot contradicts the view it was asked to
// settle; the caller builds the view again.
var errViewChanged = errors.New("changes: the mounts changed while being read")

// errViewUnsettled answers when the mounts kept changing under every try:
// the client asks again shortly (14.1, 503 `unavailable`).
var errViewUnsettled = fault.New(503, "unavailable", "Your folders are changing; try again shortly")

// viewTries bounds how often a view is built again because its snapshot
// contradicted it. Each try is a fresh build and a fresh snapshot: more
// than a few in a row means mounts change continuously.
const viewTries = 4

// settle checks v against the snapshot q and takes the roots' paths, the
// nested mounts and the epochs from it (see above). It changes v only
// when it returns nil.
func (f *Feed) settle(ctx context.Context, q *store.Queries, v *view) error {
	// The roots, by id.
	ids := make([]int64, 0, len(v.byID))
	for _, m := range v.byID {
		ids = append(ids, m.rootID)
	}
	rows, err := q.EntriesByIDs(ctx, ids)
	if err != nil {
		return err
	}
	root := make(map[int64]store.FsEntry, len(rows))
	for _, r := range rows {
		root[r.ID] = r
	}
	paths := make(map[*mountView]string, len(v.byID))
	for _, m := range v.byID {
		r, ok := root[m.rootID]
		if !ok || r.StorageKey != m.key || r.IsDir != m.rootDir {
			return errViewChanged
		}
		paths[m] = r.Path
	}

	// The shares and mounted storages the person has.
	if err := f.sameSources(ctx, q, v); err != nil {
		return err
	}

	// The epochs.
	keys := make([]string, 0, len(v.roots))
	for k := range v.roots {
		keys = append(keys, k)
	}
	heads, err := q.HeadsOf(ctx, keys)
	if err != nil {
		return err
	}
	epoch := make(map[string]string, len(heads))
	for _, h := range heads {
		epoch[h.StorageKey] = h.Epoch
	}

	// Agreed: the view takes the snapshot's paths and epochs.
	for m, p := range paths {
		m.rootPath = p
		m.api.Epoch = epoch[m.key]
		m.nested = nil
	}
	for _, a := range v.byID {
		for _, b := range v.byID {
			if a != b && a.key == b.key && b.rootPath != a.rootPath && within(b.rootPath, a.rootPath) {
				a.nested = append(a.nested, b.rootPath)
			}
		}
		sort.Strings(a.nested)
	}
	for i := range v.Mounts.Mounts {
		v.Mounts.Mounts[i].Epoch = v.byID[v.Mounts.Mounts[i].ID].api.Epoch
	}
	v.Tag = tagOf(v.Mounts.Mounts)
	return nil
}

// sameSources reports errViewChanged unless every share (with its shared
// entry) and mounted storage the view was built with is still
// the person's in the snapshot: an answer never shows a mount the snapshot
// no longer gives them, nor a share rooted at another entry. The other way
// is not required: a mount the snapshot has and the view lacks (one added
// a moment ago, or one whose storage could not be opened, which the view
// leaves out) changes nothing the answer shows; the next answer's tag
// tells the client. Spaces' libraries (team folders became libraries in
// sharing step S5) are whole storages whose roots were checked above.
func (f *Feed) sameSources(ctx context.Context, q *store.Queries, v *view) error {
	want := map[string]int64{} // mount id -> root entry id (0: not a share)
	for id, m := range v.byID {
		switch m.api.Kind {
		case files.MountShare, files.MountExternal:
			want[id] = 0
			if m.api.Kind == files.MountShare {
				want[id] = m.rootID
			}
		}
	}
	have := map[string]int64{}
	shares, err := f.d.Files.SharesFor(ctx, q, v.user.ID)
	if err != nil {
		return err
	}
	for _, s := range shares {
		if !s.Hidden {
			have["share:"+strconv.FormatInt(s.ID, 10)] = s.FileID
		}
	}
	exts, err := q.ExternalMountsOfUser(ctx, v.user.ID)
	if err != nil {
		return err
	}
	for _, e := range exts {
		have[files.MountExternal+":"+strconv.FormatInt(e.ID, 10)] = 0
	}
	for id, r := range want {
		if got, ok := have[id]; !ok || got != r {
			return errViewChanged
		}
	}
	return nil
}

// settled runs fn on a view of u's mounts settled in a snapshot, with that
// snapshot's queries: what every reader of the feed is built on. The view
// is built again (at most viewTries times) when the snapshot contradicts
// it. quota: the mounts' quotas are read too (the mounts answer).
func (f *Feed) settled(ctx context.Context, u files.User, quota bool, fn func(v *view, q *store.Queries) error) error {
	for try := 0; try < viewTries; try++ {
		v, err := f.view(ctx, u, quota)
		if err != nil {
			return err
		}
		err = f.snapshot(ctx, func(q *store.Queries) error {
			if err := f.settle(ctx, q, v); err != nil {
				return err
			}
			return fn(v, q)
		})
		if !errors.Is(err, errViewChanged) {
			return err
		}
	}
	return errViewUnsettled
}
