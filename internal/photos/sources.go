package photos

import (
	"context"
	"errors"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/jobs"
)

// PhotosFolder is where a person's own photos live (docs/photos.md 2.1).
const PhotosFolder = "/Photos"

// PhotoFolder is a folder shown in a person's timeline.
type PhotoFolder struct {
	ID   int64  `json:"id"`
	Path string `json:"path"`
	// Kind: "photos" (the Photos folder, always there) or "folder".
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

// Open makes sure a person's library exists: the library row, the Photos
// folder (made if it is not there) and its source, scanned the first
// time. Called when Photos is opened; cheap after the first time.
func (s *Service) Open(ctx context.Context, u files.User) error {
	q := store.New(s.pool)
	// A read first: this runs on every timeline request, and the row
	// exists after the first.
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
			return nil
		}
	}
	if _, err := s.files.Stat(ctx, u, PhotosFolder); errors.Is(err, files.ErrNotFound) {
		if _, err := s.files.Mkdir(ctx, u, PhotosFolder); err != nil && !errors.Is(err, files.ErrExists) {
			return err
		}
	} else if err != nil {
		return err
	}
	_, err = s.addSource(ctx, u, PhotosFolder, "photos")
	return err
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
	// One folder never shows twice: no source inside another (a photo
	// would otherwise belong to two sources and leave with either).
	for _, e := range existing {
		if e.Path == clean {
			continue
		}
		if within(clean, e.Path) || within(e.Path, clean) {
			return store.PhotoSource{}, ErrNested
		}
	}
	r, err := q.AddPhotoSource(ctx, store.AddPhotoSourceParams{UserID: u.ID, Path: clean, Kind: kind, StorageKey: key, Root: inner})
	if err != nil {
		return store.PhotoSource{}, err
	}
	s.Forget(u.ID)
	return r, s.queueScan(ctx, r.ID, u.ID, jobs.PriorityNormal)
}

// within reports whether path a is b or inside it ("/" holds everything).
func within(a, b string) bool {
	return a == b || b == "/" || strings.HasPrefix(a, strings.TrimSuffix(b, "/")+"/")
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

// validate checks a person's sources against their tree as it is now: a
// share taken away, a folder moved or deleted. A source that no longer
// resolves to the same place is marked missing (its photos leave the
// timeline at once) or moved to where it now is, and scanned. At most
// every half minute per person: the timeline calls it.
func (s *Service) validate(ctx context.Context, u files.User) ([]int64, error) {
	q := store.New(s.pool)
	rows, err := q.PhotoSources(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	recent := time.Since(s.checked[u.ID]) < 30*time.Second
	if !recent {
		s.checked[u.ID] = time.Now()
	}
	s.mu.Unlock()
	var ok []int64
	for _, r := range rows {
		state, key, inner := r.State, r.StorageKey, r.Root
		if !recent {
			k, in, _, err := s.files.Where(ctx, u, r.Path)
			n, serr := s.files.Stat(ctx, u, r.Path)
			switch {
			case err != nil || serr != nil || !n.IsDir:
				state = "missing"
			default:
				state, key, inner = "ok", k, in
			}
			if state != r.State || key != r.StorageKey || inner != r.Root {
				if err := q.SetPhotoSourcePlace(ctx, store.SetPhotoSourcePlaceParams{ID: r.ID, StorageKey: key, Root: inner, State: state}); err != nil {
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
		}
		if state == "ok" {
			ok = append(ok, r.ID)
		}
	}
	return ok, nil
}

// SetSwitches stores a person's face recognition and places switches
// (nil: the instance's default).
func (s *Service) SetSwitches(ctx context.Context, u files.User, faces, places *bool) error {
	if _, err := store.New(s.pool).EnsurePhotoLibrary(ctx, u.ID); err != nil {
		return err
	}
	return store.New(s.pool).SetPhotoSwitches(ctx, store.SetPhotoSwitchesParams{UserID: u.ID, Faces: faces, Places: places})
}

// PhotoSwitches are a person's two switches as they apply, and whether the
// instance offers each.
type PhotoSwitches struct {
	Faces         bool `json:"faces"`
	Places        bool `json:"places"`
	FacesOffered  bool `json:"facesOffered"`
	PlacesOffered bool `json:"placesOffered"`
}

// SwitchesOf reads them.
func (s *Service) SwitchesOf(ctx context.Context, u files.User) (PhotoSwitches, error) {
	var faces, places *bool
	lib, err := store.New(s.pool).PhotoLibrary(ctx, u.ID)
	if err == nil {
		faces, places = lib.Faces, lib.Places
	} else if !db.NotFound(err) {
		return PhotoSwitches{}, err
	}
	pick := func(mode string, own *bool) (bool, bool) {
		switch {
		case mode == "off":
			return false, false
		case own != nil:
			return *own, true
		}
		return mode == "on", true
	}
	var sw PhotoSwitches
	sw.Faces, sw.FacesOffered = pick(s.cfg.Faces, faces)
	sw.Places, sw.PlacesOffered = pick(s.cfg.Places, places)
	return sw, nil
}
