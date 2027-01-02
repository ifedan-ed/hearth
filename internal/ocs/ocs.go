// Package ocs answers the addresses the desktop and phone sync apps call
// besides WebDAV (the OCS API, status.php, the login flow), in the shapes
// they parse: the server status, the
// capabilities, the signed-in person, the login flow that hands a device
// its own app password, notifications and avatars.
//
// Only what the apps need to sync files is here. The sharing API
// (/ocs/v*.php/apps/files_sharing/...) is internal/shares'.
package ocs

import (
	"encoding/json"
	"encoding/xml"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/auth"
	"hearth/internal/config"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/theming"
	"hearth/internal/users"
)

// Version is the server version Hearth reports in status.php and the
// capabilities: the sync apps read it to choose their protocol, and this
// one is current enough that they use chunked upload v2 and the login
// flow v2, and accept the server.
const (
	Version       = "29.0.0.0"
	VersionString = "29.0.0"
)

// MaxChunkSize is the chunk size the apps are told to use at most: 50 MiB,
// under the 100 MB a request may carry through common proxies (Cloudflare),
// and large enough that a big file takes few requests.
const MaxChunkSize = 50 << 20

// Handler serves the addresses.
type Handler struct {
	cfg   *config.Config
	auth  *auth.Service
	users *users.Service
	files *files.Service
	kv    valkey.Client
	log   *slog.Logger
	// authenticate is the WebDAV handler's: one way of deciding who asks.
	authenticate func(http.ResponseWriter, *http.Request) (files.User, error)
	cookieName   string
	theming      *theming.Service
}

// Deps is what the Handler is built on.
type Deps struct {
	Config       *config.Config
	Auth         *auth.Service
	Users        *users.Service
	Files        *files.Service
	KV           valkey.Client
	Log          *slog.Logger
	Authenticate func(http.ResponseWriter, *http.Request) (files.User, error)
	CookieName   string
	// Theming gives the capabilities' theming block (the apps tint
	// themselves from it) and the login page's colours.
	Theming *theming.Service
}

// New makes the Handler.
func New(d Deps) *Handler {
	return &Handler{cfg: d.Config, auth: d.Auth, users: d.Users, files: d.Files, kv: d.KV, log: d.Log,
		authenticate: d.Authenticate, cookieName: d.CookieName, theming: d.Theming}
}

// Mount puts the addresses on mux.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /status.php", h.status)
	for _, v := range []string{"v1", "v2"} {
		mux.HandleFunc("GET /ocs/"+v+".php/cloud/capabilities", h.capabilities)
		mux.HandleFunc("GET /ocs/"+v+".php/cloud/user", h.user)
		mux.HandleFunc("GET /ocs/"+v+".php/cloud/users/{id}", h.user)
		mux.HandleFunc("GET /ocs/"+v+".php/apps/notifications/api/v2/notifications", h.notifications)
		mux.HandleFunc("GET /ocs/"+v+".php/apps/notifications/api/v1/notifications", h.notifications)
		// /ocs/<v>.php/apps/files_sharing/... is mounted by internal/shares.
	}
	for _, prefix := range []string{"", "/index.php"} {
		mux.HandleFunc("POST "+prefix+"/login/v2", h.flowStart)
		mux.HandleFunc("POST "+prefix+"/login/v2/poll", h.flowPoll)
		mux.HandleFunc("GET "+prefix+"/login/v2/flow/{token}", h.flowPage)
		mux.HandleFunc("POST "+prefix+"/login/v2/flow/{token}", h.flowGrant)
		mux.HandleFunc("GET "+prefix+"/avatar/{user}/{size}", h.avatar)
	}
	mux.HandleFunc("GET /login/v2/flow.css", h.flowStyle)
	// CalDAV and CardDAV discovery (RFC 6764): a redirect to the DAV root
	// for every method (clients PROPFIND it).
	toDAV := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/remote.php/dav/")
		w.WriteHeader(http.StatusMovedPermanently)
	}
	mux.HandleFunc("/.well-known/caldav", toDAV)
	mux.HandleFunc("/.well-known/carddav", toDAV)
}

