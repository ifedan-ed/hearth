package httpapi_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/files"
)

// raw sends a request with a raw body and headers, returning the response.
func (c *client) raw(method, path string, body io.Reader, hdr map[string]string) (*http.Response, []byte) {
	c.e.t.Helper()
	req, _ := http.NewRequest(method, c.e.base+path, body)
	if method != http.MethodGet {
		req.Header.Set("Origin", c.origin)
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if c.basic != nil {
		req.SetBasicAuth(c.basic[0], c.basic[1])
	}
	res, err := c.hc.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, b
}

func q(p string) string { return url.QueryEscape(p) }

func (c *client) put(p, body string) resp {
	c.e.t.Helper()
	res, b := c.raw("PUT", "/api/v1/files/content?path="+q(p), strings.NewReader(body), nil)
	return resp{status: res.StatusCode, raw: b}
}

// A tab can receive the event before the write response. Both identify
// the same version, including when two saves happen close together.
func TestFileEventVersion(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	const path = "/api/v1/files/content?path=/drawing.ink.svg"
	created := must(t, c.do("PUT", path, []byte("first")), 200)
	last := created.body["etag"].(string)
	lines, stop := openStream(t, c)
	defer stop()
	waitFor(t, lines, "event: hello")
	for _, body := range []string{"second", "third"} {
		saved := must(t, c.do("PUT", path, []byte(body)), 200)
		line := waitFor(t, lines, `"action":"changed"`)
		var ev files.FileEvent
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Name != "drawing.ink.svg" || ev.FileID != int64(saved.body["id"].(float64)) ||
			ev.ETag == "" || ev.ETag == last || ev.ETag != saved.body["etag"] {
			t.Fatalf("unexpected file event %v after %v", ev, saved.body["etag"])
		}
		last = ev.ETag
	}
}

func TestFilesAPI(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)

	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Docs"}), 201)
	if r := c.put("/Docs/hello.txt", "hello world"); r.status != 200 {
		t.Fatalf("put: %d %s", r.status, r.raw)
	}
	l := must(t, c.do("GET", "/api/v1/files/list?path=/Docs", nil), 200)
	kids := l.body["children"].([]any)
	if len(kids) != 1 || kids[0].(map[string]any)["name"] != "hello.txt" || l.body["quota"].(map[string]any)["used"].(float64) != 11 {
		t.Fatalf("list: %s", l.raw)
	}

	// Ranges.
	res, b := c.raw("GET", "/api/v1/files/content?path="+q("/Docs/hello.txt"), nil, map[string]string{"Range": "bytes=6-"})
	if res.StatusCode != 206 || string(b) != "world" || res.Header.Get("Content-Range") != "bytes 6-10/11" {
		t.Fatalf("range: %d %q %v", res.StatusCode, b, res.Header)
	}
	res, b = c.raw("GET", "/api/v1/files/content?path="+q("/Docs/hello.txt"), nil, map[string]string{"Range": "bytes=-3"})
	if res.StatusCode != 206 || string(b) != "rld" {
		t.Fatalf("suffix range: %d %q", res.StatusCode, b)
	}
	if res, _ := c.raw("GET", "/api/v1/files/content?path="+q("/Docs/hello.txt"), nil, map[string]string{"Range": "bytes=50-"}); res.StatusCode != 416 {
		t.Fatalf("bad range: %d", res.StatusCode)
	}
	res, _ = c.raw("GET", "/api/v1/files/content?download=true&path="+q("/Docs/hello.txt"), nil, nil)
	if !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment;") || !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("headers: %v", res.Header)
	}

	// Refusing to overwrite answers "exists" so the web app can ask.
	res, _ = c.raw("PUT", "/api/v1/files/content?overwrite=false&path="+q("/Docs/hello.txt"), strings.NewReader("x"), nil)
	if res.StatusCode != 409 {
		t.Fatalf("no-overwrite: %d", res.StatusCode)
	}

	// An editor's save names the version it loaded (If-Match): it goes
	// through while the file is unchanged, makes a version, and is refused
	// with 412 once someone else changed the file, leaving their change.
	c.raw("PUT", "/api/v1/files/content?path="+q("/editor.md"), strings.NewReader("# one"), nil)
	res, _ = c.raw("GET", "/api/v1/files/content?path="+q("/editor.md"), nil, nil)
	loaded := res.Header.Get("ETag")
	res, b = c.raw("PUT", "/api/v1/files/content?path="+q("/editor.md"), strings.NewReader("# two"), map[string]string{"If-Match": loaded})
	if res.StatusCode != 200 {
		t.Fatalf("save with If-Match: %d %s", res.StatusCode, b)
	}
	if res, b := c.raw("PUT", "/api/v1/files/content?path="+q("/editor.md"), strings.NewReader("# stale"), map[string]string{"If-Match": loaded}); res.StatusCode != 412 || !strings.Contains(string(b), "changed meanwhile") {
		t.Fatalf("stale save: %d %s", res.StatusCode, b)
	}
	if _, b := c.raw("GET", "/api/v1/files/content?path="+q("/editor.md"), nil, nil); string(b) != "# two" {
		t.Fatalf("after the refused save: %q", b)
	}
	if vs := must(t, c.do("GET", "/api/v1/files/versions?path="+q("/editor.md"), nil), 200); len(vs.body["versions"].([]any)) < 1 {
		t.Fatalf("no version kept by the save: %s", vs.raw)
	}

	// Chunked and resumable.
	must(t, c.do("POST", "/api/v1/files/uploads", map[string]any{"id": "u1", "path": "/Docs/big.bin", "size": 6}), 201)
	if res, _ := c.raw("PUT", "/api/v1/files/uploads/u1/2", strings.NewReader("def"), nil); res.StatusCode != 204 {
		t.Fatalf("chunk: %d", res.StatusCode)
	}
	st := must(t, c.do("GET", "/api/v1/files/uploads/u1", nil), 200)
	if n := len(st.body["chunks"].([]any)); n != 1 {
		t.Fatalf("status: %s", st.raw)
	}
	if r := c.do("POST", "/api/v1/files/uploads/u1/finish", map[string]any{"size": 6}); r.status != 409 {
		t.Fatalf("finish with a chunk missing: %d %s", r.status, r.raw)
	}
	c.raw("PUT", "/api/v1/files/uploads/u1/1", strings.NewReader("abc"), nil)
	must(t, c.do("POST", "/api/v1/files/uploads/u1/finish", map[string]any{"size": 6, "mtime": 1700000000, "overwrite": true}), 200)
	if _, b := c.raw("GET", "/api/v1/files/content?path="+q("/Docs/big.bin"), nil, nil); string(b) != "abcdef" {
		t.Fatalf("joined %q", b)
	}

	// A file saved or fetched in ranges tells proxies not to compress it
	// (it keeps its length and its ranges); one shown in the page may be.
	for path, want := range map[string]bool{"/api/v1/files/content?download=true&path=" + q("/editor.md"): true, "/api/v1/files/content?path=" + q("/editor.md"): false} {
		res, _ := c.raw("GET", path, nil, nil)
		if got := strings.Contains(res.Header.Get("Cache-Control"), "no-transform"); got != want {
			t.Fatalf("%s: Cache-Control %q", path, res.Header.Get("Cache-Control"))
		}
	}
	if res, _ := c.raw("GET", "/api/v1/files/content?path="+q("/editor.md"), nil, map[string]string{"Range": "bytes=0-1"}); res.StatusCode != 206 || !strings.Contains(res.Header.Get("Cache-Control"), "no-transform") {
		t.Fatalf("a range: %d, Cache-Control %q", res.StatusCode, res.Header.Get("Cache-Control"))
	}

	// Chunks that say where they go (the web app's way): put together as
	// they arrive, in any order; one without its offset is refused.
	must(t, c.do("POST", "/api/v1/files/uploads?inPlace=true", map[string]any{"id": "u2", "path": "/Docs/placed.bin", "size": 6}), 201)
	if res, b := c.raw("PUT", "/api/v1/files/uploads/u2/2?offset=3", strings.NewReader("def"), nil); res.StatusCode != 204 {
		t.Fatalf("chunk with its offset: %d %s", res.StatusCode, b)
	}
	if res, _ := c.raw("PUT", "/api/v1/files/uploads/u2/1", strings.NewReader("abc"), nil); res.StatusCode != 422 {
		t.Fatalf("chunk without its offset: %d", res.StatusCode)
	}
	if r := c.do("POST", "/api/v1/files/uploads/u2/finish", map[string]any{"size": 6}); r.status != 409 {
		t.Fatalf("finish with a chunk missing: %d %s", r.status, r.raw)
	}
	c.raw("PUT", "/api/v1/files/uploads/u2/1?offset=0", strings.NewReader("abc"), nil)
	if st := must(t, c.do("GET", "/api/v1/files/uploads/u2", nil), 200); len(st.body["chunks"].([]any)) != 2 || bytes.Contains(st.raw, []byte("staged")) {
		t.Fatalf("status: %s", st.raw)
	}
	must(t, c.do("POST", "/api/v1/files/uploads/u2/finish", map[string]any{"size": 6, "overwrite": true}), 200)
	if _, b := c.raw("GET", "/api/v1/files/content?path="+q("/Docs/placed.bin"), nil, nil); string(b) != "abcdef" {
		t.Fatalf("put together %q", b)
	}
	must(t, c.do("DELETE", "/api/v1/files?path="+q("/Docs/placed.bin"), nil), 204)
	// Emptied, so the trash below holds only what it deletes itself.
	must(t, c.do("DELETE", "/api/v1/trash", nil), 204)

	// Move, copy, zip.
	must(t, c.do("POST", "/api/v1/files/move", map[string]any{"from": "/Docs/big.bin", "to": "/big.bin"}), 200)
	must(t, c.do("POST", "/api/v1/files/copy", map[string]any{"from": "/big.bin", "to": "/Docs/copy.bin"}), 200)
	if r := c.do("POST", "/api/v1/files/move", map[string]any{"from": "/big.bin", "to": "/Docs/copy.bin"}); r.status != 409 {
		t.Fatalf("move onto a file: %d", r.status)
	}
	res, b = c.raw("GET", "/api/v1/files/zip?name=all&path="+q("/Docs")+"&path="+q("/big.bin"), nil, nil)
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if res.StatusCode != 200 || err != nil || len(zr.File) != 4 {
		names := []string{}
		if zr != nil {
			for _, f := range zr.File {
				names = append(names, f.Name)
			}
		}
		t.Fatalf("zip: %d %v %v", res.StatusCode, err, names)
	}
	// By id, as a long selection is asked for; another person's is not found.
	docs := num(t, must(t, c.do("GET", "/api/v1/files/stat?path="+q("/Docs"), nil), 200).body, "id")
	big := num(t, must(t, c.do("GET", "/api/v1/files/stat?path="+q("/big.bin"), nil), 200).body, "id")
	byID := fmt.Sprintf("/api/v1/files/zip?name=all&id=%d&id=%d", docs, big)
	res, b = c.raw("GET", byID, nil, nil)
	if zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b))); res.StatusCode != 200 || err != nil || len(zr.File) != 4 {
		t.Fatalf("zip by id: %d %v", res.StatusCode, err)
	}
	e.user("zipother", false, "user")
	other := e.client()
	must(t, other.signin("zipother", pw), 200)
	must(t, other.do("GET", byID, nil), 404)

	// Versions.
	c.put("/Docs/hello.txt", "hello again")
	vs := must(t, c.do("GET", "/api/v1/files/versions?path="+q("/Docs/hello.txt"), nil), 200)
	list := vs.body["versions"].([]any)
	if len(list) != 1 {
		t.Fatalf("versions: %s", vs.raw)
	}
	vid := int64(list[0].(map[string]any)["id"].(float64))
	if _, b := c.raw("GET", "/api/v1/files/versions/"+itoa(vid)+"/content?path="+q("/Docs/hello.txt"), nil, nil); string(b) != "hello world" {
		t.Fatalf("version content %q", b)
	}
	// Compared with the current file: one line edited, its words marked.
	cmp := must(t, c.do("GET", "/api/v1/files/versions/"+itoa(vid)+"/compare?path="+q("/Docs/hello.txt"), nil), 200)
	if cmp.body["kind"] != "lines" || cmp.body["changed"].(float64) != 1 || !strings.Contains(string(cmp.raw), `{"kind":"added","text":"again"}`) {
		t.Fatalf("compare: %s", cmp.raw)
	}
	must(t, c.do("PATCH", "/api/v1/files/versions/"+itoa(vid), map[string]string{"path": "/Docs/hello.txt", "label": "first"}), 204)
	must(t, c.do("POST", "/api/v1/files/versions/"+itoa(vid)+"/restore", map[string]string{"path": "/Docs/hello.txt"}), 200)
	if _, b := c.raw("GET", "/api/v1/files/content?path="+q("/Docs/hello.txt"), nil, nil); string(b) != "hello world" {
		t.Fatalf("restored %q", b)
	}

	// Favourites, tags, comments.
	must(t, c.do("PUT", "/api/v1/files/favourite", map[string]any{"path": "/Docs/hello.txt", "on": true}), 204)
	tg := must(t, c.do("PUT", "/api/v1/files/tags", map[string]any{"path": "/Docs/hello.txt", "tag": "Work", "on": true}), 200)
	cm := must(t, c.do("POST", "/api/v1/files/comments", map[string]string{"path": "/Docs/hello.txt", "body": "nice, **but** see `x*y`"}), 201)
	// The activity quotes a comment in plain words.
	if a := must(t, c.do("GET", "/api/v1/activity?path="+q("/Docs/hello.txt"), nil), 200); !strings.Contains(string(a.raw), `"nice, but see x*y"`) {
		t.Fatalf("activity: %s", a.raw)
	}
	l = must(t, c.do("GET", "/api/v1/files/list?path=/Docs", nil), 200)
	var hello map[string]any
	for _, k := range l.body["children"].([]any) {
		if k.(map[string]any)["name"] == "hello.txt" {
			hello = k.(map[string]any)
		}
	}
	if hello["favourite"] != true || len(hello["tags"].([]any)) != 1 || hello["comments"].(float64) != 1 {
		t.Fatalf("extras: %v", hello)
	}
	if r := must(t, c.do("GET", "/api/v1/files/favourites", nil), 200); len(r.body["items"].([]any)) != 1 {
		t.Fatal(r.raw)
	}
	if r := must(t, c.do("GET", "/api/v1/tags/"+itoa(int64(tg.body["id"].(float64)))+"/files", nil), 200); len(r.body["items"].([]any)) != 1 {
		t.Fatal(r.raw)
	}
	cid := itoa(int64(cm.body["id"].(float64)))
	must(t, c.do("PATCH", "/api/v1/files/comments/"+cid, map[string]string{"path": "/Docs/hello.txt", "body": "very nice"}), 204)
	if r := must(t, c.do("GET", "/api/v1/files/comments?path="+q("/Docs/hello.txt"), nil), 200); !strings.Contains(string(r.raw), "very nice") {
		t.Fatal(r.raw)
	}
	must(t, c.do("DELETE", "/api/v1/files/comments/"+cid+"?path="+q("/Docs/hello.txt"), nil), 204)

	// Recent, search, activity.
	if r := must(t, c.do("GET", "/api/v1/files/search?q=hell", nil), 200); len(r.body["items"].([]any)) != 1 {
		t.Fatal(r.raw)
	}
	if r := must(t, c.do("GET", "/api/v1/files/recent", nil), 200); len(r.body["items"].([]any)) < 3 {
		t.Fatal(r.raw)
	}
	if r := must(t, c.do("GET", "/api/v1/activity?path="+q("/Docs/hello.txt"), nil), 200); len(r.body["items"].([]any)) < 2 {
		t.Fatal(r.raw)
	}

	// Trash.
	must(t, c.do("DELETE", "/api/v1/files?path="+q("/Docs/copy.bin"), nil), 204)
	tr := must(t, c.do("GET", "/api/v1/trash", nil), 200)
	items := tr.body["items"].([]any)
	if len(items) != 1 {
		t.Fatal(tr.raw)
	}
	tid := itoa(int64(items[0].(map[string]any)["id"].(float64)))
	must(t, c.do("POST", "/api/v1/trash/"+tid+"/restore", nil), 200)
	must(t, c.do("DELETE", "/api/v1/files?path="+q("/Docs/copy.bin"), nil), 204)
	must(t, c.do("DELETE", "/api/v1/trash", nil), 204)

	// An app password reads and writes files too.
	ap := must(t, c.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "sync"}), 200)
	dev := e.client()
	dev.origin, dev.basic = "", []string{"dan", ap.body["secret"].(string)}
	must(t, dev.do("GET", "/api/v1/files/list?path=/", nil), 200)

	// Another person sees none of it.
	e.user("eve", false, "user")
	ev := e.client()
	must(t, ev.signin("eve", pw), 200)
	must(t, ev.do("GET", "/api/v1/files/stat?path="+q("/Docs/hello.txt"), nil), 404)
}

