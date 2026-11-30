package httpapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The contract's acceptance tests of the write path through the doors
// themselves (docs/sync-api.md 18.1 to 18.4): the sync API and WebDAV on
// one running Hearth, each alone and mixed. The same races at the service
// both doors call, with the proof that they fail without the holds, are
// in internal/files (races_test.go).

// doorRounds is how often a race through the doors is run (the contract:
// 200). HTTP_RACE_ROUNDS lowers it for a quick run while building.
func doorRounds(def int) int {
	if n, err := strconv.Atoi(os.Getenv("HTTP_RACE_ROUNDS")); err == nil && n > 0 {
		return n
	}
	return def
}

// try is raw for goroutines: it gives the transport's error instead of
// ending the test from the wrong goroutine.
func (c *syncClient) try(method, path string, body io.Reader, size int64, h map[string]string) (resp, error) {
	req, _ := http.NewRequest(method, c.e.base+path, body)
	req.ContentLength = size
	req.Header.Set("X-Hearth-Sync-Api", "1")
	req.Header.Set("User-Agent", "hearth-sync/0.0.1 (linux; test)")
	req.Header.Set("Authorization", "Bearer "+c.token)
	for k, v := range h {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return resp{}, err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	out := resp{status: res.StatusCode, header: res.Header, raw: b}
	_ = json.Unmarshal(b, &out.body)
	return out, nil
}

// door is one way to replace or create a file with a condition: the sync
// API or WebDAV. Both answer 2xx to the winner; refused is the status the
// door gives the losers.
type door struct {
	name string
	// replace puts body to the file (id for the sync API, its path for
	// WebDAV) if its etag is still etag.
	replace func(d *syncClient, id, path, etag string, body []byte) (resp, error)
	// create puts body at a new name if nothing has it.
	create         func(d *syncClient, root, name string, body []byte) (resp, error)
	lostReplace    int
	lostCreate     int
	lostCreateCode string
}

var (
	syncDoor = door{name: "sync",
		replace: func(d *syncClient, id, _, etag string, body []byte) (resp, error) {
			return d.try("PUT", "/api/v1/sync/files/"+id+"/content", bytes.NewReader(body), int64(len(body)), map[string]string{
				"If-Match": `"` + etag + `"`, "X-Hearth-Hash": hashOf(body), "X-Hearth-MTime": strconv.FormatInt(time.Now().UnixMicro(), 10)})
		},
		create: func(d *syncClient, root, name string, body []byte) (resp, error) {
			return d.try("PUT", "/api/v1/sync/files?parent="+root+"&name="+name, bytes.NewReader(body), int64(len(body)), map[string]string{
				"If-None-Match": "*", "X-Hearth-Hash": hashOf(body), "X-Hearth-MTime": strconv.FormatInt(time.Now().UnixMicro(), 10)})
		},
		lostReplace: 412, lostCreate: 409, lostCreateCode: "exists"}
	davDoor = door{name: "webdav",
		replace: func(d *syncClient, _, path, etag string, body []byte) (resp, error) {
			return d.try("PUT", "/remote.php/dav/files/dan"+path, bytes.NewReader(body), int64(len(body)), map[string]string{"If-Match": `"` + etag + `"`})
		},
		create: func(d *syncClient, _, name string, body []byte) (resp, error) {
			return d.try("PUT", "/remote.php/dav/files/dan/"+name, bytes.NewReader(body), int64(len(body)), map[string]string{"If-None-Match": "*"})
		},
		lostReplace: 412, lostCreate: 412}
)

// doorsOf gives writer i its door: one door for all, or the two in turn.
func doorsOf(mode string) func(i int) door {
	switch mode {
	case "sync":
		return func(int) door { return syncDoor }
	case "webdav":
		return func(int) door { return davDoor }
	}
	return func(i int) door {
		if i%2 == 0 {
			return syncDoor
		}
		return davDoor
	}
}

// dbCount reads one number straight from the database.
func (e *env) dbCount(sql string, args ...any) int64 {
	e.t.Helper()
	var n int64
	if err := e.app.Pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// entryNow is the entry as the sync API shows it now.
func (c *syncClient) entryNow(t *testing.T, id string) syncFile {
	t.Helper()
	return entryOfResp(t, must(t, c.do("GET", "/api/v1/sync/files/"+id, nil), 200))
}

// content reads a file's bytes at its etag.
func (c *syncClient) content(t *testing.T, f syncFile) []byte {
	t.Helper()
	return must(t, c.raw("GET", "/api/v1/sync/files/"+f.id+"/content", nil, map[string]string{"If-Match": `"` + f.etag + `"`}), 200).raw
}

// TestA1Doors: 50 writers put different contents to one file with one
// If-Match, through the sync API, through WebDAV, and mixed: exactly one
// 2xx, 49 answers 412; the content is the winner's; exactly one version
// and one number. 200 rounds each.
func TestA1Doors(t *testing.T) {
	for _, mode := range []string{"sync", "webdav", "mixed"} {
		t.Run(mode, func(t *testing.T) {
			e, _, d, root := syncHome(t)
			f := entryOfResp(t, must(t, d.create(root, "f.txt", []byte("first")), 201))
			pick := doorsOf(mode)
			const writers = 50
			for round := 0; round < doorRounds(200); round++ {
				versions := e.dbCount(`SELECT count(*) FROM file_versions WHERE file_id = $1`, f.id)
				var wins, lost atomic.Int32
				var winner, odd atomic.Value
				var wg sync.WaitGroup
				for i := 0; i < writers; i++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						body := []byte(fmt.Sprintf("%s round %d writer %d", mode, round, i))
						r, err := pick(i).replace(d, f.id, "/f.txt", f.etag, body)
						switch {
						case err != nil:
							odd.Store(err.Error())
						case r.status/100 == 2:
							wins.Add(1)
							winner.Store(body)
						case r.status == pick(i).lostReplace:
							lost.Add(1)
						default:
							odd.Store(fmt.Sprintf("%s answered %d: %s", pick(i).name, r.status, r.raw))
						}
					}()
				}
				wg.Wait()
				if o := odd.Load(); o != nil {
					t.Fatalf("round %d: %v", round, o)
				}
				if wins.Load() != 1 || lost.Load() != writers-1 {
					t.Fatalf("round %d: %d writers won, %d were refused", round, wins.Load(), lost.Load())
				}
				now := d.entryNow(t, f.id)
				want := winner.Load().([]byte)
				if got := d.content(t, now); !bytes.Equal(got, want) || now.hash != hashOf(want) {
					t.Fatalf("round %d: the file holds %q (hash %s), the winner wrote %q", round, got, now.hash, want)
				}
				if now.seq != f.seq+1 {
					t.Fatalf("round %d: the number went from %v to %v: not one number", round, f.seq, now.seq)
				}
				if v := e.dbCount(`SELECT count(*) FROM file_versions WHERE file_id = $1`, f.id) - versions; v > 1 {
					// At most one: versions seconds apart are thinned.
					t.Fatalf("round %d: %d versions were made", round, v)
				}
				f = now
			}
		})
	}
}

