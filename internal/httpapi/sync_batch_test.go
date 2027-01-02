package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/httpapi"
)

// batchItem is one file of an uploaded batch as a test writes it.
type batchItem struct {
	line map[string]any
	body []byte
}

// batchCreate is a create item with its size, hash and time filled in.
func batchCreate(parent, name string, body []byte) batchItem {
	return batchItem{line: map[string]any{"op": "create", "parent": parent, "name": name,
		"size": len(body), "hash": hashOf(body), "mtime": time.Now().UnixMicro()}, body: body}
}

// batchReplace is a replace item conditional on etag.
func batchReplace(id, etag string, body []byte) batchItem {
	return batchItem{line: map[string]any{"op": "replace", "id": id, "ifMatch": etag,
		"size": len(body), "hash": hashOf(body), "mtime": time.Now().UnixMicro()}, body: body}
}

// batchBody frames items as section 22.1 says: a line of JSON, then the
// bytes.
func batchBody(items ...batchItem) []byte {
	var b bytes.Buffer
	for _, it := range items {
		line, _ := json.Marshal(it.line)
		b.Write(line)
		b.WriteByte('\n')
		b.Write(it.body)
	}
	return b.Bytes()
}

// batchUp sends an uploaded batch.
func (c *syncClient) batchUp(body []byte) resp {
	return c.raw("POST", "/api/v1/sync/batch/files", body, map[string]string{"Content-Type": "application/vnd.hearth.batch"})
}

// results reads an uploaded batch's answer.
func results(t *testing.T, r resp) []map[string]any {
	t.Helper()
	list, ok := r.body["results"].([]any)
	if !ok {
		t.Fatalf("no results in %s", r.raw)
	}
	out := make([]map[string]any, len(list))
	for i, x := range list {
		out[i] = x.(map[string]any)
	}
	return out
}

// readItem is one file of a batch read's answer.
type readItem struct {
	line map[string]any
	body []byte
}

// parseBatchRead reads a batch read's framed answer; ended says whether
// the end line was there, with its count.
func parseBatchRead(t *testing.T, raw []byte) (items []readItem, ended int) {
	t.Helper()
	ended = -1
	for len(raw) > 0 {
		nl := bytes.IndexByte(raw, '\n')
		if nl < 0 {
			t.Fatalf("a line without its end: %q", raw)
		}
		var line map[string]any
		if err := json.Unmarshal(raw[:nl], &line); err != nil {
			t.Fatalf("line %q: %v", raw[:nl], err)
		}
		raw = raw[nl+1:]
		if n, ok := line["end"].(float64); ok {
			if len(raw) != 0 {
				t.Fatalf("bytes after the end line: %q", raw)
			}
			return items, int(n)
		}
		it := readItem{line: line}
		if line["status"] == 200.0 {
			size := int(line["size"].(float64))
			it.body, raw = raw[:size], raw[size:]
		}
		items = append(items, it)
	}
	return items, ended
}

// batchRead asks for files by id and etag.
func (c *syncClient) batchRead(t *testing.T, files ...syncFile) ([]readItem, int) {
	t.Helper()
	asked := []map[string]string{}
	for _, f := range files {
		asked = append(asked, map[string]string{"id": f.id, "etag": f.etag})
	}
	r := must(t, c.do("POST", "/api/v1/sync/batch/content", map[string]any{"files": asked}), 200)
	if ct := r.header.Get("Content-Type"); ct != "application/vnd.hearth.batch" {
		t.Fatalf("content type %q", ct)
	}
	return parseBatchRead(t, r.raw)
}