// fakePreviewer makes a fixed "thumbnail" for text files.
type fakePreviewer struct{ calls int }

func (f *fakePreviewer) Supported(mime string) bool { return mime == "text/plain" }
func (f *fakePreviewer) Generate(ctx context.Context, mime string, src files.PreviewSource, w, h int) ([]byte, string, error) {
	f.calls++
	r, err := src.Open(ctx)
	if err != nil {
		return nil, "", err
	}
	defer r.Close()
	b, _ := io.ReadAll(r)
	return append([]byte("PNG:"), b...), "image/png", nil
}

func TestPreviews(t *testing.T) {
	e := newEnv(t)
	fp := &fakePreviewer{}
	e.app.Files.SetPreviewer(fp)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	c.put("/a.txt", "abc")
	l := must(t, c.do("GET", "/api/v1/files/list?path=/", nil), 200)
	if l.body["children"].([]any)[0].(map[string]any)["preview"] != true {
		t.Fatal("no preview flag")
	}
	res, b := c.raw("GET", "/api/v1/files/preview?path="+q("/a.txt")+"&w=100&h=100", nil, nil)
	if res.StatusCode != 200 || string(b) != "PNG:abc" || res.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("preview: %d %q", res.StatusCode, b)
	}
	etag := res.Header.Get("ETag")
	if res, _ := c.raw("GET", "/api/v1/files/preview?path="+q("/a.txt")+"&w=120&h=120", nil, map[string]string{"If-None-Match": etag}); res.StatusCode != 304 {
		t.Fatalf("not 304: %d", res.StatusCode)
	}
	c.raw("GET", "/api/v1/files/preview?path="+q("/a.txt")+"&w=128&h=128", nil, nil)
	if fp.calls != 1 {
		t.Fatalf("made %d times; the cache should have served it", fp.calls)
	}
	// A new content gets a new preview.
	c.put("/a.txt", "xyz")
	if _, b := c.raw("GET", "/api/v1/files/preview?path="+q("/a.txt")+"&w=128&h=128", nil, nil); string(b) != "PNG:xyz" {
		t.Fatalf("stale preview %q", b)
	}
	if res, _ := c.raw("GET", "/api/v1/files/preview?path="+q("/"), nil, nil); res.StatusCode != 404 {
		t.Fatalf("folder preview: %d", res.StatusCode)
	}
}

