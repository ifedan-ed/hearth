package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/textproto"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"hearth/internal/theming"
)

func TestPageAndAssets(t *testing.T) {
	files := fstest.MapFS{
		"index.html":      {Data: []byte(`<html data-theme="system"><head><link rel="icon" href="/favicon.svg" type="image/svg+xml" /><!--hearth:boot--><link rel="stylesheet" href="/assets/app.css"></head></html>`)},
		"assets/app-1.js": {Data: []byte("js")},
		"favicon.svg":     {Data: []byte("<svg/>")},
	}
	var theme *theming.Effective
	h, err := New(files, func(*http.Request) Page { return Page{Data: map[string]string{"x": "</script><b>"}, Theme: theme} })
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	// The default theme: nothing added to the page.
	page := get("/teams/5")
	body := page.Body.String()
	if !strings.Contains(body, `data-theme="system"`) || strings.Contains(body, "theming") || !strings.Contains(body, `<script id="boot" type="application/json" data-build="`) {
		t.Fatal(body)
	}
	if strings.Contains(body, "</script><b>") {
		t.Fatal("boot data not escaped")
	}
	if page.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("page cacheable")
	}
	// A person's theme, colours and favicon arrive with the page.
	theme = &theming.Effective{Theme: "dark-contrast", DyslexiaFont: true, StylesheetURL: "/api/v1/theming/theme.css?v=ab12", FaviconURL: "/api/v1/theming/images/favicon?v=cd34"}
	body = get("/").Body.String()
	// The theme stylesheet after the app's, so its tokens win.
	for _, want := range []string{`data-theme="dark-contrast" data-font="dyslexia"`, `/assets/app.css"><link rel="stylesheet" href="/api/v1/theming/theme.css?v=ab12" /></head>`, `<link rel="icon" href="/api/v1/theming/images/favicon?v=cd34" />`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %s in %s", want, body)
		}
	}
	// Only known themes become attributes.
	theme = &theming.Effective{Theme: `"><script>`}
	if b := get("/x").Body.String(); strings.Contains(b, "<script>\"") || !strings.Contains(b, `data-theme="system"`) {
		t.Fatal("theme injected", b)
	}
	if w := get("/assets/app-1.js"); w.Body.String() != "js" || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatal("asset", w.Code, w.Header())
	}
	if w := get("/assets/missing.js"); w.Code != 404 {
		t.Fatal("missing asset", w.Code)
	}
	if w := get("/missing.png"); w.Code != 404 {
		t.Fatal("missing top-level file", w.Code)
	}
	// An app address ending in a name with a dot is the app's page.
	if w := get("/tasks/t/1/abc-123.ics"); w.Code != 200 || !strings.Contains(w.Body.String(), "data-theme") {
		t.Fatal("task address", w.Code)
	}
}

func TestNotBuilt(t *testing.T) {
	if _, err := New(fstest.MapFS{}, nil); err != ErrNotBuilt {
		t.Fatal(err)
	}
}

// TestPreload: a page that names a lazily loaded chunk gets it,
// the chunks it imports beyond the first page, and its styles as
// preloads; what the first page loads already is not repeated, and a
// page that names nothing gets nothing.
func TestPreload(t *testing.T) {
	manifest := `{
	  "index.html": {"file": "assets/index-1.js", "isEntry": true, "imports": ["_client-1.js"]},
	  "_client-1.js": {"file": "assets/client-1.js"},
	  "_data-1.js": {"file": "assets/data-1.js", "imports": ["_client-1.js"]},
	  "src/home/files/home-files.ts": {"file": "assets/widgets-1.js", "isDynamicEntry": true, "imports": ["index.html", "_client-1.js", "_data-1.js"], "css": ["assets/widgets-1.css"]}
	}`
	files := fstest.MapFS{
		"index.html":          {Data: []byte(`<html data-theme="system"><head><link rel="icon" href="/favicon.svg" type="image/svg+xml" /><!--hearth:boot--></head></html>`)},
		".vite/manifest.json": {Data: []byte(manifest)},
	}
	preload := ""
	h, err := New(files, func(*http.Request) Page { return Page{Data: 1, Preload: preload} })
	if err != nil {
		t.Fatal(err)
	}
	get := func() string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		return w.Body.String()
	}
	if b := get(); strings.Contains(b, "preload") {
		t.Fatalf("a page naming nothing preloads: %s", b)
	}
	preload = "src/home/files/home-files.ts"
	b := get()
	for _, want := range []string{`<link rel="modulepreload" crossorigin href="/assets/widgets-1.js" />`, `<link rel="preload" as="style" crossorigin href="/assets/widgets-1.css" />`, `href="/assets/data-1.js"`} {
		if !strings.Contains(b, want) {
			t.Fatalf("missing %s in %s", want, b)
		}
	}
	if strings.Contains(b, "client-1.js") || strings.Contains(b, "index-1.js") {
		t.Fatalf("the first page's own chunks preloaded again: %s", b)
	}
}

