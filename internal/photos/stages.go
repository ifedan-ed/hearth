package photos

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/photos/meta"
)

// metaTool names what made a meta row, so a better reader later can mark
// older rows stale.
const metaTool = "hearth-meta/1"

// runMeta is the meta stage: hashes (SHA-256 and SHA-1, one pass over the
// bytes), what the file says about itself, the dates decided, pairs made.
func (s *Service) runMeta(ctx context.Context, j stageJob) error {
	src, e, err := s.files.OpenEntry(ctx, j.File)
	if err != nil {
		return err
	}
	r, err := src.Open(ctx)
	if err != nil {
		return err
	}
	defer r.Close()
	h256, h1 := sha256.New(), sha1.New()
	if _, err := io.Copy(io.MultiWriter(h256, h1), r); err != nil {
		return err
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return err
	}
	info, rerr := meta.Read(&readerAt{r: r}, e.Size)
	if rerr != nil && rerr != meta.ErrUnknown {
		return fmt.Errorf("photos: reading %d: %w", e.ID, rerr)
	}
	p := decide(info, e)
	exif, _ := json.Marshal(exifOf(info))
	q := store.New(s.pool)
	err = q.SavePhotoMeta(ctx, store.SavePhotoMetaParams{FileID: e.ID, Etag: e.Etag, Kind: p.kind, Mime: e.Mime,
		Sha256: h256.Sum(nil), Sha1: h1.Sum(nil), TakenAt: p.takenAt, TakenLocal: p.takenLocal, TzOffset: p.offset,
		DateSource: p.source, Width: int32(info.Width), Height: int32(info.Height), Orientation: int16(max(1, info.Orientation)),
		DurationMs: int32(info.Duration.Milliseconds()), CameraMake: info.Make, CameraModel: info.Model, Lens: info.Lens,
		Exif: exif, Latitude: p.lat, Longitude: p.lon, Altitude: p.alt, LiveID: info.LiveID,
		RawPreviewOffset: info.PreviewOffset, RawPreviewLength: int32(info.PreviewLength)})
	if err != nil {
		return err
	}
	// What an import said of the file (its date, place, description) is
	// laid over what the file says, whichever of the two came last.
	if _, err := q.ApplyPhotoImport(ctx, []int64{e.ID}); err != nil {
		return err
	}
	if err := q.SyncPhotoItems(ctx, e.ID); err != nil {
		return err
	}
	linked := []int64{e.ID}
	imported, err := q.LinkImportedLive(ctx, []int64{e.ID})
	if err != nil {
		return err
	}
	linked = append(linked, imported...)
	if info.LiveID != "" {
		ids, err := q.LinkLivePhoto(ctx, info.LiveID)
		if err != nil {
			return err
		}
		linked = append(linked, ids...)
		// The paired video needs no pictures of its own: whatever its
		// picture stages say, they are done with.
		if _, err := s.pool.Exec(ctx, `UPDATE photo_stages SET state = 'skipped', error = 'a Live Photo''s video', updated_at = now()
			WHERE file_id IN (SELECT file_id FROM photo_assets WHERE live_id = $1 AND role = 'live') AND stage IN ('thumb', 'preview')`, info.LiveID); err != nil {
			return err
		}
	}
	if e.ParentID != nil && (isRAW(e.Mime) || contains(stillTypes, e.Mime)) {
		ids, err := q.LinkRawPairs(ctx, store.LinkRawPairsParams{FolderID: *e.ParentID, RawMimes: rawTypes, StillMimes: stillTypes})
		if err != nil {
			return err
		}
		linked = append(linked, ids...)
	}
	if err := q.RefreshPhotoShown(ctx, linked); err != nil {
		return err
	}
	// The file changed while it was read: read it again (the old hash
	// must not stand for the new bytes).
	if now, err := q.GetEntryByID(ctx, e.ID); err == nil && now.Etag != e.Etag {
		return fmt.Errorf("photos: %d changed while read", e.ID)
	}
	s.finishStage(ctx, e.ID, "meta", "done", metaTool, "")
	s.changedFile(ctx, e.ID)
	// The grid picture next, at the same priority (an upload's thumbnail
	// is wanted soon; a backlog's waits with the rest).
	return s.queueStage(ctx, kindThumb, "thumb", []int64{e.ID}, j.Priority)
}

