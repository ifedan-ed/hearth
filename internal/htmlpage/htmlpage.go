// Package htmlpage is how Hearth shows an HTML page that is not its own
// (an interactive page the Copilot wrote, an .html file in Files) so that
// the page's script runs and can still never act as the person.
//
// The page is served from Hearth's address with Policy, whose sandbox
// directive gives the document an opaque origin of its own wherever it is
// opened (in the chat's or Files' frame; alone in a tab it is framed too,
// Alone): it cannot
// read Hearth's cookies or storage, its requests carry no sign-in, and
// connect-src, img-src and the rest allow nothing outside the page, so
// nothing it was shown can leave it (a page written from someone's mail
// cannot post that mail anywhere). Forms and dialogs work inside it; it
// cannot navigate the window, open others or post a form anywhere. The
// frame that shows it carries the same sandbox attribute
// (PageFrame in web/src/screens/files/Viewer.tsx), a second lock should one be dropped.
//
// The page is a served document with a header policy, not a srcdoc frame
// with a meta policy: a srcdoc frame inherits Hearth's own policy
// (style-src 'self', Trusted Types), which would stop every inline style
// and script the page has.
package htmlpage

import (
	"fmt"
	entities "html"
	"path"
	"regexp"
	"strings"
)

// Policy is the Content-Security-Policy every page is served with.
const Policy = "sandbox allow-scripts allow-forms allow-modals; default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval'; " +
	"style-src 'unsafe-inline'; img-src data: blob:; media-src data: blob:; font-src data:; connect-src 'none'; " +
	"form-action 'none'; base-uri 'none'; frame-src 'none'; worker-src 'none'; object-src 'none'; frame-ancestors 'self'"

// Headers are the response headers a page is served with, beside Policy:
// framed only by Hearth itself, never sniffed, no address sent on.
var Headers = map[string]string{
	"Content-Security-Policy": Policy,
	"X-Frame-Options":         "SAMEORIGIN",
	"X-Content-Type-Options":  "nosniff",
	"Referrer-Policy":         "no-referrer",
	"Content-Type":            "text/html; charset=utf-8",
	// Camera, microphone, places and the rest are off inside it.
	"Permissions-Policy": "camera=(), microphone=(), geolocation=(), display-capture=(), payment=(), usb=()",
}

// AlonePolicy is the policy of Alone's document: Hearth's own, which runs
// nothing and frames only Hearth's addresses.
const AlonePolicy = "default-src 'none'; frame-src 'self'; style-src 'unsafe-inline'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'"

// Alone is a document that shows the page served at src over the whole
// tab, in the frame PageFrame shows it in. A page that is the tab's own
// document could send the tab to another address, what it holds in that
// address: no policy stops a document leaving itself, but its frame's
// (frame-src) does.
func Alone(title, src string) string {
	return `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>` +
		entities.EscapeString(title) + `</title><style>html,body{margin:0;height:100%}iframe{position:fixed;inset:0;width:100%;height:100%;border:0}</style></head><body><iframe src="` +
		entities.EscapeString(src) + `" title="` + entities.EscapeString(title) + `" sandbox="allow-scripts allow-forms allow-modals" referrerpolicy="no-referrer" allow=""></iframe></body></html>`
}

// MaxSize is the largest page the Copilot makes (1 MB): a page with its
// script, styles and data inline is far smaller; one larger is a page
// that embeds what should be a file.
const MaxSize = 1 << 20

// outside finds what would load from outside the page, which Policy
// blocks; the model is told so and writes it inline instead, rather
// than the person getting a page that silently lacks its script.
var outside = []struct {
	re   *regexp.Regexp
	what string
}{
	{regexp.MustCompile(`(?i)<script\b[^>]*\bsrc\s*=`), "a script from a file or the web (<script src>)"},
	{regexp.MustCompile(`(?i)<link\b[^>]*\bhref\s*=\s*["']?\s*(https?:)?//`), "a stylesheet or font from the web (<link href>)"},
	{regexp.MustCompile(`(?i)\b(src|srcset|poster)\s*=\s*["']?\s*(https?:)?//`), "a picture or media from the web"},
	{regexp.MustCompile(`(?i)@import\b|url\(\s*["']?\s*(https?:)?//`), "CSS from the web (@import or url())"},
	{regexp.MustCompile(`(?i)<(iframe|frame|object|embed)\b`), "a frame or embedded object"},
	{regexp.MustCompile(`\b(fetch\s*\(|XMLHttpRequest|WebSocket|EventSource|navigator\.sendBeacon)`), "network requests (fetch, XMLHttpRequest, WebSocket)"},
	{regexp.MustCompile(`\b(localStorage|sessionStorage|indexedDB|document\.cookie)\b`), "storage (localStorage, sessionStorage, IndexedDB, cookies), which a sandboxed page does not have; keep state in variables"},
}

// Check refuses a page that would rely on what its sandbox blocks, in
// words the model corrects from (nil when it is self-contained).
func Check(html string) error {
	if strings.TrimSpace(html) == "" {
		return fmt.Errorf("the page is empty")
	}
	if len(html) > MaxSize {
		return fmt.Errorf("the page is larger than %d KB; keep its data small or write the data as a file", MaxSize>>10)
	}
	var found []string
	for _, o := range outside {
		if o.re.MatchString(html) {
			found = append(found, o.what)
		}
	}
	if len(found) > 0 {
		return fmt.Errorf("the page runs sandboxed with no network, so these would not work: %s. "+
			"Put every script, style, picture and font inline (data: URLs), draw charts with inline SVG or a canvas, and keep state in variables",
			strings.Join(found, "; "))
	}
	return nil
}

var (
	hasHTML     = regexp.MustCompile(`(?i)<html[\s>]`)
	hasHead     = regexp.MustCompile(`(?i)<head[^>]*>`)
	hasViewport = regexp.MustCompile(`(?i)<meta[^>]+name\s*=\s*["']?viewport`)
	hasCharset  = regexp.MustCompile(`(?i)<meta[^>]+charset`)
)

// head is what a fragment's head starts with: its encoding and its width
// on a phone (a page without it is drawn at 980 pixels and shrunk).
const head = `<meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">`

// Document makes the model's HTML a whole document: a fragment is put
// into a page titled title; a whole document gets the encoding and the
// phone's viewport if it lacks them. Nothing else is changed.
func Document(title, html string) string {
	if !hasHTML.MatchString(html) {
		return "<!doctype html>\n<html><head>" + head + "<title>" + escape(title) + "</title></head>\n<body>\n" + html + "\n</body></html>\n"
	}
	var add string
	if !hasCharset.MatchString(html) {
		add += `<meta charset="utf-8">`
	}
	if !hasViewport.MatchString(html) {
		add += `<meta name="viewport" content="width=device-width, initial-scale=1">`
	}
	if add == "" {
		return html
	}
	if loc := hasHead.FindStringIndex(html); loc != nil {
		return html[:loc[1]] + add + html[loc[1]:]
	}
	loc := hasHTML.FindStringIndex(html)
	// After <html ...>: the tag's end.
	end := strings.IndexByte(html[loc[0]:], '>') + loc[0] + 1
	return html[:end] + "<head>" + add + "</head>" + html[end:]
}

// Is says whether a file of this name is an HTML page (Files shows it in
// its page frame).
func Is(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".html", ".htm", ".xhtml":
		return true
	}
	return false
}

// escape is title text safe inside <title>.
func escape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}
