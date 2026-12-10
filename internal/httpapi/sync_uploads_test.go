package httpapi_test

import (
	"bytes"
	"strconv"
	"testing"
	"time"
)

// The sync API's upload sessions and hash check over HTTP
// (docs/sync-api.md sections 10 and 12): the shapes of the answers, the
// codes of the refusals, and hello naming the two features. The
// guarantees under races and kills are internal/files' tests.

const syncChunk = 1 << 20

// uploadStart is a start's body for a new file name in parent.
func uploadStart(id, parent, name string, body []byte) map[string]any {
	return map[string]any{"id": id, "target": map[string]any{"parent": parent, "name": name}, "size": len(body),
		"hash": hashOf(body), "chunkSize": syncChunk, "mtime": time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC).UnixMicro(), "ifNoneMatch": "*"}
}

// putChunk sends chunk n of body.
func (c *syncClient) putChunk(id string, n int, body []byte) resp {
	from := (n - 1) * syncChunk
	part := body[from:min(from+syncChunk, len(body))]
	return c.raw("PUT", "/api/v1/sync/uploads/"+id+"/"+strconv.Itoa(n), part, map[string]string{"X-Hearth-Hash": hashOf(part)})
}

func TestSyncUploadRoutes(t *testing.T) {
	_, _, d, root := syncHome(t)
	hello := must(t, (&syncClient{e: d.e, noVersion: true}).do("GET", "/api/v1/sync/hello", nil), 200)
	if got := hello.body["features"]; len(got.([]any)) != 11 || got.([]any)[2] != "uploads" || got.([]any)[3] != "hashes" {
		t.Fatalf("features %v", got)
	}
	body := bytes.Repeat([]byte("0123456789abcdef"), (2*syncChunk+100)/16+1)[:2*syncChunk+100]
	start := uploadStart("u_http0001", root, "big.bin", body)

	// Malformed starts are refused before anything is read.
	noCond := uploadStart("u_http0002", root, "x.bin", body)
	delete(noCond, "ifNoneMatch")
	must(t, d.do("POST", "/api/v1/sync/uploads", noCond), 428)
	small := uploadStart("u_http0003", root, "x.bin", body)
	small["chunkSize"] = 1000
	if r := must(t, d.do("POST", "/api/v1/sync/uploads", small), 422); r.code() != "invalid" {
		t.Fatal(r.raw)
	}
	unknown := uploadStart("u_http0004", root, "x.bin", body)
	unknown["ifMatchh"] = "x"
	must(t, d.do("POST", "/api/v1/sync/uploads", unknown), 422)
	notNFC := uploadStart("u_http0005", root, "é.bin", body)
	if r := must(t, d.do("POST", "/api/v1/sync/uploads", notNFC), 422); r.code() != "name_refused" {
		t.Fatal(r.raw)
	}

	r := must(t, d.do("POST", "/api/v1/sync/uploads", start), 201)
	up := r.body["upload"].(map[string]any)
	if up["state"] != "open" || up["chunkSize"] != float64(syncChunk) || len(up["chunks"].([]any)) != 0 || up["expires"].(float64) <= 0 {
		t.Fatal(r.raw)
	}
	must(t, d.do("POST", "/api/v1/sync/uploads", start), 200)
	other := uploadStart("u_http0001", root, "other.bin", body)
	if r := must(t, d.do("POST", "/api/v1/sync/uploads", other), 409); r.code() != "upload_mismatch" {
		t.Fatal(r.raw)
	}

	// Chunks: the wrong hash, the wrong length, out of range, no length.
	if r := must(t, d.raw("PUT", "/api/v1/sync/uploads/u_http0001/1", body[:syncChunk], map[string]string{"X-Hearth-Hash": hashOf([]byte("x"))}), 422); r.code() != "hash_mismatch" {
		t.Fatal(r.raw)
	}
	if r := must(t, d.raw("PUT", "/api/v1/sync/uploads/u_http0001/1", body[:10], map[string]string{"X-Hearth-Hash": hashOf(body[:10])}), 422); r.code() != "chunk_size" ||
		r.body["details"].(map[string]any)["expected"] != float64(syncChunk) {
		t.Fatal(r.raw)
	}
	if r := must(t, d.raw("PUT", "/api/v1/sync/uploads/u_http0001/4", body[:10], map[string]string{"X-Hearth-Hash": hashOf(body[:10])}), 422); r.code() != "chunk_range" {
		t.Fatal(r.raw)
	}
	if r := must(t, d.raw("PUT", "/api/v1/sync/uploads/u_nosuch01/1", body[:10], map[string]string{"X-Hearth-Hash": hashOf(body[:10])}), 404); r.code() != "upload_gone" {
		t.Fatal(r.raw)
	}
	c := must(t, d.putChunk("u_http0001", 3, body), 200).body["chunk"].(map[string]any)
	if c["n"] != 3.0 || c["size"] != 100.0 {
		t.Fatal(c)
	}
	must(t, d.putChunk("u_http0001", 1, body), 200)
	if r := must(t, d.do("POST", "/api/v1/sync/uploads/u_http0001/finish", nil), 409); r.code() != "upload_incomplete" ||
		len(r.body["details"].(map[string]any)["missing"].([]any)) != 1 {
		t.Fatal(r.raw)
	}
	must(t, d.putChunk("u_http0001", 2, body), 200)
	st := must(t, d.do("GET", "/api/v1/sync/uploads/u_http0001", nil), 200).body["upload"].(map[string]any)
	if chunks := st["chunks"].([]any); len(chunks) != 3 || chunks[0].(map[string]any)["n"] != 1.0 || chunks[2].(map[string]any)["hash"] == "" {
		t.Fatal(st)
	}

	fin := must(t, d.do("POST", "/api/v1/sync/uploads/u_http0001/finish", nil), 201)
	f := entryOfResp(t, fin)
	if f.hash != hashOf(body) || fin.header.Get("ETag") != `"`+f.etag+`"` || fin.header.Get("X-Hearth-File-Id") != f.id ||
		fin.header.Get("X-Hearth-Hash") != f.hash || fin.header.Get("X-Hearth-Seq") != strconv.FormatFloat(f.seq, 'f', -1, 64) {
		t.Fatalf("%s %v", fin.raw, fin.header)
	}
	again := must(t, d.do("POST", "/api/v1/sync/uploads/u_http0001/finish", nil), 201)
	if string(again.raw) != string(fin.raw) {
		t.Fatalf("a finish asked again answered\n%s\nnot\n%s", again.raw, fin.raw)
	}
	st = must(t, d.do("GET", "/api/v1/sync/uploads/u_http0001", nil), 200).body["upload"].(map[string]any)
	if st["state"] != "finished" || st["entry"].(map[string]any)["id"] != f.id {
		t.Fatal(st)
	}
	if !bytes.Equal(d.content(t, f), body) {
		t.Fatal("content")
	}
	if r := must(t, d.putChunk("u_http0001", 1, body), 409); r.code() != "upload_finished" {
		t.Fatal(r.raw)
	}

	// A replace by session, on the etag; the old etag again is 412.
	next := append(append([]byte{}, body...), 'x')
	rep := map[string]any{"id": "u_http0010", "target": map[string]any{"file": f.id}, "size": len(next), "hash": hashOf(next),
		"chunkSize": syncChunk, "mtime": time.Now().UnixMicro(), "ifMatch": f.etag}
	must(t, d.do("POST", "/api/v1/sync/uploads", rep), 201)
	for n := 1; n <= 3; n++ {
		must(t, d.putChunk("u_http0010", n, next), 200)
	}
	g := entryOfResp(t, must(t, d.do("POST", "/api/v1/sync/uploads/u_http0010/finish", nil), 200))
	if g.id != f.id || g.etag == f.etag || g.hash != hashOf(next) {
		t.Fatal(g)
	}
	rep["id"] = "u_http0011"
	if r := must(t, d.do("POST", "/api/v1/sync/uploads", rep), 412); r.code() != "precondition" || r.body["details"].(map[string]any)["failed"] != "ifMatch" {
		t.Fatal(r.raw)
	}
	repNoCond := map[string]any{"id": "u_http0012", "target": map[string]any{"file": f.id}, "size": 1, "hash": hashOf([]byte("x")),
		"chunkSize": syncChunk, "mtime": time.Now().UnixMicro()}
	must(t, d.do("POST", "/api/v1/sync/uploads", repNoCond), 428)

	// Abort: 204, then gone, and 204 again.
	must(t, d.do("POST", "/api/v1/sync/uploads", uploadStart("u_http0020", root, "aborted.bin", body)), 201)
	must(t, d.putChunk("u_http0020", 1, body), 200)
	must(t, d.do("DELETE", "/api/v1/sync/uploads/u_http0020", nil), 204)
	if r := must(t, d.do("GET", "/api/v1/sync/uploads/u_http0020", nil), 404); r.code() != "upload_gone" {
		t.Fatal(r.raw)
	}
	must(t, d.do("DELETE", "/api/v1/sync/uploads/u_http0020", nil), 204)

	// The hash check: the file found in home; nothing for a content nobody
	// has; malformed hashes and unknown mounts refused.
	h := must(t, d.do("POST", "/api/v1/sync/hashes/have", map[string]any{"mount": "home", "hashes": []string{hashOf(next), hashOf([]byte("nobody"))}}), 200)
	have := h.body["have"].([]any)
	if len(have) != 1 || have[0].(map[string]any)["id"] != f.id || have[0].(map[string]any)["size"] != float64(len(next)) {
		t.Fatal(h.raw)
	}
	must(t, d.do("POST", "/api/v1/sync/hashes/have", map[string]any{"mount": "home", "hashes": []string{"sha256:ABC"}}), 422)
	must(t, d.do("POST", "/api/v1/sync/hashes/have", map[string]any{"mount": "share:404", "hashes": []string{hashOf(next)}}), 404)
}
