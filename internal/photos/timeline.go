package photos

// The timeline's two requests (docs/photos.md 10.2):
//
//  1. The spine, once per visit: every shown photo's day and shape,
//     packed (a day list with counts, one byte of shape per photo, newest
//     first). With every shape known, the browser lays out the whole
//     timeline at once: the scroll bar is exact from the first frame,
//     nothing shifts, and the scrubber jumps to a true place.
//  2. Windows: photos n to n+500 of that order, as parallel arrays (id,
//     ThumbHash, time, flags). Always the same size, whatever the month,
//     so every answer costs the same.
//
// Both are keyed by the library's version (photo_libraries.version, which
// the database itself raises whenever the timeline's rows change). The
// order is computed once per version and kept in memory, so a window is
// a slice of it and one query by primary key, never an OFFSET over a
// hundred thousand rows.

import (
	"context"
	"encoding/base64"
	"slices"
	"strconv"
	"strings"
	"sync"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/lookback"
)

// Views of the timeline.
var views = []string{"", "favourites", "videos", "archive", "hidden"}

// ValidView reports whether a view name is one of the timeline's.
func ValidView(v string) bool { return slices.Contains(views, v) }

// WindowSize is how many photos a window holds.
const WindowSize = 500

// ErrStale says the library changed since the spine the caller holds.
var ErrStale = fault.Conflict("stale", "The library changed; reload the timeline")

// place narrows a timeline to what a folder shows (Files' Timeline
// view, areas.go): its areas, or the whole library (all of Files, every
// shown source: the prepared fast path). fars are the external and
// network mounts in the folder, for the menu and the note.
type place struct {
	whole bool
	areas []area
	fars  []FarMount
}

func (p place) cacheTag() string {
	if p.whole {
		return ""
	}
	var b strings.Builder
	for _, a := range p.areas {
		b.WriteString("|" + a.key + "|" + a.inner)
	}
	if len(p.areas) == 0 {
		b.WriteString("|-")
	}
	return b.String()
}

// placeOf is a folder's place: "" and "/" are the whole library (all of
// Files). A folder must exist; one in external storage is not looked for
// (it may be down: it shows what was read). indexing also makes sure each
// area is indexed and marks the offline mounts (a spine's read; a
// window's needs none of it).
func (s *Service) placeOf(ctx context.Context, u files.User, folder string, indexing bool) (place, error) {
	if folder == "" {
		folder = Root
	}
	clean, err := files.CleanUserPath(folder)
	if err != nil {
		return place{}, err
	}
	areas, fars, err := s.areasOf(ctx, u, clean)
	if err != nil {
		return place{}, err
	}
	at := place{whole: clean == Root, fars: fars}
	if !at.whole {
		if len(areas) > 0 && areas[0].point == clean && !far(areas[0].kind) {
			n, err := s.files.Stat(ctx, u, clean)
			if err != nil {
				return place{}, err
			}
			if !n.IsDir {
				return place{}, ErrNotAFolder
			}
		}
		at.areas = areas
	}
	if indexing {
		offline, err := s.cover(ctx, u, areas)
		if err != nil && !lookback.Refused(err) {
			return place{}, err
		}
		for i := range at.fars {
			at.fars[i].Offline = offline[at.fars[i].Point]
		}
	}
	return at, nil
}

// spine is one view's order for one version.
type spine struct {
	version int64
	ids     []int64
	// days: for each day with photos, newest first, its day number (days
	// since 1970-01-01, the local date) and how many photos it has.
	days   []int32
	counts []int32
	shapes []byte
}

