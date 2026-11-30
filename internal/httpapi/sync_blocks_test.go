package httpapi_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/blocks"
)

// Block transfer over HTTP (docs/sync-api.md section 21): hello's feature
// and limits, the shapes of the answers and the codes of the refusals of
// each route, a start sent compressed, and B-doors: a file sent by blocks
// read back byte for byte through WebDAV and by ranges. The invariants
// BL1 to BL6 and the races and kills are internal/files' tests.

// noise is n bytes that differ by seed, cut into chunks of every size.
func noise(n int, seed byte) []byte {
	b := make([]byte, n)
	_, _ = rand.NewChaCha8([32]byte{seed}).Read(b)
	return b
}

// manifestBody is the contract's manifest of body (21.4), with the
// chunker's own manifest beside it.
func manifestBody(t *testing.T, body []byte) (map[string]any, blocks.Manifest) {
	t.Helper()
	m, err := blocks.Cut(bytes.NewReader(body), nil)
	if err != nil {
		t.Fatal(err)
	}
	hashes, sizes := make([]string, len(m.Sizes)), make([]int, len(m.Sizes))
	for i := range m.Sizes {
		at := m.Offset(i)
		hashes[i], sizes[i] = hashOf(body[at:at+int64(m.Sizes[i])]), int(m.Sizes[i])
	}
	return map[string]any{"chunker": "cdc1", "size": len(body), "hash": hashOf(body), "hashes": hashes, "sizes": sizes}, m
}

// blockStart is a start's body for a new file name in parent.
func blockStart(t *testing.T, id, parent, name string, body []byte) (map[string]any, blocks.Manifest) {
	mb, m := manifestBody(t, body)
	return map[string]any{"id": id, "target": map[string]any{"parent": parent, "name": name}, "manifest": mb,
		"mtime": time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC).UnixMicro(), "ifNoneMatch": "*"}, m
}

// putBlock sends the chunk at index i of body's manifest.
func (c *syncClient) putBlock(id string, m blocks.Manifest, i int, body []byte) resp {
	at := m.Offset(i)
	part := body[at : at+int64(m.Sizes[i])]
	return c.raw("PUT", "/api/v1/sync/blocks/uploads/"+id+"/chunks/"+strconv.Itoa(i), part, map[string]string{"X-Hearth-Hash": hashOf(part)})
}

// ints reads a JSON list of numbers.
func ints(v any) []int {
	out := []int{}
	for _, x := range v.([]any) {
		out = append(out, int(x.(float64)))
	}
	return out
}

