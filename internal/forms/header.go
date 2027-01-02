package forms

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"strconv"

	"rsc.io/qr"

	"hearth/internal/acl"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/qrsvg"
	"hearth/internal/scratch"
)

// A form's header picture and its QR code.
//
// The header picture is a file in the owner's Files, in the form's
// folder (Forms/<title>, as answers' uploads), written as the owner so
// their quota, the virus scan and the index hold; the form names it by id
// (forms.header_file_id), so it follows the folder when moved. The fill
// page shows it through its own address (/p/f/<token>/header), which
// asks who may answer the form, as the page does, and hands out Files'
// cached previews at two widths: a phone takes the smaller.
//
// The QR code of a form's address is drawn here (rsc.io/qr), never by an
// outside service.

// The largest header picture taken, and the widths it is served at.
const (
	maxHeaderBytes = 20 << 20
	headerSmall    = 1024
	headerLarge    = 2048
)

// headerTypes are the pictures a header may be, by their bytes, with the
// extension the file is saved under.
var headerTypes = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/gif": ".gif", "image/webp": ".webp"}

var errNotPicture = fault.Invalid("form_header", "Choose a JPEG, PNG, GIF or WebP picture")

// headerOf is the address of a form's header picture on its fill page
// ("" for none); the file's id in it changes when the picture does, so a
// browser keeps each one as long as it likes.
func (s *Service) headerOf(e entry, token string) string {
	if e.f.HeaderFileID == nil {
		return ""
	}
	return "/p/f/" + token + "/header?v=" + strconv.FormatInt(*e.f.HeaderFileID, 10)
}

// SetHeader keeps a picture as a form's header (Can edit): read from r
// (an upload, or a file of the person's own Files the caller opened as
// them), at most 20 MB, a JPEG, PNG, GIF or WebP by its bytes; written
// into the form's folder in the owner's Files. The picture before it,
// which the form made, goes.
func (s *Service) SetHeader(ctx context.Context, actor Actor, id int64, r io.Reader) (Form, error) {
	q := store.New(s.d.Pool)
	f, _, err := s.manage(ctx, q, actor, id, acl.Edit)
	if err != nil {
		return Form{}, err
	}
	tmp, err := os.CreateTemp("", scratch.Prefix+"form-header-*")
	if err != nil {
		return Form{}, err
	}
	defer func() { tmp.Close(); os.Remove(tmp.Name()) }()
	n, err := io.Copy(tmp, io.LimitReader(r, maxHeaderBytes+1))
	if err != nil {
		return Form{}, err
	}
	if n > maxHeaderBytes {
		return Form{}, fault.New(413, "form_header_size", "The picture is larger than 20 MB")
	}
	head := make([]byte, 512)
	k, _ := tmp.ReadAt(head, 0)
	ext, ok := headerTypes[http.DetectContentType(head[:k])]
	if !ok {
		return Form{}, errNotPicture
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return Form{}, err
	}
	e := entry{f: f.Form, owner: f.OwnerID}
	u, err := s.ownerFiles(ctx, e)
	if err != nil {
		return Form{}, err
	}
	dir, err := s.folder(ctx, u, f.Form)
	if err != nil {
		return Form{}, err
	}
	name, err := s.d.Files.FreeName(ctx, u, dir, "Header picture"+ext)
	if err != nil {
		return Form{}, err
	}
	node, _, err := s.d.Files.Write(ctx, u, path.Join(dir, name), tmp, n, files.WriteOptions{IfNoneMatch: "*"})
	if err != nil {
		return Form{}, err
	}
	if err := q.SetFormHeader(ctx, store.SetFormHeaderParams{ID: id, HeaderFileID: &node.ID}); err != nil {
		return Form{}, err
	}
	s.dropHeader(ctx, u, f.Form)
	return s.Get(ctx, actor, id)
}

// RemoveHeader takes a form's header picture away (Can edit), and its
// file from the form's folder.
func (s *Service) RemoveHeader(ctx context.Context, actor Actor, id int64) (Form, error) {
	q := store.New(s.d.Pool)
	f, _, err := s.manage(ctx, q, actor, id, acl.Edit)
	if err != nil {
		return Form{}, err
	}
	if err := q.SetFormHeader(ctx, store.SetFormHeaderParams{ID: id}); err != nil {
		return Form{}, err
	}
	if u, err := s.ownerFiles(ctx, entry{f: f.Form, owner: f.OwnerID}); err == nil {
		s.dropHeader(ctx, u, f.Form)
	}
	return s.Get(ctx, actor, id)
}

