package httpapi_test

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The device's epochs on every write (docs/sync-api.md 8.1, changelog
// (l), feature `epoch-writes`), through the API: every route refuses a
// write on an epoch that is not the storage's (412 epoch) and changes
// nothing; the same write on the present epoch is made; a device that
// sent the header once is held to it (428); a device that never did, and
// WebDAV, write as before; a restore between a plan and its write is
// refused, for one-request writes and for upload sessions alike. The
// judgment under the hold and its order against new epochs are
// internal/files' tests (epochs_test.go).

// homeEpoch is the home mount's epoch as the mounts answer gives it.
func homeEpoch(t *testing.T, c *syncClient) string {
	t.Helper()
	r := must(t, c.do("GET", "/api/v1/sync/mounts", nil), 200)
	return r.body["mounts"].([]any)[0].(map[string]any)["epoch"].(string)
}

// refusedEpoch checks a 412 epoch.
func refusedEpoch(t *testing.T, what string, r resp) {
	t.Helper()
	if r.status != 412 || r.code() != "epoch" {
		t.Fatalf("%s on a stale epoch: %d %s, want 412 epoch", what, r.status, r.raw)
	}
}

// entryNow is an entry as the server holds it now.
func entryNow(t *testing.T, c *syncClient, id string) syncFile {
	t.Helper()
	return entryOfResp(t, must(t, c.do("GET", "/api/v1/sync/files/"+id, nil), 200))
}

