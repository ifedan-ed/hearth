package photos

import (
	"context"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/jobs"
	"hearth/internal/lookback"
)

// Root is a person's whole tree: the one source every library has, so
// Files' Timeline view works in any folder of their own files.
const Root = "/"

// PhotoFolder is a folder shown in a person's timeline.
type PhotoFolder struct {
	ID   int64  `json:"id"`
	Path string `json:"path"`
	// Kind: "photos" (the person's whole tree, always there) or "folder"
	// (a folder of another storage: a team folder, a share, an external
	// storage, added when its timeline was first opened).
	Kind string `json:"kind"`
	// State: "ok", or "missing" (the folder or the share is gone).
	State string `json:"state"`
	// Encrypted: the folder is encrypted at rest (its pictures' tiers are
	// sealed too; dates and names in the index are not).
	Encrypted bool       `json:"encrypted"`
	ScannedAt *time.Time `json:"scannedAt,omitempty"`
}

// Refusals.
var (
	ErrEndToEnd   = fault.Invalid("end_to_end", "End-to-end encrypted folders cannot be shown in Photos")
	ErrNested     = fault.Conflict("nested_source", "That folder is already shown, or holds one that is")
	ErrNotAFolder = fault.Invalid("not_folder", "Choose a folder")
)

// UsesPhotos reports whether Photos belongs in a person's app menu: they
// have opened it already, or they have a folder called Photos at the top
// of their own files (docs/photos.md 4.15, defined simply).
func (s *Service) UsesPhotos(ctx context.Context, userID int64) (bool, error) {
	return store.New(s.pool).UsesPhotos(ctx, store.UsesPhotosParams{UserID: userID, Home: "home:" + itoa(userID)})
}

// Open makes sure a person's library exists: the library row and the
// source of their whole tree, scanned the first time (and again after the
// migration that made the tree the source). Called on every timeline
// read; one query after the first time.
func (s *Service) Open(ctx context.Context, u files.User) error {
	err := s.open(ctx, u)
	if lookback.Refused(err) {
		return nil // a copy shows the library as it was, or none
	}
	return err
}

