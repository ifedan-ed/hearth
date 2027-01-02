package photos

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/jobs"
)

// watcher hears of every change in Files. A file just written is put in
// the timeline straight after the write, from its headers (header.go);
// anything else (a move, a delete, a folder, a header read that failed or
// took too long) queues a sync of what changed. Both start with one small
// query: does any source live in this storage?
type watcher struct{ s *Service }

// syncJob is a sync's payload: the file or folder that changed, by id
// (its path may change again before the job runs; the id does not).
type syncJob struct {
	Entry int64 `json:"entry"`
}

func (w watcher) Changed(ctx context.Context, _ files.User, key, _ string, action string, e *store.FsEntry) {
	if e == nil || action == "commented" || action == "virus_found" {
		return
	}
	if !e.IsDir && !IsMedia(e.Mime) {
		return
	}
	s := w.s
	var any bool
	// Deleted things moved to a trash storage: the key named is where it
	// was, which is what matters (whose timeline it leaves).
	if err := s.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM photo_sources WHERE storage_key = $1)", key).Scan(&any); err != nil || !any {
		return
	}
	// A file just written is placed beside the request, not in it (the
	// upload's answer never waits on it), a few at a time; with all of
	// them busy, or when it fails, the sync job does it.
	if !e.IsDir && written(action) {
		select {
		case s.placing <- struct{}{}:
			entry := *e
			go func() {
				defer func() { <-s.placing }()
				ctx := context.WithoutCancel(ctx)
				if err := s.placeNow(ctx, key, entry); err != nil {
					s.log.InfoContext(ctx, "photos: placed by the sync job instead", "entry", entry.ID, "err", err)
					s.queueSync(ctx, entry.ID)
				}
			}()
			return
		default:
		}
	}
	s.queueSync(ctx, e.ID)
}

// queueSync queues a sync of one changed file or folder.
func (s *Service) queueSync(ctx context.Context, id int64) {
	if _, err := s.jobs.EnqueueAt(ctx, kindSync, "e"+itoa(id), syncJob{Entry: id}, time.Now(), jobs.PriorityNormal); err != nil {
		s.log.WarnContext(ctx, "photos: sync not queued", "entry", id, "err", err)
	}
}

// runSync brings the index in step with one changed file or folder,
// wherever it is now.
func (s *Service) runSync(ctx context.Context, raw json.RawMessage) error {
	var j syncJob
	if err := json.Unmarshal(raw, &j); err != nil {
		return jobs.Permanent(err)
	}
	e, err := store.New(s.pool).GetEntryByID(ctx, j.Entry)
	if db.NotFound(err) {
		return nil // removed for good: its rows went with it
	}
	if err != nil {
		return err
	}
	if !e.IsDir {
		if err := s.repair(ctx, e); err != nil {
			return err
		}
	}
	return s.syncTree(ctx, e.StorageKey, e.Path, jobs.PriorityNormal)
}

// repair parts a RAW from a picture it is no longer beside, and pairs one
// that came beside its picture: a moved file's meta stage does not run
// again.
func (s *Service) repair(ctx context.Context, e store.FsEntry) error {
	q := store.New(s.pool)
	changed, err := q.UnlinkRawPairs(ctx, e.ID)
	if err != nil {
		return err
	}
	if e.ParentID != nil && (isRAW(e.Mime) || contains(stillTypes, e.Mime)) {
		linked, err := q.LinkRawPairs(ctx, store.LinkRawPairsParams{FolderID: *e.ParentID, RawMimes: rawTypes, StillMimes: stillTypes})
		if err != nil {
			return err
		}
		changed = append(changed, linked...)
	}
	return q.RefreshPhotoShown(ctx, changed)
}