// TimelineSpine is what the browser receives.
type TimelineSpine struct {
	Version int64 `json:"version"`
	Count   int   `json:"count"`
	// Days and Counts are parallel: the day (days since 1970-01-01, the
	// local date where it was taken) and its number of photos, newest
	// first.
	Days   []int32 `json:"days"`
	Counts []int32 `json:"counts"`
	// Shapes is one byte per photo in order (ShapeOf), base64.
	Shapes string `json:"shapes"`
	// Mounts are the external and network mounts in the folder: left out
	// until included, and whether each is offline.
	Mounts []FarMount `json:"mounts,omitempty"`
	// First is the first window, when asked for with the spine.
	First *TimelineWindow `json:"first,omitempty"`
}

// spineCache keeps recent spines by person, view and version: a bounded
// map, oldest dropped first. A person's entries go at once when their
// library changes (forget).
type spineCache struct {
	mu    sync.Mutex
	max   int
	order []string
	m     map[string]*spine
}

func newSpineCache(n int) spineCache { return spineCache{max: n, m: map[string]*spine{}} }

func cacheKey(user int64, view string) string { return strconv.FormatInt(user, 10) + "/" + view }

func (c *spineCache) get(k string, version int64) *spine {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.m[k]; s != nil && s.version == version {
		return s
	}
	return nil
}

func (c *spineCache) put(k string, s *spine) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.m[k]; !ok {
		c.order = append(c.order, k)
	}
	c.m[k] = s
	for len(c.order) > c.max {
		delete(c.m, c.order[0])
		c.order = c.order[1:]
	}
}

func (c *spineCache) dropUser(user int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	pre := strconv.FormatInt(user, 10) + "/"
	for k := range c.m {
		if strings.HasPrefix(k, pre) {
			delete(c.m, k)
		}
	}
}

// Forget drops a person's cached spines (the next request computes
// them afresh).
func (s *Service) Forget(user int64) { s.spines.dropUser(user) }

// spineOf is a view's spine at the library's current version.
func (s *Service) spineOf(ctx context.Context, u files.User, view string, at place, sources []int64) (*spine, error) {
	q := store.New(s.pool)
	version, err := q.PhotoLibraryVersion(ctx, u.ID)
	if err != nil {
		return nil, ErrNotFound
	}
	k := cacheKey(u.ID, view) + at.cacheTag()
	// Favourites live in Files (a star set there is not a library
	// change), so that view is never cached.
	if view != "favourites" {
		if sp := s.spines.get(k, version); sp != nil {
			return sp, nil
		}
	}
	// The filter-free timeline is prepared in the database: another
	// instance (or this one after a restart) reads one row.
	if view == "" && at.whole {
		if row, err := q.PhotoPreparedSpine(ctx, u.ID); err == nil && row.Version == version {
			if sp, err := decodeSpine(row.Data, version); err == nil {
				s.spines.put(k, sp)
				return sp, nil
			}
		}
	}
	rows, err := s.spineRows(ctx, q, u.ID, view, at, sources)
	if err != nil {
		return nil, err
	}
	sp := &spine{version: version, ids: make([]int64, len(rows)), shapes: make([]byte, len(rows))}
	for i, r := range rows {
		sp.ids[i], sp.shapes[i] = r.id, byte(r.shape)
		if n := len(sp.days); n > 0 && sp.days[n-1] == r.day {
			sp.counts[n-1]++
		} else {
			sp.days, sp.counts = append(sp.days, r.day), append(sp.counts, 1)
		}
	}
	if view != "favourites" {
		s.spines.put(k, sp)
	}
	if view == "" && at.whole {
		if err := q.SavePhotoSpine(ctx, store.SavePhotoSpineParams{UserID: u.ID, Version: version, Data: encodeSpine(sp)}); err != nil {
			s.log.WarnContext(ctx, "photos: spine not kept", "err", err)
		}
	}
	return sp, nil
}

// spineRow is one photo of a spine.
type spineRow struct {
	id    int64
	day   int32
	shape int16
}

