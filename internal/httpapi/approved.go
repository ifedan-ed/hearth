package httpapi

import (
	"context"
	"errors"
	"io"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/etag"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/readaudit"
	"hearth/internal/spaces"
)

// Files' viewers read a file by its path. For a reader of a library under
// content approval that path is under files.SpaceRoot and stands for the
// approved version: these two answer the content and preview routes from
// Spaces, which chooses it, and nothing else of Files knows the place.

// approvedBytes answers with a file's approved version, whole or in the
// range asked for.
func (s *Server) approvedBytes(ctx context.Context, u files.User, f spaces.ApprovedFile, in *contentInput) (*huma.StreamResponse, error) {
	asked := bytesAsked{rng: in.Range, download: in.Download, page: in.Page,
		expectedFileID: in.ExpectedFileID, expectedETag: etag.Bare(in.ExpectedETag)}
	if err := asked.checkSelection(f.Node); err != nil {
		return nil, err
	}
	open := func() (io.ReadCloser, error) {
		r, _, err := s.spaces.Download(ctx, spaceActor(principal(ctx)), f.Space, f.Library, f.Inner, f.Node.ID, f.Node.ETag)
		return r, err
	}
	// Under a policy that marks views (watermark.go).
	if m := markOfViewer(principal(ctx), f.Node, time.Now()); m != nil {
		c, ok, err := s.marked(ctx, f.Node, m, "file", f.Node.Mime, func() bool { return false }, open)
		if err != nil {
			return nil, err
		}
		if ok {
			action := readaudit.Opened
			if in.Download {
				action = readaudit.Downloaded
			}
			s.reads.File(ctx, u.ID, f.Node.ID, f.Node.Name, action)
			return serveMarked(c, dispositionOf(in.Download), markedName(f.Node.Name, f.Node.Mime, c.Type)), nil
		}
	}
	var part fileRange
	var err error
	if part.start, part.length, part.partial, err = parseRange(in.Range, f.Node.Size); err != nil {
		return nil, err
	}
	r, err := open()
	if err != nil {
		return nil, err
	}
	// A kept version is read from its start: what is before the range is
	// passed over (a player asks for few, large ranges).
	if part.start > 0 {
		if _, err := io.CopyN(io.Discard, r, part.start); err != nil {
			r.Close()
			return nil, err
		}
	}
	return s.sendBytes(ctx, u, r, f.Node, part, asked), nil
}

// approvedPreview is the thumbnail of a file's approved version.
func (s *Server) approvedPreview(ctx context.Context, f spaces.ApprovedFile, in *previewInput) (*huma.StreamResponse, error) {
	data, ctype, tag, err := s.spaces.Preview(ctx, spaceActor(principal(ctx)), f.Space, f.Library, f.Inner, in.W, in.H, f.Node.ID, f.Node.ETag)
	if errors.Is(err, files.ErrNoPreview) {
		return nil, fault.New(404, "no_preview", "No preview")
	}
	if err != nil {
		return nil, err
	}
	match := `"` + tag + "-" + strconv.Itoa(files.PreviewSize(in.W)) + `"`
	if m := markOfViewer(principal(ctx), f.Node, time.Now()); m != nil {
		if data, err = s.markedPreview(ctx, f.Node, m, data, ctype, tag, in.W, func() bool { return false }); err != nil {
			return nil, err
		}
		match = ""
	}
	return previewResponse(data, ctype, match, in.IfNoneMatch, "private, no-cache"), nil
}
