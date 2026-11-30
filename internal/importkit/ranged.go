package importkit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// ChunkSize is how much of a large file one request reads
// (ClientOptions.Chunk; tests make it small). A file is read in such pieces, one after another,
// so a connection dropped half way through a large file costs one piece,
// not the whole file, and no piece is ever held in memory: each streams
// straight to Hearth's store.
const ChunkSize = 64 << 20

// maxResumes bounds how often one file's read is picked up again after a
// broken connection.
const maxResumes = 5

// ErrChangedMeanwhile is a file that changed on the source while it was
// being read.
var ErrChangedMeanwhile = errors.New("it changed at the source while being copied")

// rangedReader streams a file in pieces. With an etag, every piece asks
// for that version only (If-Match), so pieces of two versions are never
// stitched together; a source without usable etags is read without one,
// and the importer checks the whole against the source's checksum.
type rangedReader struct {
	ctx     context.Context
	c       *Client
	path    string
	etag    string
	size    int64
	off     int64
	body    io.ReadCloser
	end     int64 // the current piece ends before this offset
	resumes int
}

// Ranged opens path for streaming; size is what the listing said.
func (c *Client) Ranged(ctx context.Context, path, etag string, size int64) io.ReadCloser {
	return &rangedReader{ctx: ctx, c: c, path: path, etag: etag, size: size}
}

func (r *rangedReader) open() error {
	h := map[string]string{}
	if r.etag != "" {
		h["If-Match"] = `"` + r.etag + `"`
	}
	r.end = r.size
	if r.size > r.c.opt.Chunk || r.off > 0 {
		r.end = min(r.off+r.c.opt.Chunk, r.size)
		h["Range"] = fmt.Sprintf("bytes=%d-%d", r.off, r.end-1)
	}
	res, err := r.c.Do(r.ctx, Request{Method: http.MethodGet, Path: r.path, Header: h}, http.StatusOK, http.StatusPartialContent)
	if IsStatus(err, http.StatusPreconditionFailed) {
		return ErrChangedMeanwhile
	}
	if err != nil {
		return err
	}
	if _, ranged := h["Range"]; ranged && res.StatusCode != http.StatusPartialContent {
		res.Body.Close()
		return fmt.Errorf("the server does not read parts of files")
	}
	r.body = res.Body
	return nil
}

func (r *rangedReader) Read(p []byte) (int, error) {
	for {
		if r.off >= r.size && r.body == nil {
			// Everything said was read; one look past the end proves the
			// file did not grow (a short read is caught by the size check).
			return 0, io.EOF
		}
		if r.body == nil {
			if err := r.open(); err != nil {
				return 0, err
			}
		}
		n, err := r.body.Read(p)
		r.off += int64(n)
		if r.off > r.end {
			return n, fmt.Errorf("%w: more bytes than listed", ErrChangedMeanwhile)
		}
		switch {
		case err == io.EOF:
			r.body.Close()
			r.body = nil
			if r.off < r.end {
				return n, fmt.Errorf("%w: fewer bytes than listed", ErrChangedMeanwhile)
			}
			if n > 0 {
				return n, nil
			}
			continue
		case err != nil:
			// A broken connection: pick up where it stopped.
			r.body.Close()
			r.body = nil
			r.resumes++
			if r.resumes > maxResumes || r.ctx.Err() != nil {
				return n, err
			}
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, nil
	}
}

func (r *rangedReader) Close() error {
	if r.body != nil {
		err := r.body.Close()
		r.body = nil
		return err
	}
	return nil
}
