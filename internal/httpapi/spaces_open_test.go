package httpapi_test

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"hearth/internal/files"
	"hearth/internal/office"
)

// A space's file opens in Files' own viewers and editors: by its id, at a
// place of its own when the library is not in the person's Files, with the
// library's rules held by the server.

// openWorld is a space world whose Office is a fake engine, and a library.
type openWorld struct {
	*spaceWorld
	o   *officeEnv
	lib string // the library's API address
}

func newOpenWorld(t *testing.T, library map[string]any) *openWorld {
	t.Helper()
	w := newSpaceWorld(t)
	w.e.app.Files.SetPreviewer(&fakePreviewer{})
	eng := newFakeEngine(t, false)
	if _, err := w.e.app.Office.Configure(context.Background(), true,
		office.EngineAddrs{URL: "https://office.example", InternalURL: eng.srv.URL}, w.e.base, nil); err != nil {
		t.Fatal(err)
	}
	lib := num(t, must(t, w.owner.do("POST", w.base+"/libraries", library), 201).body, "id")
	return &openWorld{spaceWorld: w, o: &officeEnv{env: w.e, eng: eng}, lib: w.base + "/libraries/" + itoa(lib)}
}

func (w *openWorld) upload(t *testing.T, c *client, path, body string) int64 {
	t.Helper()
	return num(t, must(t, c.do("PUT", w.lib+"/content?path="+url.QueryEscape(path), []byte(body)), 200).body, "id")
}

func (w *openWorld) doc(t *testing.T, path string) map[string]any {
	t.Helper()
	return must(t, w.owner.do("GET", w.lib+"/doc?path="+url.QueryEscape(path), nil), 200).body
}

// item is a file by its id, as the viewers ask for it.
func item(t *testing.T, c *client, id int64) (path string, perm files.Perm, body map[string]any) {
	t.Helper()
	r := must(t, c.do("GET", "/api/v1/files/by-id/"+itoa(id), nil), 200)
	return r.body["path"].(string), files.Perm(num(t, r.body, "permissions")), r.body
}

func content(c *client, path string) resp {
	return c.do("GET", "/api/v1/files/content?path="+url.QueryEscape(path), nil)
}

