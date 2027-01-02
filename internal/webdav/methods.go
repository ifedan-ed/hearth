package webdav

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/httpapi"
	"hearth/internal/readaudit"
)

// serveFiles runs a method on the files tree.
func (h *Handler) serveFiles(req *request) {
	var err error
	switch req.r.Method {
	case "PROPFIND":
		err = h.propfind(req)
	case "REPORT":
		err = h.report(req)
	case http.MethodGet, http.MethodHead:
		err = h.get(req)
	default:
		// Everything else changes something: the If header first.
		var tokens []string
		tokens, err = h.evalIf(req)
		if err == nil {
			err = h.change(req, tokens)
		}
	}
	if err != nil {
		h.fail(req.w, req.r, mapErr(req.r.Method, err))
	}
}

// unchanged judges the conditions a client puts on the file it means to
// change: If-Match, and without one If-Unmodified-Since (RFC 9110 13.2.2).
// The etag returned is the one If-Match was judged on, for the operation
// to hold to; "" without If-Match. (PUT gives If-Match and If-None-Match
// to the write, which judges them under its hold.)
func (h *Handler) unchanged(req *request) (string, error) {
	match, since := req.r.Header.Get("If-Match"), req.r.Header.Get("If-Unmodified-Since")
	if match == "" && since == "" {
		return "", nil
	}
	n, err := h.files.Stat(req.ctx, req.u, req.path)
	if err != nil && !errors.Is(err, files.ErrNotFound) {
		return "", err
	}
	if match != "" {
		if err != nil || !etagMatches(match, n.ETag) {
			return "", files.ErrPrecondition
		}
		return n.ETag, nil
	}
	if t, perr := http.ParseTime(since); perr == nil && err == nil && n.MTime.Truncate(time.Second).After(t) {
		return "", files.ErrPrecondition
	}
	return "", nil
}

func (h *Handler) change(req *request, tokens []string) error {
	seen, err := h.unchanged(req)
	if err != nil {
		return err
	}
	switch req.r.Method {
	case "PROPPATCH":
		return h.proppatch(req, tokens)
	case http.MethodPut:
		return h.put(req, tokens)
	case "MKCOL":
		return h.mkcol(req, tokens)
	case http.MethodDelete:
		return h.delete(req, tokens, seen)
	case "COPY", "MOVE":
		return h.copyMove(req, tokens, seen)
	case "LOCK":
		return h.lock(req, tokens)
	case "UNLOCK":
		return h.unlock(req)
	}
	req.w.Header().Set("Allow", allowed)
	return fault.New(405, "method_not_allowed", "Method not allowed")
}

// mapErr gives the file system's refusals the status each WebDAV method
// is expected to answer with.
func mapErr(method string, err error) error {
	switch {
	case errors.Is(err, files.ErrExists) && method == "MKCOL":
		return fault.New(405, "exists", "Something is already there")
	case errors.Is(err, files.ErrExists):
		return fault.New(412, "exists", "The destination exists")
	case errors.Is(err, files.ErrIsDir) && method == http.MethodPut:
		return fault.New(405, "is_folder", "That is a folder")
	case errors.Is(err, files.ErrNotDir):
		return fault.New(409, "conflict", "A folder in the path is a file")
	case errors.Is(err, files.ErrInvalid):
		return fault.New(400, "bad_request", "Not a valid name or path")
	case errors.Is(err, files.ErrOntoParent):
		// RFC 4918 9.8.5 and 9.9.4: the source and the destination
		// overlap.
		return fault.New(403, "forbidden", "The destination holds the source")
	case errors.Is(err, files.ErrIntoItself):
		// The sync API's 409 `into_itself`; WebDAV clients have always had
		// a 400 for it here.
		return fault.New(400, "bad_request", "A folder cannot be moved into itself")
	}
	return err
}

// parentMissing turns "not found" into 409 for methods that create
// something: the folder it would go in is missing.
func (h *Handler) parentMissing(req *request, p string, err error) error {
	if errors.Is(err, files.ErrNotFound) {
		parent := p[:strings.LastIndexByte(strings.TrimRight(p, "/"), '/')+1]
		if _, perr := h.files.Stat(req.ctx, req.u, parent); perr != nil {
			return fault.New(409, "conflict", "The folder it would go in does not exist")
		}
	}
	return err
}