// status is /status.php: the first thing every app asks.
func (h *Handler) status(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"installed": true, "maintenance": false, "needsDbUpgrade": false, "version": Version,
		"versionstring": VersionString, "edition": "", "productname": "Hearth", "extendedSupport": false,
	})
}

// capabilities is what the apps may use: chunked upload v2, versions,
// trash, and the WebDAV root.
func (h *Handler) capabilities(w http.ResponseWriter, r *http.Request) {
	data := map[string]any{
		"version": map[string]any{"major": 29, "minor": 0, "micro": 0, "string": VersionString, "edition": "", "extendedSupport": false},
		"capabilities": map[string]any{
			"core": map[string]any{"pollinterval": 60, "webdav-root": "remote.php/webdav", "reference-api": false},
			"dav":  map[string]any{"chunking": "1.0"},
			"files": map[string]any{
				"bigfilechunking": true, "undelete": true, "versioning": true, "version_labeling": true,
				"blacklisted_files": []string{".htaccess"}, "forbidden_filenames": []string{".htaccess"},
				"forbidden_filename_characters": []string{"/", "\\"},
				"chunked_upload":                map[string]any{"max_size": MaxChunkSize, "max_parallel_count": 5},
			},
			"files_sharing": map[string]any{"api_enabled": true, "resharing": true, "group_sharing": true,
				"default_permissions": 31, "user": map[string]any{"send_mail": false, "expire_date": map[string]any{"enabled": true}},
				"public": map[string]any{"enabled": true, "upload": true, "password": map[string]any{"enforced": false},
					"expire_date": map[string]any{"enabled": false}, "send_mail": false}},
		},
	}
	if h.theming != nil {
		if e, err := h.theming.Effective(r.Context(), 0); err == nil {
			data["capabilities"].(map[string]any)["theming"] = theming.Capabilities(e, h.cfg.Origin())
		} else {
			h.log.ErrorContext(r.Context(), "theming for capabilities failed", "err", err)
		}
	}
	h.ocs(w, r, data)
}

// user is the signed-in person, with their quota.
func (h *Handler) user(w http.ResponseWriter, r *http.Request) {
	u, err := h.authenticate(w, r)
	if err != nil {
		status, msg := h.unsigned(w, r, err)
		h.ocsError(w, r, status, msg)
		return
	}
	if id := r.PathValue("id"); id != "" && !strings.EqualFold(id, u.Username) {
		h.ocsError(w, r, http.StatusNotFound, "User does not exist")
		return
	}
	row, err := h.users.Get(r.Context(), u.ID)
	if err != nil {
		h.ocsError(w, r, http.StatusInternalServerError, "error")
		return
	}
	q, err := h.files.QuotaOf(r.Context(), u)
	if err != nil {
		h.ocsError(w, r, http.StatusInternalServerError, "error")
		return
	}
	quota := map[string]any{"used": q.Used, "quota": -3, "free": -3, "total": -3, "relative": 0}
	if q.Limit >= 0 {
		rel := 0.0
		if q.Limit > 0 {
			rel = float64(q.Used) * 100 / float64(q.Limit)
		}
		quota = map[string]any{"used": q.Used, "quota": q.Limit, "free": max(q.Limit-q.Used, 0), "total": q.Limit, "relative": rel}
	}
	groups := []string{}
	for _, g := range row.Groups {
		groups = append(groups, g.Name)
	}
	name := row.DisplayName
	if name == "" {
		name = row.Username
	}
	h.ocs(w, r, map[string]any{
		"enabled": !row.Disabled, "id": row.Username, "display-name": name, "displayname": name, "email": row.Email,
		"quota": quota, "groups": groups, "language": "en", "locale": "", "backend": "Database", "phone": "",
		"address": "", "website": "", "twitter": "", "subadmin": []string{},
		"backendCapabilities": map[string]any{"setDisplayName": false, "setPassword": false},
	})
}

// notifications are empty for the apps: Hearth's notifications are in its
// own web app (the apps poll this; an empty answer stops them asking more).
func (h *Handler) notifications(w http.ResponseWriter, r *http.Request) {
	if _, err := h.authenticate(w, r); err != nil {
		status, msg := h.unsigned(w, r, err)
		h.ocsError(w, r, status, msg)
		return
	}
	h.ocs(w, r, []any{})
}