// spineRows reads a view's order with the query made for it.
func (s *Service) spineRows(ctx context.Context, q *store.Queries, user int64, view string, at place, sources []int64) ([]spineRow, error) {
	var out []spineRow
	add := func(id int64, day int32, shape int16) { out = append(out, spineRow{id, day, shape}) }
	if !at.whole {
		keys, paths := make([]string, len(at.areas)), make([]string, len(at.areas))
		for i, a := range at.areas {
			keys[i], paths[i] = a.key, a.inner
		}
		rows, err := q.PhotoSpineIn(ctx, store.PhotoSpineInParams{UserID: user, Sources: sources, View: view, Keys: keys, Paths: paths})
		for _, r := range rows {
			add(r.FileID, r.Day, r.Shape)
		}
		return out, err
	}
	switch view {
	case "", "videos":
		rows, err := q.PhotoSpineMain(ctx, store.PhotoSpineMainParams{UserID: user, Sources: sources, VideosOnly: view == "videos"})
		for _, r := range rows {
			add(r.FileID, r.Day, r.Shape)
		}
		return out, err
	case "archive", "hidden":
		rows, err := q.PhotoSpineMarked(ctx, store.PhotoSpineMarkedParams{UserID: user, Sources: sources, HiddenView: view == "hidden"})
		for _, r := range rows {
			add(r.FileID, r.Day, r.Shape)
		}
		return out, err
	case "favourites":
		rows, err := q.PhotoSpineFavourites(ctx, store.PhotoSpineFavouritesParams{UserID: user, Sources: sources})
		for _, r := range rows {
			add(r.FileID, r.Day, r.Shape)
		}
		return out, err
	}
	return nil, ErrNotFound
}

// Timeline is a person's spine for a view, after checking their sources
// still stand; folder narrows it to a folder and its subfolders (Files'
// Timeline view; "" or "/" is all of Files).
func (s *Service) Timeline(ctx context.Context, u files.User, view, folder string) (TimelineSpine, error) {
	if err := s.Open(ctx, u); err != nil {
		return TimelineSpine{}, err
	}
	at, err := s.placeOf(ctx, u, folder, true)
	if err != nil {
		return TimelineSpine{}, err
	}
	sources, err := s.validate(ctx, u)
	if err != nil {
		return TimelineSpine{}, err
	}
	sp, err := s.spineOf(ctx, u, view, at, sources)
	if err != nil {
		return TimelineSpine{}, err
	}
	return TimelineSpine{Version: sp.version, Count: len(sp.ids), Days: orEmpty(sp.days), Counts: orEmpty(sp.counts),
		Shapes: base64.StdEncoding.EncodeToString(sp.shapes), Mounts: at.fars}, nil
}

func orEmpty(v []int32) []int32 {
	if v == nil {
		return []int32{}
	}
	return v
}

// TimelineWindow is photos from..from+count of a view, as parallel arrays.
type TimelineWindow struct {
	Version int64   `json:"version"`
	From    int     `json:"from"`
	IDs     []int64 `json:"ids"`
	// Hashes are the ThumbHashes, base64 ("" while none is made).
	Hashes []string `json:"hashes"`
	// Taken is the local time, seconds since 1970 as if it were UTC.
	Taken []int64 `json:"taken"`
	// Flags: 1 favourite, 2 video, 4 Live Photo, 8 RAW with it, 16
	// archived, 32 hidden.
	Flags []int32 `json:"flags"`
	// Duration of videos, milliseconds.
	Duration []int32 `json:"duration"`
	// Keys version the tiers' addresses (they change with the file), so
	// the pictures can be cached for a year.
	Keys []string `json:"keys"`
}

// TimelineWindow flags.
const (
	FlagFavourite = 1 << iota
	FlagVideo
	FlagLive
	FlagRaw
	FlagArchived
	FlagHidden
)