// ------------------------------------------------------------------ GET --

func (h *Handler) get(req *request) error {
	n, err := h.files.Stat(req.ctx, req.u, req.path)
	if err != nil {
		return err
	}
	if n.IsDir {
		req.w.Header().Set("Allow", allowed)
		return fault.New(405, "is_folder", "A folder cannot be downloaded here")
	}
	// A link that hides downloads, or whose maker's policy watermarks
	// what links show, gives no stored bytes here (HEAD gives none).
	if req.r.Method == http.MethodGet {
		if err := req.visit.refused(); err != nil {
			return err
		}
	}
	hd := req.w.Header()
	etag := `"` + n.ETag + `"`
	hd.Set("ETag", etag)
	hd.Set("OC-ETag", etag)
	hd.Set("OC-FileId", h.ocID(n.ID))
	hd.Set("Last-Modified", n.MTime.UTC().Format(http.TimeFormat))
	hd.Set("Accept-Ranges", "bytes")
	hd.Set("Content-Type", n.Mime)
	hd.Set("X-Content-Type-Options", "nosniff")
	// A file here may be anyone's: put into a share, or uploaded through a
	// link by a visitor. A browser sent to its address (a session cookie
	// is enough for GET, a link needs nothing) must never show it as a
	// page of Hearth's own origin, where its script would act as the
	// person signed in: it is downloaded, and if shown all the same, shown
	// in a sandbox with nothing allowed (as the API's download routes,
	// internal/httpapi files.go). Sync clients and file managers read the
	// bytes and ignore both headers.
	hd.Set("Content-Disposition", httpapi.ContentDisposition("attachment", n.Name))
	hd.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if m := req.r.Header.Get("If-None-Match"); m != "" && etagMatches(m, n.ETag) {
		req.w.WriteHeader(http.StatusNotModified)
		return nil
	}
	if m := req.r.Header.Get("If-Match"); m != "" && !etagMatches(m, n.ETag) {
		return files.ErrPrecondition
	}
	// The date counts only without an etag to judge by (RFC 9110 13.1.3): a
	// file replaced by an older one has changed.
	if t, err := http.ParseTime(req.r.Header.Get("If-Modified-Since")); err == nil && req.r.Header.Get("If-None-Match") == "" && !n.MTime.Truncate(time.Second).After(t) {
		req.w.WriteHeader(http.StatusNotModified)
		return nil
	}
	offset, length, partial, err := parseRange(req.visit.rangeOf(req.r), n.Size)
	if err != nil {
		hd.Set("Content-Range", "bytes */"+strconv.FormatInt(n.Size, 10))
		return err
	}
	if rr := req.r.Header.Get("If-Range"); partial && rr != "" && rr != etag {
		offset, length, partial = 0, n.Size, false
	}
	hd.Set("Content-Length", strconv.FormatInt(length, 10))
	if partial {
		hd.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, offset+length-1, n.Size))
	}
	if req.r.Method == http.MethodHead {
		if partial {
			req.w.WriteHeader(http.StatusPartialContent)
		}
		return nil
	}
	r, _, err := h.files.Read(req.ctx, req.u, req.path, offset, length)
	if err != nil {
		return err
	}
	defer r.Close()
	// The organisation's audit of reads (memory only; a public link's
	// visitor is nobody's read, and a HEAD reads nothing).
	if req.u.ID != 0 && !req.u.Scoped() {
		h.reads.File(req.ctx, req.u.ID, n.ID, n.Name, readaudit.Downloaded)
	}
	// Through a link, a download counts against its limit as the link's
	// page counts it; one already used up ends here.
	if err := req.visit.count(req.ctx, offset); err != nil {
		hd.Del("Content-Length")
		hd.Del("Content-Range")
		return err
	}
	if partial {
		req.w.WriteHeader(http.StatusPartialContent)
	}
	_, _ = io.Copy(req.w, r)
	return nil
}

