package photos

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/files"
)

// Visible is the one access rule of Photos: a person sees a photo only
// when it is in their timeline (one of their sources holds it) and Files
// still lets them see the file (a share taken away, a team left). It
// gives the file as Files names it for them. Every per-photo request
// passes through here (internal/httpapi's access middleware calls it), so
// no id reveals anything to someone else.
func (s *Service) Visible(ctx context.Context, u files.User, id int64) (files.Node, error) {
	var ok bool
	if err := s.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM photo_items WHERE user_id = $1 AND file_id = $2)", u.ID, id).Scan(&ok); err != nil {
		return files.Node{}, err
	}
	if !ok {
		return files.Node{}, ErrNotFound
	}
	nodes, err := s.files.ByIDs(ctx, u, []int64{id})
	if err != nil {
		return files.Node{}, err
	}
	if len(nodes) != 1 {
		return files.Node{}, ErrNotFound
	}
	return nodes[0], nil
}

// visibleMany keeps the ids a person may act on, with their nodes: in
// their timeline and visible in Files. The rest are left out silently
// (the answer says how many were done).
func (s *Service) visibleMany(ctx context.Context, u files.User, ids []int64) ([]files.Node, error) {
	if len(ids) > 5000 {
		ids = ids[:5000]
	}
	mine, err := store.New(s.pool).PhotoItemsOf(ctx, store.PhotoItemsOfParams{UserID: u.ID, Ids: ids})
	if err != nil {
		return nil, err
	}
	return s.files.ByIDs(ctx, u, mine)
}

// PhotoDetails is one photo as the viewer's details show it.
type PhotoDetails struct {
	ID          int64          `json:"id"`
	Path        string         `json:"path"`
	Name        string         `json:"name"`
	Size        int64          `json:"size"`
	Mime        string         `json:"mime"`
	Kind        string         `json:"kind"`
	Taken       time.Time      `json:"taken"`
	TakenLocal  string         `json:"takenLocal"` // "2024-06-01T18:30:12", the time where it was taken
	Offset      *int16         `json:"offset,omitempty"`
	DateSource  string         `json:"dateSource"`
	Width       int32          `json:"width"`
	Height      int32          `json:"height"`
	DurationMs  int32          `json:"durationMs"`
	CameraMake  string         `json:"cameraMake"`
	CameraModel string         `json:"cameraModel"`
	Lens        string         `json:"lens"`
	Exif        map[string]any `json:"exif"`
	Favourite   bool           `json:"favourite"`
	Archived    bool           `json:"archived"`
	Hidden      bool           `json:"hidden"`
	Key         string         `json:"key"`
	Thumbhash   string         `json:"thumbhash"`
	// Live is the paired video's file id (a Live Photo), 0 when none.
	Live int64 `json:"live"`
	// LivePath is that video's path, to play it.
	LivePath string `json:"livePath,omitempty"`
	// Raw is the RAW stacked under this picture, if any.
	Raw  int64  `json:"raw"`
	Hash string `json:"sha256"`
	// Editable: the person may change the file (delete it, write it).
	Editable bool `json:"editable"`
}

