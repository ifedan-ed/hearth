package photos

import (
	"context"
	"fmt"
	"slices"

	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/jobs"
)

// What the importers (internal/photoimport) need from the index: their
// copies in the timeline at once, and what the source said of each laid
// over what the file says.
//
// An import writes its files through Files like anyone (so the change
// feed, hashes and the watcher apply); the watcher then queues the index
// in the background. The importer also needs the timeline's rows at once,
// to set what only rows hold (archive), so IndexNow does the same sync in
// its own call. The facts an import keeps (photo_import_assets) are laid
// over the meta stage's reading of the file (ApplyImported), by the
// importer after it writes them and by the meta stage after every read,
// so whichever runs last, the import's date, place, description, rating
// and Live Photo pairing stand, and a rebuilt index gets them again.

// IndexNow puts files of u's into the index now (and queues their stages
// as backlog), as the watcher would in a moment. Files outside u's
// sources are left out, as they would be.
func (s *Service) IndexNow(ctx context.Context, u files.User, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	q := store.New(s.pool)
	done := map[string]bool{}
	for _, id := range ids {
		e, err := q.GetEntryByID(ctx, id)
		if err != nil {
			return fmt.Errorf("photos: indexing %d: %w", id, err)
		}
		// One sync per folder: set-based, so a month of a thousand photos
		// is a handful of statements.
		dir := parentOf(e.Path)
		if done[e.StorageKey+"\x00"+dir] {
			continue
		}
		done[e.StorageKey+"\x00"+dir] = true
		if err := s.syncTree(ctx, e.StorageKey, dir, jobs.PriorityBulk); err != nil {
			return err
		}
	}
	return s.ApplyImported(ctx, ids)
}

// ApplyImported lays an import's facts over the index rows of ids (those
// that have rows yet), links Live Photos the source paired, and moves the
// rows in their owners' timelines.
func (s *Service) ApplyImported(ctx context.Context, ids []int64) error {
	q := store.New(s.pool)
	applied, err := q.ApplyPhotoImport(ctx, ids)
	if err != nil {
		return err
	}
	linked, err := q.LinkImportedLive(ctx, ids)
	if err != nil {
		return err
	}
	for _, id := range applied {
		if err := q.SyncPhotoItems(ctx, id); err != nil {
			return err
		}
	}
	if len(linked) > 0 {
		// A Live Photo's video needs no pictures of its own.
		if _, err := s.pool.Exec(ctx, `UPDATE photo_stages SET state = 'skipped', error = 'a Live Photo''s video', updated_at = now()
			WHERE file_id = ANY($1) AND stage IN ('thumb', 'preview')`, linked); err != nil {
			return err
		}
	}
	changed := slices.Concat(applied, linked)
	if len(changed) == 0 {
		return nil
	}
	if err := q.RefreshPhotoShown(ctx, slices.Concat(ids, linked)); err != nil {
		return err
	}
	rows, err := s.pool.Query(ctx, "SELECT DISTINCT user_id FROM photo_items WHERE file_id = ANY($1)", changed)
	if err != nil {
		return err
	}
	var users []int64
	for rows.Next() {
		var u int64
		if rows.Scan(&u) == nil {
			users = append(users, u)
		}
	}
	rows.Close()
	s.changed(ctx, users, nil)
	return nil
}

// IsRAW reports whether a file of this type is a camera RAW (the
// importers keep a RAW and its JPEG under one stem, as the index pairs
// them).
func IsRAW(mime string) bool { return isRAW(mime) }

// IsStill reports whether a picture of this type can be the visible half
// of a pair.
func IsStill(mime string) bool { return contains(stillTypes, mime) }