var errRange = fault.New(416, "range", "Range not satisfiable")

// parseRange reads a single "bytes=" range; several ranges, or none, mean
// the whole file.
func parseRange(h string, size int64) (offset, length int64, partial bool, err error) {
	if h == "" || !strings.HasPrefix(h, "bytes=") || strings.Contains(h, ",") {
		return 0, size, false, nil
	}
	spec := strings.TrimSpace(strings.TrimPrefix(h, "bytes="))
	a, b, ok := strings.Cut(spec, "-")
	if !ok {
		return 0, size, false, nil
	}
	switch {
	case a == "": // the last b bytes
		n, err := strconv.ParseInt(b, 10, 64)
		if err != nil || n <= 0 {
			return 0, 0, false, errRange
		}
		if n > size {
			n = size
		}
		return size - n, n, true, nil
	default:
		start, err := strconv.ParseInt(a, 10, 64)
		if err != nil || start < 0 || start >= size {
			return 0, 0, false, errRange
		}
		end := size - 1
		if b != "" {
			if end, err = strconv.ParseInt(b, 10, 64); err != nil || end < start {
				return 0, 0, false, errRange
			}
			if end >= size {
				end = size - 1
			}
		}
		return start, end - start + 1, true, nil
	}
}

// etagMatches compares an If-Match / If-None-Match header with an etag.
func etagMatches(header, etag string) bool {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(part), "W/"))
		if part == "*" || strings.Trim(part, `"`) == etag {
			return true
		}
	}
	return false
}

func (h *Handler) ocID(id int64) string { return fmt.Sprintf("%08d%s", id, h.instanceID) }

// ------------------------------------------------------------------ PUT --

// mtimeHeader reads X-OC-Mtime (Unix seconds, maybe with a fraction),
// held to the times unixTime takes; any other value is no time at all.
func mtimeHeader(r *http.Request) time.Time {
	t, _ := unixTime(r.Header.Get("X-OC-Mtime"))
	return t
}

// keptTime says whether the storage kept the time a write asked for
// (X-OC-Mtime). One it could not keep (past what its disk holds) is not
// left as the storage made it (1901 and 2216 were seen live): the file
// takes the time it was written instead, and the client is not told the
// time was accepted, so it sets the time again its own way.
func (h *Handler) keptTime(req *request, p string, n files.Node, asked time.Time, tokens []string) (files.Node, bool) {
	if asked.IsZero() {
		return n, false
	}
	if n.MTime.Equal(asked.Truncate(time.Microsecond)) {
		return n, true
	}
	now := time.Now()
	if d, err := h.files.SetMeta(req.ctx, req.u, p, files.MetaOptions{MTime: &now, LockTokens: tokens}); err == nil {
		return d.Node, false
	}
	return n, false
}

func (h *Handler) put(req *request, tokens []string) error {
	// (A link's one file is its "/": Nextcloud writes it there.)
	if oneFile := req.visit != nil && !req.visit.link.Root.IsDir; strings.HasSuffix(req.r.URL.Path, "/") && !oneFile {
		return fault.New(405, "is_folder", "Cannot write to a folder")
	}
	if req.r.Header.Get("Content-Range") != "" {
		return fault.New(400, "bad_request", "Partial PUT is not supported")
	}
	opt := files.WriteOptions{MTime: mtimeHeader(req.r), IfMatch: req.r.Header.Get("If-Match"),
		IfNoneMatch: req.r.Header.Get("If-None-Match"), LockTokens: tokens}
	n, created, err := h.files.Write(req.ctx, req.u, req.path, req.r.Body, req.r.ContentLength, opt)
	if err != nil {
		return h.parentMissing(req, req.path, err)
	}
	n, kept := h.keptTime(req, req.path, n, opt.MTime, tokens)
	h.wrote(req, n, created, kept)
	return nil
}

