package httpapi_test

import (
	"strconv"
	"strings"
	"testing"
)

// The native apps keep folders offline and revalidate them with the
// listing's ETag (docs/plans/native-apps.md 6.2): a 304 while nothing an
// app shows changed, a new validator as soon as anything does, and the
// quota, which moves with any write anywhere, left out.
func TestFilesListRevalidates(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Docs"}), 201)
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Other"}), 201)
	if r := c.put("/Docs/a.txt", "one"); r.status != 200 {
		t.Fatalf("put: %d %s", r.status, r.raw)
	}

	list := func(tag string) (int, string, []byte) {
		t.Helper()
		h := map[string]string{}
		if tag != "" {
			h["If-None-Match"] = tag
		}
		res, b := c.raw("GET", "/api/v1/files/list?path="+q("/Docs"), nil, h)
		return res.StatusCode, res.Header.Get("ETag"), b
	}
	st, tag, _ := list("")
	if st != 200 || !strings.HasPrefix(tag, `"l`) {
		t.Fatalf("first listing: %d %q", st, tag)
	}
	// Unchanged: 304, no body, the same validator.
	if st, again, b := list(tag); st != 304 || len(b) != 0 || again != tag {
		t.Fatalf("unchanged: %d %q %q", st, again, b)
	}
	// The quota moving alone (a write in another folder) keeps it.
	if r := c.put("/Other/big.txt", strings.Repeat("x", 4096)); r.status != 200 {
		t.Fatalf("put elsewhere: %d", r.status)
	}
	if st, _, _ := list(tag); st != 304 {
		t.Fatalf("after a write elsewhere: %d, want 304", st)
	}

	// Each change an app shows gives a new validator and a full answer.
	changes := []struct {
		name string
		do   func()
	}{
		{"added", func() { c.put("/Docs/b.txt", "two") }},
		{"renamed", func() {
			must(t, c.do("POST", "/api/v1/files/move", map[string]string{"from": "/Docs/b.txt", "to": "/Docs/c.txt"}), 200)
		}},
		{"favourited", func() {
			must(t, c.do("PUT", "/api/v1/files/favourite", map[string]any{"path": "/Docs/a.txt", "on": true}), 204)
		}},
		{"shared", func() {
			must(t, c.do("POST", "/api/v1/shares", map[string]any{"path": "/Docs/a.txt", "type": "link", "permissions": 1}), 201)
		}},
	}
	for _, ch := range changes {
		ch.do()
		st, next, b := list(tag)
		if st != 200 || next == tag || !strings.Contains(string(b), `"children"`) {
			t.Fatalf("%s: %d %q (was %q)", ch.name, st, next, tag)
		}
		tag = next
	}
}

// A chunked upload's finish takes If-Match as files-upload does: a stale
// one is 412 and keeps the chunks, so the client can finish again.
func TestUploadFinishIfMatch(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	if r := c.put("/f.txt", "first"); r.status != 200 {
		t.Fatalf("put: %d", r.status)
	}
	res, _ := c.raw("GET", "/api/v1/files/content?path="+q("/f.txt"), nil, nil)
	loaded := res.Header.Get("ETag")
	if r := c.put("/f.txt", "changed elsewhere"); r.status != 200 {
		t.Fatalf("second put: %d", r.status)
	}

	send := func(id, data string) {
		t.Helper()
		must(t, c.do("POST", "/api/v1/files/uploads", map[string]any{"id": id, "path": "/f.txt", "size": len(data)}), 201)
		if res, b := c.raw("PUT", "/api/v1/files/uploads/"+id+"/1", strings.NewReader(data), nil); res.StatusCode != 204 {
			t.Fatalf("chunk: %d %s", res.StatusCode, b)
		}
	}
	finish := func(id, ifMatch string, size int) (int, []byte) {
		t.Helper()
		h := map[string]string{"Content-Type": "application/json"}
		if ifMatch != "" {
			h["If-Match"] = ifMatch
		}
		res, b := c.raw("POST", "/api/v1/files/uploads/"+id+"/finish", strings.NewReader(`{"size":`+strconv.Itoa(size)+`,"overwrite":true}`), h)
		return res.StatusCode, b
	}

	send("u1", "mine")
	if st, b := finish("u1", loaded, 4); st != 412 {
		t.Fatalf("stale If-Match: %d %s, want 412", st, b)
	}
	if _, b := c.raw("GET", "/api/v1/files/content?path="+q("/f.txt"), nil, nil); string(b) != "changed elsewhere" {
		t.Fatalf("after the refused finish: %q", b)
	}
	// The chunks were kept: the same upload finishes without the condition.
	if st, b := finish("u1", "", 4); st != 200 {
		t.Fatalf("finish again: %d %s", st, b)
	}
	if _, b := c.raw("GET", "/api/v1/files/content?path="+q("/f.txt"), nil, nil); string(b) != "mine" {
		t.Fatalf("after the finish: %q", b)
	}

	// The right ETag goes through.
	res, _ = c.raw("GET", "/api/v1/files/content?path="+q("/f.txt"), nil, nil)
	send("u2", "again")
	if st, b := finish("u2", res.Header.Get("ETag"), 5); st != 200 {
		t.Fatalf("current If-Match: %d %s", st, b)
	}
}