// TestSyncBatchUpload: section 22.2. Each item is its own write of 9.1
// or 9.2: done or refused alone, with the answer it would have had
// alone, in the order sent.
func TestSyncBatchUpload(t *testing.T) {
	_, _, d, root := syncHome(t)
	hello := must(t, (&syncClient{e: d.e, noVersion: true}).do("GET", "/api/v1/sync/hello", nil), 200)
	lim := hello.body["limits"].(map[string]any)
	if feats := hello.body["features"].([]any); !slices.Contains(feats, any("batch")) ||
		lim["batchFilesMax"] != 256.0 || lim["batchBytesMax"] != 8388608.0 {
		t.Fatalf("hello: %v %v", hello.body["features"], lim)
	}

	old := entryOfResp(t, must(t, d.create(root, "old.txt", []byte("old")), 201))
	stale := entryOfResp(t, must(t, d.create(root, "stale.txt", []byte("first")), 201))
	must(t, d.replace(stale.id, stale.etag, []byte("second"), time.Now().UnixMicro()), 200)

	wrong := batchCreate(root, "wrong.txt", []byte("the bytes"))
	wrong.line["hash"] = hashOf([]byte("other bytes"))
	exec := batchCreate(root, "run.sh", []byte("#!/bin/sh\n"))
	exec.line["exec"] = true
	r := must(t, d.batchUp(batchBody(
		batchCreate(root, "a.txt", []byte("alpha")),
		batchCreate(root, "empty.txt", nil),
		batchCreate(root, "old.txt", []byte("taken")),
		batchReplace(old.id, old.etag, []byte("old, replaced")),
		batchReplace(stale.id, stale.etag, []byte("third")),
		wrong,
		batchCreate(root, "Café.txt", []byte("not nfc")),
		exec,
		batchCreate("999999999", "nowhere.txt", []byte("x")),
	)), 200)
	res := results(t, r)
	want := []struct {
		status float64
		code   any
	}{{201, nil}, {201, nil}, {409, "exists"}, {200, nil}, {412, "precondition"}, {422, "hash_mismatch"}, {422, "name_refused"}, {201, nil}, {404, "not_found"}}
	if len(res) != len(want) {
		t.Fatalf("%d results for %d items: %s", len(res), len(want), r.raw)
	}
	for i, w := range want {
		if res[i]["status"] != w.status || res[i]["code"] != w.code {
			t.Fatalf("item %d: want %v %v, got %v", i, w.status, w.code, res[i])
		}
	}
	// A done item carries its entry, authoritative as any write's (8.3).
	a := entryOfResp(t, resp{body: res[0], raw: r.raw})
	if a.hash != hashOf([]byte("alpha")) || string(d.content(t, a)) != "alpha" {
		t.Fatalf("a.txt: %v", res[0])
	}
	if e := res[1]["entry"].(map[string]any); e["size"] != 0.0 || e["hash"] != hashOf(nil) {
		t.Fatalf("the empty file: %v", e)
	}
	if e := res[7]["entry"].(map[string]any); e["exec"] != true {
		t.Fatalf("the execute bit: %v", e)
	}
	// A refusal carries what it carries alone (8.4): the present entry.
	if e := res[2]["details"].(map[string]any)["entry"].(map[string]any); e["id"] != old.id {
		t.Fatalf("exists: %v", res[2])
	}
	det := res[4]["details"].(map[string]any)
	if det["failed"] != "ifMatch" || det["entry"].(map[string]any)["hash"] != hashOf([]byte("second")) {
		t.Fatalf("stale replace: %v", res[4])
	}
	if got := d.entryNow(t, old.id); got.hash != hashOf([]byte("old, replaced")) || got.etag == old.etag {
		t.Fatalf("the replace: %v", got)
	}
	// Nothing of a refused item was stored.
	names := childNames(t, d, root)
	for _, n := range []string{"wrong.txt", "nowhere.txt", "Café.txt"} {
		if slices.Contains(names, n) {
			t.Fatalf("%s was stored: %v", n, names)
		}
	}

	// 8.5: the whole batch again, as after a lost answer. Each create is
	// 409 exists with the entry, whose hash is the one sent: done.
	again := results(t, must(t, d.batchUp(batchBody(
		batchCreate(root, "a.txt", []byte("alpha")),
		batchCreate(root, "empty.txt", nil),
	)), 200))
	for i, body := range [][]byte{[]byte("alpha"), nil} {
		e := again[i]["details"].(map[string]any)["entry"].(map[string]any)
		if again[i]["status"] != 409.0 || again[i]["code"] != "exists" || e["hash"] != hashOf(body) {
			t.Fatalf("repeat %d: %v", i, again[i])
		}
	}

	// Two items for one name: one is made, the other finds it there.
	two := results(t, must(t, d.batchUp(batchBody(
		batchCreate(root, "twice.txt", []byte("one")),
		batchCreate(root, "twice.txt", []byte("two")),
	)), 200))
	st := []float64{two[0]["status"].(float64), two[1]["status"].(float64)}
	slices.Sort(st)
	if st[0] != 201 || st[1] != 409 {
		t.Fatalf("two items for one name: %v", two)
	}
}

