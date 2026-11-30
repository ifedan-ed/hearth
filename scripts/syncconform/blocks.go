package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"hearth/internal/blocks"
)

// blocks is section 21, as a device would use it, with a file of
// r.blocksMiB MiB of noise cut by the contract's chunker:
//
//   - a new file by blocks (the start sent compressed): everything is
//     needed; a chunk cut off mid-body, one that is not its hash and an
//     index outside the manifest are refused; a finish with chunks
//     missing names them; the finish asked again answers the same;
//   - the manifest the server gives out is the cut internal/blocks makes
//     of the bytes (BL6, seen from outside; internal/blocks itself is
//     held to the reference's vectors by its own tests);
//   - the file changed in the middle (1 MiB overwritten) and sent again:
//     only the changed chunks are asked for and sent, and the bytes that
//     travelled are counted (docs/sync.md 3.18, P1: at most 24 MiB);
//   - the changed file downloaded by its manifest: only the chunks the
//     old copy lacks are fetched, as ranges, and the whole is verified
//     against the entry's hash;
//   - the same content under another name: nothing is sent (P5);
//   - the refusals of 21.5 and 21.8, the abort, and the same bytes read
//     through WebDAV.
//
// It works in a folder of its own, removed at the end.
func (r *run) blocks(m map[string]any) {
	sync := "/api/v1/sync"
	up := sync + "/blocks/uploads"
	root := str(m, "root")
	stamp := time.Now().UnixNano()
	dirName := fmt.Sprintf("syncconform-b-%d", stamp)
	a := r.do(req{method: "POST", path: sync + "/folders", body: map[string]any{"parent": root, "name": dirName}})
	if !r.check("9.4", "a folder for the block uploads", a.status == 201, a) {
		return
	}
	defer r.dav("DELETE", "/"+dirName, nil, nil)
	dirID := str(entryOf(a), "id")

	body := noise(r.blocksMiB<<20+4321, uint64(stamp))
	man := cut(body)
	n := len(man.Sizes)
	id := fmt.Sprintf("b_conform%d", stamp%1e12)
	start := map[string]any{"id": id, "target": map[string]any{"parent": dirID, "name": "big.bin"}, "manifest": manifestJSON(man),
		"mtime": time.Now().UnixMicro(), "ifNoneMatch": "*"}
	raw, _ := json.Marshal(start)
	var zipped bytes.Buffer
	zw := gzip.NewWriter(&zipped)
	_, _ = zw.Write(raw)
	_ = zw.Close()
	a = r.do(req{method: "POST", path: up, body: zipped.Bytes(), header: map[string]string{"Content-Encoding": "gzip", "Content-Type": "application/json"}})
	if !r.check("21.5", fmt.Sprintf("a block upload starts, its manifest sent compressed: 201, open, all %d chunks needed", n),
		a.status == 201 && upload(a)["state"] == "open" && upload(a)["kind"] == "blocks" && len(needOf(a)) == n, a) {
		return
	}
	a = r.do(req{method: "POST", path: up, body: start})
	r.check("21.5", "started again with the same body: 200, the same session", a.status == 200 && upload(a)["id"] == id, a)
	bad := map[string]any{"id": id + "x", "target": start["target"], "manifest": manifestJSON(man), "mtime": start["mtime"], "ifNoneMatch": "*"}
	bad["manifest"].(map[string]any)["chunker"] = "cdc2"
	a = r.do(req{method: "POST", path: up, body: bad})
	r.check("21.5", "another chunker: 422 manifest_invalid", a.status == 422 && a.code() == "manifest_invalid", a)

	sent := 0
	put := func(sid string, mf blocks.Manifest, data []byte, i int) answer {
		c := chunkOf(mf, data, i)
		sent += len(c)
		return r.do(req{method: "PUT", path: up + "/" + sid + "/chunks/" + strconv.Itoa(i), body: c, header: map[string]string{"X-Hearth-Hash": hashOf(c)}})
	}
	cutErr := r.cutChunk(up+"/"+id+"/chunks/0", chunkOf(man, body, 0))
	r.check("21.7", "a chunk cut off mid-body: the request fails", cutErr != nil, cutErr)
	wrong := append([]byte{}, chunkOf(man, body, 0)...)
	wrong[0] ^= 0xff
	a = r.do(req{method: "PUT", path: up + "/" + id + "/chunks/0", body: wrong, header: map[string]string{"X-Hearth-Hash": hashOf(chunkOf(man, body, 0))}})
	r.check("21.7", "a chunk that is not its hash: 422 hash_mismatch", a.status == 422 && a.code() == "hash_mismatch", a)
	a = r.do(req{method: "PUT", path: up + "/" + id + "/chunks/" + strconv.Itoa(n), body: wrong, header: map[string]string{"X-Hearth-Hash": hashOf(wrong)}})
	r.check("21.7", "an index outside the manifest: 422 chunk_range", a.status == 422 && a.code() == "chunk_range", a)
	a = r.do(req{method: "GET", path: up + "/" + id})
	r.check("21.7", "nothing refused is counted: the status needs every chunk", len(needOf(a)) == n, a)
	for i := n - 1; i >= n/2; i-- { // any order: the second half first, backwards
		if a = put(id, man, body, i); !r.check("21.7", fmt.Sprintf("chunk %d of %d stored", i, n), a.status == 200, a) {
			return
		}
	}
	a = r.do(req{method: "POST", path: up + "/" + id + "/finish"})
	r.check("21.7", "a finish with chunks missing: 409 blocks_missing naming them", a.status == 409 && a.code() == "blocks_missing" &&
		len(listOf(a.details(), "need")) == n/2, a)
	a = r.do(req{method: "GET", path: up + "/" + id})
	for _, i := range needOf(a) {
		if a = put(id, man, body, i); !r.check("21.7", fmt.Sprintf("chunk %d of %d stored", i, n), a.status == 200, a) {
			return
		}
	}
	fin := r.finish(up + "/" + id + "/finish")
	f := entryOf(fin)
	r.check("21.7", "finished: 201, the manifest's hash and size", fin.status == 201 && f["hash"] == hashOf(body) && f["size"] == float64(len(body)), fin)
	again := r.finish(up + "/" + id + "/finish")
	r.check("21.7", "the finish asked again: the same answer", again.status == 201 && bytes.Equal(again.raw, fin.raw), again)
	fid, etag := str(f, "id"), str(f, "etag")

	got := r.manifest(fid, etag)
	r.check("21.8", "the manifest given out is this client's own cut of the bytes (BL6)", got.status == 200 && sameManifest(got, man), got.status)
	a = r.do(req{method: "GET", path: sync + "/files/" + fid + "/manifest"})
	r.check("21.8", "a manifest asked without If-Match: 428", a.status == 428, a)
	a = r.do(req{method: "GET", path: sync + "/files/" + fid + "/manifest", header: map[string]string{"If-Match": `"stale"`}})
	r.check("21.8", "a manifest of another etag: 412", a.status == 412, a)

	// Changed in the middle and sent again: only the changed chunks.
	changed := append([]byte{}, body...)
	copy(changed[len(changed)/2:], noise(1<<20, uint64(stamp)+1))
	cman := cut(changed)
	rid := id + "r"
	a = r.do(req{method: "POST", path: up, body: map[string]any{"id": rid, "target": map[string]any{"file": fid}, "manifest": manifestJSON(cman),
		"mtime": time.Now().UnixMicro(), "ifMatch": etag}})
	need := needOf(a)
	// The answer is checked against the exact set, not a count. cdc1's cut
	// at a point depends on the bytes since the last cut (normalised
	// chunking: BitsSmall before Normal, BitsLarge after), so after the
	// edit the new cut may run several chunks before it meets an old cut
	// again; with 2 MiB chunks a 1 MiB edit asks for 1 to 7 of them
	// depending on the noise (60 seeds: up to 7), so no fixed bound such
	// as "the overlapped chunks plus one either side" holds. What must
	// hold every time is that the server asks for exactly the chunks of
	// the new cut it does not already have, in order, which this client
	// knows from its own two manifests; and that this includes every
	// chunk the edit overlaps.
	want := changedChunks(man, cman)
	r.check("21.5", fmt.Sprintf("the file with 1 MiB changed in the middle: %d of %d chunks needed, exactly the %d the old file lacks",
		len(need), len(cman.Sizes), len(want)),
		a.status == 201 && slices.Equal(need, want) && coversRange(cman, want, int64(len(changed)/2), 1<<20), a)
	sent = 0
	for _, i := range need {
		if a = put(rid, cman, changed, i); !r.check("21.7", fmt.Sprintf("changed chunk %d stored", i), a.status == 200, a) {
			return
		}
	}
	fin = r.finish(up + "/" + rid + "/finish")
	g := entryOf(fin)
	r.check("21.7", fmt.Sprintf("the changed file committed: %d bytes of %d travelled (%.1f%%), the hash is the manifest's", sent, len(changed),
		100*float64(sent)/float64(len(changed))), fin.status == 200 && g["hash"] == hashOf(changed) && str(g, "etag") != etag && sent <= 24<<20, fin)

	// Downloaded by its manifest: the old copy supplies what it has, the
	// rest comes as ranges; the whole is checked against the entry's hash.
	nm := r.manifest(fid, str(g, "etag"))
	if r.check("21.8", "the changed file's manifest", nm.status == 200 && sameManifest(nm, cman), nm.status) {
		have := map[[32]byte][]byte{}
		for i := range man.Sizes {
			have[man.Hashes[i]] = chunkOf(man, body, i)
		}
		var out []byte
		fetched, ok := 0, true
		at := int64(0)
		for i, h := range cman.Hashes {
			size := int64(cman.Sizes[i])
			if c, mine := have[h]; mine {
				out = append(out, c...)
			} else {
				p := r.do(req{method: "GET", path: sync + "/files/" + fid + "/content", header: map[string]string{"If-Match": `"` + str(g, "etag") + `"`,
					"Range": fmt.Sprintf("bytes=%d-%d", at, at+size-1)}})
				ok = ok && p.status == 206 && sha256.Sum256(p.raw) == h
				fetched += len(p.raw)
				out = append(out, p.raw...)
			}
			at += size
		}
		r.check("21.8", fmt.Sprintf("downloaded by ranges: %d bytes of %d fetched, each chunk and the whole verified", fetched, len(changed)),
			ok && hashOf(out) == str(g, "hash") && fetched <= 24<<20, fetched)
	}

	// The same content under another name: nothing travels.
	cid := id + "c"
	a = r.do(req{method: "POST", path: up, body: map[string]any{"id": cid, "target": map[string]any{"parent": dirID, "name": "copy.bin"},
		"manifest": manifestJSON(cman), "mtime": time.Now().UnixMicro(), "ifNoneMatch": "*"}})
	r.check("21.5", "the same content under another name: nothing needed", a.status == 201 && len(needOf(a)) == 0, a)
	fin = r.finish(up + "/" + cid + "/finish")
	r.check("21.7", "committed from the server's own ranges: 201, the hash", fin.status == 201 && entryOf(fin)["hash"] == hashOf(changed), fin)
	whole := r.do(req{method: "GET", path: sync + "/files/" + str(entryOf(fin), "id") + "/content",
		header: map[string]string{"If-Match": `"` + str(entryOf(fin), "etag") + `"`}})
	r.check("7", "read back whole: the bytes, hash verified", whole.status == 200 && hashOf(whole.raw) == hashOf(changed), whole.status)
	davBody, davStatus := r.davGet("/" + dirName + "/copy.bin")
	r.check("21.9", "the same file through WebDAV: the same bytes", davStatus == 200 && hashOf(davBody) == hashOf(changed), davStatus)

	// Refusals, and the abort.
	small := []byte("too small for blocks")
	a = r.do(req{method: "PUT", path: sync + "/files?parent=" + dirID + "&name=small.txt", body: small,
		header: map[string]string{"If-None-Match": "*", "X-Hearth-Hash": hashOf(small), "X-Hearth-MTime": fmt.Sprint(time.Now().UnixMicro())}})
	if s := entryOf(a); r.check("9.1", "a small file", a.status == 201, a) {
		a = r.do(req{method: "GET", path: sync + "/files/" + str(s, "id") + "/manifest", header: map[string]string{"If-Match": `"` + str(s, "etag") + `"`}})
		r.check("21.8", "a small file has no manifest: 409 blocks_unsupported, small", a.status == 409 && a.code() == "blocks_unsupported" &&
			a.details()["reason"] == "small", a)
	}
	aid := id + "a"
	a = r.do(req{method: "POST", path: up, body: map[string]any{"id": aid, "target": map[string]any{"parent": dirID, "name": "never.bin"},
		"manifest": manifestJSON(cut(noise(9<<20, uint64(stamp)+2))), "mtime": time.Now().UnixMicro(), "ifNoneMatch": "*"}})
	r.check("21.5", "a session to abort", a.status == 201, a)
	a = r.do(req{method: "DELETE", path: up + "/" + aid})
	r.check("21.7", "abort: 204", a.status == 204, a)
	a = r.do(req{method: "GET", path: up + "/" + aid})
	r.check("21.7", "aborted: 404 upload_gone", a.status == 404 && a.code() == "upload_gone", a)
}

