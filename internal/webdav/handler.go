// Package webdav is Hearth's WebDAV server: the protocol the desktop
// and phone sync apps sync with, and that file managers (Finder,
// Windows, Nautilus, rclone) mount. It answers at the addresses those
// apps call (fixed in the apps, so they never change):
//
//	/remote.php/dav/files/<user>/...     files (the current address)
//	/remote.php/webdav/...               files (the legacy address)
//	/remote.php/dav/uploads/<user>/<id>/ chunked uploads (the sync apps')
//
// It is written over internal/files and never touches a storage backend:
// permissions, quotas, locks, versions and the virus scan are the file
// system's. Who is asking is decided in one place, authenticate.
package webdav

import (
	"context"
	"crypto/subtle"
	"errors"
	"hearth/internal/readaudit"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/auth"
	"hearth/internal/auth/session"
	"hearth/internal/config"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/httpapi"
	"hearth/internal/reqctx"
	storagedav "hearth/internal/storage/webdav"
	"hearth/internal/users"
)

// Handler serves WebDAV.
type Handler struct {
	files      *files.Service
	reads      *readaudit.Service
	auth       *auth.Service
	users      *users.Service
	pool       *pgxpool.Pool
	cfg        *config.Config
	log        *slog.Logger
	cookieName string
	// instanceID ends every oc:id (the server's own instance id, as the sync
	// apps expect), so ids from two servers never look alike.
	instanceID string
	// ext serves the rest of /remote.php/dav (calendars and contacts).
	ext Extension
}

// Extension serves part of the DAV tree beside the files: calendars and
// contacts (internal/caldav). Who asks is still decided here.
type Extension interface {
	Owns(path string) bool
	Options(w http.ResponseWriter, r *http.Request)
	Serve(w http.ResponseWriter, r *http.Request, u files.User)
}

// Extend hands the addresses x owns to x.
func (h *Handler) Extend(x Extension) { h.ext = x }

// Deps is what the Handler is built on.
type Deps struct {
	Files  *files.Service
	Auth   *auth.Service
	Users  *users.Service
	Pool   *pgxpool.Pool
	Config *config.Config
	Log    *slog.Logger
	// ReadAudit hears of every file downloaded (O6); nil: none.
	ReadAudit *readaudit.Service
}

// New makes the Handler.
func New(d Deps) *Handler {
	return &Handler{files: d.Files, auth: d.Auth, users: d.Users, pool: d.Pool, cfg: d.Config, log: d.Log, reads: d.ReadAudit,
		cookieName: httpapi.CookieName(d.Config), instanceID: InstanceID(d.Config)}
}

// InstanceID is a short id of this server, from its public address.
func InstanceID(c *config.Config) string {
	h := uint32(2166136261)
	for _, b := range []byte(c.Origin()) {
		h = (h ^ uint32(b)) * 16777619
	}
	return "oc" + strconv.FormatUint(uint64(h), 36)
}

// Mount puts the WebDAV addresses on mux (every method: PROPFIND, MKCOL
// and the rest are not methods ServeMux patterns can name).
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.Handle("/remote.php/", h)
}

// request is one WebDAV request, once it is known who asks and which tree.
type request struct {
	w    http.ResponseWriter
	r    *http.Request
	u    files.User
	ctx  context.Context
	kind string // "files" or "uploads"
	// base is the address of the tree's root ("/remote.php/dav/files/dan"),
	// path the user path inside it ("/Docs/a.txt").
	base string
	path string
	// upload: the upload id and the chunk name, for kind "uploads".
	upload string
	chunk  string
	// visit is set when the request came through a link (public.go).
	visit *visit
}

