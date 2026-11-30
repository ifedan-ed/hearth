package photos

// The pictures Photos shows (docs/photos.md 10.3), in tiers:
//
//	thumbhash  ~25 bytes in the timeline's window data, drawn at once
//	grid       360 px on the short side: the timeline's tiles
//	preview    1600 px on the long side: the viewer
//	original   the file itself: zoom, download
//
// Tiers are made through Files' Previewer (internal/preview today, the
// shared imaging component when it lands) and kept beside Files' own
// previews in the primary store under previews/<file id>/, so they are
// sealed when the file's folder is encrypted at rest, and removed with
// the file. Their names carry the file's etag: a changed file gets new
// tiers at new addresses, which is why they may be cached for a year.
//
// JPEG for now (the plan says WebP): Go has no WebP encoder, and the
// imaging component that has one is the other job's; switching is one
// line there.

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/jpeg" // decodes the grid tier for the ThumbHash
	_ "image/png"
	"io"
	"strings"

	"hearth/internal/db/store"
	"hearth/internal/files"
)

// Tier is a size of picture.
type Tier string

const (
	tierGrid    Tier = "grid"
	tierPreview Tier = "preview"
)

// Sizes: the grid's short side, the preview's long side.
const (
	gridShort   = 360
	previewLong = 1600
)

// ParseTier reads a tier's name.
func ParseTier(s string) (Tier, bool) {
	switch Tier(s) {
	case tierGrid, tierPreview:
		return Tier(s), true
	}
	return "", false
}

// box is the box a tier fits in for a picture of w x h as shown: the
// grid's short side is 360 (a panorama keeps its width), the preview's
// long side 1600. Never more than the previewer allows (4096).
func box(t Tier, w, h int) (int, int) {
	if t == tierPreview || w <= 0 || h <= 0 {
		if t == tierGrid {
			return gridShort, gridShort
		}
		return previewLong, previewLong
	}
	if w >= h {
		return min(4096, gridShort*w/h), gridShort
	}
	return gridShort, min(4096, gridShort*h/w)
}

func tierDir(id int64) string { return "previews/" + itoa(id) }

func tierName(t Tier, etag, ext string) string {
	return "photo-" + string(t) + "-" + strings.ReplaceAll(etag, "/", "_") + ext
}

// ErrNoPicture is a file Photos cannot make a picture of (a format with
// no decoder here, such as HEIC until the imaging component lands).
var ErrNoPicture = errors.New("photos: no picture for this file")

// Picture is a tier's bytes.
type Picture struct {
	Data []byte
	Type string
	ETag string
}