// childNames lists a folder's entries by name through the feed's listing.
func childNames(t *testing.T, d *syncClient, root string) []string {
	t.Helper()
	r := must(t, d.do("GET", "/api/v1/sync/tree?mount=home&limit=1000", nil), 200)
	var names []string
	for _, x := range r.body["entries"].([]any) {
		e := x.(map[string]any)
		if e["parent"] == root {
			names = append(names, e["name"].(string))
		}
	}
	return names
}

// TestSyncBatchUploadFraming: a request that is not a whole, well-formed
// batch is refused as a whole and writes nothing (22.2).
func TestSyncBatchUploadFraming(t *testing.T) {
	_, _, d, root := syncHome(t)
	good := batchCreate(root, "good.txt", []byte("good"))
	unknown := batchCreate(root, "u.txt", []byte("u"))
	unknown.line["ifMach"] = "typo"
	short := batchBody(good, batchCreate(root, "cut.txt", []byte("0123456789")))
	short = short[:len(short)-4]
	noSize := batchCreate(root, "n.txt", []byte("n"))
	delete(noSize.line, "size")
	otherOp := batchCreate(root, "o.txt", []byte("o"))
	otherOp.line["op"] = "delete"
	many := make([]batchItem, 257)
	for i := range many {
		many[i] = batchCreate(root, "m"+strconv.Itoa(i)+".txt", []byte{byte(i)})
	}
	big := make([]byte, 5<<20)
	for name, c := range map[string]struct {
		body   []byte
		status int
	}{
		"an unknown field":    {batchBody(good, unknown), 400},
		"bytes cut short":     {short, 400},
		"no size":             {batchBody(good, noSize), 400},
		"another operation":   {batchBody(good, otherOp), 400},
		"no item":             {nil, 400},
		"a line with no end":  {[]byte(`{"op":"create"`), 400},
		"more files than fit": {batchBody(many...), 413},
		"more bytes than fit": {batchBody(good, batchCreate(root, "b1", big), batchCreate(root, "b2", big)), 413},
	} {
		r := d.batchUp(c.body)
		if c.body == nil {
			r = d.batchUp([]byte{})
		}
		if r.status != c.status {
			t.Fatalf("%s: status %d, want %d: %s", name, r.status, c.status, r.raw)
		}
		// Past the batch's own limits: its own code, never a file's
		// `too_large` (which sends a file to a session; review S2).
		if c.status == 413 && r.code() != "batch_too_large" {
			t.Fatalf("%s: code %q, want batch_too_large: %s", name, r.code(), r.raw)
		}
	}
	if names := childNames(t, d, root); slices.ContainsFunc(names, func(n string) bool { return strings.HasSuffix(n, ".txt") || n == "b1" }) {
		t.Fatalf("a refused batch stored something: %v", names)
	}
	// A batch needs its conditions like any write: no hash, no time.
	bare := batchCreate(root, "bare.txt", []byte("x"))
	delete(bare.line, "mtime")
	if res := results(t, must(t, d.batchUp(batchBody(bare)), 200)); res[0]["status"] != 422.0 {
		t.Fatalf("an item without its time: %v", res[0])
	}
	// A replace without a condition is 428, as alone (8.1).
	f := entryOfResp(t, must(t, d.create(root, "f.txt", []byte("f")), 201))
	loose := batchReplace(f.id, f.etag, []byte("g"))
	delete(loose.line, "ifMatch")
	if res := results(t, must(t, d.batchUp(batchBody(loose)), 200)); res[0]["status"] != 428.0 {
		t.Fatalf("a replace without a condition: %v", res[0])
	}
}

