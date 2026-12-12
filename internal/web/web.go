// Package web serves the React app (web/, built by Vite into dist/ and
// carried inside the binary) and puts the first screen's data into the
// page itself: the app paints at once, without a request for who is signed
// in or what to show.
//
// Built files under /assets/ have content hashes in their names and are
// cached for a year; the page is never cached, so a deploy shows at once.
// Earlier builds' files stay served from a folder on disk, for the pages
// still open on them (keep.go).
package web

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"hearth/internal/theming"
)

//go:embed all:dist
var dist embed.FS

// Built is the app inside the binary.
func Built() fs.FS {
	sub, _ := fs.Sub(dist, "dist")
	return sub
}

// bootMarker is where index.html takes the first screen's data, and
// themeMarker where it takes the chosen theme (web/index.html).
const (
	bootMarker  = "<!--hearth:boot-->"
	themeMarker = `data-theme="system"`
	iconMarker  = `<link rel="icon" href="/favicon.svg" type="image/svg+xml" />`
	// bodyEnd is where a page's late data goes (Page.Late).
	bodyEnd = "</body>"
)

// Page is what one page is filled with: the first screen's data, the
// theming it is drawn in (nil: the built-in default theme), the chunk to
// load alongside the first page because the page opens on what it draws
// (Preload, a source path as Vite's manifest names it: Home's chosen
// layout, httpapi.HomePart, or SignedOut), and data read after the head
// has gone out (Late).
type Page struct {
	Data    any
	Theme   *theming.Effective
	Preload string
	// Late reads data the page needs but its head does not (Home's first
	// screen): it is called after everything up to </body> has been sent
	// and flushed, so the browser is already fetching the app while it
	// runs, and its answer follows in a second data element (id
	// "boot-late"). The app's script is a module, which runs only once
	// the whole page has arrived, so it always finds the data there. Nil,
	// or a nil answer, for none.
	Late func() any
}

// SignedOut is the signed-out pages' source in Vite's manifest
// (web/src/screens/signin, loaded through screens/signedOut.tsx). A page
// nobody is signed in on names it in Preload, so the sign-in page's code
// and styles download beside the first page's instead of after its
// script has run, while a signed-in person's first page carries none of
// it.
const SignedOut = "src/screens/signin/index.tsx"

// Handler serves the app.
type Handler struct {
	files fs.FS
	// before and after are index.html around bootMarker.
	before, after []byte
	boot          func(*http.Request) Page
	// preloads holds, for each lazily loaded chunk in Vite's manifest, the
	// <link> tags that fetch it and what it imports beyond the first page.
	preloads map[string]string
	// hints, when set (Hint), names the Link header values a page sends
	// ahead of itself.
	hints func(*http.Request) []string
	// kept, when set (Kept), holds earlier builds' files under assets/,
	// named without that prefix (keep.go).
	kept fs.FS
	// build names this build (buildID); bootOpen is the data element's
	// opening tag with it.
	build    string
	bootOpen string
}

// FreshMark is the query mark of a page asked for because the app's code
// could not be fetched (web/src/lib/stale.ts, FRESH). Its answer tells
// the browser to forget what it cached for this site: on 2026-12-08 an
// iPhone's Safari, given 503 for some of a screen's files while the
// server restarted, went on failing to import them after the server was
// back, without asking for them again, however often the page was loaded.
const FreshMark = "_fresh"

// BuildHeader carries the web app's build on every API answer
// (MarkBuild): a page compares it with its own.
const BuildHeader = "X-Hearth-Web"

// Kept sets the folder earlier builds' files are served from (Keep.Sync's
// answer): whatever under /assets/ this build lacks is looked for there.
func (h *Handler) Kept(kept fs.FS) { h.kept = kept }

// Build names the web app's build this handler serves.
func (h *Handler) Build() string { return h.build }

// MarkBuild puts the build on every answer under prefix (the API): the
// one thing every open page keeps asking, so a page learns of a newer
// build without a request of its own.
func (h *Handler) MarkBuild(prefix string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, prefix) {
			w.Header().Set(BuildHeader, h.build)
		}
		next.ServeHTTP(w, r)
	})
}