// TierOf gives a tier of a file, from storage, or made now (the person is
// looking at it: not queued, only bounded by the previewer's own slots).
// Callers have checked the person may see the file.
func (s *Service) TierOf(ctx context.Context, id int64, t Tier) (Picture, error) {
	e, err := store.New(s.pool).GetEntryByID(ctx, id)
	if err != nil {
		return Picture{}, ErrNotFound
	}
	for _, ext := range []string{".jpg", ".png"} {
		r, err := s.files.Primary().Read(ctx, tierDir(id)+"/"+tierName(t, e.Etag, ext), 0, -1)
		if err != nil {
			continue
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err == nil {
			return Picture{Data: data, Type: extType(ext), ETag: e.Etag}, nil
		}
	}
	return s.makeTier(ctx, id, t)
}

// hasTier reports whether a tier of the file's current contents is kept
// (and, for the grid, its ThumbHash written).
func (s *Service) hasTier(ctx context.Context, id int64, t Tier) bool {
	e, err := store.New(s.pool).GetEntryByID(ctx, id)
	if err != nil {
		return false
	}
	if t == tierGrid {
		var has bool
		if err := s.pool.QueryRow(ctx, "SELECT thumbhash IS NOT NULL FROM photo_assets WHERE file_id = $1", id).Scan(&has); err != nil || !has {
			return false
		}
	}
	for _, ext := range []string{".jpg", ".png"} {
		if _, err := s.files.Primary().Stat(ctx, tierDir(id)+"/"+tierName(t, e.Etag, ext)); err == nil {
			return true
		}
	}
	return false
}

func extType(ext string) string {
	if ext == ".png" {
		return "image/png"
	}
	return "image/jpeg"
}

// makeTier makes one tier of a file and keeps it (and, for the grid, the
// ThumbHash), replacing the tiers of earlier contents.
func (s *Service) makeTier(ctx context.Context, id int64, t Tier) (Picture, error) {
	q := store.New(s.pool)
	a, err := q.PhotoAsset(ctx, id)
	if err != nil {
		return Picture{}, ErrNotFound
	}
	src, e, err := s.files.OpenEntry(ctx, id)
	if err != nil {
		return Picture{}, err
	}
	if s.prev == nil {
		return Picture{}, skipped{"pictures are switched off"}
	}
	mime := e.Mime
	var from files.PreviewSource = src
	if isRAW(e.Mime) {
		// A RAW is shown by the JPEG its camera embedded.
		if a.RawPreviewLength == 0 {
			return Picture{}, skipped{"no embedded preview"}
		}
		data, err := readRange(ctx, src, a.RawPreviewOffset, int64(a.RawPreviewLength))
		if err != nil {
			return Picture{}, err
		}
		from, mime = bytesSource(data), "image/jpeg"
	}
	if !s.prev.Supported(mime) {
		return Picture{}, skipped{"no decoder for " + mime}
	}
	w, h := box(t, int(a.Width), int(a.Height))
	data, ctype, err := s.prev.Generate(ctx, mime, from, w, h)
	if err != nil {
		return Picture{}, err
	}
	ext := ".jpg"
	if ctype == "image/png" {
		ext = ".png"
	}
	dir := tierDir(id)
	prim := s.files.Primary()
	if err := prim.MakeDir(ctx, dir); err == nil {
		if old, err := prim.List(ctx, dir); err == nil {
			for _, o := range old {
				if strings.HasPrefix(o.Name, "photo-"+string(t)+"-") {
					_ = prim.Remove(ctx, o.Path)
				}
			}
		}
		if _, err := prim.Write(ctx, dir+"/"+tierName(t, e.Etag, ext), bytes.NewReader(data), int64(len(data))); err != nil {
			s.log.WarnContext(ctx, "photos: tier not kept", "file", id, "err", err)
		}
	}
	if t == tierGrid {
		if img, _, err := image.Decode(bytes.NewReader(data)); err == nil {
			if err := q.SetPhotoThumbhash(ctx, store.SetPhotoThumbhashParams{FileID: id, Thumbhash: Thumbhash(img)}); err != nil {
				return Picture{}, err
			}
		}
	}
	s.finishStage(ctx, id, string(t2stage(t)), "done", "preview/1", "")
	return Picture{Data: data, Type: ctype, ETag: e.Etag}, nil
}

func t2stage(t Tier) string {
	if t == tierGrid {
		return "thumb"
	}
	return "preview"
}

// readRange reads n bytes at off of a file.
func readRange(ctx context.Context, src files.PreviewSource, off, n int64) ([]byte, error) {
	if n <= 0 || n > 64<<20 || off < 0 || off+n > src.Size() {
		return nil, skipped{"embedded preview out of range"}
	}
	r, err := src.Open(ctx)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	if _, err := r.Seek(off, io.SeekStart); err != nil {
		return nil, err
	}
	b := make([]byte, n)
	_, err = io.ReadFull(r, b)
	return b, err
}

// bytesSource is data in memory as a preview source.
type bytesSource []byte

type nopSeeker struct{ *bytes.Reader }

func (nopSeeker) Close() error { return nil }

func (b bytesSource) Open(context.Context) (io.ReadSeekCloser, error) {
	return nopSeeker{bytes.NewReader(b)}, nil
}
func (b bytesSource) Size() int64 { return int64(len(b)) }