func TestSpaceFileOutsideFilesOpens(t *testing.T) {
	w := newOpenWorld(t, map[string]any{"title": "Private", "showInFiles": false})
	must(t, w.member.do("POST", w.lib+"/folders", map[string]any{"path": "/Plans"}), 201)
	id := w.upload(t, w.member, "/Plans/plan.md", "# Plan")

	p, perm, _ := item(t, w.member, id)
	if !strings.HasPrefix(p, "/"+files.SpaceRoot+"/") || !strings.HasSuffix(p, "/Plans/plan.md") || !perm.Has(files.PermUpdate) {
		t.Fatalf("the member's file: %s %d", p, perm)
	}
	must(t, w.member.put(p, "# Plan 2"), 200)
	if _, perm, _ := item(t, w.visitor, id); perm != files.PermRead {
		t.Fatalf("a reader's rights: %d", perm)
	}
	if r := must(t, content(w.visitor, p), 200); string(r.raw) != "# Plan 2" {
		t.Fatalf("a reader read %q", r.raw)
	}
	must(t, w.visitor.put(p, "no"), 403)
	must(t, w.stranger.do("GET", "/api/v1/files/by-id/"+itoa(id), nil), 404)
	must(t, content(w.stranger, p), 404)
	must(t, w.stranger.put(p, "no"), 404)

	// Reached, never listed: the owner took it out of Files.
	top := must(t, w.member.do("GET", "/api/v1/files/list?path=/", nil), 200)
	if strings.Contains(string(top.raw), "Private") || strings.Contains(string(top.raw), files.SpaceRoot) {
		t.Fatalf("listed in Files: %s", top.raw)
	}
	if r := must(t, w.member.do("GET", "/api/v1/files/search?q=plan", nil), 200); strings.Contains(string(r.raw), "plan.md") {
		t.Fatalf("found in Files: %s", r.raw)
	}
	must(t, w.member.do("GET", "/api/v1/files/list?path=/"+files.SpaceRoot, nil), 404)
	if r := w.member.do("POST", "/api/v1/files/folder", map[string]string{"path": "/" + files.SpaceRoot}); r.status < 400 {
		t.Fatalf("made a folder at the reserved place: %d", r.status)
	}

	// Office edits it, and the save lands in the library.
	docx := w.upload(t, w.member, "/letter.docx", "one")
	tok, sess := w.o.open(t, w.member, docx, "edit")
	if sess["mode"] != "edit" {
		t.Fatalf("an editor's session: %v", sess)
	}
	lock := map[string]string{"X-WOPI-Override": "LOCK", "X-WOPI-Lock": "L"}
	wantStatus(t, "lock", w.o.wopi(t, "POST", docx, "", tok, lock, nil), 200)
	wantStatus(t, "save", w.o.wopi(t, "POST", docx, "/contents", tok, map[string]string{"X-WOPI-Override": "PUT", "X-WOPI-Lock": "L"}, []byte("two")), 200)
	if r := must(t, w.visitor.do("GET", w.lib+"/content?path=/letter.docx", nil), 200); string(r.raw) != "two" {
		t.Fatalf("saved %q", r.raw)
	}
	if _, sess := w.o.open(t, w.visitor, docx, "edit"); sess["mode"] != "view" || sess["canEdit"] != false {
		t.Fatalf("a reader's session: %v", sess)
	}
	must(t, w.stranger.do("POST", "/api/v1/office/open", map[string]any{"fileId": docx, "mode": "view"}), 404)
}

// A file someone else checked out, or that must be checked out first, opens
// to read, also through Files; a hold keeps a file, not its words.
func TestSpaceFileOpensUnderCheckOutAndHold(t *testing.T) {
	for name, shown := range map[string]bool{"in Files": true, "outside Files": false} {
		t.Run(name, func(t *testing.T) {
			w := newOpenWorld(t, map[string]any{"title": "Rules", "showInFiles": shown})
			id := w.upload(t, w.member, "/letter.docx", "one")
			may := func(c *client, want bool) {
				t.Helper()
				p, perm, _ := item(t, c, id)
				if perm.Has(files.PermUpdate) != want {
					t.Fatalf("may change: %d, want %v", perm, want)
				}
				mode := "view"
				if want {
					mode = "edit"
				}
				if _, sess := w.o.open(t, c, id, "edit"); sess["mode"] != mode || sess["canEdit"] != want {
					t.Fatalf("Office: %v, want %s", sess["mode"], mode)
				}
				if r := c.put(p, "text"); (r.status == 200) != want {
					t.Fatalf("a save: %d, want allowed %v", r.status, want)
				}
			}
			may(w.member, true)
			must(t, w.owner.do("POST", w.lib+"/checkout", map[string]any{"path": "/letter.docx"}), 200)
			may(w.member, false)
			may(w.owner, true)
			must(t, w.owner.do("POST", w.lib+"/checkin", map[string]any{"path": "/letter.docx"}), 200)
			may(w.member, true)

			// An editor open before the check-out cannot save past it.
			tok, _ := w.o.open(t, w.member, id, "edit")
			wantStatus(t, "lock", w.o.wopi(t, "POST", id, "", tok, map[string]string{"X-WOPI-Override": "LOCK", "X-WOPI-Lock": "L"}, nil), 200)
			must(t, w.owner.do("POST", w.lib+"/checkout", map[string]any{"path": "/letter.docx"}), 200)
			if r := w.o.wopi(t, "POST", id, "/contents", tok, map[string]string{"X-WOPI-Override": "PUT", "X-WOPI-Lock": "L"}, []byte("late")); r.status == 200 {
				t.Fatal("Office saved over a check-out")
			}
			wantStatus(t, "unlock", w.o.wopi(t, "POST", id, "", tok, map[string]string{"X-WOPI-Override": "UNLOCK", "X-WOPI-Lock": "L"}, nil), 200)
			must(t, w.owner.do("POST", w.lib+"/checkin", map[string]any{"path": "/letter.docx"}), 200)

			must(t, w.owner.do("PUT", w.lib, map[string]any{"title": "Rules", "showInFiles": shown, "requireCheckout": true}), 200)
			may(w.member, false)
			must(t, w.member.do("POST", w.lib+"/checkout", map[string]any{"path": "/letter.docx"}), 200)
			may(w.member, true)
			must(t, w.member.do("POST", w.lib+"/checkin", map[string]any{"path": "/letter.docx"}), 200)
			must(t, w.owner.do("PUT", w.lib, map[string]any{"title": "Rules", "showInFiles": shown}), 200)

			must(t, w.owner.do("POST", w.lib+"/hold", map[string]any{"path": "/letter.docx", "on": true}), 200)
			may(w.member, true)
			p, _, _ := item(t, w.member, id)
			if r := w.member.do("DELETE", "/api/v1/files?path="+url.QueryEscape(p), nil); r.status != 423 {
				t.Fatalf("deleted a held file through Files: %d %s", r.status, r.raw)
			}
			if r := w.member.do("POST", "/api/v1/files/move", map[string]any{"from": p, "to": "/mine.docx"}); r.status != 423 {
				t.Fatalf("moved a held file through Files: %d %s", r.status, r.raw)
			}
		})
	}
}

