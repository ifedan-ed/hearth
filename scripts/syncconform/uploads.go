package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// uploads is sections 10 and 12: an upload session of a file of
// r.uploadMiB MiB in 8 MiB chunks, one chunk cut off mid-body and sent
// again (the status says what the server holds), the folder it goes to
// moved while the chunks arrive (the file lands in the folder at its new
// place, R40), the finish asked again (the same answer), a replace by
// session refused when the file changed meanwhile (412, and 412 again,
// R26), an abort, and the hash check before and after the file goes to
// the trash (R20). It works in a folder of its own, removed at the end.
func (r *run) uploads(m map[string]any) {
	sync := "/api/v1/sync"
	root := str(m, "root")
	stamp := time.Now().UnixNano()
	dirName := fmt.Sprintf("syncconform-u-%d", stamp)
	a := r.do(req{method: "POST", path: sync + "/folders", body: map[string]any{"parent": root, "name": dirName}})
	dir := entryOf(a)
	if !r.check("9.4", "a folder for the uploads", a.status == 201, a) {
		return
	}
	// By both names: a check that fails ends this before the move.
	defer func() {
		r.dav("DELETE", "/"+dirName, nil, nil)
		r.dav("DELETE", "/"+dirName+"-moved", nil, nil)
	}()
	dirID := str(dir, "id")
	a = r.do(req{method: "POST", path: sync + "/folders", body: map[string]any{"parent": dirID, "name": "inbox"}})
	inbox := entryOf(a)
	inboxID := str(inbox, "id")

	const chunk = 8 << 20
	body := make([]byte, r.uploadMiB<<20+12345)
	for i := range body {
		body[i] = byte(i*31) ^ byte(stamp)
	}
	n := (len(body) + chunk - 1) / chunk
	part := func(k int) []byte { return body[(k-1)*chunk : min(k*chunk, len(body))] }
	id := fmt.Sprintf("u_conform%d", stamp%1e12)
	start := map[string]any{"id": id, "target": map[string]any{"parent": inboxID, "name": "big.bin"}, "size": len(body),
		"hash": hashOf(body), "chunkSize": chunk, "mtime": time.Now().UnixMicro(), "ifNoneMatch": "*"}
	a = r.do(req{method: "POST", path: sync + "/uploads", body: start})
	if !r.check("10.1", "a session starts: 201, open, no chunks", a.status == 201 && upload(a)["state"] == "open" && len(listOf(upload(a), "chunks")) == 0, a) {
		return
	}
	a = r.do(req{method: "POST", path: sync + "/uploads", body: start})
	r.check("10.1", "started again with the same body: 200, the same session", a.status == 200 && upload(a)["id"] == id, a)
	other := map[string]any{}
	for k, v := range start {
		other[k] = v
	}
	other["size"] = len(body) + 1
	a = r.do(req{method: "POST", path: sync + "/uploads", body: other})
	r.check("10.1", "the same id with another body: 409 upload_mismatch", a.status == 409 && a.code() == "upload_mismatch", a)

	put := func(k int, b []byte) answer {
		return r.do(req{method: "PUT", path: sync + "/uploads/" + id + "/" + strconv.Itoa(k), body: b, header: map[string]string{"X-Hearth-Hash": hashOf(b)}})
	}
	// The first half of the chunks, the first of them cut off mid-body.
	cut := r.cutChunk(sync+"/uploads/"+id+"/1", part(1))
	r.check("10.2", "a chunk cut off mid-body: the request fails", cut != nil, cut)
	a = r.do(req{method: "GET", path: sync + "/uploads/" + id})
	r.check("10.3", "the cut chunk is not in the status", a.status == 200 && len(listOf(upload(a), "chunks")) == 0, a)
	other1 := append([]byte{}, part(1)...)
	other1[0] ^= 0xff // one byte changed: not the bytes the hash names
	a = r.do(req{method: "PUT", path: sync + "/uploads/" + id + "/1", body: other1, header: map[string]string{"X-Hearth-Hash": hashOf(part(1))}})
	r.check("10.2", "a chunk that is not its hash: 422 hash_mismatch", a.status == 422 && a.code() == "hash_mismatch", a)
	for k := 1; k <= n/2; k++ {
		if a = put(k, part(k)); !r.check("10.2", fmt.Sprintf("chunk %d of %d stored", k, n), a.status == 200, a) {
			return
		}
	}
	a = r.do(req{method: "POST", path: sync + "/uploads/" + id + "/finish"})
	r.check("10.5", "a finish with chunks missing: 409 upload_incomplete naming them", a.status == 409 && a.code() == "upload_incomplete" &&
		len(a.details()["missing"].([]any)) == min(n-n/2, 100), a)

	// The folder moves while the rest arrives (R40): on the web, as this
	// device names no epochs (the folder's move on them: epochs.go).
	a = r.web("POST", "/api/v1/files/move", map[string]any{"from": "/" + dirName, "to": "/" + dirName + "-moved"})
	r.check("9.5", "the uploads' folder moved during the upload", a.status == 200, a)
	for k := n/2 + 1; k <= n; k++ {
		if a = put(k, part(k)); !r.check("10.2", fmt.Sprintf("chunk %d of %d stored", k, n), a.status == 200, a) {
			return
		}
	}
	a = r.do(req{method: "GET", path: sync + "/uploads/" + id})
	r.check("10.3", "the status lists every chunk, in order", len(listOf(upload(a), "chunks")) == n, a)

	fin := r.finish(sync + "/uploads/" + id + "/finish")
	f := entryOf(fin)
	r.check("10.5", "finished: 201, the announced hash, in the folder that moved", fin.status == 201 && f["hash"] == hashOf(body) &&
		f["size"] == float64(len(body)) && f["parent"] == inboxID, fin)
	again := r.finish(sync + "/uploads/" + id + "/finish")
	r.check("10.5", "the finish asked again: the same answer", again.status == 201 && bytes.Equal(again.raw, fin.raw), again)
	got := r.do(req{method: "GET", path: sync + "/files/" + str(f, "id") + "/content", header: map[string]string{"If-Match": `"` + str(f, "etag") + `"`}})
	sum := sha256.Sum256(got.raw)
	r.check("7", "read back: the bytes sent, hash verified", got.status == 200 && fmt.Sprintf("sha256:%x", sum) == hashOf(body), got.status)

	// A replace by session whose file changes meanwhile: 412, and again.
	next := append(append([]byte{}, body[:1<<20]...), 'x')
	rid := id + "r"
	a = r.do(req{method: "POST", path: sync + "/uploads", body: map[string]any{"id": rid, "target": map[string]any{"file": str(f, "id")},
		"size": len(next), "hash": hashOf(next), "chunkSize": chunk, "mtime": time.Now().UnixMicro(), "ifMatch": str(f, "etag")}})
	r.check("10.1", "a replace by session on the etag: 201", a.status == 201, a)
	r.do(req{method: "PUT", path: sync + "/uploads/" + rid + "/1", body: next, header: map[string]string{"X-Hearth-Hash": hashOf(next)}})
	small := []byte("changed meanwhile")
	a = r.do(req{method: "PUT", path: sync + "/files/" + str(f, "id") + "/content", body: small,
		header: map[string]string{"If-Match": `"` + str(f, "etag") + `"`, "X-Hearth-Hash": hashOf(small), "X-Hearth-MTime": fmt.Sprint(time.Now().UnixMicro())}})
	r.check("9.2", "the file changed by a one-request replace", a.status == 200, a)
	for i := range 2 {
		a = r.finish(sync + "/uploads/" + rid + "/finish")
		r.check("10.5", fmt.Sprintf("finish %d after the file changed: 412 ifMatch, judged afresh", i+1), a.status == 412 && a.details()["failed"] == "ifMatch", a)
	}
	a = r.do(req{method: "DELETE", path: sync + "/uploads/" + rid})
	r.check("10.6", "abort: 204", a.status == 204, a)
	a = r.do(req{method: "GET", path: sync + "/uploads/" + rid})
	r.check("10.6", "aborted: 404 upload_gone", a.status == 404 && a.code() == "upload_gone", a)

	// The hash check: the current content is found, the replaced one not
	// (it is only a version now), nor anything once the file is trashed.
	have := func() []any {
		a := r.do(req{method: "POST", path: sync + "/hashes/have", body: map[string]any{"mount": str(m, "id"), "hashes": []string{hashOf(small), hashOf(body)}}})
		return listOf(a.body, "have")
	}
	h := have()
	r.check("12", "the hash check finds the current content only", len(h) == 1 && h[0].(map[string]any)["hash"] == hashOf(small), h)
	cur := r.do(req{method: "GET", path: sync + "/files/" + str(f, "id")})
	a = r.do(req{method: "DELETE", path: sync + "/files/" + str(f, "id"), header: map[string]string{"If-Match": `"` + str(entryOf(cur), "etag") + `"`}})
	r.check("9.7", "the file deleted", a.status == 200, a)
	r.check("12", "a trashed content is not found (R20)", len(have()) == 0)
}