// manifest asks for a file's manifest until it is no longer 202, for at
// most ten minutes (a server that never cuts the file fails the check
// that follows, rather than holding the run).
func (r *run) manifest(id, etag string) answer {
	end := time.Now().Add(10 * time.Minute)
	for {
		a := r.do(req{method: "GET", path: "/api/v1/sync/files/" + id + "/manifest", header: map[string]string{"If-Match": `"` + etag + `"`}})
		if a.status != 202 || time.Now().After(end) {
			return a
		}
		wait, _ := strconv.Atoi(a.header.Get("Retry-After"))
		time.Sleep(time.Duration(min(max(wait, 1), 30)) * time.Second)
	}
}

// noise is n bytes that differ by seed (xorshift): content that cuts into
// chunks of every size.
func noise(n int, seed uint64) []byte {
	out := make([]byte, n+8)
	x := seed | 1
	for i := 0; i < n; i += 8 {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		for k := range 8 {
			out[i+k] = byte(x >> (8 * k))
		}
	}
	return out[:n]
}

// cut is the manifest of data by the contract's chunker.
func cut(data []byte) blocks.Manifest {
	m, _ := blocks.Cut(bytes.NewReader(data), nil)
	return m
}

// changedChunks is the indices of now's chunks whose hash before lacks,
// each hash once (the first index), in order: what a server that keeps
// chunks by hash must ask for when before is replaced by now.
func changedChunks(before, now blocks.Manifest) []int {
	have := map[[blocks.HashSize]byte]bool{}
	for _, h := range before.Hashes {
		have[h] = true
	}
	out := []int{}
	for i, h := range now.Hashes {
		if !have[h] {
			have[h] = true
			out = append(out, i)
		}
	}
	return out
}