func TestSyncEpochWrites(t *testing.T) {
	e, b, d, root := syncHome(t)
	hello := must(t, (&syncClient{e: e, noVersion: true}).do("GET", "/api/v1/sync/hello", nil), 200)
	if !strings.Contains(string(hello.raw), `"epoch-writes"`) {
		t.Fatalf("hello does not list epoch-writes: %s", hello.raw)
	}
	w := connectDevice(t, e, b, "Desktop")
	epoch := homeEpoch(t, w)
	stale := "e_" + strings.Repeat("0", 32)

	// d is a client built before the feature: no header, as always.
	one := []byte("one")
	f := entryOfResp(t, must(t, d.create(root, "f.txt", one), 201))
	papers := entryOfResp(t, must(t, d.do("POST", "/api/v1/sync/folders", map[string]string{"parent": root, "name": "Papers"}), 201))
	listed := func() int {
		return len(must(t, d.do("GET", "/api/v1/sync/tree?mount=home", nil), 200).body["entries"].([]any))
	}
	entries := listed()

	// A malformed header is 400, before anything else.
	for _, bad := range []string{"not an epoch!", "e_a,,e_b", strings.Repeat("e_a,", 8) + "e_a"} {
		w.header = http.Header{"X-Hearth-Epoch": {bad}}
		if r := must(t, w.create(root, "x.txt", one), 400); r.code() != "bad_request" {
			t.Fatalf("header %q: %s", bad, r.raw)
		}
	}

	// Every write on a stale epoch: 412 epoch, nothing changed.
	w.header = http.Header{"X-Hearth-Epoch": {stale}}
	refusedEpoch(t, "a create", w.create(root, "s.txt", one))
	refusedEpoch(t, "a replace", w.replace(f.id, f.etag, []byte("two"), time.Now().UnixMicro()))
	refusedEpoch(t, "a change of mtime", w.do("PATCH", "/api/v1/sync/files/"+f.id, map[string]any{"ifMatch": f.etag, "mtime": 1700000000000000}))
	refusedEpoch(t, "a folder", w.do("POST", "/api/v1/sync/folders", map[string]string{"parent": root, "name": "New"}))
	refusedEpoch(t, "a move", w.do("POST", "/api/v1/sync/files/"+f.id+"/move", map[string]any{"parent": papers.id, "name": "f.txt", "ifMatch": f.etag}))
	refusedEpoch(t, "a copy", w.do("POST", "/api/v1/sync/files/"+f.id+"/copy", map[string]any{"parent": root, "name": "c.txt", "ifHash": f.hash}))
	refusedEpoch(t, "a delete", w.raw("DELETE", "/api/v1/sync/files/"+f.id, nil, map[string]string{"If-Match": `"` + f.etag + `"`}))
	cursor := must(t, w.do("GET", "/api/v1/sync/tree?mount=home", nil), 200).body["cursor"].(string)
	refusedEpoch(t, "a folder's delete", w.raw("DELETE", "/api/v1/sync/files/"+papers.id, nil, map[string]string{"X-Hearth-If-Unchanged-Since": cursor}))
	big := bytes.Repeat([]byte("0123456789abcdef"), (2*syncChunk+100)/16+1)[:2*syncChunk+100]
	refusedEpoch(t, "an upload's start", w.do("POST", "/api/v1/sync/uploads", uploadStart("u_epoch001", root, "big.bin", big)))
	const up = "/api/v1/sync/blocks/uploads"
	blob := noise(9<<20+7, 3)
	bstart, m := blockStart(t, "b_epoch001", root, "blob.bin", blob)
	refusedEpoch(t, "a block upload's start", w.do("POST", up, bstart))
	if now := entryNow(t, d, f.id); now != f {
		t.Fatalf("the file changed under refused writes: %+v, was %+v", now, f)
	}
	if got := listed(); got != entries {
		t.Fatalf("%d entries after refused writes, %d before", got, entries)
	}

	// The finishes: sessions started on the present epoch, finished on a
	// stale one, are refused and stay open; on the present one, made.
	w.header = http.Header{"X-Hearth-Epoch": {epoch}}
	must(t, w.do("POST", "/api/v1/sync/uploads", uploadStart("u_epoch002", root, "big.bin", big)), 201)
	for n := 1; n <= 3; n++ {
		must(t, w.putChunk("u_epoch002", n, big), 200)
	}
	bs := must(t, w.do("POST", up, bstart), 201)
	for _, i := range ints(bs.body["upload"].(map[string]any)["need"]) {
		must(t, w.putBlock("b_epoch001", m, i, blob), 200)
	}
	w.header = http.Header{"X-Hearth-Epoch": {stale}}
	refusedEpoch(t, "an upload's finish", w.do("POST", "/api/v1/sync/uploads/u_epoch002/finish", nil))
	refusedEpoch(t, "a block upload's finish", w.do("POST", up+"/b_epoch001/finish", nil))
	if st := must(t, w.do("GET", "/api/v1/sync/uploads/u_epoch002", nil), 200); st.body["upload"].(map[string]any)["state"] != "open" {
		t.Fatalf("a refused finish left the session %s", st.raw)
	}

	// The same writes on the present epoch are made.
	w.header = http.Header{"X-Hearth-Epoch": {epoch}}
	must(t, w.do("POST", "/api/v1/sync/uploads/u_epoch002/finish", nil), 201)
	must(t, w.do("POST", up+"/b_epoch001/finish", nil), 201)
	s := entryOfResp(t, must(t, w.create(root, "s.txt", one), 201))
	f = entryOfResp(t, must(t, w.replace(f.id, f.etag, []byte("two"), time.Now().UnixMicro()), 200))
	f = entryOfResp(t, must(t, w.do("PATCH", "/api/v1/sync/files/"+f.id, map[string]any{"ifMatch": f.etag, "mtime": 1700000000000000}), 200))
	must(t, w.do("POST", "/api/v1/sync/folders", map[string]string{"parent": root, "name": "New"}), 201)
	f = entryOfResp(t, must(t, w.do("POST", "/api/v1/sync/files/"+f.id+"/move", map[string]any{"parent": papers.id, "name": "f.txt", "ifMatch": f.etag}), 200))
	must(t, w.do("POST", "/api/v1/sync/files/"+f.id+"/copy", map[string]any{"parent": root, "name": "c.txt", "ifHash": f.hash}), 201)
	must(t, w.raw("DELETE", "/api/v1/sync/files/"+s.id, nil, map[string]string{"If-Match": `"` + s.etag + `"`}), 200)
	// Two epochs may be named, with spaces after the comma.
	w.header = http.Header{"X-Hearth-Epoch": {epoch + ", " + epoch}}
	s = entryOfResp(t, must(t, w.create(root, "t.txt", one), 201))

	// Having sent it, the device is held to it; reads need none.
	w.header = nil
	if r := must(t, w.raw("DELETE", "/api/v1/sync/files/"+s.id, nil, map[string]string{"If-Match": `"` + s.etag + `"`}), 428); r.code() != "precondition_required" ||
		r.body["details"].(map[string]any)["condition"] != "epoch" {
		t.Fatal(r.raw)
	}
	must(t, w.do("GET", "/api/v1/sync/mounts", nil), 200)
	// The other device, which never sent it, is not.
	must(t, d.create(root, "legacy.txt", one), 201)

	// A restore between a plan and its write: the device plans a replace
	// on its base (the etag the restored server also holds), the server
	// gets new epochs, the replace arrives first. Refused; the content is
	// the restored one.
	w.header = http.Header{"X-Hearth-Epoch": {epoch}}
	base := entryNow(t, w, f.id)
	must(t, w.do("POST", "/api/v1/sync/uploads", uploadStart("u_epoch003", root, "late.bin", big)), 201)
	for n := 1; n <= 3; n++ {
		must(t, w.putChunk("u_epoch003", n, big), 200)
	}
	if err := e.app.Feed.NewEpoch(t.Context()); err != nil {
		t.Fatal(err)
	}
	refusedEpoch(t, "a replace planned before the restore", w.replace(base.id, base.etag, []byte("overwrite"), time.Now().UnixMicro()))
	if now := entryNow(t, d, f.id); now.etag != base.etag || now.hash != base.hash {
		t.Fatalf("the restored file was overwritten: %+v, was %+v", now, base)
	}
	// The session was started on the old epoch: also with the new one in
	// the finish's header it is refused (its epochs are fixed at start).
	fresh := homeEpoch(t, w)
	if fresh == epoch {
		t.Fatal("no new epoch")
	}
	w.header = http.Header{"X-Hearth-Epoch": {fresh}}
	refusedEpoch(t, "a finish of a session started before the restore", w.do("POST", "/api/v1/sync/uploads/u_epoch003/finish", nil))
	must(t, w.do("DELETE", "/api/v1/sync/uploads/u_epoch003", nil), 204)
	// After resyncing (the new epoch), the device writes again.
	must(t, w.replace(base.id, base.etag, []byte("after the resync"), time.Now().UnixMicro()), 200)

	// WebDAV with the device's token: unaffected, no header asked for.
	req, _ := http.NewRequest("PUT", e.base+"/remote.php/dav/files/dan/dav.txt", strings.NewReader("by webdav"))
	req.Header.Set("Authorization", "Bearer "+w.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 201 {
		t.Fatalf("a WebDAV write by the device: %d", res.StatusCode)
	}
}

// TestSyncEpochUnnamedStorage is the simulator's C1 through the API
// (changelog (m)): the device plans a move inside its home mount while
// the web moves the same file into a space's library. The device's move
// names home's epoch alone and now touches the library's storage
// too: no restore happened, so the answer is the ordinary 412 with the
// entry (its etag renewed by the web's move), never 412 epoch. A copy
// whose source is in the space's library, named or not, is judged by its
// ifHash alone. A stale epoch named is still 412 epoch.
func TestSyncEpochUnnamedStorage(t *testing.T) {
	e, b, d, root := syncHome(t)
	// The team's space's library: a second storage in b's tree.
	must(t, b.do("POST", "/api/v1/teams", map[string]string{"name": "Family"}), 201)
	w := connectDevice(t, e, b, "Desktop")
	var home, team map[string]any
	for _, m := range must(t, w.do("GET", "/api/v1/sync/mounts", nil), 200).body["mounts"].([]any) {
		switch mm := m.(map[string]any); mm["kind"] {
		case "home":
			home = mm
		case "library":
			team = mm
		}
	}
	if home == nil || team == nil || home["epoch"] == team["epoch"] {
		t.Fatalf("mounts: %v %v", home, team)
	}
	he, te := home["epoch"].(string), team["epoch"].(string)
	f := entryOfResp(t, must(t, d.create(root, "f.txt", []byte("one")), 201))
	papers := entryOfResp(t, must(t, d.do("POST", "/api/v1/sync/folders", map[string]string{"parent": root, "name": "Papers"}), 201))

	// The web moves it into the space's library; the device's move, planned
	// before, arrives after.
	must(t, b.do("POST", "/api/v1/files/move", map[string]any{"from": "/f.txt", "to": "/Family/f.txt"}), 200)
	moved := entryNow(t, d, f.id)
	w.header = http.Header{"X-Hearth-Epoch": {he}}
	r := w.do("POST", "/api/v1/sync/files/"+f.id+"/move", map[string]any{"parent": papers.id, "name": "f.txt", "ifMatch": f.etag})
	det, _ := r.body["details"].(map[string]any)
	ent, _ := det["entry"].(map[string]any)
	if r.status != 412 || r.code() != "precondition" || det["failed"] != "ifMatch" || ent == nil || ent["id"] != f.id || ent["etag"] != moved.etag {
		t.Fatalf("the device's move after the web's: %d %s, want 412 precondition ifMatch with the entry as it is now", r.status, r.raw)
	}
	if now := entryNow(t, d, f.id); now != moved {
		t.Fatalf("the refused move changed the file: %+v, was %+v", now, moved)
	}

	// A copy from the space's library with home's epoch alone: its source is
	// judged by ifHash only.
	r = w.do("POST", "/api/v1/sync/files/"+f.id+"/copy", map[string]any{"parent": root, "name": "c.txt", "ifHash": "sha256:" + strings.Repeat("0", 64)})
	if r.status != 412 || r.code() != "precondition" || r.body["details"].(map[string]any)["failed"] != "ifHash" {
		t.Fatalf("a copy from an unnamed storage on another hash: %d %s, want 412 precondition ifHash", r.status, r.raw)
	}
	must(t, w.do("POST", "/api/v1/sync/files/"+f.id+"/copy", map[string]any{"parent": root, "name": "c.txt", "ifHash": f.hash}), 201)
	// Planned again on the entry it was given: made, home's epoch alone or
	// both.
	w.header = http.Header{"X-Hearth-Epoch": {he + "," + te}}
	back := entryOfResp(t, must(t, w.do("POST", "/api/v1/sync/files/"+f.id+"/move", map[string]any{"parent": papers.id, "name": "f.txt", "ifMatch": moved.etag}), 200))
	if back.id != f.id {
		t.Fatalf("moved: %+v", back)
	}
	// A stale epoch named beside a present one is a restore: 412 epoch.
	w.header = http.Header{"X-Hearth-Epoch": {he + ",e_" + strings.Repeat("0", 32)}}
	refusedEpoch(t, "a move naming a stale epoch", w.do("POST", "/api/v1/sync/files/"+f.id+"/move", map[string]any{"parent": team["root"], "name": "f.txt", "ifMatch": back.etag}))
}