// slowReader sends its bytes one at a time with pauses: a slow phone.
type slowReader struct {
	b     []byte
	pause time.Duration
}

func (r *slowReader) Read(p []byte) (int, error) {
	if len(r.b) == 0 {
		return 0, io.EOF
	}
	time.Sleep(r.pause)
	p[0] = r.b[0]
	r.b = r.b[1:]
	return 1, nil
}

// TestSlowChunk: a chunk that takes longer than Huma's default 5-second
// body deadline still arrives whole.
func TestSlowChunk(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	must(t, c.do("POST", "/api/v1/files/uploads", map[string]any{"id": "slow", "path": "/slow.txt", "size": 6}), 201)
	start := time.Now()
	res, b := c.raw("PUT", "/api/v1/files/uploads/slow/1", &slowReader{b: []byte("abcdef"), pause: 1100 * time.Millisecond}, nil)
	if res.StatusCode != 204 || time.Since(start) < 6*time.Second {
		t.Fatalf("slow chunk: %d %s after %v", res.StatusCode, b, time.Since(start))
	}
	must(t, c.do("POST", "/api/v1/files/uploads/slow/finish", map[string]any{"size": 6}), 200)
	if _, got := c.raw("GET", "/api/v1/files/content?path="+q("/slow.txt"), nil, nil); string(got) != "abcdef" {
		t.Fatalf("got %q", got)
	}
}