// TestA2Doors: 50 creators of one new name with If-None-Match: one 201,
// the rest 409 exists on the sync API and 412 on WebDAV; one entry.
func TestA2Doors(t *testing.T) {
	for _, mode := range []string{"sync", "webdav", "mixed"} {
		t.Run(mode, func(t *testing.T) {
			e, _, d, root := syncHome(t)
			pick := doorsOf(mode)
			const writers = 50
			for round := 0; round < doorRounds(100); round++ {
				name := fmt.Sprintf("new-%d.txt", round)
				var wins, lost atomic.Int32
				var odd atomic.Value
				var wg sync.WaitGroup
				for i := 0; i < writers; i++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						dr := pick(i)
						r, err := dr.create(d, root, name, []byte(fmt.Sprintf("creator %d", i)))
						switch {
						case err != nil:
							odd.Store(err.Error())
						case r.status == 201:
							wins.Add(1)
						case r.status == dr.lostCreate && (dr.lostCreateCode == "" || r.code() == dr.lostCreateCode):
							lost.Add(1)
						default:
							odd.Store(fmt.Sprintf("%s answered %d: %s", dr.name, r.status, r.raw))
						}
					}()
				}
				wg.Wait()
				if o := odd.Load(); o != nil {
					t.Fatalf("round %d: %v", round, o)
				}
				if wins.Load() != 1 || lost.Load() != writers-1 {
					t.Fatalf("round %d: %d creators won, %d were refused", round, wins.Load(), lost.Load())
				}
				if n := e.dbCount(`SELECT count(*) FROM fs_entries WHERE name = $1`, name); n != 1 {
					t.Fatalf("round %d: %d entries have the name", round, n)
				}
			}
		})
	}
}