// wrote answers a successful write with the headers sync clients read.
func (h *Handler) wrote(req *request, n files.Node, created, mtimeSet bool) {
	hd := req.w.Header()
	etag := `"` + n.ETag + `"`
	hd.Set("ETag", etag)
	hd.Set("OC-ETag", etag)
	hd.Set("OC-FileId", h.ocID(n.ID))
	if mtimeSet {
		hd.Set("X-OC-MTime", "accepted")
	}
	if created {
		req.w.WriteHeader(http.StatusCreated)
	} else {
		req.w.WriteHeader(http.StatusNoContent)
	}
}

// ---------------------------------------------------- MKCOL, DELETE, ... --

func (h *Handler) mkcol(req *request, tokens []string) error {
	if req.r.ContentLength > 0 || req.r.Header.Get("Transfer-Encoding") == "chunked" {
		b, _ := io.ReadAll(io.LimitReader(req.r.Body, 1))
		if len(b) > 0 {
			return fault.New(415, "unsupported", "MKCOL with a body is not supported")
		}
	}
	if err := h.checkLocks(req, tokens); err != nil {
		return err
	}
	// A person's own folder: the organisation's encryption policy holds
	// (a plain folder at the top may be refused, internal/files
	// folderpolicy.go); WebDAV cannot make an end-to-end one.
	d, err := h.files.MkdirPersonLocked(req.ctx, req.u, req.path, tokens)
	if err != nil {
		return h.parentMissing(req, req.path, err)
	}
	n := d.Node
	req.w.Header().Set("OC-FileId", h.ocID(n.ID))
	req.w.WriteHeader(http.StatusCreated)
	return nil
}

func (h *Handler) delete(req *request, tokens []string, seen string) error {
	if d := req.r.Header.Get("Depth"); d != "" && d != "infinity" {
		n, err := h.files.Stat(req.ctx, req.u, req.path)
		if err == nil && n.IsDir {
			return fault.New(400, "bad_request", "A folder is deleted with Depth: infinity")
		}
	}
	if _, err := h.files.DeleteEntry(req.ctx, req.u, req.path, files.DeleteOptions{Cond: files.Cond{IfMatch: seen}, LockTokens: tokens, KeepUnlisted: true}); err != nil {
		return err
	}
	req.w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handler) copyMove(req *request, tokens []string, seen string) error {
	dest, err := h.destination(req)
	if err != nil {
		return err
	}
	overwrite := !strings.EqualFold(strings.TrimSpace(req.r.Header.Get("Overwrite")), "F")
	copying := req.r.Method == "COPY"
	depth := req.r.Header.Get("Depth")
	if strings.Trim(dest, "/") == strings.Trim(req.path, "/") {
		return fault.New(403, "forbidden", "Source and destination are the same")
	}
	src, err := h.files.Stat(req.ctx, req.u, req.path)
	if err != nil {
		return err
	}
	if copying && src.IsDir && depth == "0" {
		// A folder copied without its contents. Never onto a folder it
		// is in: that folder would be deleted to make room (files.Copy
		// refuses the same).
		if from, err := files.CleanUserPath(req.path); err == nil {
			if to, err := files.CleanUserPath(dest); err == nil && files.Under(from, to) {
				return files.ErrOntoParent
			}
		}
		existed := false
		if _, err := h.files.Stat(req.ctx, req.u, dest); err == nil {
			if !overwrite {
				return files.ErrPrecondition
			}
			existed = true
			if _, err := h.files.DeleteEntry(req.ctx, req.u, dest, files.DeleteOptions{LockTokens: tokens, KeepUnlisted: true}); err != nil {
				return err
			}
		}
		// A new folder is held to the encryption policy, as MKCOL's is; one
		// in the place of what was there is not new.
		mkdir := h.files.MkdirPersonLocked
		if existed {
			mkdir = h.files.MkdirLocked
		}
		if _, err := mkdir(req.ctx, req.u, dest, tokens); err != nil {
			return h.parentMissing(req, dest, err)
		}
		return created(req, !existed)
	}
	if !copying && depth != "" && depth != "infinity" {
		return fault.New(400, "bad_request", "MOVE takes Depth: infinity")
	}
	var n files.Node
	var isNew bool
	if copying {
		n, isNew, err = h.files.Copy(req.ctx, req.u, req.path, dest, overwrite, tokens)
	} else {
		var d files.Done
		d, err = h.files.MoveEntry(req.ctx, req.u, req.path, dest, files.MoveOptions{Cond: files.Cond{IfMatch: seen}, Overwrite: overwrite, LockTokens: tokens})
		n, isNew = d.Node, d.Created
	}
	if err != nil {
		if errors.Is(err, files.ErrExists) {
			return files.ErrPrecondition
		}
		return h.parentMissing(req, dest, err)
	}
	if copying {
		_ = store.New(h.pool).CopyDavProps(req.ctx, store.CopyDavPropsParams{FromID: src.ID, ToID: n.ID})
	}
	req.w.Header().Set("OC-FileId", h.ocID(n.ID))
	req.w.Header().Set("OC-ETag", `"`+n.ETag+`"`)
	return created(req, isNew)
}

