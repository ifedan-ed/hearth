package mailapp

import (
	"net/http"
)

// The reading frame. A message's body is shown in an iframe loaded from
// /mail-frame, an empty page with a policy of its own: no script at all,
// inline styles allowed (newsletters are laid out with them), pictures
// only from the message itself (data: and blob: URLs the page makes from
// the message's parts) until the reader asks for remote ones, which
// /mail-frame?remote=1 allows. The web app writes the sanitised body in
// (same origin, so it can also size the frame to its content).
//
// A srcdoc frame cannot do this: it inherits the page's own policy, whose
// style-src 'self' would strip every message's styles.

const frameHTML = `<!doctype html><html><head><meta charset="utf-8"><meta name="referrer" content="no-referrer"><base target="_blank"></head><body></body></html>`

func framePolicy(remote bool) string {
	img, style, font := "img-src data: blob:", "style-src 'unsafe-inline'", "font-src data:"
	if remote {
		img, style, font = "img-src data: blob: https: http:", "style-src 'unsafe-inline' https:", "font-src data: https:"
	}
	return "default-src 'none'; script-src 'none'; " + img + "; " + style + "; " + font + "; media-src blob: data:; " +
		"form-action 'none'; base-uri 'none'; frame-ancestors 'self'"
}

// ServeFrame answers /mail-frame.
func ServeFrame(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", framePolicy(r.URL.Query().Get("remote") == "1"))
	h.Set("X-Frame-Options", "SAMEORIGIN")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write([]byte(frameHTML))
}
