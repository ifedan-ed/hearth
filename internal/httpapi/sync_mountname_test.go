package httpapi_test

import (
	"context"
	"strings"
	"testing"
)

// TestSyncMountName is changelog (o)'s door check (docs/sync-api.md
// section 4; 18.7 C2-name): with Ada's "Team" placed at Dan's top, every
// write of the sync API under "Team" in home is 409 `exists` whose
// details.entry is the share's root as /sync/mounts names it; WebDAV and
// the web API refuse it too; "team" is another name and is made. The
// race between a write and a mount's arrival is internal/files'
// TestMountArrivalRace.
func TestSyncMountName(t *testing.T) {
	e, _, d, root := syncHome(t)
	e.user("ada", false, "user")
	var danID int64
	if err := e.app.Pool.QueryRow(context.Background(), `SELECT id FROM users WHERE username = 'dan'`).Scan(&danID); err != nil {
		t.Fatal(err)
	}
	ada := e.client()
	must(t, ada.signin("ada", pw), 200)
	must(t, ada.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Team"}), 201)
	shareTo(t, ada, map[string]any{"path": "/Team", "type": "user", "withId": danID, "permissions": 15})

	var team string
	for _, m := range must(t, d.do("GET", "/api/v1/sync/mounts", nil), 200).body["mounts"].([]any) {
		if mm := m.(map[string]any); mm["path"] == "Team" && mm["kind"] == "share" {
			team = mm["root"].(string)
		}
	}
	if team == "" {
		t.Fatal("the share is not at Team")
	}
	exists := func(what string, r resp) {
		t.Helper()
		if r.status != 409 || r.body["code"] != "exists" {
			t.Fatalf("%s: %d %s", what, r.status, r.raw)
		}
		if got := entryOfResp(t, resp{body: r.body["details"].(map[string]any), raw: r.raw}).id; got != team {
			t.Fatalf("%s: details.entry %s, want the share's root %s", what, got, team)
		}
	}

	exists("mkdir", d.do("POST", "/api/v1/sync/folders", map[string]any{"parent": root, "name": "Team"}))
	exists("create", d.create(root, "Team", []byte("mine")))
	a := entryOfResp(t, must(t, d.create(root, "a.txt", []byte("a")), 201))
	exists("move", d.do("POST", "/api/v1/sync/files/"+a.id+"/move", map[string]any{"parent": root, "name": "Team", "ifMatch": a.etag}))
	exists("copy", d.do("POST", "/api/v1/sync/files/"+a.id+"/copy", map[string]any{"parent": root, "name": "Team", "ifHash": a.hash}))

	// WebDAV (the device's token opens it) and the web API: refused, and
	// the share is still what Team is.
	dav := "/remote.php/dav/files/dan/Team"
	if r := d.raw("MKCOL", dav, nil, nil); r.status < 400 {
		t.Fatalf("WebDAV MKCOL: %d %s", r.status, r.raw)
	}
	if r := d.raw("MOVE", "/remote.php/dav/files/dan/a.txt", nil, map[string]string{"Destination": e.base + dav, "Overwrite": "F"}); r.status < 400 {
		t.Fatalf("WebDAV MOVE: %d %s", r.status, r.raw)
	}
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	if r := b.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Team"}); r.status != 409 {
		t.Fatalf("web mkdir: %d %s", r.status, r.raw)
	}
	for _, m := range must(t, d.do("GET", "/api/v1/sync/mounts", nil), 200).body["mounts"].([]any) {
		if mm := m.(map[string]any); mm["path"] == "Team" && mm["root"] != team {
			t.Fatalf("Team is now %v", mm)
		}
	}
	// Another case is another name (section 13).
	must(t, d.do("POST", "/api/v1/sync/folders", map[string]any{"parent": root, "name": "team"}), 201)
}

// TestRestoreUnderMountName is the web door's half of section 4's
// restore: Dan's /Team/notes.txt goes to the trash, then /Team itself,
// and Ada's share "Team" is placed at his top where the folder was. A
// restore of notes.txt would make /Team again under the mount's name: it
// is refused 409 `exists` whose details.entry is the share's root, as
// /sync/mounts names it (the sync API's shape, 8.4), nothing comes back
// and the item stays in the trash. Seen to fail before the change: the
// body carried "details":{}.
func TestRestoreUnderMountName(t *testing.T) {
	e, b, d, _ := syncHome(t)
	e.user("ada", false, "user")
	var danID int64
	if err := e.app.Pool.QueryRow(context.Background(), `SELECT id FROM users WHERE username = 'dan'`).Scan(&danID); err != nil {
		t.Fatal(err)
	}
	must(t, b.putBytes("/Team/notes.txt", []byte("notes")), 200)
	must(t, b.do("DELETE", "/api/v1/files?path=%2FTeam%2Fnotes.txt", nil), 204)
	must(t, b.do("DELETE", "/api/v1/files?path=%2FTeam", nil), 204)
	var item float64
	for _, it := range must(t, b.do("GET", "/api/v1/trash", nil), 200).body["items"].([]any) {
		if m := it.(map[string]any); m["originalPath"] == "/Team/notes.txt" {
			item = m["id"].(float64)
		}
	}
	if item == 0 {
		t.Fatal("notes.txt is not in the trash")
	}

	ada := e.client()
	must(t, ada.signin("ada", pw), 200)
	must(t, ada.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Team"}), 201)
	shareTo(t, ada, map[string]any{"path": "/Team", "type": "user", "withId": danID, "permissions": 15})
	var team string
	for _, m := range must(t, d.do("GET", "/api/v1/sync/mounts", nil), 200).body["mounts"].([]any) {
		if mm := m.(map[string]any); mm["path"] == "Team" && mm["kind"] == "share" {
			team = mm["root"].(string)
		}
	}
	if team == "" {
		t.Fatal("the share is not at Team")
	}

	r := b.do("POST", "/api/v1/trash/"+itoa(int64(item))+"/restore", nil)
	if r.status != 409 || r.body["code"] != "exists" {
		t.Fatalf("restore: %d %s", r.status, r.raw)
	}
	details, _ := r.body["details"].(map[string]any)
	if got := entryOfResp(t, resp{body: details, raw: r.raw}).id; got != team {
		t.Fatalf("details.entry %s, want the share's root %s: %s", got, team, r.raw)
	}
	left := must(t, b.do("GET", "/api/v1/trash", nil), 200)
	if !strings.Contains(string(left.raw), `"originalPath":"/Team/notes.txt"`) {
		t.Fatalf("the refused item left the trash: %s", left.raw)
	}
}