// There is no last byte of an empty file. Never emit a 206 with a
// fictitious final offset of -1, even for an open-ended suffix.
func TestFilesEmptyRange(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	must(t, c.put("/empty.txt", ""), 200)
	path := "/api/v1/files/content?path=/empty.txt"
	for _, rng := range []string{"bytes=-12", "bytes=0-", "bytes=0-10"} {
		res, _ := c.raw("GET", path, nil, map[string]string{"Range": rng})
		if res.StatusCode != 416 || res.Header.Get("Content-Range") == "bytes 0--1/0" {
			t.Errorf("%s returned %d and %q", rng, res.StatusCode, res.Header.Get("Content-Range"))
		}
	}
	if res, b := c.raw("GET", path, nil, nil); res.StatusCode != 200 || len(b) != 0 {
		t.Errorf("whole file returned %d and %d bytes", res.StatusCode, len(b))
	}
}

// A stale version of the same file can be reloaded. A replacement at
// the same path must never be shown or edited as the selected file.
func TestFilesSelectedContent(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	must(t, c.put("/Plan.txt", "first"), 200)
	plain := "/api/v1/files/content?path=/Plan.txt"
	file := fileID(t, c, "/Plan.txt")
	selected := plain + "&expectedFileId=" + itoa(file)
	tag := must(t, c.do("GET", plain, nil), 200).header.Get("ETag")
	if tag == "" {
		t.Fatal("missing initial ETag")
	}
	version := selected + "&expectedEtag=" + q(strings.Trim(tag, `"`))
	if res, b := c.raw("GET", version, nil, map[string]string{"Range": "bytes=1-3"}); res.StatusCode != 206 || string(b) != "irs" {
		t.Fatalf("selected range: %d %q", res.StatusCode, b)
	}
	if res, b := c.raw("PUT", selected, strings.NewReader("later"), map[string]string{"If-Match": tag}); res.StatusCode != 200 {
		t.Fatalf("selected save: %d %s", res.StatusCode, b)
	}
	must(t, c.do("GET", version, nil), 412)
	if res, b := c.raw("PUT", selected, strings.NewReader("stale"), map[string]string{"If-Match": tag}); res.StatusCode != 412 {
		t.Fatalf("stale save: %d %s", res.StatusCode, b)
	}
	if r := must(t, c.do("GET", selected, nil), 200); string(r.raw) != "later" || r.header.Get("ETag") == tag {
		t.Fatalf("reload: %s", r.raw)
	}
	must(t, c.do("POST", "/api/v1/files/move", map[string]string{"from": "/Plan.txt", "to": "/Moved.txt"}), 200)
	must(t, c.put("/Plan.txt", "other"), 200)
	replacement := must(t, c.do("GET", plain, nil), 200)
	now := replacement.header.Get("ETag")
	if string(replacement.raw) != "other" || now == "" {
		t.Fatalf("ordinary preview: %s", replacement.raw)
	}
	for _, path := range []string{selected, version, selected + "&download=true&expectedEtag=" + q(now)} {
		must(t, c.do("GET", path, nil), 404)
	}
	// Even a freshly obtained version of the replacement cannot make
	// Replace target it. Both originals must survive unchanged.
	if res, b := c.raw("PUT", selected, strings.NewReader("draft"), map[string]string{"If-Match": now}); res.StatusCode != 409 || !strings.Contains(string(b), "moved_meanwhile") {
		t.Fatalf("wrong file save: %d %s", res.StatusCode, b)
	}
	for path, want := range map[string]string{"/Plan.txt": "other", "/Moved.txt": "later"} {
		if got := must(t, c.do("GET", "/api/v1/files/content?path="+q(path), nil), 200); string(got.raw) != want {
			t.Fatalf("after rejected save at %s: %q", path, got.raw)
		}
	}
}