func created(req *request, isNew bool) error {
	if isNew {
		req.w.WriteHeader(http.StatusCreated)
	} else {
		req.w.WriteHeader(http.StatusNoContent)
	}
	return nil
}

// -------------------------------------------------------------- If header --

// ifCondition is one condition of an If header list.
type ifCondition struct {
	not   bool
	token string // a state token (lock token or another URI)
	etag  string // an entity tag, without quotes
}

// ifList is one parenthesised list, for one resource ("" = the request's).
type ifList struct {
	resource string
	conds    []ifCondition
}

// parseIf reads an If header (RFC 4918 10.4).
func parseIf(h string) ([]ifList, error) {
	var lists []ifList
	resource := ""
	s := strings.TrimSpace(h)
	for len(s) > 0 {
		switch s[0] {
		case '<':
			end := strings.IndexByte(s, '>')
			if end < 0 {
				return nil, errBadIf
			}
			resource = s[1:end]
			s = strings.TrimSpace(s[end+1:])
		case '(':
			end := strings.IndexByte(s, ')')
			if end < 0 {
				return nil, errBadIf
			}
			conds, err := parseConditions(s[1:end])
			if err != nil {
				return nil, err
			}
			lists = append(lists, ifList{resource: resource, conds: conds})
			s = strings.TrimSpace(s[end+1:])
		default:
			return nil, errBadIf
		}
	}
	if len(lists) == 0 {
		return nil, errBadIf
	}
	return lists, nil
}

func parseConditions(s string) ([]ifCondition, error) {
	var out []ifCondition
	s = strings.TrimSpace(s)
	for len(s) > 0 {
		var c ifCondition
		if strings.HasPrefix(s, "Not") {
			c.not = true
			s = strings.TrimSpace(s[3:])
		}
		switch {
		case strings.HasPrefix(s, "<"):
			end := strings.IndexByte(s, '>')
			if end < 0 {
				return nil, errBadIf
			}
			c.token, s = s[1:end], s[end+1:]
		case strings.HasPrefix(s, "["):
			end := strings.IndexByte(s, ']')
			if end < 0 {
				return nil, errBadIf
			}
			c.etag, s = strings.Trim(strings.TrimPrefix(s[1:end], "W/"), `"`), s[end+1:]
		default:
			return nil, errBadIf
		}
		out = append(out, c)
		s = strings.TrimSpace(s)
	}
	if len(out) == 0 {
		return nil, errBadIf
	}
	return out, nil
}

var errBadIf = fault.New(400, "bad_request", "The If header could not be read")

