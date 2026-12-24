package immichlive

// Thumbnails and previews for the Immich picker and Photos, through Hearth (Maintainer's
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
	"net/http"
	"strconv"
	"time"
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

// FaceSize is the size PictureOf takes for a person's face, id then being
// the person's.
const FaceSize = "face"

// PictureOf reads an asset's thumbnail or preview (size) from the cache
// or from Immich, or a person's face (FaceSize). version is the
// asset's ThumbHash as the timeline had it ("" when unknown: then
// nothing is cached). A picture Hearth does not show (shown.go) is not
// found.
func (s *Service) PictureOf(ctx context.Context, user int64, id, size, version string) (Picture, error) {
	c, err := s.Of(ctx, user)
	if err != nil {
		return Picture{}, err
	}
	// Before the cache: a picture kept there may be archived by now.
	if size != FaceSize {
		if err := c.Allowed(ctx, id, ageOf(size)); err != nil {
			return Picture{}, Public(err)
		}
	}
	key := cacheKey(user, id, size, version)
	etag := ETagOf(user, id, size, version)
	if version != "" {
		if data, mime, ok := s.cache.Get(key); ok {
			return Picture{Data: data, Mime: mime, ETag: etag}, nil
		}
	}
	read := c.Picture
	if size == FaceSize {
		read = func(ctx context.Context, id, _ string) (*http.Response, error) { return c.Face(ctx, id) }
	}
	res, err := read(ctx, id, size)
	// Immich can list a new upload before its thumbnail exists. The
	// browser asks for the image once, so give the worker a short window
	// on that specific miss. Never fetch the original or cache this reply.
	if size == "thumbnail" && version == "" && IsStatus(err, http.StatusNotFound) {
		// Include provider time in the retry budget. A slow worker must
		// not get a fresh request timeout for each attempt.
		retry, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		for _, pause := range [...]time.Duration{500 * time.Millisecond, 2 * time.Second, 5 * time.Second} {
			select {
			case <-retry.Done():
				if ctx.Err() != nil {
					return Picture{}, ctx.Err()
				}
				return Picture{}, ErrNotFound
			case <-time.After(pause):
			}
			// A disconnect or a different account may have arrived while
			// waiting. Use only this person's current connection.
			current, e := s.Of(retry, user)
			if e != nil {
				return Picture{}, e
			}
			if current.URL != c.URL || current.ImmichUser != c.ImmichUser {
				return Picture{}, ErrNotConnected
			}
			res, err = current.Picture(retry, id, size)
			if !IsStatus(err, http.StatusNotFound) {
				break
			}
		}
	}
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

// Holds is nil when the browser's own copy of a picture may still be shown:
// the person is connected and it is a picture Hearth shows.
func (s *Service) Holds(ctx context.Context, user int64, id, size string) error {
	c, err := s.Of(ctx, user)
	if err != nil || size == FaceSize {
		return err
	}
	return Public(c.Allowed(ctx, id, ageOf(size)))
}

// CacheBytes is what the disk cache holds (Administration, Immich).
func (s *Service) CacheBytes() string { return strconv.FormatInt(s.cache.Size(), 10) }
