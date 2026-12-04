package photos

// What a folder's timeline covers (Maintainer, 2026-12-04: as Google Drive
// and iCloud do). A folder's timeline holds what one sees in the folder:
// its own files and every mount placed below it (a folder shared with
// the person, a space's library), with the permissions listing has, read
// from Files' mount table. External and network storage (mount kinds
// external and remote) can be slow and huge: they are left out until the
// person includes that mount (photo_mounts). Nothing here opens a
// storage, so a mount that is down or slow never holds a timeline up; a
// mount whose last read failed is shown with what was read before and
// marked Offline in the spine's Mounts, for a quiet note.

import (
	"context"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/jobs"
)

// area is a part of a timeline in one storage: the folder (or shared
// file) inner of storage key, which appears at point in the person's
// tree.
type area struct {
	key, inner string
	kind       string
	name       string
	point      string
}

// FarMount is an external or network mount in a folder (or below it),
// as the timeline's menu offers it: Shown once the person includes it,
// Offline when its storage did not answer the last read (what was read
// before still shows).
type FarMount struct {
	Point   string `json:"point"`
	Name    string `json:"name"`
	Shown   bool   `json:"shown"`
	Offline bool   `json:"offline,omitempty"`
}

// far says whether a mount kind is external or network storage.
func far(kind string) bool { return kind == files.MountExternal || kind == files.MountRemote }

// areasOf is what folder's timeline covers, and the external and network
// mounts in it (shown or not).
func (s *Service) areasOf(ctx context.Context, u files.User, folder string) ([]area, []FarMount, error) {
	ms, err := s.files.MountsAt(ctx, u, folder)
	if err != nil {
		return nil, nil, err
	}
	q := store.New(s.pool)
	inc, err := q.PhotoMountsIncluded(ctx, u.ID)
	if err != nil {
		return nil, nil, err
	}
	included := map[string]bool{}
	for _, k := range inc {
		included[k] = true
	}
	var keep []area
	var fars []FarMount
	for _, m := range ms {
		a := area{key: m.Key, inner: m.Root, kind: m.Kind, name: m.Name, point: m.Point}
		if far(m.Kind) {
			fars = append(fars, FarMount{Point: m.Point, Name: nameOf(a), Shown: included[m.Key]})
			if !included[m.Key] {
				continue
			}
		}
		keep = append(keep, a)
	}
	return keep, fars, nil
}

// nameOf is what a note calls an area: its mount's name, else the last
// part of where it is.
func nameOf(a area) string {
	if a.name != "" {
		return a.name
	}
	if i := lastSlash(a.point); i >= 0 && i+1 < len(a.point) {
		return a.point[i+1:]
	}
	return a.point
}

func lastSlash(p string) int {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return i
		}
	}
	return -1
}

// cover makes sure every area is indexed: a source whose storage folder
// holds it, else a new one (scanned: from Files' records, external
// storage walked). It opens no storage. It gives the points of the areas
// whose source is offline.
func (s *Service) cover(ctx context.Context, u files.User, areas []area) (map[string]bool, error) {
	q := store.New(s.pool)
	srcs, err := q.PhotoSources(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	offline := map[string]bool{}
	for _, a := range areas {
		var found *store.PhotoSource
		for i := range srcs {
			if srcs[i].State != "missing" && srcs[i].StorageKey == a.key && innerWithin(a.inner, srcs[i].Root) {
				found = &srcs[i]
				break
			}
		}
		if found == nil {
			r, err := s.addArea(ctx, u, a, srcs)
			if err != nil {
				return nil, err
			}
			srcs = append(srcs, r)
			continue
		}
		if found.State == "offline" {
			offline[a.point] = true
			// Asked again now and then, while someone looks.
			if s.retryDue(found.ID) {
				_ = s.queueScan(ctx, found.ID, u.ID, jobs.PriorityBulk)
			}
		}
	}
	return offline, nil
}

// addArea adds an area as a source, replacing sources of the same storage
// inside it (one photo never belongs to two sources of one person), and
// queues its first scan.
func (s *Service) addArea(ctx context.Context, u files.User, a area, existing []store.PhotoSource) (store.PhotoSource, error) {
	// The server cannot read end-to-end folders: never a source.
	if s.files.InEndToEnd(ctx, a.key, a.inner) {
		return store.PhotoSource{}, nil
	}
	for _, e := range existing {
		if e.StorageKey == a.key && e.Kind == "folder" && innerWithin(e.Root, a.inner) {
			if _, err := s.pool.Exec(ctx, "DELETE FROM photo_sources WHERE id = $1", e.ID); err != nil {
				return store.PhotoSource{}, err
			}
		}
	}
	r, err := store.New(s.pool).AddPhotoSource(ctx, store.AddPhotoSourceParams{UserID: u.ID, Path: a.point, Kind: "folder", StorageKey: a.key, Root: a.inner})
	if err != nil {
		return store.PhotoSource{}, err
	}
	s.Forget(u.ID)
	return r, s.queueScan(ctx, r.ID, u.ID, jobs.PriorityNormal)
}

// retryDue says whether an offline source may be asked again: at most
// every ten minutes per process.
func (s *Service) retryDue(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.retried[id]) < 10*time.Minute {
		return false
	}
	if len(s.retried) > 10000 {
		clear(s.retried)
	}
	s.retried[id] = time.Now()
	return true
}

// Include shows (or leaves out again) an external or network mount in
// the person's timelines. folder is where the mount appears.
func (s *Service) Include(ctx context.Context, u files.User, folder string, on bool) error {
	ms, err := s.files.MountsAt(ctx, u, folder)
	if err != nil {
		return err
	}
	m := ms[0]
	if !far(m.Kind) {
		return ErrNotFound
	}
	q := store.New(s.pool)
	if on {
		if err := q.IncludePhotoMount(ctx, store.IncludePhotoMountParams{UserID: u.ID, StorageKey: m.Key}); err != nil {
			return err
		}
	} else {
		if err := q.ExcludePhotoMount(ctx, store.ExcludePhotoMountParams{UserID: u.ID, StorageKey: m.Key}); err != nil {
			return err
		}
		if _, err := q.DeletePhotoSourcesIn(ctx, store.DeletePhotoSourcesInParams{UserID: u.ID, StorageKey: m.Key}); err != nil {
			return err
		}
	}
	s.Forget(u.ID)
	s.publish(ctx, []int64{u.ID})
	return nil
}