// TestSyncBatchRead: section 22.3. Each file is the read of section 7
// it would be alone: the bytes of the etag named, or its refusal; the
// end line closes a whole answer.
func TestSyncBatchRead(t *testing.T) {
	_, _, d, root := syncHome(t)
	var made []syncFile
	bodies := [][]byte{[]byte("one"), nil, bytes.Repeat([]byte("three "), 5000)}
	for i, b := range bodies {
		made = append(made, entryOfResp(t, must(t, d.create(root, "f"+strconv.Itoa(i), b), 201)))
	}
	stale := entryOfResp(t, must(t, d.create(root, "stale", []byte("v1")), 201))
	now := entryOfResp(t, must(t, d.replace(stale.id, stale.etag, []byte("v2"), time.Now().UnixMicro()), 200))
	folder := must(t, d.do("POST", "/api/v1/sync/folders", map[string]string{"parent": root, "name": "dir"}), 201)
	dir := syncFile{id: folder.body["entry"].(map[string]any)["id"].(string), etag: "x"}

	items, ended := d.batchRead(t, made[0], stale, made[1], dir, syncFile{id: "999999999", etag: "x"}, made[2])
	if ended != 6 || len(items) != 6 {
		t.Fatalf("%d items, end %d", len(items), ended)
	}
	for at, i := range map[int]int{0: 0, 2: 1, 5: 2} {
		l := items[at].line
		if l["status"] != 200.0 || l["id"] != made[i].id || l["etag"] != made[i].etag || l["hash"] != hashOf(bodies[i]) ||
			!bytes.Equal(items[at].body, bodies[i]) || l["mtime"] == nil {
			t.Fatalf("file %d: %v", i, l)
		}
	}
	l := items[1].line
	if l["status"] != 412.0 || l["code"] != "precondition" || l["details"].(map[string]any)["entry"].(map[string]any)["etag"] != now.etag {
		t.Fatalf("the stale etag: %v", l)
	}
	if items[3].line["status"] != 409.0 || items[3].line["code"] != "is_folder" {
		t.Fatalf("the folder: %v", items[3].line)
	}
	if items[4].line["status"] != 404.0 {
		t.Fatalf("the unknown id: %v", items[4].line)
	}

	// Past batchBytesMax a file is not sent: 413 batch_full, read alone.
	var large []syncFile
	for i := range 3 {
		large = append(large, entryOfResp(t, must(t, d.create(root, "large"+strconv.Itoa(i), bytes.Repeat([]byte{byte('a' + i)}, 3<<20)), 201)))
	}
	items, ended = d.batchRead(t, large[0], large[1], large[2], made[0])
	if ended != 4 || items[0].line["status"] != 200.0 || items[1].line["status"] != 200.0 ||
		items[2].line["status"] != 413.0 || items[2].line["code"] != "batch_full" || items[3].line["status"] != 200.0 {
		t.Fatalf("past the limit: %v %v %v %v", items[0].line, items[1].line, items[2].line, items[3].line)
	}

	// The request's own limits: no file, and more than batchFilesMax.
	must(t, d.do("POST", "/api/v1/sync/batch/content", map[string]any{"files": []any{}}), 422)
	over := make([]map[string]string, 257)
	for i := range over {
		over[i] = map[string]string{"id": made[0].id, "etag": made[0].etag}
	}
	must(t, d.do("POST", "/api/v1/sync/batch/content", map[string]any{"files": over}), 422)
}