// unsigned is the answer to a request nobody is signed in to: 401 only when
// the sign-in itself was refused (refusal for the rest).
func (h *Handler) unsigned(w http.ResponseWriter, r *http.Request, err error) (int, string) {
	status, msg := h.refusal(w, r, err)
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return http.StatusUnauthorized, "Current user is not logged in"
	}
	return status, msg
}

// refusal is the status and words for why a request is not taken, with
// Retry-After when it says so. A failure of Hearth's own (the database
// away) is a 503 and logged: the apps try again, and never take it for a
// sign-in that ended, as they would a 401.
func (h *Handler) refusal(w http.ResponseWriter, r *http.Request, err error) (int, string) {
	f, ok := fault.As(err)
	if !ok {
		if r.Context().Err() == nil {
			h.log.ErrorContext(r.Context(), "a sync app's request failed", "path", r.URL.Path, "err", err)
		}
		return http.StatusServiceUnavailable, "Try again later"
	}
	if f.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(f.RetryAfter.Seconds()+0.999)))
	}
	return f.Status, f.Message
}

// ---------------------------------------------------------------- OCS --

// wantsJSON: format=json, or an Accept that asks for it.
func wantsJSON(r *http.Request) bool {
	return r.URL.Query().Get("format") == "json" || strings.Contains(r.Header.Get("Accept"), "application/json")
}

// ocs wraps data in the OCS envelope: v1 says status code 100, v2 200.
func (h *Handler) ocs(w http.ResponseWriter, r *http.Request, data any) {
	code := 200
	if strings.HasPrefix(r.URL.Path, "/ocs/v1.php") {
		code = 100
	}
	meta := map[string]any{"status": "ok", "statuscode": code, "message": "OK"}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, map[string]any{"ocs": map[string]any{"meta": meta, "data": data}})
		return
	}
	writeXML(w, http.StatusOK, meta, data)
}

func (h *Handler) ocsError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	meta := map[string]any{"status": "failure", "statuscode": status, "message": msg}
	httpStatus := status
	if strings.HasPrefix(r.URL.Path, "/ocs/v1.php") {
		// OCS v1 answers 200 and puts the status in the envelope, except 401.
		if status != http.StatusUnauthorized {
			httpStatus = http.StatusOK
		}
		meta["statuscode"] = map[int]int{401: 997, 404: 998}[status]
		if meta["statuscode"] == 0 {
			meta["statuscode"] = 996
		}
	}
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Basic realm="Hearth", charset="UTF-8"`)
	}
	if wantsJSON(r) {
		writeJSON(w, httpStatus, map[string]any{"ocs": map[string]any{"meta": meta, "data": []any{}}})
		return
	}
	writeXML(w, httpStatus, meta, []any{})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeXML writes the OCS envelope as XML, the format the API answers
// in unless a client asks for JSON.
func writeXML(w http.ResponseWriter, status int, meta map[string]any, data any) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(status)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?>` + "\n<ocs>")
	writeXMLValue(&b, "meta", meta)
	writeXMLValue(&b, "data", data)
	b.WriteString("</ocs>\n")
	_, _ = w.Write([]byte(b.String()))
}

// writeXMLValue writes maps as elements, lists as <element> items.
func writeXMLValue(b *strings.Builder, name string, v any) {
	b.WriteString("<" + name + ">")
	switch t := v.(type) {
	case map[string]any:
		for _, k := range sortedKeys(t) {
			writeXMLValue(b, k, t[k])
		}
	case []any:
		for _, x := range t {
			writeXMLValue(b, "element", x)
		}
	case []string:
		for _, x := range t {
			writeXMLValue(b, "element", x)
		}
	case string:
		_ = xml.EscapeText(b, []byte(t))
	default:
		// A number, true, false or null, or a type of its own that JSON
		// writes as a string.
		raw, _ := json.Marshal(t)
		var s string
		if json.Unmarshal(raw, &s) != nil || s == "" {
			s = strings.Trim(string(raw), `"`)
		}
		_ = xml.EscapeText(b, []byte(s))
	}
	b.WriteString("</" + name + ">")
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}