// changedFile tells the people who see a file that their timeline moved.
func (s *Service) changedFile(ctx context.Context, id int64) {
	rows, err := s.pool.Query(ctx, "SELECT user_id FROM photo_items WHERE file_id = $1", id)
	if err != nil {
		return
	}
	var users []int64
	for rows.Next() {
		var u int64
		if rows.Scan(&u) == nil {
			users = append(users, u)
			s.Forget(u)
		}
	}
	rows.Close()
	s.publish(ctx, users)
}

// placed is what meta decides about a file's date and place.
type placed struct {
	kind                string
	takenAt, takenLocal time.Time
	offset              *int16
	source              string
	lat, lon, alt       *float64
}

// decide turns what a file says into the index's date: the file's own
// date with its zone when it has one (the instant is then exact and the
// day is the day where it was taken); its own date without a zone (the
// camera's clock is taken as the local time, and as UTC for ordering);
// a video's UTC instant; otherwise the file's time, marked "file" (date
// uncertain).
func decide(i meta.Info, e store.FsEntry) placed {
	p := placed{kind: "photo"}
	if i.Video || isVideo(e.Mime) {
		p.kind = "video"
	}
	switch {
	case i.HasTaken && i.Instant:
		p.takenAt, p.takenLocal, p.source = i.Taken, i.Taken, "video"
	case i.HasTaken:
		p.takenLocal, p.takenAt, p.source = i.Taken, i.InstantUTC(), "exif"
		if p.kind == "video" {
			p.source = "video"
		}
		if i.HasOffset {
			o := int16(i.Offset)
			p.offset = &o
		}
	default:
		t := e.Mtime.UTC()
		p.takenAt, p.takenLocal, p.source = t, t, "file"
	}
	if i.HasGPS {
		p.lat, p.lon, p.alt = &i.Latitude, &i.Longitude, &i.Altitude
	}
	return p
}

// exifOf is the EXIF worth showing in the details panel.
func exifOf(i meta.Info) map[string]any {
	m := map[string]any{}
	if i.Exposure != "" {
		m["exposure"] = i.Exposure
	}
	if i.FNumber > 0 {
		m["fNumber"] = i.FNumber
	}
	if i.ISO > 0 {
		m["iso"] = i.ISO
	}
	if i.FocalLength > 0 {
		m["focalLength"] = i.FocalLength
	}
	if i.FocalLength35 > 0 {
		m["focalLength35"] = i.FocalLength35
	}
	if i.Software != "" {
		m["software"] = i.Software
	}
	return m
}

// runThumb makes the grid picture and the ThumbHash.
func (s *Service) runThumb(ctx context.Context, j stageJob) error {
	// A Live Photo's video is shown through its still: it needs no
	// pictures of its own.
	if a, err := store.New(s.pool).PhotoAsset(ctx, j.File); err == nil && a.Role == "live" {
		return skipped{"a Live Photo's video"}
	}
	// Someone looking at the photo may have had it made already.
	if !s.hasTier(ctx, j.File, tierGrid) {
		if _, err := s.makeTier(ctx, j.File, tierGrid); err != nil {
			return err
		}
	}
	// The viewer's picture is made ahead, as backlog: at night or when
	// the server has room (the viewer makes one at once when opened).
	return s.queueStage(ctx, kindPreview, "preview", []int64{j.File}, jobs.PriorityBulk)
}

// runPreview makes the viewer's picture.
func (s *Service) runPreview(ctx context.Context, j stageJob) error {
	if s.hasTier(ctx, j.File, tierPreview) {
		return nil
	}
	_, err := s.makeTier(ctx, j.File, tierPreview)
	return err
}

// readerAt reads a ReadSeeker at offsets (the metadata reader's needs);
// one read at a time.
type readerAt struct {
	mu sync.Mutex
	r  io.ReadSeeker
}

func (a *readerAt) ReadAt(p []byte, off int64) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, err := a.r.Seek(off, io.SeekStart); err != nil {
		return 0, err
	}
	return io.ReadFull(a.r, p)
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