// TestFileByID: the internal link of a file's details resolves an id to
// the entry at each person's own place (a share at the recipient's
// path), and to the same not-found for someone it is not shared with as
// for an id that does not exist.
func TestFileByID(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	eve := e.user("eve", false, "user")
	e.user("mal", false, "user")
	d, ev, m := e.client(), e.client(), e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, ev.signin("eve", pw), 200)
	must(t, m.signin("mal", pw), 200)

	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Docs"}), 201)
	must(t, d.put("/Docs/plan.txt", "plan"), 200)
	st := must(t, d.do("GET", "/api/v1/files/stat?path="+q("/Docs/plan.txt"), nil), 200)
	id := int64(st.body["id"].(float64))
	byID := "/api/v1/files/by-id/" + strconv.FormatInt(id, 10)

	if r := must(t, d.do("GET", byID, nil), 200); r.body["path"] != "/Docs/plan.txt" {
		t.Fatalf("owner: %s", r.raw)
	}
	// Not shared yet: Eve learns nothing.
	must(t, ev.do("GET", byID, nil), 404)
	shareTo(t, d, map[string]any{"path": "/Docs", "type": "user", "withId": eve.ID, "permissions": 1})
	if r := must(t, ev.do("GET", byID, nil), 200); r.body["path"] != "/Docs/plan.txt" || r.body["name"] != "plan.txt" {
		t.Fatalf("recipient: %s", r.raw)
	}
	// Someone it is not shared with, and an id that does not exist: alike.
	must(t, m.do("GET", byID, nil), 404)
	must(t, d.do("GET", "/api/v1/files/by-id/999999999", nil), 404)
}