// coversRange reports whether idx holds every chunk of m that overlaps
// the n bytes at off: an edit cannot leave the chunks it touches alone.
func coversRange(m blocks.Manifest, idx []int, off, n int64) bool {
	for i := range m.Sizes {
		at := m.Offset(i)
		if at < off+n && at+int64(m.Sizes[i]) > off && !slices.Contains(idx, i) {
			return false
		}
	}
	return true
}

// chunkOf is the bytes of chunk i of data's manifest.
func chunkOf(m blocks.Manifest, data []byte, i int) []byte {
	at := m.Offset(i)
	return data[at : at+int64(m.Sizes[i])]
}

// manifestJSON is a manifest as the contract writes it (21.4).
func manifestJSON(m blocks.Manifest) map[string]any {
	hashes, sizes := make([]string, len(m.Sizes)), make([]int, len(m.Sizes))
	for i := range m.Sizes {
		hashes[i], sizes[i] = fmt.Sprintf("sha256:%x", m.Hashes[i]), int(m.Sizes[i])
	}
	return map[string]any{"chunker": blocks.Name, "size": m.Size, "hash": fmt.Sprintf("sha256:%x", m.Hash), "hashes": hashes, "sizes": sizes}
}

// sameManifest says whether an answer's manifest is m.
func sameManifest(a answer, m blocks.Manifest) bool {
	got, _ := a.body["manifest"].(map[string]any)
	want := manifestJSON(m)
	gr, _ := json.Marshal(got)
	wr, _ := json.Marshal(want)
	var g, w any
	_ = json.Unmarshal(gr, &g)
	_ = json.Unmarshal(wr, &w)
	gr, _ = json.Marshal(g)
	wr, _ = json.Marshal(w)
	return got != nil && bytes.Equal(gr, wr)
}

// needOf is the `need` of a block upload's answer.
func needOf(a answer) []int {
	out := []int{}
	for _, x := range listOf(upload(a), "need") {
		if f, ok := x.(float64); ok {
			out = append(out, int(f))
		}
	}
	return out
}

// davGet reads a file's bytes through WebDAV with the device's token.
func (r *run) davGet(p string) ([]byte, int) {
	hr, _ := http.NewRequest("GET", r.base+"/remote.php/dav/files/"+url.PathEscape(r.user)+p, nil)
	hr.Header.Set("Authorization", "Bearer "+r.token)
	res, err := http.DefaultClient.Do(hr)
	if err != nil {
		return nil, -1
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return b, res.StatusCode
}