// runScan indexes one source from Files' records. External and network
// storage is walked first through Files (which reconciles its records
// with what is there: its folders are not all known before); a walk that
// fails marks the source offline, and what was read before stays.
func (s *Service) runScan(ctx context.Context, raw json.RawMessage) error {
	var j scanJob
	if err := json.Unmarshal(raw, &j); err != nil {
		return jobs.Permanent(err)
	}
	q := store.New(s.pool)
	src, err := q.PhotoSource(ctx, store.PhotoSourceParams{ID: j.Source, UserID: j.User})
	if db.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	u, err := s.user(ctx, j.User)
	if err != nil {
		return err
	}
	if farKey(src.StorageKey) {
		if err := s.walk(ctx, u, src.Path, 0); err != nil {
			if ctx.Err() != nil {
				return err
			}
			s.log.InfoContext(ctx, "photos: source offline", "source", src.ID, "err", err)
			if src.State != "ok" {
				return nil
			}
			if err := q.MarkPhotoSourceOffline(ctx, src.ID); err != nil {
				return err
			}
			if err := s.raise(ctx, src.UserID); err != nil {
				return err
			}
			s.publish(ctx, []int64{src.UserID})
			return nil
		}
	}
	if err := s.syncTree(ctx, src.StorageKey, src.Root, j.Priority); err != nil {
		return err
	}
	if err := q.MarkPhotoSourceScanned(ctx, src.ID); err != nil || src.State != "offline" {
		return err
	}
	// It answers again: the open pages take their note away.
	if err := s.raise(ctx, src.UserID); err != nil {
		return err
	}
	s.publish(ctx, []int64{src.UserID})
	return nil
}

