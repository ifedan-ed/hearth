package files

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"

	"hearth/internal/storage"
)

// PreviewSource is a file a previewer reads: opened (seekable) as often
// as it needs, without the previewer knowing where it lives.
type PreviewSource interface {
	Open(ctx context.Context) (io.ReadSeekCloser, error)
	Size() int64
}

// Previewer makes thumbnails (internal/preview); nil turns previews off.
type Previewer interface {
	// Supported reports whether a preview can be made for a type.
	Supported(mime string) bool
	// Generate makes a preview at most maxW by maxH.
	Generate(ctx context.Context, mime string, src PreviewSource, maxW, maxH int) ([]byte, string, error)
}

// ErrNoPreview means no preview exists for the file (its type, or the
// previewer failed on it).
var ErrNoPreview = errors.New("files: no preview")

// SetPreviewer installs the previewer (internal/app).
func (s *Service) SetPreviewer(p Previewer) { s.previewer = p }

// HasPreview reports whether a node can get a preview.
func (s *Service) HasPreview(n Node) bool {
	return s.previewer != nil && !n.IsDir && n.Size > 0 && s.previewer.Supported(n.Mime)
}

// previewSizes are the sizes handed out: any request is rounded up to one,
// so the cache holds few variants per file.
var previewSizes = []int{64, 128, 256, 512, 1024, 2048, 4096}

// PreviewSize rounds a requested size up to one Hearth makes.
func PreviewSize(n int) int {
	for _, s := range previewSizes {
		if n <= s {
			return s
		}
	}
	return previewSizes[len(previewSizes)-1]
}

// VersionPreview renders the exact content selected by Spaces,
// never populating the current file's thumbnail cache with historical data.
func (s *Service) VersionPreview(ctx context.Context, u User, n Node, vid int64, w, h int) ([]byte, string, string, error) {
	if vid == 0 {
		// Generate from a pinned snapshot, not the mutable storage path.
		// Bound memory even for formats a previewer reads multiple times.
		const limit = 16 << 20
		if !s.HasPreview(n) || n.Size > limit || s.EndToEnd(ctx, u, n.Path) {
			return nil, "", "", ErrNoPreview
		}
		r, err := s.ReadSelected(ctx, u, n)
		if err != nil {
			return nil, "", "", err
		}
		defer r.Close()
		b, err := io.ReadAll(io.LimitReader(r, limit+1))
		if err != nil || int64(len(b)) != n.Size {
			return nil, "", "", ErrNoPreview
		}
		data, mime, err := s.previewer.Generate(ctx, n.Mime, snapshotSource(b), PreviewSize(w), PreviewSize(h))
		if err != nil {
			return nil, "", "", ErrNoPreview
		}
		return data, mime, n.ETag, nil
	}
	got, v, r, err := s.ReadVersion(ctx, u, n.Path, vid)
	if err != nil {
		return nil, "", "", err
	}
	r.Close()
	got.Size = v.Size
	if got.ID != n.ID || !got.Perm.Has(PermRead) || !s.HasPreview(got) || s.EndToEnd(ctx, u, n.Path) {
		return nil, "", "", ErrNoPreview
	}
	src := &backendSource{b: s.primary, path: versionPath(n.ID, vid), size: v.Size}
	data, mime, err := s.previewer.Generate(ctx, got.Mime, src, PreviewSize(w), PreviewSize(h))
	if err != nil {
		return nil, "", "", ErrNoPreview
	}
	return data, mime, "version-" + strconv.FormatInt(vid, 10), nil
}

// snapshotSource can be reopened without resolving a live name again.
type snapshotSource []byte
type snapshotReader struct{ *bytes.Reader }

func (snapshotReader) Close() error  { return nil }
func (b snapshotSource) Size() int64 { return int64(len(b)) }
func (b snapshotSource) Open(context.Context) (io.ReadSeekCloser, error) {
	return snapshotReader{bytes.NewReader(b)}, nil
}

