package httpapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/files"
	"hearth/internal/shares"
	"hearth/internal/watermark"
)

// Watermarks (docs/plans/organisations.md, O5; orgpolicy.Sharing): the
// routes that hand a file's bytes to a person in the browser ask here
// first. This file is the one place that decides who is marked:
//
//   - a public link's visitor, when the link's maker's policy marks links
//     (shares.Link.Policy, read with the link: no statement more). The
//     mark names the link (its address for a link sent by mail) and the
//     time, as a visitor has no name;
//   - a signed-in person whose policy marks views, for a file they may not
//     change (shared with them read-only, a space's library they only
//     read): their name and address and the time. The policy rides in
//     the session's limits, so deciding costs nothing.
//
// Only PDFs and pictures are marked (watermark.KindOf); other files are
// handed out as they are. End-to-end files never are (sealed bytes).
// WebDAV and the sync API hand out the stored bytes: sync clients compare
// them with the file's version, and a marked copy would never match.

// markOfLink is the mark for what a link shows, or nil.
func markOfLink(l *shares.Link, now time.Time) *watermark.Mark {
	if !l.Policy.WatermarkLinks {
		return nil
	}
	return &watermark.Mark{Who: watermark.LinkWho(l.Share.ID, l.Share.ShareType == shares.TypeEmail, l.Share.WithText), At: now}
}

// markOfViewer is the mark for what a signed-in person opens of n, or
// nil: only under a policy that marks views, and only for a file they
// may not change (their own and editable files stay as they are, so
// editing them is never done on a marked copy).
func markOfViewer(p *Principal, n files.Node, now time.Time) *watermark.Mark {
	if !viewsMarked(p) || n.Perm.Has(files.PermUpdate) {
		return nil
	}
	return &watermark.Mark{Who: watermark.PersonWho(p.User), At: now}
}

// markOfReader is markOfViewer for a file reached another way than through
// the person's own Files (a card's attachment, read as whoever attached
// it): n's rights are not theirs, so what they may do with the file
// themselves is asked, only under a policy that marks views.
func (s *Server) markOfReader(ctx context.Context, n files.Node) (*watermark.Mark, error) {
	p := principal(ctx)
	if !viewsMarked(p) {
		return nil, nil
	}
	perm, err := s.files.RightsOf(ctx, fuser(p), n.ID)
	if err != nil && !errors.Is(err, files.ErrNotFound) {
		return nil, err
	}
	n.Perm = perm
	return markOfViewer(p, n, time.Now()), nil
}

// zipMarker marks a zip's entries for m (nil: none). For a member
// (views), files they may change in it stay as they are, as everywhere.
func (s *Server) zipMarker(m *watermark.Mark, views bool) files.Marker {
	if m == nil {
		return nil
	}
	return func(ctx context.Context, name string, perm files.Perm, open func() (io.ReadCloser, error)) (io.ReadCloser, bool, error) {
		if views && perm.Has(files.PermUpdate) {
			return nil, false, nil
		}
		mime := files.TypeOf(name)
		kind := watermark.KindOf(mime)
		if kind == watermark.KindNone {
			return nil, false, nil
		}
		if s.marks == nil {
			return nil, false, watermark.ErrNoEngine
		}
		c, err := s.marks.Draw(ctx, kind, mime, *m, open)
		if err != nil {
			return nil, false, err
		}
		return io.NopCloser(bytes.NewReader(c.Data)), true, nil
	}
}

// viewerMark is the mark of a person whose policy marks views (nil
// otherwise), for what is decided per file later (a zip's entries).
func viewerMark(p *Principal, now time.Time) *watermark.Mark {
	if !viewsMarked(p) {
		return nil
	}
	return &watermark.Mark{Who: watermark.PersonWho(p.User), At: now}
}

// viewsMarked says whether the person's policy marks what they view (the
// session's limits: no statement), before anything is looked up for it.
func viewsMarked(p *Principal) bool {
	return p != nil && p.Session != nil && p.Session.Sharing != nil && p.Session.Sharing.WatermarkViews
}

// marked is the marked copy of n for m (nil: no mark; ok false, the
// caller hands out the bytes as they are). variant names what is marked
// ("file", or a preview's size), mime is the type of what open reads;
// sealed says whether n is in an end-to-end folder, asked only when a
// mark applies.
func (s *Server) marked(ctx context.Context, n files.Node, m *watermark.Mark, variant, mime string, sealed func() bool,
	open func() (io.ReadCloser, error)) (c watermark.Copy, ok bool, err error) {
	if m == nil {
		return c, false, nil
	}
	kind := watermark.KindOf(mime)
	if kind == watermark.KindNone || sealed() {
		return c, false, nil
	}
	if s.marks == nil {
		return c, false, watermark.ErrNoEngine
	}
	c, err = s.marks.Apply(ctx, watermark.Key{FileID: n.ID, ETag: n.ETag, Variant: variant}, kind, mime, *m, open)
	return c, err == nil, err
}

// markedPreview is a preview of n (data, of type ctype, for the version
// etag) marked for m; unchanged when no mark applies.
func (s *Server) markedPreview(ctx context.Context, n files.Node, m *watermark.Mark, data []byte, ctype, etag string, w int, sealed func() bool) ([]byte, error) {
	if m == nil {
		return data, nil
	}
	n.ETag = etag
	c, ok, err := s.marked(ctx, n, m, "preview-"+strconv.Itoa(files.PreviewSize(w)), ctype, sealed,
		func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil })
	if err != nil || !ok {
		return data, err
	}
	return c.Data, nil
}

// sealedIn is marked's sealed for a path of u's files.
func (s *Server) sealedIn(ctx context.Context, u files.User, p string) func() bool {
	return func() bool { return s.files.EndToEnd(ctx, u, p) }
}

// markedName is the name a marked copy is saved under: a picture the
// engine wrote in another format (HEIC as JPEG) takes that format's
// extension.
func markedName(name, from, to string) string {
	if from == to {
		return name
	}
	ext := map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "image/avif": ".avif"}[to]
	if ext == "" {
		return name
	}
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		name = name[:i]
	}
	return name + ext
}

// serveMarked writes a marked copy whole: no ranges (each would have to
// come from the same copy), never cached by the browser past this view.
func serveMarked(c watermark.Copy, disposition, name string) *huma.StreamResponse {
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		hctx.SetHeader("Content-Type", c.Type)
		hctx.SetHeader("Content-Disposition", contentDisposition(disposition, name))
		hctx.SetHeader("Content-Length", strconv.Itoa(len(c.Data)))
		hctx.SetHeader("Cache-Control", "private, no-store")
		hctx.SetHeader("Content-Security-Policy", "default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'; sandbox")
		hctx.SetStatus(http.StatusOK)
		_, _ = hctx.BodyWriter().Write(c.Data)
	}}
}
