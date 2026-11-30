package files

import (
	"context"
	"slices"

	"hearth/internal/db/store"
)

// Narrowing: telling other modules that people may see fewer files than
// before. Something that keeps a list of people per file (a file's Talk
// chat, internal/talk/fileaccess) must drop whoever can no longer read it,
// and Files is where every such change passes: a share taken back or
// changed, a share left, a team folder's access changed, a folder deleted
// or moved. Modules outside Files whose changes narrow access (teams,
// groups, accounts switched off) say so through Narrowed too, from
// internal/app.
//
// Listeners hear of it after the change is saved and must not fail it:
// they queue their work, and recheck what people see with SeesNow.

// Narrowing says where access may have shrunk. Several fields may be set;
// an empty Narrowing names nothing.
type Narrowing struct {
	// All: anything anywhere (an external storage's or a space's audience
	// changed).
	All bool `json:"all,omitempty"`
	// Users may see less than before (left a team or a group, switched
	// off, left a share).
	Users []int64 `json:"users,omitempty"`
	// Entries are files or folders whose audience may have shrunk, by id:
	// a share of them changed or went, they were deleted or moved.
	Entries []int64 `json:"entries,omitempty"`
	// Storage is a storage whose audience may have shrunk (a team
	// folder's access, "tf:3").
	Storage string `json:"storage,omitempty"`
}

// Empty says whether n names nothing.
func (n Narrowing) Empty() bool {
	return !n.All && len(n.Users) == 0 && len(n.Entries) == 0 && n.Storage == ""
}

// OnNarrowed adds a listener of narrowed access. Set at start-up, before
// serving.
func (s *Service) OnNarrowed(f func(context.Context, Narrowing)) {
	if len(s.narrowed) == 0 {
		s.AddWatcher(narrowWatcher{s})
	}
	s.narrowed = append(s.narrowed, f)
}

// Narrowed tells the listeners that access may have shrunk. Call it after
// the change is saved; it never fails the change.
func (s *Service) Narrowed(ctx context.Context, n Narrowing) {
	if n.Empty() {
		return
	}
	ctx = context.WithoutCancel(ctx)
	for _, f := range s.narrowed {
		f(ctx, n)
	}
}

// narrowWatcher turns deletes and moves into Narrowed: a deleted file or
// folder is in the trash (where nobody reads it) or gone, and a moved one
// may have left a shared folder.
type narrowWatcher struct{ s *Service }

func (w narrowWatcher) Changed(ctx context.Context, _ User, _, _, action string, e *store.FsEntry) {
	if e == nil || (action != "deleted" && action != "moved") {
		return
	}
	w.s.Narrowed(ctx, Narrowing{Entries: []int64{e.ID}})
}

// SeesNow says which of ids the person can see at this moment, from a
// mount table built now rather than the cached one (which may be seconds
// old on this process): for deciding that someone has lost access, where
// a stale "yes" would keep them in.
func (s *Service) SeesNow(ctx context.Context, u User, ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := store.New(s.pool).EntriesByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	ms, err := s.buildMounts(ctx, u, true)
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, e := range rows {
		if seenThrough(ms, e) != nil {
			out = append(out, e.ID)
		}
	}
	slices.Sort(out)
	return out, nil
}
