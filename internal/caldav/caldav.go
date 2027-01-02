// Package caldav is Hearth's CalDAV (RFC 4791) and CardDAV (RFC 6352)
// server, with sync-collection (RFC 6578), scheduling's inbox and outbox
// (RFC 6638), extended MKCOL (RFC 5689) and the read side of WebDAV ACL
// (RFC 3744). It answers at the addresses the sync apps and DAV clients
// look for (/remote.php/dav/...), so a phone, Thunderbird or DAVx5 finds
// its calendars and address books there:
//
//	/remote.php/dav/                                  the root
//	/remote.php/dav/principals/users/<user>/          a person
//	/remote.php/dav/calendars/<user>/<calendar>/      a calendar
//	/remote.php/dav/calendars/<user>/inbox/ /outbox/  scheduling
//	/remote.php/dav/addressbooks/users/<user>/<book>/ an address book
//
// It is a protocol layer only: what is stored, who may see it and what a
// change sets off (scheduling, reminders, live updates) is internal/pim's.
// Who asks is decided by the WebDAV handler (one authenticate for files,
// calendars and contacts), which hands requests under these addresses here.
package caldav

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/apps"
	"hearth/internal/config"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/pim"
)

// Base is where the tree starts.
const Base = "/remote.php/dav"

// Handler serves calendars and contacts over DAV.
type Handler struct {
	pim  *pim.Service
	pool *pgxpool.Pool
	q    *store.Queries
	cfg  *config.Config
	log  *slog.Logger
	apps Apps
}

// Apps says which apps are switched off (internal/appswitch): with Tasks
// off and Calendar on, lists that hold tasks only are left out here. The
// addresses of a whole app that is off never reach this handler.
type Apps interface {
	Off(ctx context.Context, id string) bool
}

// off says whether a collection's app is switched off.
func (h *Handler) off(ctx context.Context, c pim.Collection) bool {
	return h.apps != nil && h.apps.Off(ctx, apps.OfCollection(c.Kind == pim.KindAddressBook, len(c.Components) == 0 || c.Has(pim.CompEvent)))
}

// Deps is what the Handler is built from.
type Deps struct {
	PIM    *pim.Service
	Pool   *pgxpool.Pool
	Config *config.Config
	Log    *slog.Logger
	// Apps: nil, every app is on.
	Apps Apps
}

// New makes the Handler.
func New(d Deps) *Handler {
	return &Handler{pim: d.PIM, pool: d.Pool, q: store.New(d.Pool), cfg: d.Config, log: d.Log, apps: d.Apps}
}

// Owns says whether a path is this server's (the WebDAV handler asks).
func (h *Handler) Owns(p string) bool {
	if p == Base || p == Base+"/" {
		return true
	}
	for _, x := range []string{"/principals", "/calendars", "/addressbooks"} {
		if p == Base+x || strings.HasPrefix(p, Base+x+"/") {
			return true
		}
	}
	return false
}

// davHeader is what the DAV response header says this server does.
const davHeader = "1, 3, extended-mkcol, access-control, calendarserver-principal-property-search, calendar-access, " +
	"calendar-auto-schedule, calendar-availability, calendarserver-sharing, calendarserver-subscribed, addressbook, nc-calendar-search"

const allowHeader = "OPTIONS, GET, HEAD, POST, DELETE, PROPFIND, PROPPATCH, MKCOL, MKCALENDAR, PUT, MOVE, REPORT"

// Options answers OPTIONS (no account needed: clients ask first).
func (h *Handler) Options(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("DAV", davHeader)
	w.Header().Set("Allow", allowHeader)
	w.Header().Set("MS-Author-Via", "DAV")
	w.WriteHeader(http.StatusOK)
}

// kind of resource an address names.
type kind int

const (
	kRoot kind = iota
	kPrincipals
	kPrincipalUsers
	kPrincipal
	kGroupPrincipal
	kCalendars
	kCalHome
	kCal
	kCalObject
	kInbox
	kInboxItem
	kOutbox
	kBooks
	kBookUsers
	kBookHome
	kBook
	kBookObject
)