// AssetOf gives one photo's details to a person who may see it (the
// caller has checked Visible).
func (s *Service) AssetOf(ctx context.Context, u files.User, n files.Node) (PhotoDetails, error) {
	q := store.New(s.pool)
	a, err := q.PhotoAsset(ctx, n.ID)
	if err != nil {
		return PhotoDetails{}, ErrNotFound
	}
	it, err := q.PhotoItem(ctx, store.PhotoItemParams{UserID: u.ID, FileID: n.ID})
	if err != nil {
		return PhotoDetails{}, ErrNotFound
	}
	out := PhotoDetails{ID: n.ID, Path: n.Path, Name: n.Name, Size: n.Size, Mime: n.Mime, Kind: a.Kind, Taken: a.TakenAt,
		TakenLocal: a.TakenLocal.Format("2006-01-02T15:04:05"), Offset: a.TzOffset, DateSource: a.DateSource, Width: a.Width,
		Height: a.Height, DurationMs: a.DurationMs, CameraMake: a.CameraMake, CameraModel: a.CameraModel, Lens: a.Lens,
		Archived: it.Archived, Hidden: it.Hidden, Key: tierKey(n.ETag), Editable: n.Perm.Has(files.PermDelete)}
	_ = json.Unmarshal(a.Exif, &out.Exif)
	if a.Etag == n.ETag && len(a.Thumbhash) > 0 {
		out.Thumbhash = base64.StdEncoding.EncodeToString(a.Thumbhash)
	}
	if len(a.Sha256) > 0 {
		out.Hash = hex.EncodeToString(a.Sha256)
	}
	if ex, err := s.files.ExtrasOf(ctx, u, []int64{n.ID}); err == nil {
		out.Favourite = ex.Favourite[n.ID]
	}
	kids, err := s.pool.Query(ctx, "SELECT file_id, role FROM photo_assets WHERE parent_id = $1", n.ID)
	if err != nil {
		return PhotoDetails{}, err
	}
	for kids.Next() {
		var id int64
		var role string
		if kids.Scan(&id, &role) != nil {
			continue
		}
		switch role {
		case "live":
			out.Live = id
		case "raw":
			out.Raw = id
		}
	}
	kids.Close()
	if out.Live != 0 {
		if nodes, err := s.files.ByIDs(ctx, u, []int64{out.Live}); err == nil && len(nodes) == 1 {
			out.LivePath = nodes[0].Path
		} else {
			out.Live = 0
		}
	}
	return out, nil
}

// withFamily adds each photo's pair (a Live Photo's video, a stacked
// RAW): they are one photo to the person, so they are marked, deleted and
// restored together.
func (s *Service) withFamily(ctx context.Context, ids []int64) []int64 {
	kids, err := store.New(s.pool).PhotoChildren(ctx, ids)
	if err != nil {
		return ids
	}
	seen := map[int64]bool{}
	var out []int64
	for _, id := range append(ids, kids...) {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// Mark sets archived or hidden (nil leaves it) on photos, with their
// pairs. Returns how many were changed.
func (s *Service) Mark(ctx context.Context, u files.User, ids []int64, archived, hidden *bool) (int, error) {
	nodes, err := s.visibleMany(ctx, u, ids)
	if err != nil {
		return 0, err
	}
	sel := make([]int64, len(nodes))
	for i, n := range nodes {
		sel[i] = n.ID
	}
	p := store.MarkPhotoItemsParams{UserID: u.ID, Ids: s.withFamily(ctx, sel)}
	if archived != nil {
		p.SetArchived, p.Archived = true, *archived
	}
	if hidden != nil {
		p.SetHidden, p.Hidden = true, *hidden
	}
	n, err := store.New(s.pool).MarkPhotoItems(ctx, p)
	s.Forget(u.ID)
	return int(min(n, int64(len(sel)))), err
}

// Favourite sets Files' favourite (one value for both apps).
func (s *Service) Favourite(ctx context.Context, u files.User, ids []int64, on bool) (int, error) {
	nodes, err := s.visibleMany(ctx, u, ids)
	if err != nil {
		return 0, err
	}
	for _, n := range nodes {
		if _, err := s.files.SetFavourite(ctx, u, n.Path, on); err != nil {
			return 0, err
		}
	}
	s.Forget(u.ID)
	return len(nodes), nil
}

// Delete moves photos, with their pairs, to Files' trash. Files' own
// rules apply (permission to delete, locks).
func (s *Service) Delete(ctx context.Context, u files.User, ids []int64) (int, error) {
	nodes, err := s.visibleMany(ctx, u, ids)
	if err != nil {
		return 0, err
	}
	gone := map[int64]bool{}
	remove := func(n files.Node) error {
		if gone[n.ID] {
			return nil
		}
		err := s.files.Delete(ctx, u, n.Path, nil)
		// Not theirs to delete (a read-only share), locked, or gone
		// meanwhile: left, and not counted.
		if errors.Is(err, files.ErrNotFound) || errors.Is(err, files.ErrForbidden) || errors.Is(err, files.ErrLocked) {
			return nil
		}
		gone[n.ID] = err == nil
		return err
	}
	done := 0
	for _, n := range nodes {
		pair := s.withFamily(ctx, []int64{n.ID})[1:]
		if err := remove(n); err != nil {
			return done, err
		}
		if !gone[n.ID] {
			continue // its pair stays with it
		}
		done++
		if len(pair) == 0 {
			continue
		}
		kids, err := s.files.ByIDs(ctx, u, pair)
		if err != nil {
			return done, err
		}
		for _, k := range kids {
			if err := remove(k); err != nil {
				return done, err
			}
		}
	}
	// Out of every timeline now, not when the sync the change queued runs:
	// the person's own timeline is reloaded straight after this answer.
	// (A file in the trash is in nobody's source; the sync agrees.)
	if len(gone) > 0 {
		if err := store.New(s.pool).RemovePhotoItems(ctx, slices.Collect(maps.Keys(gone))); err != nil {
			return done, err
		}
	}
	return done, nil
}

// DeletedPhoto is a deleted photo, from Files' trash.
type DeletedPhoto struct {
	TrashID   int64     `json:"trashId"`
	FileID    int64     `json:"fileId"`
	Name      string    `json:"name"`
	DeletedAt time.Time `json:"deletedAt"`
	Kind      string    `json:"kind"`
	Thumbhash string    `json:"thumbhash"`
	Width     int32     `json:"width"`
	Height    int32     `json:"height"`
	Key       string    `json:"key"`
}

// Trash lists the person's deleted photos and videos (deleted files that
// were in Photos; a deleted folder stays in Files' trash as a folder).
func (s *Service) Trash(ctx context.Context, u files.User) ([]DeletedPhoto, error) {
	items, err := s.files.Trash(ctx, u)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(items))
	byID := map[int64]files.TrashItem{}
	for _, it := range items {
		if !it.IsDir && IsMedia(it.Mime) {
			ids = append(ids, it.ID)
			byID[it.ID] = it
		}
	}
	rows, err := store.New(s.pool).PhotoTrashAssets(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]DeletedPhoto, 0, len(rows))
	for _, r := range rows {
		it := byID[r.TrashID]
		t := DeletedPhoto{TrashID: r.TrashID, FileID: r.FileID, Name: it.Name, DeletedAt: it.DeletedAt, Kind: r.Kind, Width: r.Width,
			Height: r.Height, Key: tierKey(r.Etag)}
		if len(r.Thumbhash) > 0 {
			t.Thumbhash = base64.StdEncoding.EncodeToString(r.Thumbhash)
		}
		out = append(out, t)
	}
	return out, nil
}