// Preview gives a thumbnail of a file at most w by h (rounded up to the
// sizes Hearth makes), from the cache in the primary store or made now and
// kept there, keyed by the file's id and etag so a changed file gets a new
// one. Also returns the etag it belongs to, for HTTP caching.
func (s *Service) Preview(ctx context.Context, u User, p string, w, h int) ([]byte, string, string, error) {
	return s.preview(ctx, u, p, w, h, nil)
}

// PreviewSelected keeps a thumbnail tied to the authorised library entry.
// Cache hits stay cheap. On a miss, each range is opened against the same
// file and etag, including when a renderer seeks during a replacement.
func (s *Service) PreviewSelected(ctx context.Context, u User, n Node, w, h int) ([]byte, string, string, error) {
	return s.preview(ctx, u, n.Path, w, h, &n)
}

func (s *Service) preview(ctx context.Context, u User, p string, w, h int, selected *Node) ([]byte, string, string, error) {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return nil, "", "", err
	}
	if !l.m.perm.Has(PermRead) {
		return nil, "", "", ErrForbidden
	}
	e, err := s.ensure(ctx, l.m.key, l.m.backend, l.inner)
	if err != nil {
		return nil, "", "", err
	}
	if selected != nil && (e.ID != selected.ID || e.Etag != selected.ETag) {
		return nil, "", "", ErrNotFound
	}
	n := node(l.m, e)
	if !s.HasPreview(n) || s.inE2EE(ctx, l.m.key, l.inner) {
		// End-to-end files are sealed bytes to the server: previews of
		// them are made on the device, if anywhere.
		return nil, "", "", ErrNoPreview
	}
	w, h = PreviewSize(w), PreviewSize(h)
	dir := "previews/" + strconv.FormatInt(e.ID, 10)
	name := strings.ReplaceAll(e.Etag, "/", "_") + "-" + strconv.Itoa(w) + "x" + strconv.Itoa(h)
	// A selected read may only reuse a preview made under the same
	// identity checks. Keep the etag prefix for normal cache cleanup.
	if selected != nil {
		name += "-selected"
	}
	for _, ext := range []string{".jpg", ".png"} {
		if r, err := s.primary.Read(ctx, dir+"/"+name+ext, 0, -1); err == nil {
			data, err := io.ReadAll(r)
			r.Close()
			if err == nil {
				return data, previewType(ext), e.Etag, nil
			}
		}
	}
	var src PreviewSource = &backendSource{b: l.m.backend, path: l.inner, size: e.Size}
	if selected != nil {
		src = selectedPreview{size: e.Size, open: func(ctx context.Context, off int64) (io.ReadCloser, error) {
			return s.openSelection(ctx, l, *selected, off)
		}}
	}
	data, ctype, err := s.previewer.Generate(ctx, e.Mime, src, w, h)
	if err != nil {
		s.log.DebugContext(ctx, "no preview", "file", e.ID, "err", err)
		return nil, "", "", ErrNoPreview
	}
	// Previews of older contents of this file are no use any more. Others'
	// pictures kept beside them (Photos' tiers, "photo-...") are theirs to
	// replace.
	if old, err := s.primary.List(ctx, dir); err == nil {
		for _, o := range old {
			if strings.HasPrefix(o.Name, "photo-") {
				continue
			}
			if !strings.HasPrefix(o.Name, e.Etag+"-") && !strings.HasPrefix(o.Name, strings.ReplaceAll(e.Etag, "/", "_")+"-") {
				_ = s.primary.Remove(ctx, o.Path)
			}
		}
	}
	ext := ".jpg"
	if ctype == "image/png" {
		ext = ".png"
	}
	if err := s.primary.MakeDir(ctx, dir); err == nil {
		_, _ = s.primary.Write(ctx, dir+"/"+name+ext, bytes.NewReader(data), int64(len(data)))
	}
	return data, ctype, e.Etag, nil
}