// Hint sets the Link header values (another origin to connect to, say)
// that a page sends ahead of itself: as a 103 Early Hints answer before
// its data is read, and again on the page. hints must be quick (no
// query): it runs before everything else the page does. The Office
// editor's address connects to the engine this way, so its connection
// is open by the time the editor's frame asks for anything there.
func (h *Handler) Hint(hints func(*http.Request) []string) { h.hints = hints }

// ErrNotBuilt means dist has no index.html: the web app was not built
// before the binary (see docs/development.md, "Building").
var ErrNotBuilt = errors.New("web app not built: run npm run build in web/")

// New serves files, filling each page with boot(request).
func New(files fs.FS, boot func(*http.Request) Page) (*Handler, error) {
	index, err := fs.ReadFile(files, "index.html")
	if err != nil {
		return nil, ErrNotBuilt
	}
	before, after, ok := bytes.Cut(index, []byte(bootMarker))
	if !ok || !bytes.Contains(before, []byte(themeMarker)) || !bytes.Contains(before, []byte(iconMarker)) || !bytes.Contains(after, []byte("</head>")) {
		return nil, errors.New("web: index.html lacks the boot, theme or icon marker, or </head> after the boot marker")
	}
	preloads, err := readPreloads(files)
	if err != nil {
		return nil, err
	}
	build := buildID(files, index)
	return &Handler{files: files, before: before, after: after, boot: boot, preloads: preloads, build: build,
		bootOpen: `<script id="boot" type="application/json" data-build="` + build + `">`}, nil
}

// manifestEntry is one chunk in Vite's build manifest (.vite/manifest.json).
type manifestEntry struct {
	File           string   `json:"file"`
	Imports        []string `json:"imports"`
	CSS            []string `json:"css"`
	IsEntry        bool     `json:"isEntry"`
	IsDynamicEntry bool     `json:"isDynamicEntry"`
}

// readPreloads turns Vite's manifest into preload tags for each lazily
// loaded chunk: the chunk, the chunks it imports statically that the first
// page does not already load, and their styles. A build without a
// manifest (the tests' stand-in files) has none.
func readPreloads(files fs.FS) (map[string]string, error) {
	raw, err := fs.ReadFile(files, ".vite/manifest.json")
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	var m map[string]manifestEntry
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("web: Vite's manifest: %w", err)
	}
	// What the first page loads already: the entries and their imports.
	first := map[string]bool{}
	var mark func(key string)
	mark = func(key string) {
		if first[key] {
			return
		}
		first[key] = true
		for _, k := range m[key].Imports {
			mark(k)
		}
	}
	for key, e := range m {
		if e.IsEntry {
			mark(key)
		}
	}
	out := map[string]string{}
	for key, e := range m {
		if !e.IsDynamicEntry {
			continue
		}
		var b strings.Builder
		seen := map[string]bool{}
		var add func(key string)
		add = func(key string) {
			if seen[key] || first[key] {
				return
			}
			seen[key] = true
			e := m[key]
			b.WriteString(`<link rel="modulepreload" crossorigin href="/` + html.EscapeString(e.File) + `" />`)
			for _, c := range e.CSS {
				b.WriteString(`<link rel="preload" as="style" crossorigin href="/` + html.EscapeString(c) + `" />`)
			}
			for _, k := range e.Imports {
				add(k)
			}
		}
		add(key)
		out[key] = b.String()
	}
	return out, nil
}

