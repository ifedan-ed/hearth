package appswitch

import (
	"encoding/json"
	"html/template"
	"net/http"
	"strings"

	"hearth/internal/apps"
	"hearth/internal/fault"
)

// Prefix is where the API lives (httpapi.Prefix, which imports this).
const Prefix = "/api/v1"

// Gate stands in front of every address: what belongs to an app that is
// off is refused here, whoever asks and before the app's own code runs.
// The API answers 403 with Code, a calendar program's address 403 (which
// a phone takes as "not now" and keeps what it has, where a 404 would
// have it delete the list), and a page for people outside a page that
// says it is not available. The web app's own addresses go through: the
// page says it itself, in the person's frame (web shell/NoAccess.tsx).
//
// With every app on it costs a look at the process's copy.
func (s *Service) Gate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s == nil || len(s.now(r.Context()).ids) == 0 {
			next.ServeHTTP(w, r)
			return
		}
		p := r.URL.Path
		if api, ok := strings.CutPrefix(p, Prefix); ok {
			if id := apps.OfAPI(api); s.Off(r.Context(), id) {
				refuseAPI(w, refusal(id))
				return
			}
		} else if id := apps.OfDAV(p); s.Off(r.Context(), id) {
			http.Error(w, refusal(id).Message, http.StatusForbidden)
			return
		} else if id := apps.OfPublic(p); s.Off(r.Context(), id) {
			refusePage(w, s.d.Look.Of(r.Context()).Name)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// refuseAPI answers as the API's own refusals do (httpapi apiError).
func refuseAPI(w http.ResponseWriter, f *fault.Error) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(f.Status)
	_ = json.NewEncoder(w).Encode(struct {
		Status  int    `json:"status"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}{f.Status, f.Code, f.Message})
}

// offPage is what somebody outside sees behind a link of an app that is
// off, in the style of the other public pages (internal/pim/sched). It
// names no app: the visitor was sent a link, not Hearth.
var offPage = template.Must(template.New("off").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Not available · Hearth Suite</title><link rel="stylesheet" href="/p/sched.css"><meta name="robots" content="noindex"></head>
<body><main>
<p class="brand">{{.}}</p>
<h1>This page is not available</h1>
<p class="msg">This part of Hearth is turned off on this server.</p>
</main></body></html>
`))

func refusePage(w http.ResponseWriter, site string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusForbidden)
	_ = offPage.Execute(w, site)
}
