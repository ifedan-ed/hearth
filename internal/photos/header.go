package photos

// Dates when a picture is written (Maintainer, 2026-12-04): an upload, a
// WebDAV PUT, a sync client's write, a copy or a restore puts the picture
// in the timeline straight after (beside the request, which never waits
// on it: index.go), at the date it was taken and with its shape,
// from its headers alone (meta.Read: the EXIF segment, the video's
// header boxes; never the picture decoded, never the whole file). The
// meta stage reads the rest (hashes, camera, place) in the background as
// before. The cost per upload is measured by TestPhotosUploadSpeed;
// docs/performance.md has the figures.

import (
	"context"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/photos/meta"
)

// headerTimeout bounds the header read after a write: a storage slower
// than this (an external one far away) leaves the picture to the sync
// job, at its file time until the meta stage reads it.
const headerTimeout = 750 * time.Millisecond

// written says whether a Files action wrote a file's bytes.
func written(action string) bool {
	switch action {
	case "created", "changed", "copied", "restored", "restored_version":
		return true
	}
	return false
}

// placeNow reads a just-written file's headers and puts it in the
// timelines of the people whose sources hold it.
func (s *Service) placeNow(ctx context.Context, key string, e store.FsEntry) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), headerTimeout)
	defer cancel()
	info, err := s.readHeader(ctx, e)
	if err != nil {
		return err
	}
	return s.saveHeader(ctx, key, e, info)
}

func (s *Service) saveHeader(ctx context.Context, key string, e store.FsEntry, info meta.Info) error {
	p := decide(info, e)
	q := store.New(s.pool)
	n, err := q.SavePhotoHeader(ctx, store.SavePhotoHeaderParams{FileID: e.ID, Etag: e.Etag, Kind: p.kind, Mime: e.Mime, TakenAt: p.takenAt,
		TakenLocal: p.takenLocal, TzOffset: p.offset, DateSource: p.source, Width: int32(info.Width), Height: int32(info.Height),
		Orientation: int16(max(1, info.Orientation)), DurationMs: int32(info.Duration.Milliseconds())})
	if err != nil {
		return err
	}
	if n == 0 {
		return errPhotoChanged
	}
	// A file written again keeps its items: they take the new date.
	if err := q.SyncPhotoItems(ctx, e.ID); err != nil {
		return err
	}
	return s.syncTree(ctx, key, e.Path, jobs.PriorityNormal)
}

// readHeader reads what a file's headers say. A format the reader does
// not know gives nothing (the file's time stands), not an error.
func (s *Service) readHeader(ctx context.Context, e store.FsEntry) (meta.Info, error) {
	r, err := s.files.OpenMetadata(ctx, e)
	if err != nil {
		return meta.Info{}, err
	}
	defer r.Close()
	info, err := meta.Read(&readerAt{r: r}, e.Size)
	if err == meta.ErrUnknown {
		return meta.Info{}, nil
	}
	return info, err
}
