package filesrc

import (
	"context"
	"strconv"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/index"
)

// A person's folders kept out of the index (Settings, Copilot): a place
// for what they do not want found by the search or read by the Copilot's
// search. Only folders of their own files: a team folder or someone
// else's share is not theirs to keep out for everyone, and keeping it
// out for one person would be a per-person rule the index does not hold.
// What is inside is forgotten at once and not indexed while the folder is
// listed; taking it off the list indexes it again.

// Excluded is one folder kept out.
type Excluded struct {
	ID   int64  `json:"id"`
	Path string `json:"path"`
}

// ErrNotOwnFolder: only folders of one's own files can be kept out.
var ErrNotOwnFolder = fault.New(400, "not_own_folder", "Only folders of your own files can be kept out of search")

// Excluded lists the person's folders kept out, by their paths now.
func (s *Source) Excluded(ctx context.Context, v index.Viewer) ([]Excluded, error) {
	ids, err := s.q.IndexExcludedOf(ctx, v.ID)
	if err != nil {
		return nil, err
	}
	nodes, err := s.files.ByIDs(ctx, v.Files, ids)
	if err != nil {
		return nil, err
	}
	out := make([]Excluded, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, Excluded{ID: n.ID, Path: n.Path})
	}
	return out, nil
}

// Exclude keeps one of the person's own folders out of the index.
func (s *Source) Exclude(ctx context.Context, v index.Viewer, folder string) (Excluded, error) {
	n, err := s.files.Stat(ctx, v.Files, folder)
	if err != nil {
		return Excluded{}, err
	}
	key, inner, _, err := s.files.Where(ctx, v.Files, folder)
	if err != nil {
		return Excluded{}, err
	}
	if !n.IsDir || inner == "" || key != "home:"+strconv.FormatInt(v.ID, 10) {
		return Excluded{}, ErrNotOwnFolder
	}
	if err := s.q.AddIndexExcluded(ctx, store.AddIndexExcludedParams{UserID: v.ID, EntryID: n.ID}); err != nil {
		return Excluded{}, err
	}
	return Excluded{ID: n.ID, Path: n.Path}, s.x.ForgetUnder(ctx, n.ID)
}

// Include takes a folder off the person's list and indexes it again.
func (s *Source) Include(ctx context.Context, v index.Viewer, id int64) error {
	if err := s.q.RemoveIndexExcluded(ctx, store.RemoveIndexExcludedParams{UserID: v.ID, EntryID: id}); err != nil {
		return err
	}
	return s.queueUnder(ctx, "home:"+strconv.FormatInt(v.ID, 10), id, index.Now)
}