// res is a resolved address.
type res struct {
	kind kind
	href string
	// user is whose principal or home it is.
	user store.User
	// group, for a group principal.
	groupID   int64
	groupName string
	coll      pim.Collection
	// seg is the collection's segment in this person's home (its own uri,
	// or "<uri>_shared_by_<owner>" for one shared with them).
	seg string
	// obj is the resource's last segment (it may not exist yet).
	obj string
}

func (r res) isCollection() bool {
	switch r.kind {
	case kCalObject, kBookObject, kInboxItem:
		return false
	}
	return true
}

// request is one request, once it is known who asks.
type request struct {
	w   http.ResponseWriter
	r   *http.Request
	ctx context.Context
	u   pim.User
	row store.User
	// uid is the UID of a PUT's body (for the no-uid-conflict answer).
	uid string
}

// Serve handles a request for user u (authenticated by the caller).
func (h *Handler) Serve(w http.ResponseWriter, r *http.Request, fu files.User) {
	w.Header().Set("DAV", davHeader)
	row, err := h.q.GetUser(r.Context(), fu.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	req := &request{w: w, r: r, ctx: r.Context(), u: pim.UserOf(row), row: row}
	// A new account's calendar and address book exist from its first
	// request (a client may PUT into "personal" before ever listing).
	if strings.HasPrefix(r.URL.Path, Base+"/calendars/") || strings.HasPrefix(r.URL.Path, Base+"/addressbooks/") {
		if err := h.pim.EnsureDefaults(req.ctx, req.u); err != nil {
			h.fail(w, r, err)
			return
		}
	}
	if err := h.serve(req); err != nil {
		h.fail(w, r, err)
	}
}

func (h *Handler) serve(req *request) error {
	switch req.r.Method {
	case http.MethodOptions:
		h.Options(req.w, req.r)
		return nil
	case "PROPFIND":
		return h.propfind(req)
	case "REPORT":
		return h.report(req)
	case http.MethodGet, http.MethodHead:
		return h.get(req)
	case http.MethodPut:
		return h.put(req)
	case http.MethodDelete:
		return h.delete(req)
	case "MKCALENDAR":
		return h.mkcol(req, true)
	case "MKCOL":
		return h.mkcol(req, false)
	case "PROPPATCH":
		return h.proppatch(req)
	case "MOVE":
		return h.move(req)
	case http.MethodPost:
		return h.post(req)
	case "COPY", "LOCK", "UNLOCK", "ACL":
		return errNotAllowed
	}
	return errNotAllowed
}

// Refusals of the protocol layer.
var (
	errNotHere    = fault.New(404, "not_found", "Not found")
	errNotAllowed = fault.New(405, "not_allowed", "Method not allowed here")
	errForbidden  = fault.New(403, "forbidden", "Not allowed")
)

// sharedMark joins a collection's uri and its owner in a sharee's home,
// in the form CalDAV clients already know ("<uri>_shared_by_<owner>").
const sharedMark = "_shared_by_"

// segments splits a path below Base. The path is unescaped already, as
// url.URL's Path is: unescaped again, a name holding "%" became another.
func segments(p string) ([]string, bool) {
	rest := strings.Trim(strings.TrimPrefix(p, Base), "/")
	if rest == "" {
		return nil, true
	}
	parts := strings.Split(rest, "/")
	for _, x := range parts {
		if x == "" || x == "." || x == ".." {
			return nil, false
		}
	}
	return parts, true
}

// esc1 escapes one path segment.
func esc1(s string) string { return url.PathEscape(s) }

// Address builders.
func principalHref(user string) string { return Base + "/principals/users/" + esc1(user) + "/" }
func groupHref(group string) string    { return Base + "/principals/groups/" + esc1(group) + "/" }
func calHomeHref(user string) string   { return Base + "/calendars/" + esc1(user) + "/" }
func bookHomeHref(user string) string  { return Base + "/addressbooks/users/" + esc1(user) + "/" }

// segOf is a collection's segment in u's home.
func segOf(u pim.User, c pim.Collection) string {
	if c.OwnerID == u.ID {
		return c.URI
	}
	return c.URI + sharedMark + c.OwnerName
}

func collHref(u pim.User, c pim.Collection) string {
	if c.Kind == pim.KindAddressBook {
		return bookHomeHref(u.Username) + esc1(segOf(u, c)) + "/"
	}
	return calHomeHref(u.Username) + esc1(segOf(u, c)) + "/"
}

// resolve reads what an address names. Homes are only their owner's;
// another person's principal is readable (sharing and attendees need it).
func (h *Handler) resolve(req *request, p string) (res, error) {
	parts, ok := segments(p)
	if !ok {
		return res{}, errNotHere
	}
	r := res{}
	switch {
	case len(parts) == 0:
		r.kind, r.href = kRoot, Base+"/"
		return r, nil
	case parts[0] == "principals":
		switch {
		case len(parts) == 1:
			r.kind, r.href = kPrincipals, Base+"/principals/"
		case len(parts) == 2 && parts[1] == "users":
			r.kind, r.href = kPrincipalUsers, Base+"/principals/users/"
		case len(parts) == 3 && parts[1] == "users":
			u, err := h.userNamed(req.ctx, parts[2])
			if err != nil {
				return r, err
			}
			r.kind, r.user, r.href = kPrincipal, u, principalHref(u.Username)
		case len(parts) == 3 && parts[1] == "groups":
			id, gname, err := h.groupNamed(req.ctx, parts[2])
			if err != nil {
				return r, err
			}
			r.kind, r.groupID, r.groupName, r.href = kGroupPrincipal, id, gname, groupHref(gname)
		default:
			return r, errNotHere
		}
		return r, nil
	case parts[0] == "calendars":
		if len(parts) == 1 {
			r.kind, r.href = kCalendars, Base+"/calendars/"
			return r, nil
		}
		if !strings.EqualFold(parts[1], req.u.Username) {
			return r, errNotHere
		}
		r.user, r.href = req.row, calHomeHref(req.u.Username)
		if len(parts) == 2 {
			r.kind = kCalHome
			return r, nil
		}
		switch parts[2] {
		case "inbox":
			r.kind, r.href = kInbox, r.href+"inbox/"
			if len(parts) == 4 {
				r.kind, r.obj, r.href = kInboxItem, parts[3], r.href+esc1(parts[3])
			} else if len(parts) > 4 {
				return r, errNotHere
			}
			return r, nil
		case "outbox":
			if len(parts) > 3 {
				return r, errNotHere
			}
			r.kind, r.href = kOutbox, r.href+"outbox/"
			return r, nil
		}
		c, err := h.collectionIn(req, pim.KindCalendar, parts[2])
		if err != nil {
			return r, err
		}
		r.coll, r.seg = c, parts[2]
		r.kind, r.href = kCal, r.href+esc1(parts[2])+"/"
		if len(parts) == 4 {
			r.kind, r.obj, r.href = kCalObject, parts[3], r.href+esc1(parts[3])
		} else if len(parts) > 4 {
			return r, errNotHere
		}
		return r, nil
	case parts[0] == "addressbooks":
		switch {
		case len(parts) == 1:
			r.kind, r.href = kBooks, Base+"/addressbooks/"
			return r, nil
		case parts[1] != "users":
			return r, errNotHere
		case len(parts) == 2:
			r.kind, r.href = kBookUsers, Base+"/addressbooks/users/"
			return r, nil
		}
		if !strings.EqualFold(parts[2], req.u.Username) {
			return r, errNotHere
		}
		r.user, r.href = req.row, bookHomeHref(req.u.Username)
		if len(parts) == 3 {
			r.kind = kBookHome
			return r, nil
		}
		c, err := h.collectionIn(req, pim.KindAddressBook, parts[3])
		if err != nil {
			return r, err
		}
		r.coll, r.seg = c, parts[3]
		r.kind, r.href = kBook, r.href+esc1(parts[3])+"/"
		if len(parts) == 5 {
			r.kind, r.obj, r.href = kBookObject, parts[4], r.href+esc1(parts[4])
		} else if len(parts) > 5 {
			return r, errNotHere
		}
		return r, nil
	}
	return r, errNotHere
}

// collectionIn finds a collection by its segment in the asker's home: their
// own by uri, or one shared with them as "<uri>_shared_by_<owner>".
func (h *Handler) collectionIn(req *request, k, seg string) (pim.Collection, error) {
	owner := req.u.ID
	uri := seg
	if i := strings.LastIndex(seg, sharedMark); i > 0 {
		o, err := h.userNamed(req.ctx, seg[i+len(sharedMark):])
		if err == nil && o.ID != req.u.ID {
			owner, uri = o.ID, seg[:i]
		}
	}
	c, err := h.pim.CollectionAt(req.ctx, req.u, owner, k, uri)
	if errors.Is(err, pim.ErrNotFound) {
		return c, errNotHere
	}
	if err == nil && h.off(req.ctx, c) {
		return c, pim.ErrForbidden
	}
	return c, err
}

// userNamed finds an enabled account by username (exactly, any case).
func (h *Handler) userNamed(ctx context.Context, n string) (store.User, error) {
	u, err := h.q.FindUserByLogin(ctx, n)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!strings.EqualFold(u.Username, n) || u.DisabledAt != nil)) {
		return store.User{}, errNotHere
	}
	return u, err
}