// TestSyncBatchBesideSingleRequests: a client built before the feature
// (one request a file, 9.1, 9.2 and section 7) and one that batches work
// on the same files, each seeing the other's writes as any write: the
// batch adds a door, and changes none.
func TestSyncBatchBesideSingleRequests(t *testing.T) {
	e, b, newer, root := syncHome(t)
	older := connectDevice(t, e, b, "Old laptop")

	// The old client creates; the new one reads it in a batch and
	// replaces it in a batch on the etag the old one was answered.
	f := entryOfResp(t, must(t, older.create(root, "shared.txt", []byte("from the old client")), 201))
	items, _ := newer.batchRead(t, f)
	if string(items[0].body) != "from the old client" {
		t.Fatalf("batch read of a single create: %v", items[0].line)
	}
	res := results(t, must(t, newer.batchUp(batchBody(
		batchReplace(f.id, f.etag, []byte("from the new client")),
		batchCreate(root, "new.txt", []byte("made in a batch")),
	)), 200))
	f2 := entryOfResp(t, resp{body: res[0]})
	made := entryOfResp(t, resp{body: res[1]})

	// The old client reads both alone, sees them in the feed, and its
	// replace on the old etag is 412 with the entry the batch wrote.
	if got := older.content(t, f2); string(got) != "from the new client" {
		t.Fatalf("single read of a batch replace: %q", got)
	}
	if got := older.content(t, made); string(got) != "made in a batch" {
		t.Fatalf("single read of a batch create: %q", got)
	}
	r := must(t, older.replace(f.id, f.etag, []byte("too late"), time.Now().UnixMicro()), 412)
	if r.body["details"].(map[string]any)["entry"].(map[string]any)["etag"] != f2.etag {
		t.Fatalf("stale single replace: %s", r.raw)
	}
	must(t, older.replace(made.id, made.etag, []byte("replaced alone"), time.Now().UnixMicro()), 200)
	feed := must(t, older.do("GET", "/api/v1/sync/tree?mount=home&limit=1000", nil), 200)
	if !strings.Contains(string(feed.raw), `"new.txt"`) || !strings.Contains(string(feed.raw), f2.etag) {
		t.Fatalf("the feed lacks the batch's writes: %s", feed.raw)
	}
	// A hello read by the old client still carries every limit it knew.
	hello := must(t, (&syncClient{e: e, noVersion: true}).do("GET", "/api/v1/sync/hello", nil), 200)
	lim := hello.body["limits"].(map[string]any)
	for _, k := range []string{"pageMax", "waitMax", "bodyMax", "chunkMin", "chunkMax", "chunksMax", "uploadTtl", "nameBytesMax", "hashesMax", "goneDays", "tokenRotateDays", "blocksChunker"} {
		if lim[k] == nil {
			t.Fatalf("hello lost %s: %v", k, lim)
		}
	}
}

// TestSyncBatchStalled: a device that announces a batch and then sends
// nothing gives its place back in a minute (here a moment), not after the
// half hour an upload may take, and so does one that sends a byte now and
// then; one that arrives slowly is waited for.
func TestSyncBatchStalled(t *testing.T) {
	_, _, d, root := syncHome(t)
	defer httpapi.SetSyncBatchStall(300 * time.Millisecond)()
	body, sender := io.Pipe()
	defer sender.Close()
	req, _ := http.NewRequest("POST", d.e.base+"/api/v1/sync/batch/files", body)
	req.ContentLength = 1000
	req.Header.Set("Content-Type", "application/vnd.hearth.batch")
	req.Header.Set("X-Hearth-Sync-Api", "1")
	req.Header.Set("Authorization", "Bearer "+d.token)
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("a batch that never comes: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != 503 || res.Header.Get("Retry-After") == "" {
		t.Fatalf("a batch that never comes: %d", res.StatusCode)
	}
	drip, drop := io.Pipe()
	defer drip.Close()
	go func() {
		for {
			if _, err := drop.Write([]byte("x")); err != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	req, _ = http.NewRequest("POST", d.e.base+"/api/v1/sync/batch/files", drip)
	req.ContentLength = 400_000
	req.Header.Set("Content-Type", "application/vnd.hearth.batch")
	req.Header.Set("X-Hearth-Sync-Api", "1")
	req.Header.Set("Authorization", "Bearer "+d.token)
	if res, err = (&http.Client{Timeout: 20 * time.Second}).Do(req); err != nil {
		t.Fatalf("a batch that drips: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != 503 {
		t.Fatalf("a batch that drips: %d", res.StatusCode)
	}
	// A slow line is not a quiet one: this takes several times as long as
	// nothing may be sent, and arrives.
	slow, feed := io.Pipe()
	whole := batchBody(batchCreate(root, "slow.txt", bytes.Repeat([]byte("s"), 20_000)))
	go func() {
		for part := range slices.Chunk(whole, len(whole)/10+1) {
			_, _ = feed.Write(part)
			time.Sleep(150 * time.Millisecond)
		}
		feed.Close()
	}()
	req, _ = http.NewRequest("POST", d.e.base+"/api/v1/sync/batch/files", slow)
	req.ContentLength = int64(len(whole))
	req.Header.Set("Content-Type", "application/vnd.hearth.batch")
	req.Header.Set("X-Hearth-Sync-Api", "1")
	req.Header.Set("Authorization", "Bearer "+d.token)
	if res, err = (&http.Client{Timeout: 20 * time.Second}).Do(req); err != nil {
		t.Fatalf("a batch over a slow line: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("a batch over a slow line: %d", res.StatusCode)
	}
	must(t, d.batchUp(batchBody(batchCreate(root, "after.txt", []byte("after")))), 200)
}