// ServeHTTP routes a request: who asks, which tree, then the method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.ext != nil && h.ext.Owns(r.URL.Path) {
		if r.Method == http.MethodOptions {
			h.ext.Options(w, r)
			return
		}
		// Calendars and contacts: an app password made for a mail program
		// opens them too (auth scope.go); files below, never.
		// Which kind of app password it was goes with the request (the
		// phone's notes are shown to a mail program's sign-in only).
		var scope string
		u, err := h.who(w, r, auth.UseCalendars, &scope)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		reqctx.SetUser(r.Context(), u.ID)
		h.ext.Serve(w, r.WithContext(auth.WithAppScope(r.Context(), scope)), u)
		return
	}
	w.Header().Set("DAV", "1, 2, 3")
	w.Header().Set("MS-Author-Via", "DAV")
	if r.Method == http.MethodOptions {
		// OPTIONS needs no account (Windows asks before it authenticates).
		w.Header().Set("Allow", allowed)
		w.Header().Set("Accept-Ranges", "bytes")
		w.WriteHeader(http.StatusOK)
		return
	}
	u, err := h.authenticate(w, r, auth.UseFiles)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	req := &request{w: w, r: r, u: u, ctx: mountCtx(r)}
	if err := h.route(req); err != nil {
		h.fail(w, r, err)
		return
	}
	switch req.kind {
	case "uploads":
		h.serveUpload(req)
	default:
		h.serveFiles(req)
	}
}

// mountCtx is the request's context, marked when it comes from external
// storage on a Hearth (another one's, or this one's): such a request
// sees this server's own storage only, never its mounts of other
// servers (files.FromMount), so a mount can never loop back into one.
func mountCtx(r *http.Request) context.Context {
	if r.Header.Get(storagedav.MountHeader) != "" {
		return files.FromMount(r.Context())
	}
	return r.Context()
}

const allowed = "OPTIONS, GET, HEAD, POST, DELETE, TRACE, PROPFIND, PROPPATCH, COPY, MOVE, LOCK, UNLOCK, PUT, MKCOL, REPORT"

var errNotHere = fault.New(404, "not_found", "Not found")

// route reads which tree a path is in. The user in the address must be the
// one signed in (another's tree is simply not there).
func (h *Handler) route(req *request) error {
	p := req.r.URL.Path
	switch {
	case p == "/remote.php/webdav" || strings.HasPrefix(p, "/remote.php/webdav/"):
		req.kind, req.base = "files", "/remote.php/webdav"
		req.path = "/" + strings.TrimPrefix(strings.TrimPrefix(p, "/remote.php/webdav"), "/")
		return nil
	case strings.HasPrefix(p, "/remote.php/dav/files/"):
		rest := strings.TrimPrefix(p, "/remote.php/dav/files/")
		name, inner, _ := strings.Cut(rest, "/")
		if !strings.EqualFold(name, req.u.Username) {
			return errNotHere
		}
		req.kind, req.base, req.path = "files", "/remote.php/dav/files/"+name, "/"+inner
		return nil
	case strings.HasPrefix(p, "/remote.php/dav/uploads/"):
		rest := strings.TrimPrefix(p, "/remote.php/dav/uploads/")
		name, inner, _ := strings.Cut(rest, "/")
		if !strings.EqualFold(name, req.u.Username) {
			return errNotHere
		}
		req.kind, req.base = "uploads", "/remote.php/dav/uploads/"+name
		inner = strings.Trim(inner, "/")
		req.upload, req.chunk, _ = strings.Cut(inner, "/")
		return nil
	}
	return errNotHere
}

var (
	errUnauthorized = fault.New(401, "unauthorized", "Sign in with your username and an app password")
	errCSRF         = fault.New(403, "csrf", "Request refused")
	// errSyncTokenHere: a sync token outside the person's files.
	errSyncTokenHere = fault.New(403, "forbidden", "A sync token does not open this")
)

// Authenticate is authenticate for the sync apps' endpoints (internal/ocs):
// one way of deciding who asks.
func (h *Handler) Authenticate(w http.ResponseWriter, r *http.Request) (files.User, error) {
	return h.authenticate(w, r, auth.UseFiles)
}