// ServeHTTP answers GET and HEAD for everything outside the API.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name != "" && name != "index.html" {
		if f, err := fs.Stat(h.files, name); err == nil && !f.IsDir() {
			if strings.HasPrefix(name, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "public, max-age=3600")
			}
			http.ServeFileFS(w, r, h.files, name)
			return
		}
		// A file of an earlier build, for a page opened before the deploy.
		if rel, ok := strings.CutPrefix(name, "assets/"); ok && h.kept != nil {
			if f, err := fs.Stat(h.kept, rel); err == nil && f.Mode().IsRegular() {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				http.ServeFileFS(w, r, h.kept, rel)
				return
			}
		}
		// A missing file the app would ask for (a bundle, a top-level icon)
		// is a 404; any other address is one of the app's pages, even
		// when it ends in a name with a dot (a task's /tasks/t/1/x.ics, a
		// file's path), so it reloads.
		if strings.HasPrefix(name, "assets/") || (!strings.Contains(name, "/") && path.Ext(name) != "") {
			// Never kept: the file may be there a moment later.
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
	}
	h.page(w, r)
}

// page is index.html with the data and theming filled in: the person's
// theme as attributes on <html> (light, dark, high contrast, the dyslexia
// font), the theme stylesheet when the colours differ from the built-in
// ones, and the instance's favicon. All of it arrives with the page, so
// nothing flashes.
func (h *Handler) page(w http.ResponseWriter, r *http.Request) {
	if h.hints != nil {
		if links := h.hints(r); len(links) > 0 {
			for _, l := range links {
				w.Header().Add("Link", l)
			}
			// The headers set so far go out now and again with the page.
			w.WriteHeader(http.StatusEarlyHints)
		}
	}
	p := h.boot(r)
	data, err := json.Marshal(p.Data) // escapes <, > and &: safe inside <script>
	if err != nil {
		http.Error(w, "page data failed", http.StatusInternalServerError)
		return
	}
	before := h.before
	var head string
	if t := p.Theme; t != nil {
		attrs := ""
		if themes[t.Theme] {
			attrs = `data-theme="` + t.Theme + `"`
		} else {
			attrs = themeMarker
		}
		if t.DyslexiaFont {
			attrs += ` data-font="dyslexia"`
		}
		before = bytes.Replace(before, []byte(themeMarker), []byte(attrs), 1)
		// The URLs are Hearth's own paths with hex versions (internal/theming).
		if t.StylesheetURL != "" {
			head += `<link rel="stylesheet" href="` + html.EscapeString(t.StylesheetURL) + `" />`
		}
		if t.FaviconURL != "" {
			before = bytes.Replace(before, []byte(iconMarker), []byte(`<link rel="icon" href="`+html.EscapeString(t.FaviconURL)+`" />`), 1)
		}
	}
	// What the page opens on, when it is a chunk of its own: fetched with
	// the first page, not after its script has run.
	head = h.preloads[p.Preload] + head
	// The theme stylesheet goes last in <head>, after the app's own (which
	// Vite puts there), so its tokens win at equal specificity.
	after := h.after
	if head != "" {
		after = bytes.Replace(after, []byte("</head>"), []byte(head+"</head>"), 1)
	}
	var b bytes.Buffer
	b.Grow(len(before) + len(data) + len(after) + 64)
	b.Write(before)
	b.WriteString(h.bootOpen)
	b.Write(data)
	b.WriteString(`</script>`)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Has(FreshMark) {
		w.Header().Set("Clear-Site-Data", `"cache"`)
	}
	upTo, tail, cut := bytes.Cut(after, []byte(bodyEnd))
	if p.Late == nil || !cut {
		b.Write(after)
		_, _ = w.Write(b.Bytes())
		return
	}
	// Everything before </body> goes now, so the browser has the head and
	// fetches what it links while Late reads.
	b.Write(upTo)
	_, _ = w.Write(b.Bytes())
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	if v := p.Late(); v != nil {
		// json.Marshal escapes <, > and &: safe inside <script>.
		if late, err := json.Marshal(v); err == nil {
			_, _ = w.Write([]byte(`<script id="boot-late" type="application/json">`))
			_, _ = w.Write(late)
			_, _ = w.Write([]byte(`</script>`))
		}
	}
	_, _ = w.Write([]byte(bodyEnd))
	_, _ = w.Write(tail)
}

// themes are the values data-theme may take (the person's Appearance
// choice); "system" leaves the marker as it is.
var themes = map[string]bool{"light": true, "dark": true, "light-contrast": true, "dark-contrast": true}
