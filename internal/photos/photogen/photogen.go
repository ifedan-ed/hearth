// Package photogen writes a made-up photo library of any size, for
// Photos' benchmarks and the browser's scroll test (docs/photos.md 10.5):
// rows written straight into
// fs_entries, photo_assets, photo_items and photo_stages with COPY, in the
// spread of a real phone library (ten years, the recent ones denser, trips
// of many photos a day, most pictures 4:3 either way up, some 16:9,
// panoramas, squares, five percent videos), each with a ThumbHash from a
// small set of real made-up pictures. Optionally the grid pictures too, as
// files in the storage, so a browser test draws real tiles.
//
// Test-only code: the server never imports it.
package photogen

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/photos"
	"hearth/internal/photos/meta/metatest"
)

// PhotoLibrary says what to generate.
type PhotoLibrary struct {
	UserID int64
	Count  int
	Seed   uint64
	// StorageDir, when set, is the local primary store's folder: the grid
	// pictures are written there for every photo (reused by content from
	// Distinct real pictures).
	StorageDir string
	// Distinct is how many different pictures there are (default 300).
	Distinct int
}

// GenerateLibrary writes the library and returns the source's id.
func GenerateLibrary(ctx context.Context, pool *pgxpool.Pool, lib PhotoLibrary) (int64, error) {
	if lib.Distinct <= 0 {
		lib.Distinct = 300
	}
	rng := rand.New(rand.NewPCG(lib.Seed, lib.Seed+1))
	key := "home:" + strconv.FormatInt(lib.UserID, 10)
	// The pictures: real JPEGs at grid size, their ThumbHashes.
	type pic struct {
		w, h  int
		hash  []byte
		grid  []byte
		video bool
	}
	pics := make([]pic, lib.Distinct)
	for i := range pics {
		w, h := shapeOf(rng)
		p := metatest.Photo{W: w, H: h, Seed: lib.Seed*1000 + uint64(i)}
		gw, gh := 360*w/min(w, h), 360*h/min(w, h)
		img := metatest.Photo{W: max(1, gw/4), H: max(1, gh/4), Seed: p.Seed}.Picture()
		var buf bytes.Buffer
		if lib.StorageDir != "" {
			full := metatest.Photo{W: min(gw, 4096), H: min(gh, 4096), Seed: p.Seed}.Picture()
			_ = jpeg.Encode(&buf, full, &jpeg.Options{Quality: 75})
		}
		pics[i] = pic{w: w, h: h, hash: photos.Thumbhash(img.(*image.RGBA)), grid: buf.Bytes(), video: i%20 == 0}
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "INSERT INTO photo_libraries (user_id) VALUES ($1) ON CONFLICT DO NOTHING", lib.UserID); err != nil {
		return 0, err
	}
	var root int64
	now := time.Now().UTC()
	if err := tx.QueryRow(ctx, `INSERT INTO fs_entries (storage_key, path, name, is_dir, mtime, etag, mime)
		VALUES ($1, '', '', true, $2, 'root', 'httpd/unix-directory')
		ON CONFLICT (storage_key, path) DO UPDATE SET name = '' RETURNING id`, key, now).Scan(&root); err != nil {
		return 0, err
	}
	var photosDir int64
	if err := tx.QueryRow(ctx, `INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, mtime, etag, mime)
		VALUES ($1, 'Photos', $2, 'Photos', true, $3, 'photos', 'httpd/unix-directory')
		ON CONFLICT (storage_key, path) DO UPDATE SET name = 'Photos' RETURNING id`, key, root, now).Scan(&photosDir); err != nil {
		return 0, err
	}
	var source int64
	if err := tx.QueryRow(ctx, `INSERT INTO photo_sources (user_id, path, kind, storage_key, root) VALUES ($1, '/Photos', 'photos', $2, 'Photos')
		ON CONFLICT (user_id, path) DO UPDATE SET state = 'ok' RETURNING id`, lib.UserID, key).Scan(&source); err != nil {
		return 0, err
	}
	// Dates: newest first, ten years back; a day has photos with
	// probability falling into the past, and some days are trips.
	type shot struct {
		at  time.Time
		pic int
	}
	shots := make([]shot, 0, lib.Count)
	day := now.Truncate(24 * time.Hour)
	for len(shots) < lib.Count {
		age := now.Sub(day).Hours() / 24 / 365
		if rng.Float64() < 0.6/(1+age/3) {
			n := 1 + rng.IntN(12)
			if rng.Float64() < 0.08 {
				n += 40 + rng.IntN(150) // a trip, a party
			}
			for i := 0; i < n && len(shots) < lib.Count; i++ {
				at := day.Add(time.Duration(7*3600+rng.IntN(15*3600)) * time.Second)
				shots = append(shots, shot{at: at, pic: rng.IntN(len(pics))})
			}
		}
		day = day.Add(-24 * time.Hour)
	}
	// Month folders.
	months := map[string]int64{}
	years := map[string]int64{}
	for _, s := range shots {
		y, m := s.at.Format("2006"), s.at.Format("2006-01")
		if _, ok := years[y]; !ok {
			var id int64
			if err := tx.QueryRow(ctx, `INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, mtime, etag, mime)
				VALUES ($1, $2, $3, $4, true, $5, $4, 'httpd/unix-directory') ON CONFLICT (storage_key, path) DO UPDATE SET name = $4 RETURNING id`,
				key, "Photos/"+y, photosDir, y, now).Scan(&id); err != nil {
				return 0, err
			}
			years[y] = id
		}
		if _, ok := months[m]; !ok {
			var id int64
			if err := tx.QueryRow(ctx, `INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, mtime, etag, mime)
				VALUES ($1, $2, $3, $4, true, $5, $4, 'httpd/unix-directory') ON CONFLICT (storage_key, path) DO UPDATE SET name = $4 RETURNING id`,
				key, "Photos/"+y+"/"+m, years[y], m, now).Scan(&id); err != nil {
				return 0, err
			}
			months[m] = id
		}
	}
	// The files: ids taken in one go, then COPY.
	var first int64
	if err := tx.QueryRow(ctx, "SELECT nextval(pg_get_serial_sequence('fs_entries', 'id'))").Scan(&first); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, "SELECT setval(pg_get_serial_sequence('fs_entries', 'id'), $1)", first+int64(len(shots))+1); err != nil {
		return 0, err
	}
	entries := make([][]any, len(shots))
	assets := make([][]any, len(shots))
	items := make([][]any, len(shots))
	var stages [][]any
	for i, s := range shots {
		id := first + int64(i)
		p := pics[s.pic]
		y, m := s.at.Format("2006"), s.at.Format("2006-01")
		ext, mime, kind := ".JPG", "image/jpeg", "photo"
		if p.video {
			ext, mime, kind = ".MOV", "video/quicktime", "video"
		}
		name := fmt.Sprintf("IMG_%06d%s", i, ext)
		etag := "g" + strconv.FormatInt(id, 36)
		entries[i] = []any{id, key, "Photos/" + y + "/" + m + "/" + name, months[m], name, false, int64(2_500_000 + rng.IntN(2_000_000)), s.at, etag, mime}
		dur := int32(0)
		if p.video {
			dur = int32(3000 + rng.IntN(60000))
		}
		assets[i] = []any{id, etag, kind, mime, s.at, s.at, int16(60), "exif", int32(p.w), int32(p.h), dur, p.hash, "Testcam", "T1", now}
		items[i] = []any{lib.UserID, id, source, s.at, int16(photos.ShapeOf(p.w, p.h)), p.video}
		for _, st := range []string{"meta", "thumb", "preview"} {
			stages = append(stages, []any{id, st, "done", "generated"})
		}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"fs_entries"}, []string{"id", "storage_key", "path", "parent_id", "name", "is_dir", "size", "mtime", "etag", "mime"},
		pgx.CopyFromRows(entries)); err != nil {
		return 0, fmt.Errorf("fs_entries: %w", err)
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"photo_assets"}, []string{"file_id", "etag", "kind", "mime", "taken_at", "taken_local", "tz_offset",
		"date_source", "width", "height", "duration_ms", "thumbhash", "camera_make", "camera_model", "indexed_at"}, pgx.CopyFromRows(assets)); err != nil {
		return 0, fmt.Errorf("photo_assets: %w", err)
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"photo_items"}, []string{"user_id", "file_id", "source_id", "taken_local", "shape", "video"},
		pgx.CopyFromRows(items)); err != nil {
		return 0, fmt.Errorf("photo_items: %w", err)
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"photo_stages"}, []string{"file_id", "stage", "state", "tool"}, pgx.CopyFromRows(stages)); err != nil {
		return 0, fmt.Errorf("photo_stages: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	// As autovacuum would soon after: statistics, and the visibility map
	// that lets the timeline read its index alone.
	_, _ = pool.Exec(ctx, "VACUUM ANALYZE fs_entries, photo_assets, photo_items, photo_stages")
	if lib.StorageDir != "" {
		// The Photos folder itself exists on disk, as Files expects (the
		// month folders and originals are rows only: nothing lists them).
		if err := os.MkdirAll(filepath.Join(lib.StorageDir, "users", strconv.FormatInt(lib.UserID, 10), "files", "Photos"), 0o755); err != nil {
			return 0, err
		}
		for i, s := range shots {
			id := first + int64(i)
			dir := filepath.Join(lib.StorageDir, "previews", strconv.FormatInt(id, 10))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return 0, err
			}
			name := "photo-grid-g" + strconv.FormatInt(id, 36) + ".jpg"
			if err := os.WriteFile(filepath.Join(dir, name), pics[s.pic].grid, 0o644); err != nil {
				return 0, err
			}
		}
	}
	return source, nil
}

// shapeOf picks a picture's size as phones and cameras make them.
func shapeOf(rng *rand.Rand) (int, int) {
	switch r := rng.Float64(); {
	case r < 0.55:
		return 4032, 3024
	case r < 0.75:
		return 3024, 4032
	case r < 0.85:
		return 1920, 1080
	case r < 0.90:
		return 1080, 1920
	case r < 0.95:
		return 3000, 3000
	default:
		return 12000, 2600 // a panorama
	}
}
