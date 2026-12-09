package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestNotesDefaultFolderKeptInFiles: the default folder of Notes, its
// notebook and /Notebooks are kept through every door of the files layer
// (decisions.md, 2026-12-09, "Notes' default folder is kept in Files
// too"): the API's files endpoints, WebDAV and the sync API refuse
// deleting, moving, renaming and replacing them with 403 `kept_folder` and
// words that say why. Their contents move in and out and are deleted as
// ever; other folders, a section named Notes that is not the default
// among them, are renamed and deleted as ever; and an administrator
// still deletes the whole account.
func TestNotesDefaultFolderKeptInFiles(t *testing.T) {
	w := newNotesWorld(t)
	d := w.dan
	work, _ := w.notebook(t, d, "Work")
	def := must(t, d.do("POST", "/api/v1/notes/default", nil), 200).body
	nb, sec := num(t, def, "notebookId"), num(t, def, "sectionId")
	// A section named Notes in another notebook: not the default.
	must(t, d.do("POST", fmt.Sprintf("/api/v1/notes/notebooks/%d/sections", work), map[string]string{"name": "Notes"}), 201)

	kept := func(r resp, what, says string) {
		t.Helper()
		if r.status != 403 || r.code() != "kept_folder" || !strings.Contains(r.body["message"].(string), says) {
			t.Errorf("%s: %d %s, want 403 kept_folder saying %q", what, r.status, r.raw, says)
		}
	}
	const (
		folder   = "/Notebooks/Notes/Notes"
		notebook = "/Notebooks/Notes"
		root     = "/Notebooks"
	)
	says := map[string]string{folder: "This is Notes' default folder", notebook: "This notebook holds Notes' default folder", root: "Notebooks holds Notes' default folder"}
	move := func(from, to string, overwrite bool) resp {
		return d.do("POST", "/api/v1/files/move", map[string]any{"from": from, "to": to, "overwrite": overwrite})
	}

	// The API's files endpoints (the web's Files and the native apps).
	for _, p := range []string{folder, notebook, root} {
		kept(d.do("DELETE", "/api/v1/files?path="+q(p), nil), "delete "+p, says[p])
		kept(move(p, p+" renamed", false), "rename "+p, says[p])
	}
	kept(move(folder, "/Notebooks/Work/Moved", false), "move the default into another notebook", says[folder])
	kept(move(notebook, "/Archive", false), "move the default notebook out of Notebooks", says[notebook])
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Spare"}), 201)
	kept(move("/Spare", folder, true), "a move over the default", says[folder])
	kept(d.do("POST", "/api/v1/files/copy", map[string]any{"from": "/Spare", "to": notebook, "overwrite": true}), "a copy over its notebook", says[notebook])

	// Its contents are free: in, out, renamed, deleted.
	p := w.page(t, d, sec, "Draft")
	page := p["path"].(string)
	must(t, move(page, "/Notebooks/Work/General/Draft.md", false), 200)
	must(t, move("/Notebooks/Work/General/Draft.md", folder+"/Draft.md", false), 200)
	must(t, move(folder+"/Draft.md", folder+"/Kept.md", false), 200)
	must(t, d.do("DELETE", "/api/v1/files?path="+q(folder+"/Kept.md"), nil), 204)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": folder + "/Sub"}), 201)
	must(t, move(folder+"/Sub", notebook+"/Sub", false), 200)
	must(t, d.do("DELETE", "/api/v1/files?path="+q(notebook+"/Sub"), nil), 204)
	// Other folders as ever, the Notes section of Work too.
	must(t, move("/Notebooks/Work/Notes", "/Notebooks/Work/Old notes", false), 200)
	must(t, d.do("DELETE", "/api/v1/files?path="+q("/Notebooks/Work/Old notes"), nil), 204)
	must(t, move("/Notebooks/Work", "/Notebooks/Job", false), 200)

	// WebDAV, as a sync device's token opens it (and an app password).
	dev := connectDevice(t, w.e, d, "Laptop")
	dav := func(method, p string, h map[string]string) resp {
		t.Helper()
		return dev.raw(method, "/remote.php/dav/files/dan"+p, nil, h)
	}
	to := func(p string, overwrite bool) map[string]string {
		h := map[string]string{"Destination": w.e.base + "/remote.php/dav/files/dan" + p, "Overwrite": "F"}
		if overwrite {
			h["Overwrite"] = "T"
		}
		return h
	}
	for _, p := range []string{folder, notebook, root} {
		must(t, dav("DELETE", p, nil), 403)
		must(t, dav("MOVE", p, to(p+"-renamed", false)), 403)
	}
	must(t, dav("MOVE", "/Spare", to(folder, true)), 403)
	must(t, dav("COPY", "/Spare", to(notebook, true)), 403)
	if r := dav("DELETE", folder, nil); !strings.Contains(string(r.raw), "default folder") {
		t.Errorf("WebDAV's refusal does not say why: %s", r.raw)
	}
	must(t, d.put(folder+"/dav.md", "# From WebDAV\n"), 200)
	if r := dav("MOVE", folder+"/dav.md", to("/dav.md", false)); r.status != 201 {
		t.Fatalf("WebDAV move out of the default: %d %s", r.status, r.raw)
	}
	if r := dav("MOVE", "/dav.md", to(folder+"/dav.md", false)); r.status != 201 {
		t.Fatalf("WebDAV move into the default: %d %s", r.status, r.raw)
	}
	must(t, dav("DELETE", folder+"/dav.md", nil), 204)

	// The sync API, by id, under its conditions.
	tree := must(t, dev.do("GET", "/api/v1/sync/tree?mount=home", nil), 200)
	cursor := tree.body["cursor"].(string)
	ids := map[string]string{folder: fmt.Sprint(sec), notebook: fmt.Sprint(nb)}
	rootID := num(t, must(t, d.do("GET", "/api/v1/files/stat?path="+q(root), nil), 200).body, "id")
	ids[root] = fmt.Sprint(rootID)
	for _, p := range []string{folder, notebook, root} {
		r := dev.raw("DELETE", "/api/v1/sync/files/"+ids[p], nil, map[string]string{"X-Hearth-If-Unchanged-Since": cursor})
		kept(r, "sync delete "+p, says[p])
		e := must(t, dev.do("GET", "/api/v1/sync/files/"+ids[p], nil), 200).body["entry"].(map[string]any)
		r = dev.do("POST", "/api/v1/sync/files/"+ids[p]+"/move", map[string]any{"parent": e["parent"], "name": "Elsewhere", "ifSeq": e["seq"]})
		kept(r, "sync rename "+p, says[p])
	}

	// All still there, and still the default.
	for _, p := range []string{folder, notebook, root} {
		must(t, d.do("GET", "/api/v1/files/stat?path="+q(p), nil), 200)
	}
	if got := must(t, d.do("POST", "/api/v1/notes/default", nil), 200).body; num(t, got, "notebookId") != nb || num(t, got, "sectionId") != sec {
		t.Fatalf("the default changed: %v", got)
	}

	// An administrator deletes the whole account, default folder and all.
	w.e.user("root", true, "user")
	admin := w.e.client()
	must(t, admin.signin("root", pw), 200)
	var dan int64
	if err := w.e.app.Pool.QueryRow(context.Background(), `SELECT id FROM users WHERE username = 'dan'`).Scan(&dan); err != nil {
		t.Fatal(err)
	}
	must(t, admin.do("DELETE", fmt.Sprintf("/api/v1/admin/users/%d", dan), nil), 204)
	must(t, d.do("GET", "/api/v1/auth/me", nil), http.StatusUnauthorized)
}