// evalIf checks the If header: at least one of its lists must hold, or the
// request fails (412). It returns the lock tokens the request submitted,
// which the file system checks against its locks.
func (h *Handler) evalIf(req *request) ([]string, error) {
	header := req.r.Header.Get("If")
	var tokens []string
	if lt := strings.Trim(strings.TrimSpace(req.r.Header.Get("Lock-Token")), "<>"); lt != "" && req.r.Method != "UNLOCK" {
		tokens = append(tokens, lt)
	}
	if header == "" {
		return tokens, nil
	}
	lists, err := parseIf(header)
	if err != nil {
		return nil, err
	}
	ok := false
	for _, l := range lists {
		path := req.path
		if l.resource != "" {
			if u, err := url.Parse(l.resource); err == nil {
				rr := *req
				rr.r = req.r.Clone(req.ctx)
				rr.r.Header.Set("Destination", u.String())
				if p, err := h.destination(&rr); err == nil {
					path = p
				}
			}
		}
		holds := true
		var node *files.Node
		for _, c := range l.conds {
			var cond bool
			if c.token != "" {
				if !c.not {
					tokens = append(tokens, c.token)
				}
				lk, _ := h.files.LockTokenOf(req.ctx, req.u, path, c.token)
				cond = lk != nil
			} else {
				if node == nil {
					if n, err := h.files.Stat(req.ctx, req.u, path); err == nil {
						node = &n
					}
				}
				cond = node != nil && node.ETag == c.etag
			}
			if c.not {
				cond = !cond
			}
			if !cond {
				holds = false
			}
		}
		if holds {
			ok = true
		}
	}
	if !ok {
		return nil, files.ErrPrecondition
	}
	return tokens, nil
}

// ---------------------------------------------------------- LOCK, UNLOCK --

// lockInfo is a LOCK request's body.
type lockInfo struct {
	shared bool
	owner  string // the owner element as it will be returned
}

func readLockInfo(r io.Reader) (*lockInfo, error) {
	data, err := io.ReadAll(io.LimitReader(r, 1<<16))
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil // a refresh
	}
	d := xml.NewDecoder(bytes.NewReader(data))
	info := &lockInfo{}
	var stack [][]xml.Attr
	sawRoot := false
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errBadXML
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth := len(stack) + 1
			if badNamespace(t.Attr) {
				return nil, errBadXML
			}
			if depth == 1 {
				if t.Name.Space != nsDAV || t.Name.Local != "lockinfo" {
					return nil, errBadXML
				}
				sawRoot = true
			}
			if t.Name.Space == nsDAV && t.Name.Local == "shared" {
				info.shared = true
			}
			if depth == 2 && t.Name.Space == nsDAV && t.Name.Local == "owner" {
				var inner struct {
					Inner string `xml:",innerxml"`
				}
				all := append(flatten(stack), t.Attr...)
				if err := d.DecodeElement(&inner, &t); err != nil || badInside(inner.Inner) {
					return nil, errBadXML
				}
				var decls strings.Builder
				seen := map[string]bool{}
				for i := len(all) - 1; i >= 0; i-- {
					a := all[i]
					switch {
					case a.Name.Space == "xmlns" && !seen[a.Name.Local]:
						seen[a.Name.Local] = true
						decls.WriteString(" xmlns:" + a.Name.Local + `="` + xmlEscape(a.Value) + `"`)
					case a.Name.Space == "" && a.Name.Local == "xmlns" && !seen[""]:
						seen[""] = true
						decls.WriteString(` xmlns="` + xmlEscape(a.Value) + `"`)
					}
				}
				info.owner = "<d:owner" + decls.String() + ">" + inner.Inner + "</d:owner>"
				continue
			}
			stack = append(stack, t.Attr)
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	if !sawRoot {
		return nil, errBadXML
	}
	return info, nil
}