// groupNamed finds a group by name (or id).
func (h *Handler) groupNamed(ctx context.Context, n string) (int64, string, error) {
	groups, err := h.q.ListGroups(ctx)
	if err != nil {
		return 0, "", err
	}
	for _, g := range groups {
		if strings.EqualFold(g.Name, n) || strconv.FormatInt(g.ID, 10) == n {
			return g.ID, g.Name, nil
		}
	}
	return 0, "", errNotHere
}

// fail answers an error: the status, and the Sabre-style body the sync apps
// read (or the RFC precondition element when there is one).
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	var pe *precondition
	if errors.As(err, &pe) {
		writeError(w, r, pe.status, pe.body)
		return
	}
	status, msg := 500, "Internal error"
	var f *fault.Error
	switch {
	case errors.As(err, &f):
		status, msg = f.Status, f.Message
	case errors.Is(err, context.Canceled):
		return
	default:
		h.log.ErrorContext(r.Context(), "dav request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Basic realm="Hearth", charset="UTF-8"`)
	}
	writeError(w, r, status, `<s:exception>`+exception(status)+`</s:exception><s:message>`+esc(msg)+`</s:message>`)
}

func writeError(w http.ResponseWriter, r *http.Request, status int, inner string) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>` + "\n<d:error " + rootNS + ">" + inner + "</d:error>"))
	}
}

func exception(status int) string {
	switch status {
	case 400:
		return `Sabre\DAV\Exception\BadRequest`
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
	case 413:
		return `Sabre\DAV\Exception\RequestedRangeNotSatisfiable`
	case 415:
		return `Sabre\DAV\Exception\UnsupportedMediaType`
	}
	return `Sabre\DAV\Exception`
}

// precondition is an RFC-named refusal: its status and the element that
// says which rule failed (e.g. <cal:valid-calendar-data/>).
type precondition struct {
	status int
	body   string
}

func (p *precondition) Error() string { return "precondition " + p.body }

func pre(status int, body string) error { return &precondition{status: status, body: body} }

// needPrivileges is the 403 body for a write to a read-only share.
func needPrivileges(href, priv string) error {
	return pre(403, `<d:need-privileges><d:resource>`+hrefEl(href)+`<d:privilege><d:`+priv+`/></d:privilege></d:resource></d:need-privileges>`)
}