// authenticate decides who a request acts as, in one place: an app
// password over HTTP Basic (the clients), Hearth's phone app's session as
// a Bearer token, or a signed-in browser session with its CSRF token on
// anything that changes files (the web app). The
// account password itself is never accepted here (phase 0's decision: each
// device has its own revocable password). use is what the request is for
// (files, or calendars and contacts): an app password opens only what
// its scope reaches.
func (h *Handler) authenticate(w http.ResponseWriter, r *http.Request, use auth.Use) (files.User, error) {
	u, err := h.who(w, r, use, nil)
	if err == nil {
		// The request's log line names the account by its id (reqctx).
		reqctx.SetUser(r.Context(), u.ID)
	}
	return u, err
}

// who is authenticate's decision, before the request is told. scope,
// when asked for, is set to the scope of the app password that signed
// the request in (left as it is for any other sign-in).
func (h *Handler) who(w http.ResponseWriter, r *http.Request, use auth.Use, scope *string) (files.User, error) {
	ctx := r.Context()
	if name, secret, ok := r.BasicAuth(); ok {
		row, _, sc, err := h.auth.AppPasswordSignin(ctx, h.client(r), name, secret, use)
		if err != nil {
			return files.User{}, err
		}
		if scope != nil {
			*scope = sc
		}
		return files.User{ID: row.ID, Username: row.Username, Guest: row.Kind == users.KindGuest}, nil
	}
	if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && auth.IsSyncToken(token) {
		// A sync device's token (docs/sync-api.md 3.3) opens the person's
		// files here and nothing else of DAV: no uploads tree, no
		// calendars or contacts, none of the sync apps' endpoints.
		if !strings.HasPrefix(r.URL.Path, "/remote.php/dav/files/") && !strings.HasPrefix(r.URL.Path, "/remote.php/webdav") {
			return files.User{}, errSyncTokenHere
		}
		row, _, err := h.auth.SyncTokenUser(ctx, h.client(r), token)
		if err != nil {
			return files.User{}, err
		}
		return files.User{ID: row.ID, Username: row.Username, Guest: row.Kind == users.KindGuest}, nil
	}
	if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		// The phone app's session: no CSRF token, as no browser sends it
		// by itself.
		sess, err := h.auth.Sessions().GetApp(ctx, token)
		if err != nil {
			return files.User{}, err
		}
		return h.sessionUser(ctx, sess)
	}
	if c, err := r.Cookie(h.cookieName); err == nil {
		sess, err := h.auth.Sessions().GetBrowser(ctx, c.Value)
		if err != nil {
			return files.User{}, err
		}
		if sess != nil && sess.State == session.Full && changes(r.Method) && !h.csrfOK(r, sess) {
			return files.User{}, errCSRF
		}
		return h.sessionUser(ctx, sess)
	}
	return files.User{}, errUnauthorized
}

// sessionUser is the enabled account behind a full session, or
// errUnauthorized.
func (h *Handler) sessionUser(ctx context.Context, sess *session.Session) (files.User, error) {
	if sess == nil || sess.State != session.Full {
		return files.User{}, errUnauthorized
	}
	row, err := h.users.Row(ctx, sess.UserID)
	if err != nil {
		return files.User{}, err
	}
	if row == nil || row.DisabledAt != nil {
		return files.User{}, errUnauthorized
	}
	return files.User{ID: row.ID, Username: row.Username, Guest: row.Kind == users.KindGuest}, nil
}

// csrfOK: a browser's changing request carries its session's token
// (X-CSRF-Token, or the "requesttoken" header older web clients send) and
// comes from Hearth's own pages.
func (h *Handler) csrfOK(r *http.Request, sess *session.Session) bool {
	if o := r.Header.Get("Origin"); o != "" && o != h.cfg.Origin() {
		return false
	}
	tok := r.Header.Get("X-CSRF-Token")
	if tok == "" {
		tok = r.Header.Get("requesttoken")
	}
	return subtle.ConstantTimeCompare([]byte(tok), []byte(sess.CSRF)) == 1
}