func (s *Service) open(ctx context.Context, u files.User) error {
	q := store.New(s.pool)
	if _, err := q.PhotoLibrary(ctx, u.ID); db.NotFound(err) {
		if _, err := q.EnsurePhotoLibrary(ctx, u.ID); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	srcs, err := q.PhotoSources(ctx, u.ID)
	if err != nil {
		return err
	}
	for _, src := range srcs {
		if src.Kind == "photos" {
			if src.ScannedAt == nil && s.firstScan(src.ID) {
				return s.queueScan(ctx, src.ID, u.ID, jobs.PriorityNormal)
			}
			return nil
		}
	}
	_, err = s.addSource(ctx, u, Root, "photos")
	return err
}

// firstScan says whether this process has not yet queued the first scan
// of a source (queuing again merges into the queued job, but costs a
// write on every read until the scan ends).
func (s *Service) firstScan(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scanQueued[id] {
		return false
	}
	if len(s.scanQueued) > 10000 {
		clear(s.scanQueued)
	}
	s.scanQueued[id] = true
	return true
}

// Sources lists a person's sources.
func (s *Service) Sources(ctx context.Context, u files.User) ([]PhotoFolder, error) {
	rows, err := store.New(s.pool).PhotoSources(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	out := make([]PhotoFolder, 0, len(rows))
	for _, r := range rows {
		src := PhotoFolder{ID: r.ID, Path: r.Path, Kind: r.Kind, State: r.State, ScannedAt: r.ScannedAt}
		if c, err := s.files.CryptOf(ctx, u, r.Path); err == nil && c != nil && c.Mode == "rest" {
			src.Encrypted = true
		}
		out = append(out, src)
	}
	return out, nil
}

// AddSource shows another folder of a person's tree in their timeline:
// read in place, nothing copied or moved.
func (s *Service) AddSource(ctx context.Context, u files.User, path string) (PhotoFolder, error) {
	if _, err := store.New(s.pool).EnsurePhotoLibrary(ctx, u.ID); err != nil {
		return PhotoFolder{}, err
	}
	r, err := s.addSource(ctx, u, path, "folder")
	if err != nil {
		return PhotoFolder{}, err
	}
	return PhotoFolder{ID: r.ID, Path: r.Path, Kind: r.Kind, State: r.State}, nil
}

func (s *Service) addSource(ctx context.Context, u files.User, path, kind string) (store.PhotoSource, error) {
	clean, err := files.CleanUserPath(path)
	if err != nil {
		return store.PhotoSource{}, err
	}
	n, err := s.files.Stat(ctx, u, clean)
	if err != nil {
		return store.PhotoSource{}, err
	}
	if !n.IsDir {
		return store.PhotoSource{}, ErrNotAFolder
	}
	key, inner, _, err := s.files.Where(ctx, u, clean)
	if err != nil {
		return store.PhotoSource{}, err
	}
	// The server cannot read end-to-end folders: never a source.
	if s.files.InEndToEnd(ctx, key, inner) {
		return store.PhotoSource{}, ErrEndToEnd
	}
	q := store.New(s.pool)
	existing, err := q.PhotoSources(ctx, u.ID)
	if err != nil {
		return store.PhotoSource{}, err
	}
	// One folder never shows twice: no source inside another of the same
	// storage (a photo would otherwise belong to two sources and leave with
	// either). A source inside the new one gives way to it; the new one
	// inside another is already shown.
	for _, e := range existing {
		if e.Path == clean || e.StorageKey != key {
			continue
		}
		switch {
		case innerWithin(inner, e.Root):
			return store.PhotoSource{}, ErrNested
		case innerWithin(e.Root, inner):
			if _, err := s.pool.Exec(ctx, "DELETE FROM photo_sources WHERE id = $1", e.ID); err != nil {
				return store.PhotoSource{}, err
			}
		}
	}
	r, err := q.AddPhotoSource(ctx, store.AddPhotoSourceParams{UserID: u.ID, Path: clean, Kind: kind, StorageKey: key, Root: inner})
	if err != nil {
		return store.PhotoSource{}, err
	}
	s.Forget(u.ID)
	return r, s.queueScan(ctx, r.ID, u.ID, jobs.PriorityNormal)
}

// innerWithin reports whether storage path a is b or inside it (""
// holds everything).
func innerWithin(a, b string) bool {
	return b == "" || a == b || strings.HasPrefix(a, b+"/")
}

// RemoveSource stops showing a folder (not the Photos folder). Its photos
// leave the timeline; the files are not touched.
func (s *Service) RemoveSource(ctx context.Context, u files.User, id int64) error {
	n, err := store.New(s.pool).DeletePhotoSource(ctx, store.DeletePhotoSourceParams{ID: id, UserID: u.ID})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	s.Forget(u.ID)
	s.publish(ctx, []int64{u.ID})
	return nil
}

// Rescan walks a source again (changes made outside Hearth).
func (s *Service) Rescan(ctx context.Context, u files.User, id int64) error {
	if _, err := store.New(s.pool).PhotoSource(ctx, store.PhotoSourceParams{ID: id, UserID: u.ID}); err != nil {
		if db.NotFound(err) {
			return ErrNotFound
		}
		return err
	}
	return s.queueScan(ctx, id, u.ID, jobs.PriorityNormal)
}

type scanJob struct {
	Source   int64 `json:"source"`
	User     int64 `json:"user"`
	Priority int   `json:"priority"`
}

func (s *Service) queueScan(ctx context.Context, source, user int64, priority int) error {
	_, err := s.jobs.EnqueueAt(ctx, kindScan, itoa(source), scanJob{Source: source, User: user, Priority: priority}, time.Now(), priority)
	return err
}

// validate checks a person's sources against their tree as it is now,
// as Files' mount table has it (a share taken away or moved, an external
// storage left out of the timeline): a source no area of their tree holds
// is marked missing (its photos leave the timeline at once); one that is
// held again is ok and scanned. It opens no storage, so it is cheap
// enough for every timeline read, and a storage that is down holds
// nothing up. It gives the sources the timeline shows.
func (s *Service) validate(ctx context.Context, u files.User) ([]int64, error) {
	areas, _, err := s.areasOf(ctx, u, Root)
	if err != nil {
		return nil, err
	}
	q := store.New(s.pool)
	rows, err := q.PhotoSources(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	var ok []int64
	for _, r := range rows {
		held := false
		for _, a := range areas {
			if a.key == r.StorageKey && innerWithin(r.Root, a.inner) {
				held = true
				break
			}
		}
		state := "missing"
		switch {
		case held && r.State == "offline":
			state = "offline"
		case held:
			state = "ok"
		}
		if state != r.State {
			err := q.SetPhotoSourcePlace(ctx, store.SetPhotoSourcePlaceParams{ID: r.ID, StorageKey: r.StorageKey, Root: r.Root, State: state})
			if lookback.Refused(err) {
				// A copy: the timeline is that night's, whatever is there now.
				if r.State != "missing" {
					ok = append(ok, r.ID)
				}
				continue
			}
			if err != nil {
				return nil, err
			}
			// What the timeline shows changed without any item changing:
			// its version moves, so no prepared spine stands.
			if _, err := s.pool.Exec(ctx, "UPDATE photo_libraries SET version = version + 1 WHERE user_id = $1", u.ID); err != nil {
				return nil, err
			}
			s.Forget(u.ID)
			if state == "ok" {
				_ = s.queueScan(ctx, r.ID, u.ID, jobs.PriorityNormal)
			}
		}
		if state != "missing" {
			ok = append(ok, r.ID)
		}
	}
	return ok, nil
}