// slowBody sends its bytes one at a time with a pause between.
type slowBody struct {
	data  []byte
	pause time.Duration
	sent  atomic.Int32
}

func (s *slowBody) Read(p []byte) (int, error) {
	n := int(s.sent.Load())
	if n >= len(s.data) {
		return 0, io.EOF
	}
	time.Sleep(s.pause)
	p[0] = s.data[n]
	s.sent.Add(1)
	return 1, nil
}

// TestA5: a writer that sends its body slowly does not delay another
// writer of the same file: the second is answered while the first is
// still sending, and the first, whose condition no longer holds when its
// body is complete, is refused.
func TestA5(t *testing.T) {
	_, _, d, root := syncHome(t)
	f := entryOfResp(t, must(t, d.create(root, "f.txt", []byte("first")), 201))
	slow := &slowBody{data: bytes.Repeat([]byte("s"), 30), pause: 100 * time.Millisecond} // three seconds of body
	type answer struct {
		r   resp
		err error
	}
	slowDone := make(chan answer, 1)
	go func() {
		r, err := d.try("PUT", "/api/v1/sync/files/"+f.id+"/content", slow, int64(len(slow.data)), map[string]string{
			"If-Match": `"` + f.etag + `"`, "X-Hearth-Hash": hashOf(slow.data), "X-Hearth-MTime": "1700000000000000"})
		slowDone <- answer{r, err}
	}()
	// Once the slow body is on its way, the second writer comes and goes.
	for slow.sent.Load() < 3 {
		time.Sleep(10 * time.Millisecond)
	}
	start := time.Now()
	r := must(t, d.replace(f.id, f.etag, []byte("quick"), time.Now().UnixMicro()), 200)
	took := time.Since(start)
	if int(slow.sent.Load()) >= len(slow.data) {
		t.Fatalf("the quick writer was answered only after the slow body was complete (%v)", took)
	}
	select {
	case a := <-slowDone:
		t.Fatalf("the slow writer was answered before its body was complete: %d %s %v", a.r.status, a.r.raw, a.err)
	default:
	}
	quick := entryOfResp(t, r)
	a := <-slowDone
	if a.err != nil || a.r.status != 412 {
		t.Fatalf("the slow writer, whose etag was overtaken: %d %s %v", a.r.status, a.r.raw, a.err)
	}
	if now := d.entryNow(t, f.id); now.etag != quick.etag || string(d.content(t, now)) != "quick" {
		t.Fatalf("the file is not the quick writer's: %+v", now)
	}
	t.Logf("the quick writer took %v while the slow body arrived", took)
}

