package webdav

import (
	"bytes"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"hearth/internal/fault"
	"hearth/internal/files"
)

// serveUpload is the sync apps' chunked upload, as they use it:
//
//	MKCOL  uploads/<user>/<id>            (Destination: the file; v2)
//	PUT    uploads/<user>/<id>/<n>        chunk n (v2: 1..10000; older
//	                                      clients: the chunk's byte offset)
//	PROPFIND uploads/<user>/<id>          which chunks arrived (resuming)
//	MOVE   uploads/<user>/<id>/.file      join into Destination
//	DELETE uploads/<user>/<id>            give up
//
// The chunks and the joining are internal/files' (uploads.go).
func (h *Handler) serveUpload(req *request) {
	var err error
	switch {
	case req.upload == "":
		err = h.uploadRoot(req)
	case req.r.Method == "MKCOL" && req.chunk == "":
		err = h.uploadStart(req)
	case req.r.Method == http.MethodPut && req.chunk != "":
		err = h.uploadChunk(req)
	case req.r.Method == "MOVE" && req.chunk == ".file":
		err = h.uploadFinish(req)
	case req.r.Method == "PROPFIND" && req.chunk == "":
		err = h.uploadList(req)
	case req.r.Method == http.MethodDelete && req.chunk == "":
		err = h.files.AbortUpload(req.ctx, req.u, req.upload)
		if err == nil {
			req.w.WriteHeader(http.StatusNoContent)
		}
	default:
		err = fault.New(405, "method_not_allowed", "Method not allowed here")
	}
	if err != nil {
		h.fail(req.w, req.r, mapErr(req.r.Method, err))
	}
}

// uploadRoot answers PROPFIND on the uploads folder itself (empty).
func (h *Handler) uploadRoot(req *request) error {
	if req.r.Method != "PROPFIND" {
		return fault.New(405, "method_not_allowed", "Method not allowed here")
	}
	return h.multistatus(req, func(b *bytes.Buffer) {
		b.WriteString("<d:response><d:href>" + xmlEscape(req.base+"/") + "</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>")
	})
}

// totalLength reads OC-Total-Length; -1 when absent.
func totalLength(r *http.Request) int64 {
	if v := r.Header.Get("OC-Total-Length"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			return n
		}
	}
	return -1
}

func (h *Handler) uploadStart(req *request) error {
	dest := ""
	if req.r.Header.Get("Destination") != "" {
		d, err := h.destination(&request{w: req.w, r: req.r, u: req.u, ctx: req.ctx, base: "/remote.php/dav/files/" + req.u.Username})
		if err != nil {
			return err
		}
		dest = d
	}
	if _, err := h.files.StartUpload(req.ctx, req.u, req.upload, dest, totalLength(req.r)); err != nil {
		if errors.Is(err, files.ErrUploadExists) {
			// MKCOL of a collection that exists (RFC 4918 9.3.1), as
			// the sync apps expect for a second MKCOL of an upload's folder.
			return fault.New(405, "exists", "This upload was started already")
		}
		return err
	}
	req.w.WriteHeader(http.StatusCreated)
	return nil
}

func (h *Handler) uploadChunk(req *request) error {
	up, err := h.files.UploadStatus(req.ctx, req.u, req.upload)
	if err != nil {
		return err
	}
	name := req.chunk
	if i := strings.IndexByte(name, '-'); i > 0 {
		name = name[:i] // "<start>-<end>" names: the start offset orders them
	}
	n, err := strconv.ParseInt(name, 10, 64)
	if err != nil || n < 0 {
		return fault.New(400, "bad_request", "Chunk names are numbers")
	}
	if up.Path != "" && n >= 1 && n <= files.MaxChunks && !strings.Contains(req.chunk, "-") {
		err = h.files.PutChunk(req.ctx, req.u, req.upload, int(n), req.r.Body, req.r.ContentLength)
	} else {
		err = h.files.PutChunkAt(req.ctx, req.u, req.upload, n, req.r.Body, req.r.ContentLength)
	}
	if err != nil {
		return err
	}
	req.w.WriteHeader(http.StatusCreated)
	return nil
}

func (h *Handler) uploadFinish(req *request) error {
	fr := &request{w: req.w, r: req.r, u: req.u, ctx: req.ctx, base: "/remote.php/dav/files/" + req.u.Username}
	dest, err := h.destination(fr)
	if err != nil {
		return err
	}
	// What the client asks is asked of the file being written.
	fr.path = dest
	tokens, err := h.evalIf(fr)
	if err != nil {
		return err
	}
	if _, err := h.unchanged(fr); err != nil {
		return err
	}
	opt := files.WriteOptions{MTime: mtimeHeader(req.r), IfMatch: req.r.Header.Get("If-Match"), IfNoneMatch: req.r.Header.Get("If-None-Match"),
		LockTokens: tokens}
	if strings.EqualFold(strings.TrimSpace(req.r.Header.Get("Overwrite")), "F") {
		opt.IfNoneMatch = "*"
	}
	n, created, err := h.files.FinishUpload(req.ctx, req.u, req.upload, dest, totalLength(req.r), opt)
	if err != nil {
		return h.parentMissing(fr, dest, err)
	}
	n, kept := h.keptTime(fr, dest, n, opt.MTime, tokens)
	h.wrote(req, n, created, kept)
	return nil
}

// uploadList lists the chunks that arrived, so a client can resume.
func (h *Handler) uploadList(req *request) error {
	up, err := h.files.UploadStatus(req.ctx, req.u, req.upload)
	if err != nil {
		return err
	}
	return h.multistatus(req, func(b *bytes.Buffer) {
		dir := req.base + "/" + req.upload + "/"
		b.WriteString("<d:response><d:href>" + xmlEscape(dir) + "</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>")
		for _, c := range up.Chunks {
			b.WriteString("<d:response><d:href>" + xmlEscape(dir+strconv.Itoa(c.N)) + "</d:href><d:propstat><d:prop><d:resourcetype/><d:getcontentlength>" +
				strconv.FormatInt(c.Size, 10) + "</d:getcontentlength></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>")
		}
	})
}
