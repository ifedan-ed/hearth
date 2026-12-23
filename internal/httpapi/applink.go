package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"html/template"
	"net/http"
	"path"

	"hearth/internal/appreleases"
)

// The link an operator makes for one app build (`hearth releases link`)
// and sends to people: /app-install/{token}. For an iPhone it is a page
// with an Install button, because messages and mail open only web
// addresses, not iOS's own itms-services; for any other build it is the
// file. No list, no search, nothing about the instance: the token opens
// its one build and says when it ends.

const busyLink = "Too many at once; try again in a few minutes"

var appLinkPage = template.Must(template.New("").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex, nofollow">
<title>{{.Title}}</title><style>{{.CSS}}</style></head>
<body><main><h1>{{.Title}}</h1>
{{if .Install}}<p>Version {{.Version}} ({{.Build}})</p>
<a class="btn" href="{{.Install}}">Install</a>
<p>This link ends on {{.Ends}}.</p>
{{else}}<p>{{.Text}}</p>
{{end}}</main></body></html>
`))

const appLinkCSS = `body{margin:0;min-height:100vh;display:grid;place-items:center;background:var(--bg);color:var(--text);font:16px/1.5 system-ui,sans-serif}
main{box-sizing:border-box;width:min(400px,100%);padding:32px 24px;text-align:center}
h1{margin:0 0 8px;font-size:28px;line-height:36px}
p{margin:0;color:var(--muted);text-wrap:balance}
.btn{display:flex;align-items:center;justify-content:center;min-height:48px;margin:24px 0;border-radius:4px;background:var(--accent);color:var(--accent-text);font-weight:600;text-decoration:none}
.btn:hover{background:var(--accent-hover)}
`

type appLinkView struct {
	Title, Version, Text, Ends string
	Build                      int
	Install                    template.URL
	CSS                        template.CSS
}

// linkHeaders keep a link to the people it was sent to: no cache, no
// search engine, no address passed on to another site.
func linkHeaders(h http.Header) {
	h.Set("Cache-Control", "no-store")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("Referrer-Policy", "no-referrer")
}

// installAllowed counts one request on the token's link. The token itself
// is a secret and never a key.
func (s *Server) installAllowed(r *http.Request) bool {
	if s.installLimit == nil {
		return true
	}
	sum := sha256.Sum256([]byte(r.PathValue("token")))
	ok, err := s.installLimit.Allow(r.Context(), hex.EncodeToString(sum[:16]))
	if err != nil {
		s.log.WarnContext(r.Context(), "app link limit not checked", "err", err)
		return true
	}
	return ok
}

func (s *Server) serveAppLink(w http.ResponseWriter, r *http.Request) {
	linkHeaders(w.Header())
	const ended = "This link has ended"
	if s.installTokens == nil {
		s.appLinkSays(w, r, http.StatusNotFound, appLinkView{Title: "This link does not work"})
		return
	}
	sum, ends, err := s.installTokens.Check(r.PathValue("token"))
	if errors.Is(err, appreleases.ErrExpired) {
		s.appLinkSays(w, r, http.StatusGone, appLinkView{Title: ended, Text: "Ask for a new one."})
		return
	}
	if err != nil {
		s.appLinkSays(w, r, http.StatusNotFound, appLinkView{Title: "This link does not work", Text: "Check that all of it was copied."})
		return
	}
	if !s.installAllowed(r) {
		s.appLinkSays(w, r, http.StatusTooManyRequests, appLinkView{Title: busyLink})
		return
	}
	b, err := s.releases.FindHash(sum)
	if errors.Is(err, appreleases.ErrNone) {
		// The build was taken out of the folder since.
		s.appLinkSays(w, r, http.StatusGone, appLinkView{Title: ended, Text: "Ask for a new one."})
		return
	}
	if err != nil {
		s.log.ErrorContext(r.Context(), "app releases: index", "err", err)
		s.appLinkSays(w, r, http.StatusInternalServerError, appLinkView{Title: "Something went wrong", Text: "Try again in a few minutes."})
		return
	}
	if b.Platform != appreleases.IOS {
		s.appLinkFile(w, r, b)
		return
	}
	install, err := appreleases.InstallLink(s.cfg.Origin() + installPrefix + r.PathValue("token") + "/manifest.plist")
	if err != nil {
		s.appLinkSays(w, r, http.StatusConflict, appLinkView{Title: errInstallHTTPS.Message})
		return
	}
	s.appLinkSays(w, r, http.StatusOK, appLinkView{Title: appreleases.Title(b.App), Version: b.Version, Build: b.Build,
		Install: template.URL(install), Ends: ends.Format("2 January 2006 at 15:04 UTC")}) //nolint:gosec // made here, for our own address
}

// appLinkFile hands out the build as a download under its own name.
func (s *Server) appLinkFile(w http.ResponseWriter, r *http.Request, b appreleases.Release) {
	f, err := s.releases.Open(b)
	if err != nil {
		if !errors.Is(err, appreleases.ErrNone) {
			s.log.ErrorContext(r.Context(), "app releases: open", "err", err)
		}
		s.appLinkSays(w, r, http.StatusGone, appLinkView{Title: "This link has ended", Text: "Ask for a new one."})
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", appreleases.ContentType(b.File))
	w.Header().Set("Content-Disposition", contentDisposition("attachment", path.Base(b.File)))
	http.ServeContent(w, r, path.Base(b.File), b.Date, f)
}

func (s *Server) appLinkSays(w http.ResponseWriter, r *http.Request, status int, v appLinkView) {
	css := s.theming.PageLook(r.Context()).CSS + appLinkCSS
	v.CSS = template.CSS(css) //nolint:gosec // our own stylesheet and the instance's checked colours
	var out bytes.Buffer
	if err := appLinkPage.Execute(&out, v); err != nil {
		s.log.ErrorContext(r.Context(), "app link page", "err", err)
		http.Error(w, "Something went wrong", http.StatusInternalServerError)
		return
	}
	sum := sha256.Sum256([]byte(css))
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(out.Bytes())
}
