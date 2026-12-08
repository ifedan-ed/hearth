package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// build is a stand-in web app whose lazily loaded chunk is named chunk.
func build(chunk, body string) fstest.MapFS {
	return fstest.MapFS{
		"index.html":                 {Data: []byte(`<html data-theme="system"><head><link rel="icon" href="/favicon.svg" type="image/svg+xml" /><!--hearth:boot--><script src="/assets/` + chunk + `"></script></head></html>`)},
		"assets/" + chunk:            {Data: []byte(body)},
		"assets/pdfjs-1/cmaps/a.bin": {Data: []byte("cmap")},
	}
}

// serve starts the handler a release serves with: its own build, and the
// kept folder brought up to date as app.Handler does at start.
func serve(t *testing.T, files fstest.MapFS, keep Keep, now time.Time) func(string) *httptest.ResponseRecorder {
	t.Helper()
	h, err := New(files, func(*http.Request) Page { return Page{} })
	if err != nil {
		t.Fatal(err)
	}
	kept, err := keep.Sync(files, now)
	if err != nil {
		t.Fatal(err)
	}
	h.Kept(kept)
	return func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
}

// A page opened on one release asks for that release's chunk after the
// next is deployed, and gets it; the page itself is the new release's.
func TestOldAssetServedAfterUpgrade(t *testing.T) {
	keep := Keep{Dir: t.TempDir(), MaxAge: 14 * 24 * time.Hour, MaxBytes: 1 << 20}
	day := time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)

	old := serve(t, build("Composer-AAAA.js", "old composer"), keep, day)
	if w := old("/assets/Composer-AAAA.js"); w.Code != 200 || w.Body.String() != "old composer" {
		t.Fatal("the release's own chunk", w.Code, w.Body)
	}

	// The deploy: a new binary whose build names the chunk otherwise.
	next := serve(t, build("Composer-BBBB.js", "new composer"), keep, day.Add(time.Hour))
	w := next("/assets/Composer-AAAA.js")
	if w.Code != 200 || w.Body.String() != "old composer" {
		t.Fatalf("the earlier release's chunk after the deploy: %d %q", w.Code, w.Body)
	}
	if cc := w.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatal("a kept file is cached as any other:", cc)
	}
	if w := next("/assets/Composer-BBBB.js"); w.Body.String() != "new composer" {
		t.Fatal("the new release's chunk", w.Code, w.Body)
	}
	if b := next("/mail").Body.String(); !strings.Contains(b, "Composer-BBBB.js") || strings.Contains(b, "Composer-AAAA.js") {
		t.Fatal("the page must be the new release's:", b)
	}
	// Files in folders are kept with their folders.
	if b, err := os.ReadFile(filepath.Join(keep.Dir, "pdfjs-1/cmaps/a.bin")); err != nil || string(b) != "cmap" {
		t.Fatal(err, string(b))
	}
	// What no release ever had is still missing, and never cached.
	if w := next("/assets/Composer-CCCC.js"); w.Code != 404 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("a missing file", w.Code, w.Header())
	}
	// Nothing outside the folder is reachable through it.
	if err := os.WriteFile(filepath.Join(filepath.Dir(keep.Dir), "secret.js"), []byte("no"), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := next("/assets/../secret.js"); w.Code == 200 && w.Body.String() == "no" {
		t.Fatal("left the folder")
	}

	// Two weeks after it was last a running release's, the old chunk goes.
	later := serve(t, build("Composer-BBBB.js", "new composer"), keep, day.Add(13*24*time.Hour))
	if w := later("/assets/Composer-AAAA.js"); w.Code != 200 {
		t.Fatal("removed before its time", w.Code)
	}
	later = serve(t, build("Composer-BBBB.js", "new composer"), keep, day.Add(15*24*time.Hour))
	if w := later("/assets/Composer-AAAA.js"); w.Code != 404 {
		t.Fatal("kept past its time", w.Code)
	}
	if w := later("/assets/Composer-BBBB.js"); w.Code != 200 {
		t.Fatal("the running release's own file", w.Code)
	}
}