func previewType(ext string) string {
	if ext == ".png" {
		return "image/png"
	}
	return "image/jpeg"
}

// backendSource is a file in a backend as a PreviewSource.
type backendSource struct {
	b    storage.Backend
	path string
	size int64
}

func (s *backendSource) Size() int64 { return s.size }

// OpenFile hands over the file itself when its backend keeps it on local
// disk (a whole read of a local file is the open file), so ffmpeg in its
// jail reads it through the descriptor (preview.VideoFile); nil, nil for
// any other backend, whose bytes the previewer copies instead.
func (s *backendSource) OpenFile(ctx context.Context) (*os.File, error) {
	rc, err := s.b.Read(ctx, s.path, 0, -1)
	if err != nil {
		return nil, err
	}
	if f, ok := rc.(*os.File); ok {
		return f, nil
	}
	rc.Close()
	return nil, nil
}

func (s *backendSource) Open(ctx context.Context) (io.ReadSeekCloser, error) {
	return &backendSeeker{ctx: ctx, open: func(ctx context.Context, off int64) (io.ReadCloser, error) {
		return s.b.Read(ctx, s.path, off, -1)
	}, size: s.size}, nil
}

type selectedPreview struct {
	size int64
	open func(context.Context, int64) (io.ReadCloser, error)
}

func (s selectedPreview) Size() int64 { return s.size }

// OpenFile preserves the local video fast path without reopening a
// mutable name. openHeld has already buffered the first byte. Transfer
// the descriptor to the caller at byte zero, or close the remote stream.
func (s selectedPreview) OpenFile(ctx context.Context) (*os.File, error) {
	r, err := s.openForSeek(ctx)
	if err != nil {
		return nil, err
	}
	if f, ok := r.(*os.File); ok {
		return f, nil
	}
	r.Close()
	return nil, nil
}

func (s selectedPreview) openForSeek(ctx context.Context) (io.ReadSeekCloser, error) {
	r, err := s.open(ctx, 0)
	if err != nil {
		return nil, err
	}
	h, local := r.(heldFile)
	if local {
		if f, ok := h.Closer.(*os.File); ok {
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				r.Close()
				return nil, err
			}
			return f, nil
		}
	}
	return &backendSeeker{ctx: ctx, open: s.open, size: s.size, cur: r}, nil
}

func (s selectedPreview) Open(ctx context.Context) (io.ReadSeekCloser, error) {
	return &backendSeeker{ctx: ctx, open: s.open, size: s.size}, nil
}

// backendSeeker reads a backend file with Seek, opening a range read at the
// current offset when needed: what image and video readers expect, without
// downloading the whole file first.
type backendSeeker struct {
	ctx  context.Context
	open func(context.Context, int64) (io.ReadCloser, error)
	size int64
	off  int64
	cur  io.ReadCloser
}

func (r *backendSeeker) Read(p []byte) (int, error) {
	if r.off >= r.size {
		return 0, io.EOF
	}
	if r.cur == nil {
		rc, err := r.open(r.ctx, r.off)
		if err != nil {
			return 0, err
		}
		r.cur = rc
	}
	n, err := r.cur.Read(p)
	r.off += int64(n)
	return n, err
}

func (r *backendSeeker) Seek(offset int64, whence int) (int64, error) {
	var to int64
	switch whence {
	case io.SeekStart:
		to = offset
	case io.SeekCurrent:
		to = r.off + offset
	case io.SeekEnd:
		to = r.size + offset
	}
	if to < 0 {
		return 0, errors.New("files: seek before start")
	}
	if to != r.off && r.cur != nil {
		r.cur.Close()
		r.cur = nil
	}
	r.off = to
	return to, nil
}

func (r *backendSeeker) Close() error {
	if r.cur != nil {
		return r.cur.Close()
	}
	return nil
}