// TestB2: a body altered after its hash was announced (one bit) is 422
// hash_mismatch, on a replace and on a create; the file, its versions,
// its etag and its number are as before, and nothing was created.
func TestB2(t *testing.T) {
	e, _, d, root := syncHome(t)
	f := entryOfResp(t, must(t, d.create(root, "f.txt", []byte("the content")), 201))
	versions := e.dbCount(`SELECT count(*) FROM file_versions`)
	good := []byte("what was announced")
	bad := append([]byte(nil), good...)
	bad[3] ^= 1
	h := map[string]string{"If-Match": `"` + f.etag + `"`, "X-Hearth-Hash": hashOf(good), "X-Hearth-MTime": "1700000000000000"}
	r := must(t, d.raw("PUT", "/api/v1/sync/files/"+f.id+"/content", bad, h), 422)
	det, _ := r.body["details"].(map[string]any)
	if r.code() != "hash_mismatch" || det["expected"] != hashOf(good) || det["actual"] != hashOf(bad) {
		t.Fatal(string(r.raw))
	}
	if now := d.entryNow(t, f.id); now != f || string(d.content(t, now)) != "the content" {
		t.Fatalf("the file changed: %+v, was %+v", now, f)
	}
	if n := e.dbCount(`SELECT count(*) FROM file_versions`); n != versions {
		t.Fatalf("a version was made: %d", n)
	}
	r = must(t, d.raw("PUT", "/api/v1/sync/files?parent="+root+"&name=g.txt", bad,
		map[string]string{"If-None-Match": "*", "X-Hearth-Hash": hashOf(good), "X-Hearth-MTime": "1700000000000000"}), 422)
	if r.code() != "hash_mismatch" || e.dbCount(`SELECT count(*) FROM fs_entries WHERE name = 'g.txt'`) != 0 {
		t.Fatalf("a refused create left something: %s", r.raw)
	}
	if n := e.dbCount(`SELECT count(*) FROM fs_intents`); n != 0 {
		t.Fatalf("%d intents left", n)
	}
}

// versionHashes are the content hashes of a file's kept versions.
func (e *env) versionHashes(id string) map[string]bool {
	e.t.Helper()
	rows, err := e.app.Pool.Query(context.Background(), `SELECT content_hash FROM file_versions WHERE file_id = $1`, id)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var h []byte
		_ = rows.Scan(&h)
		out[fmt.Sprintf("sha256:%x", h)] = true
	}
	return out
}

// TestC1toC3: the etag renews on every change of content and only then
// (18.3), through the sync API and through WebDAV with X-OC-MTime.
//
//   - C1: `aaaa` at time T, then `bbbb` at the same T: another etag, a new
//     number, the feed carries it, and `aaaa` is a version.
//   - C2: the same bytes at the same time again: etag, number and versions
//     unchanged.
//   - C3: the same bytes at another time: a new etag and number, no new
//     version.
func TestC1toC3(t *testing.T) {
	const T = int64(1700000000) // seconds: WebDAV's precision
	put := map[string]func(d *syncClient, f *syncFile, name string, body []byte, secs int64) resp{
		"sync": func(d *syncClient, f *syncFile, _ string, body []byte, secs int64) resp {
			return d.replace(f.id, f.etag, body, secs*1e6)
		},
		"webdav": func(d *syncClient, _ *syncFile, name string, body []byte, secs int64) resp {
			return d.raw("PUT", "/remote.php/dav/files/dan/"+name, body, map[string]string{"X-OC-MTime": strconv.FormatInt(secs, 10)})
		},
	}
	for mode, write := range put {
		t.Run(mode, func(t *testing.T) {
			e, _, d, root := syncHome(t)
			f := entryOfResp(t, must(t, d.raw("PUT", "/api/v1/sync/files?parent="+root+"&name=f.txt", []byte("aaaa"),
				map[string]string{"If-None-Match": "*", "X-Hearth-Hash": hashOf([]byte("aaaa")), "X-Hearth-MTime": strconv.FormatInt(T*1e6, 10)}), 201))
			tree := must(t, d.do("GET", "/api/v1/sync/tree?mount=home", nil), 200)
			cursor := tree.body["cursor"].(string)
			step := func(body string, secs int64) syncFile {
				t.Helper()
				if r := write(d, &f, "f.txt", []byte(body), secs); r.status/100 != 2 {
					t.Fatalf("write: %d %s", r.status, r.raw)
				}
				return d.entryNow(t, f.id)
			}

			// C1.
			c1 := step("bbbb", T)
			if c1.etag == f.etag || c1.seq <= f.seq || c1.hash != hashOf([]byte("bbbb")) {
				t.Fatalf("C1: same size and time, other bytes: %+v, was %+v", c1, f)
			}
			if !e.versionHashes(f.id)[hashOf([]byte("aaaa"))] {
				t.Fatalf("C1: the replaced content is not a version: %v", e.versionHashes(f.id))
			}
			ch := must(t, d.do("GET", "/api/v1/sync/changes?mount=home&cursor="+cursor, nil), 200)
			found := false
			for _, c := range ch.body["changes"].([]any) {
				if en, ok := c.(map[string]any)["upsert"].(map[string]any); ok && en["id"] == f.id && en["etag"] == c1.etag {
					found = true
				}
			}
			if !found {
				t.Fatalf("C1: the feed does not carry the new etag: %s", ch.raw)
			}
			f = c1

			// C2.
			versions := len(e.versionHashes(f.id))
			c2 := step("bbbb", T)
			if c2 != f || len(e.versionHashes(f.id)) != versions {
				t.Fatalf("C2: the same bytes at the same time changed something: %+v, was %+v", c2, f)
			}

			// C3.
			c3 := step("bbbb", T+60)
			if c3.etag == f.etag || c3.seq <= f.seq || c3.hash != f.hash || len(e.versionHashes(f.id)) != versions {
				t.Fatalf("C3: the same bytes at another time: %+v, was %+v, versions %d (were %d)", c3, f, len(e.versionHashes(f.id)), versions)
			}
		})
	}
}