// TestRecentLeavesOutNotes: Recent (GET /files/recent, which the apps'
// Home reads, and Home's own Recent section) shows no file of Notes'
// area: pages, _notebook.json and _resources, one's own and those of a
// notebook shared with one. The rest is unchanged: a folder elsewhere
// named Notebooks, and a file whose name only starts so, still show. A
// run of note edits newer than every other file still leaves the other
// files in a short list, since the area is left out before the limit.
func TestRecentLeavesOutNotes(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	eve := e.user("eve", false, "user")
	d, ev := e.client(), e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, ev.signin("eve", pw), 200)

	for _, dir := range []string{"/Docs", "/Docs/Notebooks", "/Notebooks", "/Notebooks/Team", "/Notebooks/Team/General", "/Notebooks/Team/_resources"} {
		must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": dir}), 201)
	}
	must(t, d.put("/report.txt", "a report"), 200)
	must(t, d.put("/Notebooks.txt", "not a notebook"), 200)
	must(t, d.put("/Docs/Notebooks/kept.txt", "a folder of that name elsewhere"), 200)
	// Written after the files above, so a list cut before leaving the
	// notes out would hold nothing else.
	for i := range 12 {
		must(t, d.put(fmt.Sprintf("/Notebooks/Team/General/Page %d.md", i), "a page"), 200)
	}
	must(t, d.put("/Notebooks/Team/_notebook.json", `{"color":"#123456"}`), 200)
	must(t, d.put("/Notebooks/Team/_resources/pic.txt", "a pasted file"), 200)
	shareTo(t, d, map[string]any{"path": "/Notebooks/Team", "type": "user", "withId": eve.ID, "permissions": 1})
	must(t, ev.put("/eve.txt", "eve's own"), 200)

	paths := func(c *client, limit int) []string {
		t.Helper()
		var out []string
		for _, it := range must(t, c.do("GET", fmt.Sprintf("/api/v1/files/recent?limit=%d", limit), nil), 200).body["items"].([]any) {
			out = append(out, it.(map[string]any)["path"].(string))
		}
		return out
	}
	for _, limit := range []int{3, 100} {
		got := paths(d, limit)
		for _, want := range []string{"/report.txt", "/Notebooks.txt", "/Docs/Notebooks/kept.txt"} {
			if !slices.Contains(got, want) {
				t.Errorf("dan's recent (limit %d) lacks %s: %v", limit, want, got)
			}
		}
		if len(got) != 3 {
			t.Errorf("dan's recent (limit %d): %v", limit, got)
		}
	}
	// eve reaches the shared notebook, but its pages are not her recent
	// files either.
	if got := paths(ev, 100); len(got) != 1 || got[0] != "/eve.txt" {
		t.Errorf("eve's recent: %v", got)
	}
	// Home's Recent reads the same list.
	var home []string
	for _, it := range must(t, d.do("GET", "/api/v1/home?layout=files", nil), 200).body["recentFiles"].([]any) {
		home = append(home, it.(map[string]any)["path"].(string))
	}
	if len(home) != 3 || !slices.Contains(home, "/report.txt") {
		t.Errorf("Home's recent files: %v", home)
	}
}