// walk lists every folder under p (to depth 64), so Files' records match
// the disk.
func (s *Service) walk(ctx context.Context, u files.User, p string, depth int) error {
	if depth > 64 {
		return nil
	}
	_, kids, err := s.files.List(ctx, u, p)
	if err != nil {
		return err
	}
	for _, k := range kids {
		if k.IsDir {
			if err := s.walk(ctx, u, k.Path, depth+1); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

// farKey says whether a storage key is external or network storage.
func farKey(key string) bool {
	return strings.HasPrefix(key, "ext:") || strings.HasPrefix(key, "remote:")
}

// catchupMax is how many changed files the catch-up looks at per storage
// and run: small, the rest waits for the next run.
const catchupMax = 2000

// runCatchup is the small net under the events (Maintainer, 2026-12-04: no
// nightly walk of anyone's files): files that changed outside Hearth's
// write paths (written straight onto the disk, found by Files when it
// next listed their folder) are synced at bulk priority. It follows each
// storage's change numbers from where it left off; a storage new to it
// starts at its newest number, the first index having read the rest.
func (s *Service) runCatchup(ctx context.Context, _ json.RawMessage) error {
	q := store.New(s.pool)
	rows, err := q.PhotoCatchupStorages(ctx)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.Seq == 0 {
			head, err := q.PhotoCatchupHead(ctx, r.StorageKey)
			if err != nil {
				return err
			}
			if err := q.SetPhotoCatchup(ctx, store.SetPhotoCatchupParams{StorageKey: r.StorageKey, Seq: max(head, 1)}); err != nil {
				return err
			}
			continue
		}
		changed, err := q.PhotoCatchupChanged(ctx, store.PhotoCatchupChangedParams{StorageKey: r.StorageKey, ChangeSeq: r.Seq, Mimes: mediaTypes, Max: catchupMax})
		if err != nil || len(changed) == 0 {
			if err != nil {
				return err
			}
			continue
		}
		ids := make([]int64, len(changed))
		for i, c := range changed {
			ids[i] = c.ID
		}
		stale, err := q.PhotoCatchupStale(ctx, ids)
		if err != nil {
			return err
		}
		items := make([]jobs.Batch, len(stale))
		for i, id := range stale {
			items[i] = jobs.Batch{Key: "e" + itoa(id), Payload: syncJob{Entry: id}}
		}
		if len(items) > 0 {
			if err := s.jobs.EnqueueMany(ctx, kindSync, jobs.PriorityBulk, items); err != nil {
				return err
			}
		}
		if err := q.SetPhotoCatchup(ctx, store.SetPhotoCatchupParams{StorageKey: r.StorageKey, Seq: changed[len(changed)-1].ChangeSeq}); err != nil {
			return err
		}
	}
	return nil
}

// syncTree brings the index in step with everything at or below one
// storage path: each media file is put in the timeline of each person
// whose source holds it and out of everyone else's, new and changed files
// get their stages queued, and pairs are shown right. Set-based: a folder
// of ten thousand moved in Files costs a handful of statements.
func (s *Service) syncTree(ctx context.Context, key, path string, priority int) error {
	q := store.New(s.pool)
	media, err := q.MediaUnder(ctx, store.MediaUnderParams{StorageKey: key, Path: path, Mimes: mediaTypes})
	if err != nil || len(media) == 0 {
		return err
	}
	covering, err := q.PhotoSourcesCovering(ctx, store.PhotoSourcesCoveringParams{StorageKey: key, Path: path})
	if err != nil {
		return err
	}
	// End-to-end folders are never indexed, whoever shows the folder
	// above them; checked once per folder.
	e2ee := map[string]bool{}
	var all, keep []int64
	var users, fids, srcs []int64
	for _, m := range media {
		all = append(all, m.ID)
		dir := parentOf(m.Path)
		hidden, seen := e2ee[dir]
		if !seen {
			hidden = s.files.InEndToEnd(ctx, key, m.Path)
			e2ee[dir] = hidden
		}
		if hidden {
			continue
		}
		taken := map[int64]bool{}
		for _, src := range covering {
			if taken[src.UserID] || !(src.Root == "" || m.Path == src.Root || strings.HasPrefix(m.Path, src.Root+"/")) {
				continue
			}
			taken[src.UserID] = true
			users, fids, srcs = append(users, src.UserID), append(fids, m.ID), append(srcs, src.ID)
		}
		if len(taken) > 0 {
			keep = append(keep, m.ID)
		}
	}
	if len(keep) > 0 {
		if _, err := q.AddPhotoAssets(ctx, keep); err != nil {
			return err
		}
	}
	// Whoever had any of these before hears of the change too (a folder
	// moved out of their source).
	rows, err := s.pool.Query(ctx, "SELECT DISTINCT user_id FROM photo_items WHERE file_id = ANY($1)", all)
	if err != nil {
		return err
	}
	for rows.Next() {
		var u int64
		if err := rows.Scan(&u); err == nil {
			covering = append(covering, store.PhotoSource{UserID: u})
		}
	}
	rows.Close()
	// Items are set only for files that have an asset: a file nobody
	// shows (in the trash, moved out) has none to put back.
	if err := q.SetPhotoItems(ctx, store.SetPhotoItemsParams{Users: users, Files: fids, Sources: srcs, AllFiles: all}); err != nil {
		return err
	}
	if len(keep) > 0 {
		stale, err := q.StalePhotoAssets(ctx, keep)
		if err != nil {
			return err
		}
		if err := s.queueStage(ctx, kindMeta, "meta", stale, priority); err != nil {
			return err
		}
	}
	if err := q.RefreshPhotoShown(ctx, all); err != nil {
		return err
	}
	s.changed(ctx, users, covering)
	return nil
}

// changed forgets cached timelines and tells the open tabs of the people
// concerned.
func (s *Service) changed(ctx context.Context, users []int64, covering []store.PhotoSource) {
	set := map[int64]bool{}
	for _, u := range users {
		set[u] = true
	}
	for _, c := range covering {
		set[c.UserID] = true
	}
	list := make([]int64, 0, len(set))
	for u := range set {
		list = append(list, u)
		s.Forget(u)
	}
	s.publish(ctx, list)
}

// queueStage marks a stage waiting for files and queues its jobs.
func (s *Service) queueStage(ctx context.Context, kind, stage string, ids []int64, priority int) error {
	if len(ids) == 0 {
		return nil
	}
	if err := store.New(s.pool).SetPhotoStages(ctx, store.SetPhotoStagesParams{Ids: ids, Stage: stage}); err != nil {
		return err
	}
	items := make([]jobs.Batch, len(ids))
	for i, id := range ids {
		items[i] = jobs.Batch{Key: itoa(id), Payload: stageJob{File: id, Priority: priority}}
	}
	return s.jobs.EnqueueMany(ctx, kind, priority, items)
}

func parentOf(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return ""
}