// TestD4: the feed after a replacing move, read by a client that held
// both entries: the occupant gone as trashed, then the moved entry at its
// new name, in that order, so the client's tree equals the server's. And
// the trash holds the displaced bytes (I1).
func TestD4(t *testing.T) {
	e, _, d, root := syncHome(t)
	occ := entryOfResp(t, must(t, d.create(root, "name.txt", []byte("the occupant")), 201))
	src := entryOfResp(t, must(t, d.create(root, "src.txt", []byte("the mover")), 201))
	tree := must(t, d.do("GET", "/api/v1/sync/tree?mount=home", nil), 200)
	held := map[string]string{} // id -> name: the client's tree
	for _, en := range tree.body["entries"].([]any) {
		m := en.(map[string]any)
		held[m["id"].(string)] = m["name"].(string)
	}
	must(t, d.do("POST", "/api/v1/sync/files/"+src.id+"/move", map[string]any{"parent": root, "name": "name.txt", "ifMatch": src.etag,
		"replace": map[string]any{"id": occ.id, "ifMatch": occ.etag}}), 200)
	ch := must(t, d.do("GET", "/api/v1/sync/changes?mount=home&cursor="+tree.body["cursor"].(string), nil), 200)
	var order []string
	for _, c := range ch.body["changes"].([]any) {
		m := c.(map[string]any)
		if g, ok := m["gone"].(map[string]any); ok {
			order = append(order, "gone "+g["id"].(string)+" "+g["reason"].(string))
			delete(held, g["id"].(string))
		}
		if en, ok := m["upsert"].(map[string]any); ok {
			order = append(order, "entry "+en["id"].(string)+" "+en["name"].(string))
			held[en["id"].(string)] = en["name"].(string)
		}
	}
	want := []string{"gone " + occ.id + " trashed", "entry " + src.id + " name.txt"}
	if fmt.Sprint(order) != fmt.Sprint(want) {
		t.Fatalf("the feed: %v, want %v (%s)", order, want, ch.raw)
	}
	// The client's tree is the server's.
	now := must(t, d.do("GET", "/api/v1/sync/tree?mount=home", nil), 200)
	server := map[string]string{}
	for _, en := range now.body["entries"].([]any) {
		m := en.(map[string]any)
		server[m["id"].(string)] = m["name"].(string)
	}
	if fmt.Sprint(held) != fmt.Sprint(server) {
		t.Fatalf("the client holds %v, the server has %v", held, server)
	}
	// I1: the displaced bytes are in the trash, the same bytes.
	var item int64
	if err := e.app.Pool.QueryRow(context.Background(), `SELECT id FROM trash_items`).Scan(&item); err != nil {
		t.Fatal(err)
	}
	rc, err := e.app.Files.Primary().Read(context.Background(), "trash/"+strconv.FormatInt(item, 10), 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(rc)
	rc.Close()
	if sum := sha256.Sum256(body); fmt.Sprintf("sha256:%x", sum) != occ.hash {
		t.Fatalf("the trash holds %q, not the occupant's bytes", body)
	}
}