func TestSpaceFileOpensUnderApproval(t *testing.T) {
	w := newOpenWorld(t, map[string]any{"title": "Policies", "contentApproval": true, "showInFiles": true})
	fs := w.e.app.Files
	ctx := context.Background()
	approve := func(path string) {
		t.Helper()
		must(t, w.owner.do("POST", w.lib+"/approve", map[string]any{"path": path, "on": true}), 200)
	}
	state := func(path, want string) {
		t.Helper()
		if d := w.doc(t, path); d["approval"] != want {
			t.Fatalf("%s is %v, want %s", path, d["approval"], want)
		}
	}
	id := w.upload(t, w.member, "/policy.docx", "approved words")
	must(t, w.visitor.do("GET", "/api/v1/files/by-id/"+itoa(id), nil), 404)
	must(t, w.visitor.do("POST", "/api/v1/office/open", map[string]any{"fileId": id, "mode": "view"}), 404)
	approve("/policy.docx")

	// An editor's save from Files or Office is a draft; readers keep the
	// approved words.
	p, perm, _ := item(t, w.member, id)
	if !perm.Has(files.PermUpdate) {
		t.Fatalf("an editor's rights: %d", perm)
	}
	must(t, w.member.put(p, "draft from Files"), 200)
	state("/policy.docx", "pending")
	tok, _ := w.o.open(t, w.member, id, "edit")
	lock := map[string]string{"X-WOPI-Override": "LOCK", "X-WOPI-Lock": "L"}
	save := map[string]string{"X-WOPI-Override": "PUT", "X-WOPI-Lock": "L"}
	wantStatus(t, "lock", w.o.wopi(t, "POST", id, "", tok, lock, nil), 200)
	wantStatus(t, "save", w.o.wopi(t, "POST", id, "/contents", tok, save, []byte("draft from Office")), 200)
	state("/policy.docx", "pending")

	at, perm, body := item(t, w.visitor, id)
	if perm != files.PermRead || body["approved"] != true || num(t, body, "size") != int64(len("approved words")) {
		t.Fatalf("a reader's file: %v", body)
	}
	if r := must(t, content(w.visitor, at), 200); string(r.raw) != "approved words" {
		t.Fatalf("a reader read %q", r.raw)
	}
	res, part := w.visitor.raw("GET", "/api/v1/files/content?path="+url.QueryEscape(at), nil, map[string]string{"Range": "bytes=9-13"})
	if res.StatusCode != 206 || string(part) != "words" {
		t.Fatalf("a range: %d %q", res.StatusCode, part)
	}
	must(t, w.visitor.put(at, "no"), 404)
	for _, op := range []string{"stat?path=", "versions?path=", "zip?path="} {
		if r := w.visitor.do("GET", "/api/v1/files/"+op+url.QueryEscape(at), nil); r.status != 404 {
			t.Fatalf("%s answered a reader %d", op, r.status)
		}
	}
	must(t, content(w.stranger, at), 404)

	rtok, sess := w.o.open(t, w.visitor, id, "edit")
	if sess["mode"] != "view" || sess["canEdit"] != false || sess["path"] != "" {
		t.Fatalf("a reader's session: %v", sess)
	}
	info := wantStatus(t, "info", w.o.wopi(t, "GET", id, "", rtok, nil, nil), 200).json()
	draft := wantStatus(t, "info", w.o.wopi(t, "GET", id, "", tok, nil, nil), 200).json()
	if info["UserCanWrite"] != false || info["Version"] == draft["Version"] || info["LastModifiedTime"] == draft["LastModifiedTime"] {
		t.Fatalf("a reader's document: %v, the draft: %v", info, draft)
	}
	if r := wantStatus(t, "read", w.o.wopi(t, "GET", id, "/contents", rtok, nil, nil), 200); string(r.body) != "approved words" {
		t.Fatalf("Office gave a reader %q", r.body)
	}
	if r := w.o.wopi(t, "POST", id, "/contents", rtok, save, []byte("no")); r.status == 200 {
		t.Fatal("a reader saved")
	}

	// The owner joins the member's document and the engine saves it as the
	// owner: still the member's changes, still to be approved.
	otok, _ := w.o.open(t, w.owner, id, "edit")
	wantStatus(t, "save", w.o.wopi(t, "POST", id, "/contents", otok, save, []byte("written together")), 200)
	state("/policy.docx", "pending")
	if r := must(t, content(w.visitor, at), 200); string(r.raw) != "approved words" {
		t.Fatalf("a reader read %q", r.raw)
	}

	// Alone, the owner's own save needs nobody.
	mine := w.upload(t, w.owner, "/mine.docx", "mine")
	otok, _ = w.o.open(t, w.owner, mine, "edit")
	wantStatus(t, "lock", w.o.wopi(t, "POST", mine, "", otok, lock, nil), 200)
	wantStatus(t, "save", w.o.wopi(t, "POST", mine, "/contents", otok, save, []byte("mine again")), 200)
	state("/mine.docx", "approved")
	wantStatus(t, "unlock", w.o.wopi(t, "POST", mine, "", otok, map[string]string{"X-WOPI-Override": "UNLOCK", "X-WOPI-Lock": "L"}, nil), 200)

	// Through a link the owner made, a visitor writes as the owner.
	link, _, err := fs.ScopedUser(ctx, files.User{ID: w.ownerID}, mine, files.PermRead|files.PermUpdate)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := fs.Write(ctx, link, "/", strings.NewReader("by a stranger"), 13, files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	state("/mine.docx", "pending")
	approve("/mine.docx")

	// Someone outside the space, given the one file to change.
	shareTo(t, w.owner, map[string]any{"path": "/Crew - Policies/mine.docx", "type": "user", "withId": w.strangerID(t), "permissions": 3})
	sp, _, _ := item(t, w.stranger, mine)
	must(t, w.stranger.put(sp, "from outside"), 200)
	state("/mine.docx", "pending")
}

func (w *openWorld) strangerID(t *testing.T) int64 {
	t.Helper()
	var id int64
	if err := w.e.app.Pool.QueryRow(context.Background(), "SELECT id FROM users WHERE username='stan'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