// Late data follows the page's head in its own element, before </body>;
// a page without any is sent whole and unflushed, and a nil answer adds
// nothing.
func TestLateData(t *testing.T) {
	files := fstest.MapFS{"index.html": {Data: []byte(`<html data-theme="system"><head><link rel="icon" href="/favicon.svg" type="image/svg+xml" /><!--hearth:boot--></head><body><div id="root"></div></body></html>`)}}
	var late func() any
	h, err := New(files, func(*http.Request) Page { return Page{Data: 1, Late: late} })
	if err != nil {
		t.Fatal(err)
	}
	get := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		return w
	}
	if w := get(); strings.Contains(w.Body.String(), "boot-late") || w.Flushed {
		t.Fatalf("a page without late data: %s", w.Body)
	}
	late = func() any { return map[string]string{"x": "</script>"} }
	w := get()
	body := w.Body.String()
	if !w.Flushed || !strings.HasSuffix(body, `<div id="root"></div><script id="boot-late" type="application/json">{"x":"\u003c/script\u003e"}</script></body></html>`) {
		t.Fatalf("late data: flushed %v, %s", w.Flushed, body)
	}
	late = func() any { return nil }
	if body := get().Body.String(); strings.Contains(body, "boot-late") || !strings.HasSuffix(body, "</body></html>") {
		t.Fatalf("no late answer: %s", body)
	}
}

// TestHint: a page with hints sends them as 103 Early Hints before its
// data is read, and again on the page; a page without sends no 103.
func TestHint(t *testing.T) {
	files := fstest.MapFS{"index.html": {Data: []byte(`<html data-theme="system"><head><link rel="icon" href="/favicon.svg" type="image/svg+xml" /><!--hearth:boot--></head><body></body></html>`)}}
	var order []string
	h, err := New(files, func(*http.Request) Page { order = append(order, "boot"); return Page{Data: 1} })
	if err != nil {
		t.Fatal(err)
	}
	const link = "<https://office.example>; rel=preconnect"
	h.Hint(func(r *http.Request) []string {
		if strings.HasPrefix(r.URL.Path, "/office/") {
			return []string{link}
		}
		return nil
	})
	// The order on the server: the 103 before the page's data.
	w := &orderWriter{ResponseRecorder: httptest.NewRecorder(), order: &order}
	h.ServeHTTP(w, httptest.NewRequest("GET", "/office/7", nil))
	if strings.Join(order, " ") != "103 boot" {
		t.Fatalf("order %q", order)
	}
	// On the wire: the hint as a 103, then on the page.
	srv := httptest.NewServer(h)
	defer srv.Close()
	get := func(path string) (early []string, final *http.Response) {
		trace := &httptrace.ClientTrace{Got1xxResponse: func(code int, hdr textproto.MIMEHeader) error {
			if code == http.StatusEarlyHints {
				early = append(early, hdr.Values("Link")...)
			}
			return nil
		}}
		req, _ := http.NewRequestWithContext(httptrace.WithClientTrace(context.Background(), trace), "GET", srv.URL+path, nil)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return early, resp
	}
	early, resp := get("/office/7")
	if len(early) != 1 || early[0] != link || resp.StatusCode != 200 || resp.Header.Get("Link") != link {
		t.Fatalf("office page: early %q, status %d, link %q", early, resp.StatusCode, resp.Header.Get("Link"))
	}
	early, resp = get("/files")
	if len(early) != 0 || resp.Header.Get("Link") != "" || resp.StatusCode != 200 {
		t.Fatalf("files page: early %q, link %q", early, resp.Header.Get("Link"))
	}
}

// orderWriter notes informational answers in order beside other events.
type orderWriter struct {
	*httptest.ResponseRecorder
	order *[]string
}

func (w *orderWriter) WriteHeader(code int) {
	if code < 200 {
		*w.order = append(*w.order, strconv.Itoa(code))
		return
	}
	w.ResponseRecorder.WriteHeader(code)
}