// dropHeader deletes a header picture the form no longer shows (gone
// already, or moved where the owner keeps it: left as it is).
func (s *Service) dropHeader(ctx context.Context, u files.User, was store.Form) {
	if was.HeaderFileID == nil || was.FolderID == nil {
		return
	}
	dir, _, err := s.d.Files.PathOfID(ctx, u, *was.FolderID)
	if err != nil {
		return
	}
	p, _, err := s.d.Files.PathOfID(ctx, u, *was.HeaderFileID)
	if err != nil || path.Dir(p) != dir {
		return
	}
	if err := s.d.Files.Delete(context.WithoutCancel(ctx), u, p, nil); err != nil && !errors.Is(err, files.ErrNotFound) {
		s.d.Log.WarnContext(ctx, "forms: an old header picture left", "file", *was.HeaderFileID, "err", err)
	}
}

// serveHeader answers a form's header picture to whoever may open the
// form (the same question as the page), as Files' preview at the width
// asked for (?w=2048, else 1024).
func (s *Service) serveHeader(w http.ResponseWriter, r *http.Request, v Visitor) {
	ctx := r.Context()
	e, err := s.reach(ctx, r.PathValue("token"), v)
	if err != nil || e.f.HeaderFileID == nil {
		http.NotFound(w, r)
		return
	}
	u, err := s.ownerFiles(ctx, e)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	p, _, err := s.d.Files.PathOfID(ctx, u, *e.f.HeaderFileID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	width := headerSmall
	if r.URL.Query().Get("w") == strconv.Itoa(headerLarge) {
		width = headerLarge
	}
	data, ctype, etag, err := s.d.Files.Preview(ctx, u, p, width, width)
	if err != nil {
		// No preview (a server without the picture engine): the picture
		// as it was saved, which was checked to be one when it was.
		if data, ctype, etag, err = s.original(ctx, u, p); err != nil {
			http.NotFound(w, r)
			return
		}
	}
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("Content-Security-Policy", "default-src 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	// Private: a form for chosen people keeps its picture out of shared
	// caches. The address changes with the picture (?v=), so a day is safe.
	h.Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, "", e.f.ModifiedAt, bytesReader(data, etag, width, h))
}

// original is a header picture's own bytes (at most 20 MB, as taken),
// with its type read from them.
func (s *Service) original(ctx context.Context, u files.User, p string) ([]byte, string, string, error) {
	rc, n, err := s.d.Files.Read(ctx, u, p, 0, -1)
	if err != nil {
		return nil, "", "", err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxHeaderBytes))
	if err != nil {
		return nil, "", "", err
	}
	ctype := http.DetectContentType(data)
	if _, ok := headerTypes[ctype]; !ok {
		return nil, "", "", errNotPicture
	}
	return data, ctype, n.ETag, nil
}

// bytesReader is a picture's bytes for ServeContent, with its ETag set
// first (a revalidation then answers 304 without the bytes).
func bytesReader(data []byte, etag string, width int, h http.Header) io.ReadSeeker {
	h.Set("ETag", `"`+etag+"-"+strconv.Itoa(width)+`"`)
	return bytes.NewReader(data)
}

// QR is a form's address as a QR code (Can edit): an SVG, or a PNG of 12
// pixels a module (with the standard's quiet margin) for print.
func (s *Service) QR(ctx context.Context, actor Actor, id int64, format string) ([]byte, string, error) {
	f, _, err := s.manage(ctx, store.New(s.d.Pool), actor, id, acl.Edit)
	if err != nil {
		return nil, "", err
	}
	addr := s.address(f.Form.Token)
	if format == "png" {
		c, err := qr.Encode(addr, qr.M)
		if err != nil {
			return nil, "", err
		}
		c.Scale = 12
		return c.PNG(), "image/png", nil
	}
	svg, err := qrsvg.Draw(addr)
	return []byte(svg), "image/svg+xml", err
}