// finish asks a session's finish until it is no longer 202, ten minutes at
// most.
func (r *run) finish(path string) answer {
	end := time.Now().Add(10 * time.Minute)
	for {
		a := r.do(req{method: "POST", path: path})
		if a.status != 202 || time.Now().After(end) {
			return a
		}
		wait, _ := strconv.Atoi(a.header.Get("Retry-After"))
		time.Sleep(time.Duration(max(wait, 1)) * time.Second)
	}
}

// cutChunk sends a chunk whose body breaks off halfway, as a lost
// connection does; it gives the client's error (nil: the request went
// through, which it must not).
func (r *run) cutChunk(path string, b []byte) error {
	body := io.MultiReader(bytes.NewReader(b[:len(b)/2]), errReader{})
	hr, _ := http.NewRequest("PUT", r.base+path, body)
	hr.ContentLength = int64(len(b))
	hr.Header.Set("X-Hearth-Sync-Api", "1")
	hr.Header.Set("User-Agent", "hearth-sync/0.0.0 (linux; syncconform)")
	hr.Header.Set("Authorization", "Bearer "+r.token)
	hr.Header.Set("X-Hearth-Hash", hashOf(b))
	hr.Header.Set("Content-Type", "application/octet-stream")
	res, err := http.DefaultClient.Do(hr)
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("connection lost") }

// upload is the session of an answer.
func upload(a answer) map[string]any { u, _ := a.body["upload"].(map[string]any); return u }

// listOf is a JSON list field.
func listOf(m map[string]any, k string) []any { l, _ := m[k].([]any); return l }
