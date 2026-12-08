package httpapi

import (
	"context"
	"fmt"
	"hearth/internal/readaudit"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/changes"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// Reading a file's content through the sync API (docs/sync-api.md section
// 7).
//
// What this file keeps:
//
//   - Every read names the version it means (If-Match, 428 without): a
//     resumed download continues the same bytes or is told 412, never
//     silently other bytes.
//   - The bytes sent are those of the etag, hash and size in the headers,
//     to the last byte: internal/files opens them together with the row
//     (files.ReadEntry). If they cannot be read to the end the connection
//     is cut, so the client sees a short body, never a wrong one.
//   - The body is never encoded: ranges and hashes speak of the file's
//     own bytes (1.1).

type syncContentInput struct {
	ID      string `path:"id" maxLength:"64"`
	IfMatch string `header:"If-Match" maxLength:"200"`
	Range   string `header:"Range" maxLength:"100"`
}

// byteRange is one range of a file: off, and n bytes (-1: to the end).
type byteRange struct {
	off, n int64
	set    bool
}

// contentRange reads `bytes=a-b`, `bytes=a-` or `bytes=-n` against a file
// of size bytes. Several ranges, another unit or a malformed one are 400;
// a range that starts at or beyond the size is 416.
func contentRange(h string, size int64) (byteRange, error) {
	if h == "" {
		return byteRange{n: -1}, nil
	}
	spec, ok := strings.CutPrefix(h, "bytes=")
	if !ok || strings.Contains(spec, ",") {
		return byteRange{}, errSyncBadRequest
	}
	from, to, ok := strings.Cut(strings.TrimSpace(spec), "-")
	if !ok {
		return byteRange{}, errSyncBadRequest
	}
	num := func(s string) (int64, bool) {
		n, err := strconv.ParseInt(s, 10, 64)
		return n, err == nil && n >= 0 && !strings.HasPrefix(s, "+")
	}
	beyond := fault.New(416, "range", "The range is beyond the file's end").With(map[string]int64{"size": size})
	if from == "" {
		// The last n bytes.
		n, ok := num(to)
		if !ok || n == 0 {
			return byteRange{}, errSyncBadRequest
		}
		if size == 0 {
			return byteRange{}, beyond
		}
		n = min(n, size)
		return byteRange{off: size - n, n: n, set: true}, nil
	}
	a, ok := num(from)
	if !ok {
		return byteRange{}, errSyncBadRequest
	}
	if a >= size {
		return byteRange{}, beyond
	}
	if to == "" {
		return byteRange{off: a, n: size - a, set: true}, nil
	}
	b, ok := num(to)
	if !ok || b < a {
		return byteRange{}, errSyncBadRequest
	}
	return byteRange{off: a, n: min(b, size-1) - a + 1, set: true}, nil
}

func (s *Server) registerSyncReads(op func(id, method, path, summary string) huma.Operation) {
	register(s, withBytes("The file's bytes", []string{"application/octet-stream"}, op("content", http.MethodGet, "/files/{id}/content", "A file's bytes, of the version named by If-Match")), Sync,
		func(ctx context.Context, in *syncContentInput) (*huma.StreamResponse, error) {
			u := syncFiles(ctx)
			id, err := syncID(in.ID)
			if err != nil {
				return nil, err
			}
			etag, err := syncEtag(in.IfMatch)
			if err != nil {
				return nil, err
			}
			if etag == "" {
				return nil, errSyncPrecondRequired
			}
			// The row first, for the size a range is read against. It is
			// the row of the etag asked for or the read ends here; the
			// bytes are then opened with the same condition, under the
			// hold, so a change between the two is a 412 as well.
			_, row, err := s.files.PathOfID(ctx, u, id)
			if err != nil {
				return nil, err
			}
			if row.IsDir {
				return nil, s.syncRefusal(ctx, u, files.ErrIsDir.With(files.Refused{Entry: &row}))
			}
			if row.Etag != etag {
				return nil, s.syncRefusal(ctx, u, files.ErrPrecondition.With(files.Refused{Failed: files.FailedIfMatch, Entry: &row}))
			}
			rg, err := contentRange(in.Range, row.Size)
			if err != nil {
				return nil, err
			}
			r, d, err := s.files.ReadEntry(ctx, u, id, etag, rg.off, rg.n)
			if err != nil {
				return nil, s.syncRefusal(ctx, u, err)
			}
			s.reads.File(ctx, u.ID, row.ID, row.Name, readaudit.Downloaded)
			e := d.Row
			length := e.Size
			if rg.set {
				length = rg.n
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				defer r.Close()
				hctx.SetHeader("Content-Type", "application/octet-stream")
				hctx.SetHeader("Content-Length", strconv.FormatInt(length, 10))
				hctx.SetHeader("Accept-Ranges", "bytes")
				hctx.SetHeader("ETag", `"`+e.Etag+`"`)
				hctx.SetHeader("X-Hearth-File-Id", changes.EntryID(e.ID))
				hctx.SetHeader("X-Hearth-Size", strconv.FormatInt(e.Size, 10))
				hctx.SetHeader("X-Hearth-MTime", strconv.FormatInt(e.Mtime.UnixMicro(), 10))
				if e.ContentHash != nil {
					hctx.SetHeader("X-Hearth-Hash", changes.HashText(e.ContentHash))
				}
				if rg.set {
					hctx.SetHeader("Content-Range", fmt.Sprintf("bytes %d-%d/%d", rg.off, rg.off+rg.n-1, e.Size))
					hctx.SetStatus(http.StatusPartialContent)
				} else {
					hctx.SetStatus(http.StatusOK)
				}
				// Exactly length bytes or a cut connection: the declared
				// Content-Length makes a short copy visible to the client.
				if n, err := io.CopyN(hctx.BodyWriter(), r, length); err != nil {
					s.log.WarnContext(hctx.Context(), "sync: a download ended early", "file", e.ID, "sent", n, "of", length, "err", err)
				}
			}}, nil
		})
}
