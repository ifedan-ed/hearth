package httpapi_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/config"
)

// TestDeleteAccountRemovesData: deleting an account (the admin API, and
// the users.Delete that `hearth user delete` calls) removes the person's
// files on storage, the versions, previews, trash and unfinished uploads
// kept outside their folder, their file rows and shares, and their
// sessions, and leaves everyone else's files alone.
func TestDeleteAccountRemovesData(t *testing.T) {
	dir := t.TempDir()
	e := newEnv(t, func(c *config.Config) { c.Storage = config.Storage{Kind: "local", Dir: dir} })
	e.app.Files.SetPreviewer(&fakePreviewer{})
	e.user("root", true, "user")
	dan := e.user("dan", false, "user")
	eve := e.user("eve", false, "user")
	admin, d, ev := e.client(), e.client(), e.client()
	must(t, admin.signin("root", pw), 200)
	must(t, d.signin("dan", pw), 200)
	must(t, ev.signin("eve", pw), 200)

	// Dan's things: a file with a version and a preview, something in
	// the trash, an unfinished upload, a folder shared with Eve.
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Docs"}), 201)
	must(t, d.put("/Docs/a.txt", "one"), 200)
	must(t, d.put("/Docs/a.txt", "two"), 200)
	if res, _ := d.raw("GET", "/api/v1/files/preview?path="+q("/Docs/a.txt")+"&w=64&h=64", nil, nil); res.StatusCode != 200 {
		t.Fatalf("preview: %d", res.StatusCode)
	}
	must(t, d.put("/old.txt", "bye"), 200)
	must(t, d.do("DELETE", "/api/v1/files?path="+q("/old.txt"), nil), 204)
	must(t, d.do("POST", "/api/v1/files/uploads", map[string]any{"id": "u1", "path": "/big.bin", "size": 6}), 201)
	d.raw("PUT", "/api/v1/files/uploads/u1/1", strings.NewReader("abc"), nil)
	shareTo(t, d, map[string]any{"path": "/Docs", "type": "user", "withId": eve.ID, "permissions": 1})
	must(t, ev.put("/mine.txt", "eve's"), 200)
	if r := must(t, ev.do("GET", "/api/v1/files/list?path=/", nil), 200); !strings.Contains(string(r.raw), `"name":"Docs"`) {
		t.Fatalf("share not in eve's root: %s", r.raw)
	}

	ctx := context.Background()
	count := func(sql string, args ...any) int {
		t.Helper()
		var n int
		if err := e.app.Pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	home := "home:" + strconv.FormatInt(dan.ID, 10)
	var fileID int64
	if err := e.app.Pool.QueryRow(ctx, `SELECT id FROM fs_entries WHERE storage_key = $1 AND path = 'Docs/a.txt'`, home).Scan(&fileID); err != nil {
		t.Fatal(err)
	}
	var trashID int64
	if err := e.app.Pool.QueryRow(ctx, `SELECT id FROM trash_items WHERE owner_key = $1`, home).Scan(&trashID); err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatInt(dan.ID, 10)
	left := []string{"users/" + id, "uploads/" + id, "versions/" + strconv.FormatInt(fileID, 10),
		"previews/" + strconv.FormatInt(fileID, 10), "trash/" + strconv.FormatInt(trashID, 10)}
	for _, p := range left {
		if _, err := os.Stat(filepath.Join(dir, p)); err != nil {
			t.Fatalf("set-up: %s missing: %v", p, err)
		}
	}

	must(t, admin.do("DELETE", "/api/v1/admin/users/"+itoa(dan.ID), nil), 204)

	for _, p := range left {
		if _, err := os.Stat(filepath.Join(dir, p)); !os.IsNotExist(err) {
			t.Errorf("%s still on storage (%v)", p, err)
		}
	}
	if n := count(`SELECT count(*) FROM fs_entries WHERE storage_key = $1 OR storage_key = $2`, home, "trash:"+strconv.FormatInt(trashID, 10)); n != 0 {
		t.Errorf("%d file rows left", n)
	}
	if n := count(`SELECT count(*) FROM trash_items WHERE owner_key = $1`, home); n != 0 {
		t.Errorf("%d trash rows left", n)
	}
	if n := count(`SELECT count(*) FROM shares WHERE owner_id = $1`, dan.ID); n != 0 {
		t.Errorf("%d shares left", n)
	}
	must(t, d.do("GET", "/api/v1/auth/me", nil), 401)
	if r := must(t, ev.do("GET", "/api/v1/files/list?path=/", nil), 200); strings.Contains(string(r.raw), `"name":"Docs"`) || !strings.Contains(string(r.raw), `"name":"mine.txt"`) {
		t.Fatalf("eve's root after: %s", r.raw)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "users", strconv.FormatInt(eve.ID, 10), "files", "mine.txt")); err != nil || string(b) != "eve's" {
		t.Fatalf("eve's file: %q %v", b, err)
	}

	// The command line's way (`hearth user delete --username eve`): found
	// by username only, then the same Delete.
	if _, err := e.app.Users.ByUsername(ctx, "eve@example.org"); err == nil {
		t.Fatal("an email taken as a username")
	}
	u, err := e.app.Users.ByUsername(ctx, "EVE")
	if err != nil || u.ID != eve.ID {
		t.Fatalf("by username: %v %v", u, err)
	}
	if _, err := e.app.Users.Delete(ctx, audit.Actor{Name: "command line"}, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "users", strconv.FormatInt(eve.ID, 10))); !os.IsNotExist(err) {
		t.Fatalf("eve's folder left: %v", err)
	}
	// The last admin stays, files and all.
	root, _ := e.app.Users.ByUsername(ctx, "root")
	if _, err := e.app.Users.Delete(ctx, audit.Actor{Name: "command line"}, root.ID); err == nil {
		t.Fatal("the last admin deleted")
	}
}
