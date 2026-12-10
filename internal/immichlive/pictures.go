package immichlive

// Thumbnails and previews for the Immich picker, through Hearth (Maintainer's
// ask: streamed from Immich through a proxy with HTTP caching). The browser addresses a
// picture by its Immich id, size and ThumbHash, so the address changes
// whenever Immich makes the picture again; the answer is then cached by
// the browser for a year (immutable), carries an ETag (a request with
// the browser's copy is answered 304 with no work at all), and is kept
// in the small disk cache, so a scroll back or another tab costs Immich
// nothing.

import (
	"context"
	"io"
	"strconv"
)

// Picture is one picture's bytes.
type Picture struct {
	Data []byte
	Mime string
	ETag string
}

// maxPicture bounds a thumbnail or preview read whole (a preview is a
// few hundred KB; Immich's full-size pictures are never asked here).
const maxPicture = 16 << 20

// ETagOf is the ETag a picture is answered with: the same for the same
// person, picture, size and version, so a revalidation needs no read.
func ETagOf(user int64, id, size, version string) string {
	return `"` + cacheKey(user, id, size, version)[:24] + `"`
}

// PictureOf reads an asset's thumbnail or preview (size) from the cache
// or from Immich. version is the
// asset's ThumbHash as the timeline had it ("" when unknown: then
// nothing is cached).
func (s *Service) PictureOf(ctx context.Context, user int64, id, size, version string) (Picture, error) {
	c, err := s.Of(ctx, user)
	if err != nil {
		return Picture{}, err
	}
	key := cacheKey(user, id, size, version)
	etag := ETagOf(user, id, size, version)
	if version != "" {
		if data, mime, ok := s.cache.Get(key); ok {
			return Picture{Data: data, Mime: mime, ETag: etag}, nil
		}
	}
	res, err := c.Picture(ctx, id, size)
	if err != nil {
		return Picture{}, Public(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxPicture+1))
	if err != nil {
		return Picture{}, ErrUnreachable
	}
	if len(data) > maxPicture {
		return Picture{}, ErrNotFound
	}
	mime := res.Header.Get("Content-Type")
	if mime == "" {
		mime = "application/octet-stream"
	}
	if version != "" {
		s.cache.Put(key, mime, data)
	}
	return Picture{Data: data, Mime: mime, ETag: etag}, nil
}

// CacheBytes is what the disk cache holds (Administration, Immich).
func (s *Service) CacheBytes() string { return strconv.FormatInt(s.cache.Size(), 10) }