func TestSyncBlockRoutes(t *testing.T) {
	e, _, d, root := syncHome(t)
	hello := must(t, (&syncClient{e: d.e, noVersion: true}).do("GET", "/api/v1/sync/hello", nil), 200)
	lim := hello.body["limits"].(map[string]any)
	if feats := hello.body["features"].([]any); !slices.Contains(feats, any("blocks")) || lim["blocksChunker"] != "cdc1" ||
		lim["blocksMinFile"] != 8388609.0 || lim["blocksChunksMax"] != 100000.0 || lim["blocksSourcesMax"] != 8.0 {
		t.Fatalf("hello: %v %v", hello.body["features"], lim)
	}
	const up = "/api/v1/sync/blocks/uploads"
	body := noise(20<<20+11, 1)
	start, m := blockStart(t, "b_http0001", root, "big.bin", body)
	n := len(m.Sizes)

	// Malformed starts are refused before anything is read.
	noCond, _ := blockStart(t, "b_http0002", root, "x.bin", body)
	delete(noCond, "ifNoneMatch")
	must(t, d.do("POST", up, noCond), 428)
	unknown, _ := blockStart(t, "b_http0003", root, "x.bin", body)
	unknown["chunkSize"] = 1 << 20
	must(t, d.do("POST", up, unknown), 422)
	other, _ := blockStart(t, "b_http0004", root, "x.bin", body)
	other["manifest"].(map[string]any)["chunker"] = "cdc2"
	if r := must(t, d.do("POST", up, other), 422); r.code() != "manifest_invalid" || r.body["details"].(map[string]any)["reason"] != "chunker" {
		t.Fatal(r.raw)
	}
	tiny, _ := blockStart(t, "b_http0005", root, "x.bin", body[:1<<20])
	if r := must(t, d.do("POST", up, tiny), 422); r.code() != "manifest_invalid" || r.body["details"].(map[string]any)["reason"] != "small" {
		t.Fatal(r.raw)
	}
	// Every rule of 21.4 a manifest can break, with the reason 21.5
	// lists for it: a hash written wrongly inside the manifest is the
	// manifest's fault (manifest_invalid "hash"), not 1.5's `invalid`; a
	// value of the wrong JSON type is the body's (`invalid`).
	if last := n - 1; m.Sizes[0] == m.Sizes[last] {
		t.Fatalf("the noise's first and last chunks are the same length (%d): pick another seed", m.Sizes[0])
	}
	hashes := func(mb map[string]any) []string { return mb["hashes"].([]string) }
	sizes := func(mb map[string]any) []int { return mb["sizes"].([]int) }
	broken := []struct {
		reason string
		edit   func(mb map[string]any)
	}{
		{"hash", func(mb map[string]any) { h := hashes(mb)[1]; hashes(mb)[1] = h[:7] + strings.ToUpper(h[7:]) }},
		{"hash", func(mb map[string]any) { hashes(mb)[1] = strings.Replace(hashes(mb)[1], "sha256:", "SHA256:", 1) }},
		{"hash", func(mb map[string]any) { hashes(mb)[0] = hashes(mb)[0][:70] }},
		{"hash", func(mb map[string]any) { hashes(mb)[0] = "sha1:" + hashes(mb)[0][7:] }},
		{"hash", func(mb map[string]any) { hashes(mb)[0] = hashes(mb)[0][:69] + "zz" }},
		{"hash", func(mb map[string]any) { hashes(mb)[0] = "" }},
		{"hash", func(mb map[string]any) { mb["hash"] = "sha256:00" }},
		{"lengths", func(mb map[string]any) { mb["sizes"] = sizes(mb)[1:] }},
		{"size", func(mb map[string]any) { sizes(mb)[0] = 0 }},
		{"size", func(mb map[string]any) { sizes(mb)[0] = blocks.Max + 1 }},
		{"size", func(mb map[string]any) { sizes(mb)[0] = blocks.Min - 1 }},       // short, and not the last
		{"size", func(mb map[string]any) { h := hashes(mb); h[len(h)-1] = h[0] }}, // one hash, two lengths
		{"total", func(mb map[string]any) { mb["size"] = mb["size"].(int) + 1 }},
		{"small", func(mb map[string]any) { mb["size"] = -1 }},
		{"chunker", func(mb map[string]any) { delete(mb, "chunker") }},
	}
	for i, b := range broken {
		bad, _ := blockStart(t, "b_httpbad"+strconv.Itoa(i), root, "x.bin", body)
		b.edit(bad["manifest"].(map[string]any))
		if r := must(t, d.do("POST", up, bad), 422); r.code() != "manifest_invalid" || r.body["details"].(map[string]any)["reason"] != b.reason {
			t.Errorf("broken manifest %d: want manifest_invalid %q, got %s", i, b.reason, r.raw)
		}
	}
	wrongType, _ := blockStart(t, "b_httpbadtype", root, "x.bin", body)
	mt := wrongType["manifest"].(map[string]any)
	mixed := []any{7}
	for _, h := range hashes(mt)[1:] {
		mixed = append(mixed, h)
	}
	mt["hashes"] = mixed
	if r := must(t, d.do("POST", up, wrongType), 422); r.code() != "invalid" {
		t.Errorf("a number among the hashes: want invalid, got %s", r.raw)
	}
	unknownIn, _ := blockStart(t, "b_httpbadfield", root, "x.bin", body)
	unknownIn["manifest"].(map[string]any)["chunkSize"] = 1 << 20
	if r := must(t, d.do("POST", up, unknownIn), 422); r.code() != "invalid" {
		t.Errorf("an unknown field in the manifest: want invalid, got %s", r.raw)
	}
	far, _ := blockStart(t, "b_http0006", root, "x.bin", body)
	far["sources"] = []string{"share:404"}
	must(t, d.do("POST", up, far), 404)
	must(t, d.raw("POST", up, []byte("{not json"), nil), 422)

	// The start, sent compressed (21.4): everything is needed.
	raw, _ := json.Marshal(start)
	var zipped bytes.Buffer
	zw := gzip.NewWriter(&zipped)
	_, _ = zw.Write(raw)
	_ = zw.Close()
	r := must(t, d.raw("POST", up, zipped.Bytes(), map[string]string{"Content-Encoding": "gzip", "Content-Type": "application/json"}), 201)
	u := r.body["upload"].(map[string]any)
	if u["state"] != "open" || u["kind"] != "blocks" || len(ints(u["need"])) != n || u["expires"].(float64) <= 0 {
		t.Fatal(r.raw)
	}
	must(t, d.do("POST", up, start), 200) // the same body, plain: the same session
	again, _ := blockStart(t, "b_http0001", root, "other.bin", body)
	if r := must(t, d.do("POST", up, again), 409); r.code() != "upload_mismatch" {
		t.Fatal(r.raw)
	}
	// A body that is not gzip under that name, and one that unpacks past
	// the limit.
	must(t, d.raw("POST", up, raw, map[string]string{"Content-Encoding": "gzip"}), 400)
	var bomb bytes.Buffer
	zw = gzip.NewWriter(&bomb)
	_, _ = zw.Write(make([]byte, 17<<20))
	_ = zw.Close()
	if r := must(t, d.raw("POST", up, bomb.Bytes(), map[string]string{"Content-Encoding": "gzip"}), 413); r.code() != "too_large" {
		t.Fatal(r.raw)
	}

	// A small compressed body that names millions of chunks is refused by
	// their number, not unpacked into memory first.
	var many bytes.Buffer
	zw = gzip.NewWriter(&many)
	_, _ = zw.Write([]byte(`{"id":"b_http0007","target":{"parent":"` + root + `","name":"x.bin"},"mtime":1,"ifNoneMatch":"*","manifest":{"chunker":"cdc1","size":1,"hash":"` + hashOf(body) + `","hashes":[],"sizes":[`))
	_, _ = zw.Write(bytes.Repeat([]byte("0,"), 6<<20))
	_, _ = zw.Write([]byte(`0]}}`))
	_ = zw.Close()
	if r := must(t, d.raw("POST", up, many.Bytes(), map[string]string{"Content-Encoding": "gzip"}), 422); r.code() != "manifest_invalid" ||
		r.body["details"].(map[string]any)["reason"] != "chunks" {
		t.Fatalf("%d compressed bytes naming six million chunks: %s", many.Len(), r.raw)
	}
	var srcs bytes.Buffer
	zw = gzip.NewWriter(&srcs)
	_, _ = zw.Write([]byte(`{"id":"b_http0008","sources":[`))
	_, _ = zw.Write(bytes.Repeat([]byte(`"",`), 4<<20))
	_, _ = zw.Write([]byte(`""]}`))
	_ = zw.Close()
	if r := must(t, d.raw("POST", up, srcs.Bytes(), map[string]string{"Content-Encoding": "gzip"}), 422); r.code() != "invalid" {
		t.Fatalf("four million sources: %s", r.raw)
	}
	if r := must(t, d.raw("PUT", up+"/b_http0001/chunks/-1", []byte("x"), map[string]string{"X-Hearth-Hash": hashOf([]byte("x"))}), 422); r.code() != "chunk_range" {
		t.Fatal(r.raw)
	}

	// Chunks: the wrong hash, the wrong length, out of range, no session.
	c1 := body[m.Offset(1) : m.Offset(1)+int64(m.Sizes[1])]
	if r := must(t, d.raw("PUT", up+"/b_http0001/chunks/1", c1, map[string]string{"X-Hearth-Hash": hashOf([]byte("x"))}), 422); r.code() != "hash_mismatch" {
		t.Fatal(r.raw)
	}
	if r := must(t, d.raw("PUT", up+"/b_http0001/chunks/1", c1[:10], map[string]string{"X-Hearth-Hash": hashOf(c1)}), 422); r.code() != "chunk_size" ||
		r.body["details"].(map[string]any)["expected"] != float64(len(c1)) {
		t.Fatal(r.raw)
	}
	if r := must(t, d.raw("PUT", up+"/b_http0001/chunks/"+strconv.Itoa(n), c1, map[string]string{"X-Hearth-Hash": hashOf(c1)}), 422); r.code() != "chunk_range" {
		t.Fatal(r.raw)
	}
	if r := must(t, d.raw("PUT", up+"/b_nosuch01/chunks/0", c1, map[string]string{"X-Hearth-Hash": hashOf(c1)}), 404); r.code() != "upload_gone" {
		t.Fatal(r.raw)
	}
	c := must(t, d.putBlock("b_http0001", m, 1, body), 200).body["chunk"].(map[string]any)
	if c["index"] != 1.0 || c["size"] != float64(len(c1)) || c["hash"] != hashOf(c1) {
		t.Fatal(c)
	}
	// A finish with chunks missing names them; the status too.
	fin := must(t, d.do("POST", up+"/b_http0001/finish", nil), 409)
	if fin.code() != "blocks_missing" || len(ints(fin.body["details"].(map[string]any)["need"])) != n-1 {
		t.Fatal(fin.raw)
	}
	st := must(t, d.do("GET", up+"/b_http0001", nil), 200).body["upload"].(map[string]any)
	need := ints(st["need"])
	if len(need) != n-1 || need[0] != 0 || need[1] != 2 {
		t.Fatal(st)
	}
	// Section 10's doors do not know this session.
	if r := must(t, d.do("GET", "/api/v1/sync/uploads/b_http0001", nil), 404); r.code() != "upload_gone" {
		t.Fatal(r.raw)
	}
	for _, i := range need {
		must(t, d.putBlock("b_http0001", m, i, body), 200)
	}
	fin = must(t, d.do("POST", up+"/b_http0001/finish", nil), 201)
	f := entryOfResp(t, fin)
	if f.hash != hashOf(body) || fin.header.Get("ETag") != `"`+f.etag+`"` || fin.header.Get("X-Hearth-Hash") != f.hash {
		t.Fatalf("%s %v", fin.raw, fin.header)
	}
	if rep := must(t, d.do("POST", up+"/b_http0001/finish", nil), 201); string(rep.raw) != string(fin.raw) {
		t.Fatalf("a finish asked again answered\n%s\nnot\n%s", rep.raw, fin.raw)
	}
	st = must(t, d.do("GET", up+"/b_http0001", nil), 200).body["upload"].(map[string]any)
	if st["state"] != "finished" || st["entry"].(map[string]any)["id"] != f.id || len(ints(st["need"])) != 0 {
		t.Fatal(st)
	}
	if r := must(t, d.putBlock("b_http0001", m, 0, body), 409); r.code() != "upload_finished" {
		t.Fatal(r.raw)
	}

	// B-doors: the same bytes through the sync read and through WebDAV.
	if !bytes.Equal(d.content(t, f), body) {
		t.Fatal("the sync API's read is not the body")
	}
	if dav := must(t, d.raw("GET", "/remote.php/dav/files/dan/big.bin", nil, nil), 200); !bytes.Equal(dav.raw, body) {
		t.Fatal("WebDAV's read is not the body")
	}

	// 21.8: the manifest of that version is the server's own cut, and a
	// chunk of it is a range of the file.
	const fm = "/api/v1/sync/files/"
	must(t, d.do("GET", fm+f.id+"/manifest", nil), 428)
	if r := must(t, d.raw("GET", fm+f.id+"/manifest", nil, map[string]string{"If-Match": `"stale"`}), 412); r.code() != "precondition" {
		t.Fatal(r.raw)
	}
	must(t, d.raw("GET", fm+"999999999/manifest", nil, map[string]string{"If-Match": `"x"`}), 404)
	mr := must(t, d.raw("GET", fm+f.id+"/manifest", nil, map[string]string{"If-Match": `"` + f.etag + `"`}), 200)
	want, _ := manifestBody(t, body)
	wantRaw, _ := json.Marshal(want)
	gotRaw, _ := json.Marshal(mr.body["manifest"])
	var wantAny, gotAny any
	_ = json.Unmarshal(wantRaw, &wantAny)
	_ = json.Unmarshal(gotRaw, &gotAny)
	if mr.body["id"] != f.id || mr.body["etag"] != f.etag || string(mustJSON(gotAny)) != string(mustJSON(wantAny)) {
		t.Fatalf("manifest: %.300s", mr.raw)
	}
	off, size := m.Offset(2), int64(m.Sizes[2])
	rg := must(t, d.raw("GET", fm+f.id+"/content", nil, map[string]string{"If-Match": `"` + f.etag + `"`,
		"Range": "bytes=" + strconv.FormatInt(off, 10) + "-" + strconv.FormatInt(off+size-1, 10)}), 206)
	if hashOf(rg.raw) != want["hashes"].([]string)[2] {
		t.Fatal("a chunk fetched as a range is not the manifest's chunk")
	}
	// A small file has none; a folder is not a file.
	small := entryOfResp(t, must(t, d.create(root, "small.txt", []byte("small")), 201))
	if r := must(t, d.raw("GET", fm+small.id+"/manifest", nil, map[string]string{"If-Match": `"` + small.etag + `"`}), 409); r.code() != "blocks_unsupported" ||
		r.body["details"].(map[string]any)["reason"] != "small" {
		t.Fatal(r.raw)
	}
	if r := must(t, d.raw("GET", fm+root+"/manifest", nil, map[string]string{"If-Match": `"x"`}), 409); r.code() != "is_folder" {
		t.Fatal(r.raw)
	}

	// A file that arrived whole (WebDAV): 202 until it is cut, then its
	// manifest; and it supplies the next block upload, which sends only
	// what changed.
	whole := noise(18<<20, 2)
	must(t, d.raw("PUT", "/remote.php/dav/files/dan/whole.bin", whole, nil), 201)
	var wid int64
	var w syncFile
	if err := e.app.Pool.QueryRow(context.Background(), "SELECT id, etag FROM fs_entries WHERE name = 'whole.bin'").Scan(&wid, &w.etag); err != nil {
		t.Fatal(err)
	}
	w.id = strconv.FormatInt(wid, 10)
	ifw := map[string]string{"If-Match": `"` + w.etag + `"`}
	if r := must(t, d.raw("GET", fm+w.id+"/manifest", nil, ifw), 202); r.body["state"] != "computing" || r.header.Get("Retry-After") == "" {
		t.Fatalf("%s %v", r.raw, r.header)
	}
	if err := e.app.Files.CutFile(context.Background(), wid, 0); err != nil {
		t.Fatal(err)
	}
	must(t, d.raw("GET", fm+w.id+"/manifest", nil, ifw), 200)
	changed := bytes.Clone(whole)
	copy(changed[9<<20:], noise(1<<20, 3))
	mb, cm := manifestBody(t, changed)
	rep := map[string]any{"id": "b_http0010", "target": map[string]any{"file": w.id}, "manifest": mb, "mtime": time.Now().UnixMicro(), "ifMatch": w.etag}
	need = ints(must(t, d.do("POST", up, rep), 201).body["upload"].(map[string]any)["need"])
	if len(need) == 0 || len(need) > 3 {
		t.Fatalf("an edit of one MiB needs %v of %d chunks", need, len(cm.Sizes))
	}
	for _, i := range need {
		must(t, d.putBlock("b_http0010", cm, i, changed), 200)
	}
	g := entryOfResp(t, must(t, d.do("POST", up+"/b_http0010/finish", nil), 200))
	if g.id != w.id || g.etag == w.etag || g.hash != hashOf(changed) || !bytes.Equal(d.content(t, g), changed) {
		t.Fatal(g)
	}
	if dav := must(t, d.raw("GET", "/remote.php/dav/files/dan/whole.bin", nil, nil), 200); !bytes.Equal(dav.raw, changed) {
		t.Fatal("WebDAV's read of the file replaced by blocks is not the body")
	}
	rep["id"] = "b_http0011"
	if r := must(t, d.do("POST", up, rep), 412); r.code() != "precondition" {
		t.Fatal(r.raw)
	}

	// Abort: 204, then gone, and 204 again; section 10's abort leaves a
	// block upload alone.
	ab, _ := blockStart(t, "b_http0020", root, "aborted.bin", noise(9<<20, 4))
	must(t, d.do("POST", up, ab), 201)
	must(t, d.do("DELETE", "/api/v1/sync/uploads/b_http0020", nil), 204)
	must(t, d.do("GET", up+"/b_http0020", nil), 200)
	must(t, d.do("DELETE", up+"/b_http0020", nil), 204)
	if r := must(t, d.do("GET", up+"/b_http0020", nil), 404); r.code() != "upload_gone" {
		t.Fatal(r.raw)
	}
	must(t, d.do("DELETE", up+"/b_http0020", nil), 204)
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
