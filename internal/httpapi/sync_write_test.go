package httpapi_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"testing"
	"time"
)

// syncFile is what the tests keep of an entry the sync API answered.
type syncFile struct {
	id, etag, hash string
	seq            float64
}

func entryOfResp(t *testing.T, r resp) syncFile {
	t.Helper()
	e, ok := r.body["entry"].(map[string]any)
	if !ok {
		t.Fatalf("no entry in %s", r.raw)
	}
	f := syncFile{id: e["id"].(string), seq: e["seq"].(float64)}
	if s, ok := e["etag"].(string); ok {
		f.etag = s
	}
	if s, ok := e["hash"].(string); ok {
		f.hash = s
	}
	return f
}

func hashOf(body []byte) string {
	sum := sha256.Sum256(body)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// raw sends a request whose body is file content, with headers.
func (c *syncClient) raw(method, path string, body []byte, h map[string]string) resp {
	c.e.t.Helper()
	req, _ := http.NewRequest(method, c.e.base+path, bytes.NewReader(body))
	req.Header.Set("X-Hearth-Sync-Api", "1")
	req.Header.Set("User-Agent", "hearth-sync/0.0.1 (linux; test)")
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	for k, v := range c.header {
		req.Header[k] = v
	}
	for k, v := range h {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	out := resp{status: res.StatusCode, header: res.Header, raw: b}
	_ = json.Unmarshal(b, &out.body)
	return out
}

// create is 9.1 with the hash and time filled in.
func (c *syncClient) create(parent, name string, body []byte) resp {
	return c.raw("PUT", "/api/v1/sync/files?parent="+parent+"&name="+name, body, map[string]string{
		"If-None-Match": "*", "X-Hearth-Hash": hashOf(body), "X-Hearth-MTime": strconv.FormatInt(time.Now().UnixMicro(), 10)})
}

// replace is 9.2 conditional on etag.
func (c *syncClient) replace(id, etag string, body []byte, mtime int64) resp {
	return c.raw("PUT", "/api/v1/sync/files/"+id+"/content", body, map[string]string{
		"If-Match": `"` + etag + `"`, "X-Hearth-Hash": hashOf(body), "X-Hearth-MTime": strconv.FormatInt(mtime, 10)})
}

// syncHome signs dan in, connects a device and gives it with the id of
// the home mount's root.
func syncHome(t *testing.T) (*env, *client, *syncClient, string) {
	t.Helper()
	e := newEnv(t)
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	d := connectDevice(t, e, b, "Laptop")
	mounts := must(t, d.do("GET", "/api/v1/sync/mounts", nil), 200)
	root := mounts.body["mounts"].([]any)[0].(map[string]any)["root"].(string)
	return e, b, d, root
}

// TestSyncWriteRoutes walks each write of section 9 and the read of
// section 7 once, with its conditions kept and broken: the shapes of the
// answers. The guarantees under races and crashes have their own tests.
func TestSyncWriteRoutes(t *testing.T) {
	e, b, d, root := syncHome(t)

	// 9.1: create; again is 409 exists with the entry.
	one := []byte("one")
	r := must(t, d.create(root, "a.txt", one), 201)
	a := entryOfResp(t, r)
	if a.hash != hashOf(one) || a.etag == "" || r.header.Get("ETag") != `"`+a.etag+`"` || r.header.Get("X-Hearth-Hash") != a.hash || r.header.Get("X-Hearth-File-Id") != a.id {
		t.Fatalf("create: %s %v", r.raw, r.header)
	}
	r = must(t, d.create(root, "a.txt", []byte("other")), 409)
	if r.body["code"] != "exists" || entryOfResp(t, resp{body: r.body["details"].(map[string]any), raw: r.raw}).id != a.id {
		t.Fatalf("create again: %s", r.raw)
	}
	// No condition: 428. A wrong announced hash: 422, nothing stored.
	must(t, d.raw("PUT", "/api/v1/sync/files?parent="+root+"&name=b.txt", one, map[string]string{"X-Hearth-Hash": hashOf(one), "X-Hearth-MTime": "1"}), 428)
	r = must(t, d.raw("PUT", "/api/v1/sync/files?parent="+root+"&name=b.txt", one, map[string]string{"If-None-Match": "*", "X-Hearth-Hash": hashOf([]byte("two")), "X-Hearth-MTime": "1700000000000000"}), 422)
	if r.body["code"] != "hash_mismatch" {
		t.Fatal(r.raw)
	}
	// A time from the year 10000 on is refused (1.6): an entry dated so
	// made every listing of its folder fail.
	must(t, d.raw("PUT", "/api/v1/sync/files?parent="+root+"&name=far.txt", one, map[string]string{"If-None-Match": "*", "X-Hearth-Hash": hashOf(one), "X-Hearth-MTime": "253402300800000000"}), 422)
	// A name that is not NFC is refused, not repaired.
	r = must(t, d.create(root, "Cafe%CC%81.txt", one), 422)
	if r.body["code"] != "name_refused" || r.body["details"].(map[string]any)["reason"] != "not_nfc" {
		t.Fatal(r.raw)
	}

	// 9.2: replace with the etag; the stale etag is 412 with the entry.
	two := []byte("two!")
	mt := time.Now().UnixMicro()
	r = must(t, d.replace(a.id, a.etag, two, mt), 200)
	a2 := entryOfResp(t, r)
	if a2.id != a.id || a2.etag == a.etag || a2.hash != hashOf(two) || a2.seq <= a.seq {
		t.Fatalf("replace: %s", r.raw)
	}
	r = must(t, d.replace(a.id, a.etag, []byte("three"), mt), 412)
	det := r.body["details"].(map[string]any)
	if det["failed"] != "ifMatch" || det["entry"].(map[string]any)["etag"] != a2.etag {
		t.Fatalf("stale replace: %s", r.raw)
	}
	// The same bytes, time and bit again: nothing changes.
	r = must(t, d.replace(a.id, a2.etag, two, mt), 200)
	if same := entryOfResp(t, r); same.etag != a2.etag || same.seq != a2.seq {
		t.Fatalf("no-change replace changed something: %s", r.raw)
	}

	// Section 7: the bytes of the etag named; a range; a stale etag.
	r = must(t, d.raw("GET", "/api/v1/sync/files/"+a.id+"/content", nil, map[string]string{"If-Match": `"` + a2.etag + `"`}), 200)
	if string(r.raw) != "two!" || r.header.Get("X-Hearth-Hash") != hashOf(two) || r.header.Get("X-Hearth-Size") != "4" {
		t.Fatalf("read: %q %v", r.raw, r.header)
	}
	r = must(t, d.raw("GET", "/api/v1/sync/files/"+a.id+"/content", nil, map[string]string{"If-Match": `"` + a2.etag + `"`, "Range": "bytes=1-2"}), 206)
	if string(r.raw) != "wo" || r.header.Get("Content-Range") != "bytes 1-2/4" {
		t.Fatalf("range: %q %v", r.raw, r.header)
	}
	must(t, d.raw("GET", "/api/v1/sync/files/"+a.id+"/content", nil, map[string]string{"If-Match": `"` + a.etag + `"`}), 412)
	must(t, d.raw("GET", "/api/v1/sync/files/"+a.id+"/content", nil, nil), 428)
	must(t, d.raw("GET", "/api/v1/sync/files/"+a.id+"/content", nil, map[string]string{"If-Match": `"` + a2.etag + `"`, "Range": "bytes=9-"}), 416)

	// 9.3: the execute bit; equal values change nothing.
	r = must(t, d.do("PATCH", "/api/v1/sync/files/"+a.id, map[string]any{"ifMatch": a2.etag, "exec": true}), 200)
	a3 := entryOfResp(t, r)
	if a3.etag == a2.etag || a3.hash != a2.hash || r.body["entry"].(map[string]any)["exec"] != true {
		t.Fatalf("patch: %s", r.raw)
	}
	r = must(t, d.do("PATCH", "/api/v1/sync/files/"+a.id, map[string]any{"ifMatch": a3.etag, "exec": true}), 200)
	if entryOfResp(t, r).etag != a3.etag {
		t.Fatalf("no-change patch: %s", r.raw)
	}

	// 9.4: a folder; again is 409 exists with the folder.
	r = must(t, d.do("POST", "/api/v1/sync/folders", map[string]any{"parent": root, "name": "Docs"}), 201)
	docs := entryOfResp(t, r)
	r = must(t, d.do("POST", "/api/v1/sync/folders", map[string]any{"parent": root, "name": "Docs"}), 409)
	if r.body["details"].(map[string]any)["entry"].(map[string]any)["id"] != docs.id {
		t.Fatal(r.raw)
	}

	// 9.5: move into the folder; a repeat answers the entry as it is.
	r = must(t, d.do("POST", "/api/v1/sync/files/"+a.id+"/move", map[string]any{"parent": docs.id, "name": "b.txt", "ifMatch": a3.etag}), 200)
	a4 := entryOfResp(t, r)
	if a4.id != a.id || a4.etag == a3.etag || a4.hash != a3.hash || r.body["entry"].(map[string]any)["parent"] != docs.id {
		t.Fatalf("move: %s", r.raw)
	}
	r = must(t, d.do("POST", "/api/v1/sync/files/"+a.id+"/move", map[string]any{"parent": docs.id, "name": "b.txt", "ifMatch": a3.etag}), 200)
	if again := entryOfResp(t, r); again.etag != a4.etag || again.seq != a4.seq {
		t.Fatalf("move again: %s", r.raw)
	}
	// A folder moves on its own number; without it, 428, and without the
	// epoch of its storage, 428 too: a number is a storage's.
	must(t, d.do("POST", "/api/v1/sync/files/"+docs.id+"/move", map[string]any{"parent": root, "name": "Papers"}), 428)
	r = must(t, d.do("POST", "/api/v1/sync/files/"+docs.id+"/move", map[string]any{"parent": root, "name": "Papers", "ifSeq": docs.seq}), 428)
	if r.body["details"].(map[string]any)["condition"] != "epoch" {
		t.Fatal(r.raw)
	}
	// (A device of its own: one that names an epoch once always must.)
	w := connectDevice(t, e, b, "Desktop")
	home := must(t, w.do("GET", "/api/v1/sync/mounts", nil), 200).body["mounts"].([]any)[0].(map[string]any)
	w.header = http.Header{"X-Hearth-Epoch": {home["epoch"].(string)}}
	r = must(t, w.do("POST", "/api/v1/sync/files/"+docs.id+"/move", map[string]any{"parent": root, "name": "Papers", "ifSeq": docs.seq}), 200)
	papers := entryOfResp(t, r)

	// 9.6: a copy, if the source still has these bytes.
	r = must(t, d.do("POST", "/api/v1/sync/files/"+a.id+"/copy", map[string]any{"parent": root, "name": "copy.txt", "ifHash": a4.hash}), 201)
	cp := entryOfResp(t, r)
	if cp.id == a.id || cp.hash != a4.hash {
		t.Fatalf("copy: %s", r.raw)
	}
	must(t, d.do("POST", "/api/v1/sync/files/"+a.id+"/copy", map[string]any{"parent": root, "name": "copy2.txt", "ifHash": hashOf([]byte("not these"))}), 412)

	// 9.5 with replace: the copy takes b.txt's place; b.txt is trashed.
	r = must(t, d.do("POST", "/api/v1/sync/files/"+cp.id+"/move", map[string]any{"parent": papers.id, "name": "b.txt", "ifMatch": cp.etag,
		"replace": map[string]any{"id": a.id, "ifMatch": a4.etag}}), 200)
	moved := entryOfResp(t, r)
	must(t, d.do("GET", "/api/v1/sync/files/"+a.id, nil), 404)

	// 9.7: a file on its etag; a folder on a cursor nothing changed after.
	must(t, d.raw("DELETE", "/api/v1/sync/files/"+moved.id, nil, nil), 428)
	r = must(t, d.raw("DELETE", "/api/v1/sync/files/"+moved.id, nil, map[string]string{"If-Match": `"` + moved.etag + `"`}), 200)
	if g := r.body["gone"].(map[string]any); g["id"] != moved.id || g["reason"] != "trashed" {
		t.Fatal(r.raw)
	}
	must(t, d.raw("DELETE", "/api/v1/sync/files/"+moved.id, nil, map[string]string{"If-Match": `"` + moved.etag + `"`}), 404)
	tree := must(t, d.do("GET", "/api/v1/sync/tree?mount=home", nil), 200)
	cursor := tree.body["cursor"].(string)
	inside := entryOfResp(t, must(t, d.create(papers.id, "new.txt", one), 201))
	r = must(t, d.raw("DELETE", "/api/v1/sync/files/"+papers.id, nil, map[string]string{"X-Hearth-If-Unchanged-Since": cursor}), 412)
	if r.body["details"].(map[string]any)["failed"] != "unchangedSince" {
		t.Fatal(r.raw)
	}
	tree = must(t, d.do("GET", "/api/v1/sync/tree?mount=home", nil), 200)
	must(t, d.raw("DELETE", "/api/v1/sync/files/"+papers.id, nil, map[string]string{"X-Hearth-If-Unchanged-Since": tree.body["cursor"].(string)}), 200)
	must(t, d.do("GET", "/api/v1/sync/files/"+inside.id, nil), 404)
}