// Past the folder's size the oldest earlier files go first; the running
// release's own never do, and a copy left half written is cleared.
func TestKeepSizeAndLeftovers(t *testing.T) {
	dir := t.TempDir()
	keep := Keep{Dir: dir, MaxAge: 14 * 24 * time.Hour, MaxBytes: 40}
	day := time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)
	big := func(c string) string { return strings.Repeat(c, 16) }

	serve(t, build("a-1.js", big("a")), keep, day)
	serve(t, build("b-2.js", big("b")), keep, day.Add(time.Hour))
	// A third release: 16 + 4 of its own, and room for one earlier chunk.
	if err := os.WriteFile(filepath.Join(dir, partial+"1-1-x.js"), []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := day.Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(dir, partial+"1-1-x.js"), old, old); err != nil {
		t.Fatal(err)
	}
	get := serve(t, build("c-3.js", big("c")), keep, day.Add(2*time.Hour))
	for path, want := range map[string]int{"/assets/a-1.js": 404, "/assets/b-2.js": 200, "/assets/c-3.js": 200} {
		if w := get(path); w.Code != want {
			t.Errorf("%s: %d, want %d", path, w.Code, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, partial+"1-1-x.js")); !os.IsNotExist(err) {
		t.Error("a half-written copy from an hour ago stays:", err)
	}

	// A folder that cannot be written stops the start with its name.
	if _, err := (Keep{Dir: filepath.Join(dir, "absent"), MaxAge: time.Hour, MaxBytes: 1}).Sync(build("d.js", "d"), day); err == nil || !strings.Contains(err.Error(), "absent") {
		t.Fatal("a missing folder:", err)
	}
}

// The page names its build, every API answer does, and a page asked for
// because code could not be fetched clears the browser's cache.
func TestBuildAndFreshMark(t *testing.T) {
	a, err := New(build("x-1.js", "1"), func(*http.Request) Page { return Page{} })
	if err != nil {
		t.Fatal(err)
	}
	b, _ := New(build("x-2.js", "2"), func(*http.Request) Page { return Page{} })
	if a.Build() == "" || a.Build() == b.Build() {
		t.Fatal("builds", a.Build(), b.Build())
	}
	again, _ := New(build("x-1.js", "1"), func(*http.Request) Page { return Page{} })
	if again.Build() != a.Build() {
		t.Fatal("the same build twice is two builds")
	}
	get := func(h http.Handler, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	page := get(a, "/mail")
	if !strings.Contains(page.Body.String(), `<script id="boot" type="application/json" data-build="`+a.Build()+`">`) {
		t.Fatal(page.Body)
	}
	if page.Header().Get("Clear-Site-Data") != "" {
		t.Fatal("an ordinary page clears the cache")
	}
	if fresh := get(a, "/mail?open=3&"+FreshMark+"=1"); fresh.Header().Get("Clear-Site-Data") != `"cache"` || fresh.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(fresh.Header())
	}
	api := a.MarkBuild("/api/v1/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	if w := get(api, "/api/v1/boot"); w.Header().Get(BuildHeader) != a.Build() {
		t.Fatal(w.Header())
	}
	if w := get(api, "/dav/x"); w.Header().Get(BuildHeader) != "" {
		t.Fatal("outside the API", w.Header())
	}
}

// A worker another product left in browsers is answered with a script
// (never the app's page) that removes it.
func TestRetiredWorker(t *testing.T) {
	w := httptest.NewRecorder()
	ServeRetiredWorker(w, httptest.NewRequest("GET", RetiredWorkers[0], nil))
	h := w.Header()
	if w.Code != 200 || !strings.HasPrefix(h.Get("Content-Type"), "text/javascript") || h.Get("Cache-Control") != "no-store" || h.Get("Service-Worker-Allowed") != "/" {
		t.Fatal(w.Code, h)
	}
	for _, want := range []string{"skipWaiting()", "caches.delete(", "registration.unregister()"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("the worker lacks %s", want)
		}
	}
}