// timeoutHeader reads "Second-600" or "Infinite" (the first of a list).
func timeoutHeader(h string) time.Duration {
	first, _, _ := strings.Cut(h, ",")
	first = strings.TrimSpace(first)
	if strings.HasPrefix(first, "Second-") {
		if n, err := strconv.Atoi(strings.TrimPrefix(first, "Second-")); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return files.MaxLockTime
}

func (h *Handler) lock(req *request, tokens []string) error {
	info, err := readLockInfo(req.r.Body)
	if err != nil {
		return err
	}
	timeout := timeoutHeader(req.r.Header.Get("Timeout"))
	if info == nil {
		// A refresh: the If header names the lock.
		for _, t := range tokens {
			if lk, err := h.files.RefreshLock(req.ctx, req.u, req.path, t, timeout); err == nil {
				return h.lockAnswer(req, lk, http.StatusOK)
			}
		}
		return files.ErrPrecondition
	}
	deep := req.r.Header.Get("Depth") != "0"
	status := http.StatusOK
	// Before an empty file is made for a lock that will be refused.
	if err := h.files.MayChange(req.ctx, req.u, req.path); err != nil {
		return err
	}
	n, err := h.files.Stat(req.ctx, req.u, req.path)
	if errors.Is(err, files.ErrNotFound) {
		// Locking nothing yet makes an empty file, which the client fills.
		// A file someone made meanwhile is locked as it is, never emptied.
		_, _, err := h.files.Write(req.ctx, req.u, req.path, strings.NewReader(""), 0, files.WriteOptions{IfNoneMatch: "*", LockTokens: tokens})
		if err == nil {
			status = http.StatusCreated
		} else if !errors.Is(err, files.ErrPrecondition) {
			return h.parentMissing(req, req.path, err)
		}
		deep = false
	} else if err != nil {
		return err
	} else if !n.IsDir {
		deep = false
	}
	lk, err := h.files.LockPath(req.ctx, req.u, req.path, deep, info.shared, info.owner, timeout)
	if err != nil {
		return err
	}
	return h.lockAnswer(req, lk, status)
}

func (h *Handler) lockAnswer(req *request, lk *files.Lock, status int) error {
	req.w.Header().Set("Lock-Token", "<"+lk.Token+">")
	req.w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	req.w.WriteHeader(status)
	root := req.href(req.path, strings.HasSuffix(req.r.URL.Path, "/"))
	_, err := req.w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>` + "\n<d:prop " + rootNS + "><d:lockdiscovery>" +
		activeLock(lk, root) + "</d:lockdiscovery></d:prop>"))
	return err
}

func (h *Handler) unlock(req *request) error {
	token := strings.Trim(strings.TrimSpace(req.r.Header.Get("Lock-Token")), "<>")
	if token == "" {
		return fault.New(400, "bad_request", "Lock-Token missing")
	}
	if err := h.files.UnlockPath(req.ctx, req.u, req.path, token); err != nil {
		if errors.Is(err, files.ErrPrecondition) {
			return fault.New(409, "conflict", "That lock is not on this resource")
		}
		return err
	}
	req.w.WriteHeader(http.StatusNoContent)
	return nil
}

// --------------------------------------------------------------- REPORT --

// report answers oc:filter-files (the favourites, as the sync apps ask
// for them); other reports are not supported.
func (h *Handler) report(req *request) error {
	data, err := io.ReadAll(io.LimitReader(req.r.Body, 1<<20))
	if err != nil {
		return err
	}
	if !bytes.Contains(data, []byte("filter-files")) {
		return fault.New(415, "unsupported", "This report is not supported")
	}
	if !bytes.Contains(data, []byte("favorite")) {
		return fault.New(400, "bad_request", "Only the favourite filter is supported")
	}
	props := propfindBody{}
	d := xml.NewDecoder(bytes.NewReader(data))
	depth, inProp := 0, false
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth == 2 && t.Name.Space == nsDAV && t.Name.Local == "prop" {
				inProp = true
			} else if depth == 3 && inProp {
				if err := props.ask(pname{t.Name.Space, t.Name.Local}); err != nil {
					return err
				}
			}
		case xml.EndElement:
			if depth == 2 {
				inProp = false
			}
			depth--
		}
	}
	if len(props.props) == 0 {
		props.all = true
	}
	nodes, err := h.files.Favourites(req.ctx, req.u)
	if err != nil {
		return err
	}
	info, err := h.loadInfo(req, nodes, false)
	if err != nil {
		return err
	}
	return h.writeNodes(req, nodes, info, props)
}

// checkLocks refuses a change the file system does not check itself
// (properties, a new folder) when a lock covers the path and the request
// holds none of its tokens.
func (h *Handler) checkLocks(req *request, tokens []string) error {
	locks, err := h.files.LocksOf(req.ctx, req.u, req.path)
	if err != nil {
		return err
	}
	for _, lk := range locks {
		if contains(tokens, lk.Token) {
			return nil
		}
	}
	if len(locks) > 0 {
		return files.ErrLocked
	}
	return nil
}