func changes(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, "PROPFIND", "REPORT":
		return false
	}
	return true
}

// client is the caller's address and browser, for throttling.
func (h *Handler) client(r *http.Request) auth.Client {
	ip := httpapi.ClientIP(r, h.cfg.TrustedProxies)
	if !ip.IsValid() {
		ip = netip.IPv4Unspecified()
	}
	return auth.Client{IP: ip, UserAgent: r.UserAgent()}
}

// fail answers an error as WebDAV clients expect: a status, and for most a
// small Sabre-style XML body the sync apps show the message of.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	msg := "Internal error"
	var f *fault.Error
	if errors.As(err, &f) {
		status, msg = f.Status, f.Message
		if f.RetryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(f.RetryAfter.Seconds()+0.999)))
		}
	} else if errors.Is(err, context.Canceled) {
		return
	} else {
		h.log.ErrorContext(r.Context(), "webdav request failed", "method", r.Method, "err", err)
	}
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Basic realm="Hearth", charset="UTF-8"`)
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>` + "\n" +
			`<d:error xmlns:d="DAV:" xmlns:s="http://sabredav.org/ns"><s:exception>` + exceptionName(status) +
			`</s:exception><s:message>` + xmlEscape(msg) + `</s:message></d:error>`))
	}
}

// exceptionName is the Sabre exception the sync apps see for a status.
func exceptionName(status int) string {
	switch status {
	case 401:
		return `Sabre\DAV\Exception\NotAuthenticated`
	case 403:
		return `Sabre\DAV\Exception\Forbidden`
	case 404:
		return `Sabre\DAV\Exception\NotFound`
	case 405:
		return `Sabre\DAV\Exception\MethodNotAllowed`
	case 409:
		return `Sabre\DAV\Exception\Conflict`
	case 412:
		return `Sabre\DAV\Exception\PreconditionFailed`
	case 423:
		return `Sabre\DAV\Exception\Locked`
	case 507:
		return `Sabre\DAV\Exception\InsufficientStorage`
	}
	return `Sabre\DAV\Exception`
}

// destination reads the Destination header as a user path in the same tree.
func (h *Handler) destination(req *request) (string, error) {
	raw := req.r.Header.Get("Destination")
	if raw == "" {
		return "", fault.New(400, "bad_request", "Destination missing")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fault.New(400, "bad_request", "Bad Destination")
	}
	if u.Host != "" && !strings.EqualFold(u.Host, req.r.Host) && !strings.EqualFold(u.Host, h.cfg.PublicURL.Host) {
		return "", fault.New(502, "bad_gateway", "Destination is on another server")
	}
	p := u.Path
	switch {
	case p == req.base || strings.HasPrefix(p, req.base+"/"):
		return "/" + strings.TrimPrefix(strings.TrimPrefix(p, req.base), "/"), nil
	case strings.HasPrefix(p, "/remote.php/dav/files/"):
		rest := strings.TrimPrefix(p, "/remote.php/dav/files/")
		name, inner, _ := strings.Cut(rest, "/")
		if strings.EqualFold(name, req.u.Username) {
			return "/" + inner, nil
		}
	case strings.HasPrefix(p, "/remote.php/webdav"):
		return "/" + strings.TrimPrefix(strings.TrimPrefix(p, "/remote.php/webdav"), "/"), nil
	}
	return "", fault.New(403, "forbidden", "Destination outside your files")
}

// href is the address of a user path in the request's tree.
func (req *request) href(p string, dir bool) string {
	parts := strings.Split(strings.Trim(p, "/"), "/")
	for i, x := range parts {
		parts[i] = url.PathEscape(x)
	}
	out := req.base + "/" + strings.Join(parts, "/")
	if strings.Trim(p, "/") == "" {
		out = req.base + "/"
	} else if dir {
		out += "/"
	}
	return out
}