// WindowOf answers a window of a view at a version; ErrStale when the
// library has changed since (the browser fetches the spine again).
func (s *Service) WindowOf(ctx context.Context, u files.User, view, folder string, from, count int, version int64) (TimelineWindow, error) {
	count = min(max(count, 1), WindowSize)
	at, err := s.placeOf(ctx, u, folder, false)
	if err != nil {
		return TimelineWindow{}, err
	}
	// The spine of the caller's version, when this instance has it: then
	// the version is checked inside the window's own query (one round
	// trip). Otherwise it is found (or made) at the current version.
	check := version
	sp := s.spines.get(cacheKey(u.ID, view)+at.cacheTag(), version)
	if sp == nil || view == "favourites" {
		var err error
		if sp, err = s.windowSpine(ctx, u, view, at); err != nil {
			return TimelineWindow{}, err
		}
		if sp.version != version && view != "favourites" {
			return TimelineWindow{}, ErrStale
		}
		check = 0
	}
	from = min(max(from, 0), len(sp.ids))
	ids := sp.ids[from:min(from+count, len(sp.ids))]
	rows, err := store.New(s.pool).PhotoWindow(ctx, store.PhotoWindowParams{UserID: u.ID, Ids: ids, Version: check})
	if err != nil {
		return TimelineWindow{}, err
	}
	if check != 0 && len(rows) == 0 && len(ids) > 0 {
		s.Forget(u.ID)
		return TimelineWindow{}, ErrStale
	}
	byID := make(map[int64]store.PhotoWindowRow, len(rows))
	for _, r := range rows {
		byID[r.FileID] = r
	}
	w := TimelineWindow{Version: sp.version, From: from, IDs: ids, Hashes: make([]string, len(ids)), Taken: make([]int64, len(ids)),
		Flags: make([]int32, len(ids)), Duration: make([]int32, len(ids)), Keys: make([]string, len(ids))}
	for i, id := range ids {
		r, ok := byID[id]
		if !ok {
			continue // went between the spine and now: drawn as a placeholder
		}
		if len(r.Thumbhash) > 0 {
			w.Hashes[i] = base64.StdEncoding.EncodeToString(r.Thumbhash)
		}
		w.Taken[i] = r.TakenLocal.Unix()
		w.Duration[i] = r.DurationMs
		w.Keys[i] = tierKey(r.Etag)
		var f int32
		if r.Favourite {
			f |= FlagFavourite
		}
		if r.Kind == "video" {
			f |= FlagVideo
		}
		if r.Pairs&1 != 0 {
			f |= FlagLive
		}
		if r.Pairs&2 != 0 {
			f |= FlagRaw
		}
		if r.Archived {
			f |= FlagArchived
		}
		if r.Hidden {
			f |= FlagHidden
		}
		w.Flags[i] = f
	}
	return w, nil
}

// windowSpine is the spine a window slices: the cached one when it is
// still the library's version (the sources were checked when it was
// made), else made again after checking them.
func (s *Service) windowSpine(ctx context.Context, u files.User, view string, at place) (*spine, error) {
	if view != "favourites" {
		version, err := store.New(s.pool).PhotoLibraryVersion(ctx, u.ID)
		if err != nil {
			return nil, ErrNotFound
		}
		if sp := s.spines.get(cacheKey(u.ID, view)+at.cacheTag(), version); sp != nil {
			return sp, nil
		}
	}
	sources, err := s.validate(ctx, u)
	if err != nil {
		return nil, err
	}
	return s.spineOf(ctx, u, view, at, sources)
}

// MatchesKey reports whether a timeline address names this version of
// the picture. An old address can still serve a replacement after an edit.
func (p Picture) MatchesKey(key string) bool {
	return key != "" && p.ETag != "" && key == tierKey(p.ETag)
}

// tierKey is a short version of a file's etag for tier addresses.
func tierKey(etag string) string {
	var h uint32 = 2166136261
	for i := 0; i < len(etag); i++ {
		h = (h ^ uint32(etag[i])) * 16777619
	}
	return strconv.FormatUint(uint64(h), 36)
}