// TrashTier is a deleted photo's picture, for someone whose trash holds
// it (Files' trash decides).
func (s *Service) TrashTier(ctx context.Context, u files.User, trashID int64, t Tier) (Picture, error) {
	items, err := s.Trash(ctx, u)
	if err != nil {
		return Picture{}, err
	}
	for _, it := range items {
		if it.TrashID == trashID {
			return s.TierOf(ctx, it.FileID, t)
		}
	}
	return Picture{}, ErrNotFound
}

// IndexProgress is how far the pipeline is for a person's library.
type IndexProgress struct {
	Total   int64 `json:"total"`
	Read    int64 `json:"read"`
	Thumbs  int64 `json:"thumbs"`
	Waiting int64 `json:"waiting"`
	Failed  int64 `json:"failed"`
}

// ProgressOf counts a person's assets by stage.
func (s *Service) ProgressOf(ctx context.Context, u files.User) (IndexProgress, error) {
	var p IndexProgress
	if err := s.pool.QueryRow(ctx, "SELECT count(*) FROM photo_items WHERE user_id = $1", u.ID).Scan(&p.Total); err != nil {
		return p, err
	}
	rows, err := store.New(s.pool).PhotoStageCounts(ctx, u.ID)
	if err != nil {
		return p, err
	}
	for _, r := range rows {
		switch {
		case r.Stage == "meta" && r.State != "waiting":
			p.Read += r.N
		case r.Stage == "thumb" && r.State != "waiting":
			p.Thumbs += r.N
		}
		if r.State == "waiting" && r.Stage != "preview" {
			p.Waiting += r.N
		}
		if r.State == "failed" {
			p.Failed += r.N
		}
	}
	return p, nil
}

// IsHidden reports whether a photo is hidden for a person (opening it
// then needs their password again).
func (s *Service) IsHidden(ctx context.Context, u files.User, id int64) (bool, error) {
	var hidden bool
	err := s.pool.QueryRow(ctx, "SELECT hidden FROM photo_items WHERE user_id = $1 AND file_id = $2", u.ID, id).Scan(&hidden)
	return hidden, err
}
