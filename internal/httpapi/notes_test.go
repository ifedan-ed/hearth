package httpapi_test

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"hearth/internal/config"
	"hearth/internal/notes/importer/onenote"
)

// notesWorld is two people: dan, who keeps notebooks, and eve, who is
// given some of them.
type notesWorld struct {
	e        *env
	dan, eve *client
	eveID    int64
}

func newNotesWorld(t *testing.T, tweak ...func(*config.Config)) *notesWorld {
	e := newEnv(t, tweak...)
	e.user("dan", false, "user")
	eve := e.user("eve", false, "user")
	w := &notesWorld{e: e, dan: e.client(), eve: e.client(), eveID: eve.ID}
	must(t, w.dan.signin("dan", pw), 200)
	must(t, w.eve.signin("eve", pw), 200)
	return w
}

// notebook makes a notebook and answers its id and its first section's.
func (w *notesWorld) notebook(t *testing.T, c *client, name string) (int64, int64) {
	t.Helper()
	r := must(t, c.do("POST", "/api/v1/notes/notebooks", map[string]string{"name": name}), 201)
	secs := r.body["sections"].([]any)
	return num(t, r.body, "id"), num(t, secs[0].(map[string]any), "id")
}

func (w *notesWorld) page(t *testing.T, c *client, section int64, title string) map[string]any {
	t.Helper()
	return must(t, c.do("POST", fmt.Sprintf("/api/v1/notes/sections/%d/pages", section), map[string]any{"title": title}), 201).body
}

// docWith is an editor document: a heading, a paragraph with a link to
// another page, and a picture.
func docWith(text, linkTo, picture string) map[string]any {
	para := []any{map[string]any{"type": "text", "text": text}}
	if linkTo != "" {
		para = append(para, map[string]any{"type": "text", "text": " see also", "marks": []any{map[string]any{"type": "link", "attrs": map[string]any{"href": "note:" + linkTo}}}})
	}
	content := []any{
		map[string]any{"type": "heading", "attrs": map[string]any{"level": 2}, "content": []any{map[string]any{"type": "text", "text": "Plan"}}},
		map[string]any{"type": "paragraph", "content": para},
	}
	if picture != "" {
		content = append(content, map[string]any{"type": "image", "attrs": map[string]any{"src": picture, "alt": "pic"}})
	}
	return map[string]any{"type": "doc", "content": content}
}

func fileText(t *testing.T, c *client, p string) string {
	t.Helper()
	res, body := c.raw("GET", "/api/v1/files/content?path="+url.QueryEscape(p), nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("read %s: %d %s", p, res.StatusCode, body)
	}
	return string(body)
}

func TestNotesPagesAreMarkdownFiles(t *testing.T) {
	w := newNotesWorld(t)
	d := w.dan
	nb, sec := w.notebook(t, d, "Medicine")
	other := num(t, must(t, d.do("POST", fmt.Sprintf("/api/v1/notes/notebooks/%d/sections", nb), map[string]string{"name": "Cardiology"}), 201).body, "id")
	a := w.page(t, d, sec, "Ward round")
	b := w.page(t, d, other, "Murmurs")
	aid, bid := a["id"].(string), b["id"].(string)
	if a["path"] != "/Notebooks/Medicine/General/Ward round.md" || a["canEdit"] != true {
		t.Fatalf("page: %v", a)
	}

	// A picture, then a save: the file is Markdown with the page's id.
	res := must(t, d.do("POST", "/api/v1/notes/pages/"+aid+"/files?name=scan.png", tinyPNG()), 201)
	src := res.body["src"].(string)
	if !strings.HasPrefix(src, "../_resources/") || !strings.HasSuffix(src, "-scan.png") {
		t.Fatalf("src %s", src)
	}
	saved := must(t, d.do("PUT", "/api/v1/notes/pages/"+aid, map[string]any{"doc": docWith("Bed 4 amoxicillin", bid, src)}), 200)
	if saved.body["written"] != true {
		t.Fatalf("not written: %s", saved.raw)
	}
	md := fileText(t, d, "/Notebooks/Medicine/General/Ward round.md")
	for _, want := range []string{"hearth-id: " + aid, "## Plan", "Bed 4 amoxicillin", "[[Murmurs|see also]]", "![pic](" + src + ")"} {
		if !strings.Contains(md, want) {
			t.Errorf("file lacks %q:\n%s", want, md)
		}
	}
	// Saving the same document again writes nothing.
	if r := must(t, d.do("PUT", "/api/v1/notes/pages/"+aid, map[string]any{"doc": docWith("Bed 4 amoxicillin", bid, src)}), 200); r.body["written"] != false {
		t.Fatal("an unchanged page was written")
	}

	// Backlinks, search, recent, Home.
	pb := must(t, d.do("GET", "/api/v1/notes/pages/"+bid, nil), 200)
	if bl := pb.body["backlinks"].([]any); len(bl) != 1 || bl[0].(map[string]any)["id"] != aid {
		t.Fatalf("backlinks: %s", pb.raw)
	}
	for _, q := range []string{"amoxi", "Ward", "bed 4"} {
		r := must(t, d.do("GET", "/api/v1/notes/search?q="+url.QueryEscape(q), nil), 200)
		if ps := r.body["pages"].([]any); len(ps) != 1 || ps[0].(map[string]any)["id"] != aid {
			t.Errorf("search %q: %s", q, r.raw)
		}
	}
	if r := must(t, d.do("GET", "/api/v1/home?layout=today", nil), 200); !strings.Contains(string(r.raw), aid) {
		t.Errorf("home: %s", r.raw)
	}

	// A sync client edits the file: the page follows, its co-editing state
	// starts again, and its links are reread.
	must(t, d.do("POST", "/api/v1/notes/pages/"+aid+"/ystate", map[string]any{"state": []byte{1, 2, 3}, "etag": saved.body["etag"]}), 204)
	must(t, d.put("/Notebooks/Medicine/General/Ward round.md", "---\nhearth-id: "+aid+"\n---\n\nEdited on the laptop, *gentamicin*.\n"), 200)
	pa := must(t, d.do("GET", "/api/v1/notes/pages/"+aid, nil), 200)
	if !strings.Contains(string(pa.raw), "gentamicin") || pa.body["ystate"] != nil {
		t.Fatalf("after outside edit: %s", pa.raw)
	}
	if bl := must(t, d.do("GET", "/api/v1/notes/pages/"+bid, nil), 200).body["backlinks"].([]any); len(bl) != 0 {
		t.Fatal("stale backlink")
	}
	if r := must(t, d.do("GET", "/api/v1/notes/search?q=gentamicin", nil), 200); len(r.body["pages"].([]any)) != 1 {
		t.Fatalf("search after outside edit: %s", r.raw)
	}

	// A page made by a sync client shows in its section.
	must(t, d.put("/Notebooks/Medicine/Cardiology/From phone.md", "Written on the phone"), 200)
	list := must(t, d.do("GET", fmt.Sprintf("/api/v1/notes/sections/%d/pages", other), nil), 200)
	if !strings.Contains(string(list.raw), `"title":"From phone"`) {
		t.Fatalf("section: %s", list.raw)
	}

	// Rename, file in a second section, move to another notebook (the
	// picture comes along), delete.
	r := must(t, d.do("PATCH", "/api/v1/notes/pages/"+aid, map[string]any{"title": "Ward round 2"}), 200)
	if r.body["path"] != "/Notebooks/Medicine/General/Ward round 2.md" {
		t.Fatalf("rename: %s", r.raw)
	}
	must(t, d.do("PUT", "/api/v1/notes/pages/"+aid, map[string]any{"doc": docWith("x", "", src)}), 200)
	must(t, d.do("POST", "/api/v1/notes/pages/"+aid+"/placements", map[string]any{"sectionId": other}), 204)
	if list := must(t, d.do("GET", fmt.Sprintf("/api/v1/notes/sections/%d/pages", other), nil), 200); !strings.Contains(string(list.raw), `"placed":true`) {
		t.Fatalf("placement: %s", list.raw)
	}
	nb2, sec2 := w.notebook(t, d, "Archive")
	_ = nb2
	r = must(t, d.do("PATCH", "/api/v1/notes/pages/"+aid, map[string]any{"sectionId": sec2}), 200)
	if r.body["path"] != "/Notebooks/Archive/General/Ward round 2.md" {
		t.Fatalf("move: %s", r.raw)
	}
	if res, _ := d.raw("GET", "/api/v1/files/content?path="+url.QueryEscape("/Notebooks/Archive/"+strings.TrimPrefix(src, "../")), nil, nil); res.StatusCode != 200 {
		t.Fatalf("picture not copied: %d", res.StatusCode)
	}
	must(t, d.do("DELETE", "/api/v1/notes/pages/"+aid+"/placements/"+itoa(other), nil), 204)
	must(t, d.do("DELETE", "/api/v1/notes/pages/"+aid, nil), 204)
	must(t, d.do("GET", "/api/v1/notes/pages/"+aid, nil), 404)

	// Notebooks: the list, colours, renaming.
	color := "#c0392b"
	must(t, d.do("PATCH", fmt.Sprintf("/api/v1/notes/notebooks/%d", nb), map[string]any{"name": "Clinical", "color": color}), 204)
	nbs := must(t, d.do("GET", "/api/v1/notes/notebooks", nil), 200)
	if !strings.Contains(string(nbs.raw), `"name":"Clinical"`) || !strings.Contains(string(nbs.raw), color) || !strings.Contains(string(nbs.raw), `"name":"Cardiology"`) {
		t.Fatalf("notebooks: %s", nbs.raw)
	}
	// The resources folder is no section.
	if strings.Contains(string(nbs.raw), `"name":"_resources"`) {
		t.Fatalf("_resources listed: %s", nbs.raw)
	}
}

func TestNotesCoEditing(t *testing.T) {
	w := newNotesWorld(t)
	d := w.dan
	_, sec := w.notebook(t, d, "Shared")
	p := w.page(t, d, sec, "Minutes")
	id, etag := p["id"].(string), p["etag"].(string)
	base := "/api/v1/notes/pages/" + id
	// No state yet; updates are refused until an editor starts it.
	must(t, d.do("POST", base+"/updates", map[string]any{"data": []byte{9}}), 409)
	must(t, d.do("POST", base+"/ystate", map[string]any{"state": []byte{1}, "etag": "stale"}), 409)
	must(t, d.do("POST", base+"/ystate", map[string]any{"state": []byte{1}, "etag": etag}), 204)
	// A second tab that raced is told to reload.
	must(t, d.do("POST", base+"/ystate", map[string]any{"state": []byte{2}, "etag": etag}), 409)

	// A second tab of dan's hears the first one's edits.
	other := w.e.client()
	must(t, other.signin("dan", pw), 200)
	if r := must(t, d.do("POST", base+"/presence", nil), 200); len(r.body["viewers"].([]any)) != 1 {
		t.Fatalf("viewers: %s", r.raw)
	}
	if r := must(t, other.do("POST", base+"/presence", nil), 200); len(r.body["viewers"].([]any)) != 2 {
		t.Fatalf("viewers: %s", r.raw)
	}
	lines, stop := openStream(t, other)
	defer stop()
	waitFor(t, lines, "event: hello")
	s1 := num(t, must(t, d.do("POST", base+"/updates", map[string]any{"data": []byte{10, 11}}), 200).body, "seq")
	s2 := num(t, must(t, d.do("POST", base+"/updates", map[string]any{"data": []byte{12}}), 200).body, "seq")
	if s2 != s1+1 {
		t.Fatalf("seq %d then %d", s1, s2)
	}
	waitFor(t, lines, "event: notes.update")
	waitFor(t, lines, base64.StdEncoding.EncodeToString([]byte{10, 11}))
	up := must(t, other.do("GET", base+"/updates?after=0", nil), 200)
	if us := up.body["updates"].([]any); len(us) != 2 || num(t, up.body, "last") != s2 {
		t.Fatalf("updates: %s", up.raw)
	}
	// A save folds the updates into the state.
	must(t, d.do("PUT", base, map[string]any{"doc": docWith("Agreed", "", ""), "ystate": []byte{1, 10, 11, 12}, "yseq": s2}), 200)
	pg := must(t, other.do("GET", base, nil), 200)
	if pg.body["ystate"] != base64.StdEncoding.EncodeToString([]byte{1, 10, 11, 12}) || num(t, pg.body, "yseq") != s2 {
		t.Fatalf("folded: %s", pg.raw)
	}
	must(t, other.do("GET", base+"/updates?after=0", nil), 409)
	must(t, other.do("DELETE", base+"/presence", nil), 204)
	if r := must(t, d.do("POST", base+"/presence", nil), 200); len(r.body["viewers"].([]any)) != 1 {
		t.Fatalf("after leaving: %s", r.raw)
	}
	// Two tabs of one browser have one session: an edit in one reaches the
	// other, and closing one tells the other, which was taken off with it.
	mine, stop2 := openStream(t, d)
	defer stop2()
	waitFor(t, mine, "event: hello")
	must(t, d.do("POST", base+"/updates", map[string]any{"data": []byte{13, 14}}), 200)
	waitFor(t, mine, base64.StdEncoding.EncodeToString([]byte{13, 14}))
	must(t, d.do("DELETE", base+"/presence", nil), 204)
	waitFor(t, mine, `"left":true`)
}

// TestNotesEveryEndpointChecksAccess calls every Notes operation as the
// owner, as someone the notebook is shared with read-only, as someone it
// is shared with to edit, and as a stranger. The test fails when an
// operation is missing from its table.
func TestNotesEveryEndpointChecksAccess(t *testing.T) {
	w := newNotesWorld(t)
	d := w.dan
	e := w.e
	ann := e.user("ann", false, "user")
	carol := e.user("carol", false, "user")
	an, ca := e.client(), e.client()
	must(t, an.signin("ann", pw), 200)
	must(t, ca.signin("carol", pw), 200)
	nb, sec := w.notebook(t, d, "Team")
	other := num(t, must(t, d.do("POST", fmt.Sprintf("/api/v1/notes/notebooks/%d/sections", nb), map[string]string{"name": "Other"}), 201).body, "id")
	p := w.page(t, d, sec, "Plan")
	id := p["id"].(string)
	must(t, d.do("POST", "/api/v1/notes/pages/"+id+"/ystate", map[string]any{"state": []byte{1}, "etag": p["etag"]}), 204)
	// eve reads, ann edits; carol has nothing.
	shareTo(t, d, map[string]any{"path": "/Notebooks/Team", "type": "user", "withId": w.eveID, "permissions": 1})
	shareTo(t, d, map[string]any{"path": "/Notebooks/Team", "type": "user", "withId": ann.ID, "permissions": 31})
	_ = carol
	// The shared notebook is in eve's list, marked shared.
	if r := must(t, w.eve.do("GET", "/api/v1/notes/notebooks", nil), 200); !strings.Contains(string(r.raw), `"shared":true`) || !strings.Contains(string(r.raw), `"canEdit":false`) {
		t.Fatalf("eve's notebooks: %s", r.raw)
	}
	// Her bell's notice opens it in Notes (/notes/shared/<share>), not in
	// Files' Shared view.
	if r := must(t, w.eve.do("GET", "/api/v1/notifications", nil), 200); !strings.Contains(string(r.raw), `"link":"/notes/shared/`) {
		t.Fatalf("eve's notice of the shared notebook: %s", r.raw)
	}

	// A day that has a page opens for a reader; only making one takes more.
	kept := must(t, d.do("PUT", fmt.Sprintf("/api/v1/notes/sections/%d/days/2026-12-01", sec), nil), 200)
	if r := must(t, w.eve.do("PUT", fmt.Sprintf("/api/v1/notes/sections/%d/days/2026-12-01", sec), nil), 200); r.body["id"] != kept.body["id"] || r.body["made"] != false {
		t.Fatalf("eve opened another page for the day: %s", r.raw)
	}

	fresh := func(kind string) string {
		switch kind {
		case "page":
			return w.page(t, d, sec, "Tmp")["id"].(string)
		case "section":
			return itoa(num(t, must(t, d.do("POST", fmt.Sprintf("/api/v1/notes/notebooks/%d/sections", nb), map[string]string{"name": "S" + randName()}), 201).body, "id"))
		case "placement":
			must(t, d.do("POST", "/api/v1/notes/pages/"+id+"/placements", map[string]any{"sectionId": other}), 204)
			return itoa(other)
		}
		panic(kind)
	}
	pg := "/api/v1/notes/pages/" + id
	ns := fmt.Sprintf("/api/v1/notes/sections/%d", sec)
	nbp := fmt.Sprintf("/api/v1/notes/notebooks/%d", nb)
	type ep struct {
		method, path string
		body         any
		// read: those the notebook is shared with read-only may do it.
		read bool
		// own: only the owner (renaming the notebook itself).
		own bool
		// prep makes the path (a fresh thing to delete); {x} in path.
		prep string
	}
	eps := []ep{
		{method: "GET", path: "/api/v1/notes/notebooks", read: true},
		{method: "POST", path: "/api/v1/notes/notebooks", body: map[string]string{"name": "Mine"}, read: true},
		// One's own default folder, made in one's own files: anyone.
		{method: "POST", path: "/api/v1/notes/default", read: true},
		{method: "PATCH", path: nbp, body: map[string]any{"name": "Team"}},
		{method: "POST", path: nbp + "/sections", body: map[string]string{"name": "New"}},
		{method: "PATCH", path: ns, body: map[string]any{"color": "#123456"}},
		{method: "DELETE", path: "/api/v1/notes/sections/{x}", prep: "section"},
		{method: "POST", path: "/api/v1/notes/sections/{x}/move", body: map[string]any{"notebookId": nb}, prep: "section"},
		{method: "POST", path: "/api/v1/notes/sections/{x}/merge", body: map[string]any{"into": other}, prep: "section"},
		{method: "GET", path: ns + "/pages", read: true},
		{method: "POST", path: ns + "/pages", body: map[string]any{"title": "Another"}},
		{method: "GET", path: ns + "/days?months=2026-12", read: true},
		{method: "PUT", path: ns + "/days/2026-12-23"},
		{method: "GET", path: pg, read: true},
		{method: "PUT", path: pg, body: map[string]any{"doc": docWith("changed", "", "")}},
		{method: "PATCH", path: pg, body: map[string]any{"after": ""}},
		{method: "GET", path: pg + "/resolve?target=Plan", read: true},
		{method: "DELETE", path: "/api/v1/notes/pages/{x}", prep: "page"},
		{method: "POST", path: pg + "/placements", body: map[string]any{"sectionId": sec}},
		{method: "DELETE", path: pg + "/placements/{x}", prep: "placement"},
		{method: "POST", path: pg + "/files?name=a.png", body: tinyPNG()},
		{method: "POST", path: pg + "/ystate", body: map[string]any{"state": []byte{1}, "etag": "x"}},
		{method: "POST", path: pg + "/updates", body: map[string]any{"data": []byte{1}}},
		{method: "GET", path: pg + "/updates?after=1", read: true},
		{method: "POST", path: pg + "/presence", read: true},
		{method: "DELETE", path: pg + "/presence", read: true},
		{method: "GET", path: "/api/v1/notes/search?q=plan", read: true},
		{method: "GET", path: "/api/v1/notes/recent", read: true},
		{method: "GET", path: "/api/v1/notes/tags", read: true},
		// The tag goes under itself, so each may rename it in turn.
		{method: "PATCH", path: pg, body: map[string]any{"addTag": "team"}},
		{method: "POST", path: "/api/v1/notes/tags/rename", body: map[string]any{"from": "team", "to": "team/plan"}},
		{method: "GET", path: "/api/v1/notes/by-file/" + itoa(num(t, p, "fileId")), read: true},
		{method: "POST", path: "/api/v1/notes/clip", body: map[string]any{"sectionId": sec, "url": "https://example.org/a", "html": "<p>clipped</p>", "selection": true}},
		// Refused for its address once the section is known to be theirs to
		// write in (409s and address refusals pass the access check).
		{method: "POST", path: "/api/v1/notes/web-page", body: map[string]any{"sectionId": sec, "url": "http://127.0.0.1/"}},
		// Reading a clipboard touches nobody's notes: anyone signed in.
		{method: "POST", path: "/api/v1/notes/paste", body: map[string]any{"text": "# Title"}, read: true},
		{method: "POST", path: "/api/v1/notes/import?kind=markdown&name=Imp", body: zipOfNote(t), read: true},
		// The owner's own folder (at another path for the others).
		{method: "POST", path: "/api/v1/notes/import-folder", body: map[string]any{"path": "/Notebooks/Team", "name": "Copy"}, own: true},
		// Last: renaming is the owner's; deleting is leaving for the others.
		{method: "PATCH", path: nbp, body: map[string]any{"name": "Renamed"}, own: true},
		{method: "DELETE", path: nbp, read: true, own: true},
	}
	// Every Notes operation is in the table.
	spec := must(t, d.do("GET", "/api/v1/openapi.json", nil), 200).body["paths"].(map[string]any)
	covered := map[string]bool{}
	for _, x := range eps {
		pth := strings.SplitN(x.path, "?", 2)[0]
		covered[x.method+" "+pth] = true
	}
	for pth, ops := range spec {
		if !strings.HasPrefix(pth, "/notes") {
			continue
		}
		for m := range ops.(map[string]any) {
			found := false
			for c := range covered {
				cm, cp, _ := strings.Cut(c, " ")
				if strings.EqualFold(cm, m) && matchPath(pth, strings.TrimPrefix(cp, "/api/v1")) {
					found = true
				}
			}
			if !found {
				t.Errorf("%s %s is not in the access table", strings.ToUpper(m), pth)
			}
		}
	}
	for _, x := range eps {
		name := x.method + " " + x.path
		target := func() string {
			if x.prep == "" {
				return x.path
			}
			return strings.Replace(x.path, "{x}", fresh(x.prep), 1)
		}
		// A stranger sees nothing of dan's (lists answer empty).
		if r := ca.do(x.method, target(), x.body); r.status < 400 && x.method != "GET" && !strings.HasSuffix(x.path, "/notebooks") && !strings.HasSuffix(x.path, "/paste") && !strings.HasSuffix(x.path, "/default") && !strings.Contains(x.path, "/import") {
			t.Errorf("%s as a stranger: %d %s", name, r.status, r.raw)
		} else if x.method == "GET" && r.status == 200 && strings.Contains(string(r.raw), id) {
			t.Errorf("%s as a stranger shows the page: %s", name, r.raw)
		}
		// Read-only: allowed only for read operations.
		r := w.eve.do(x.method, target(), x.body)
		if x.read && !x.own && !passed(r) {
			t.Errorf("%s as a reader: %d %s", name, r.status, r.raw)
		}
		if !x.read && passed(r) {
			t.Errorf("%s as a reader was allowed: %d", name, r.status)
		}
		// Edit share: everything but the owner's own.
		if !x.own {
			if r := an.do(x.method, target(), x.body); !passed(r) {
				t.Errorf("%s as an editor: %d %s", name, r.status, r.raw)
			}
		}
		// The owner.
		if x.own && x.method == "DELETE" {
			continue // would end the test's notebook
		}
		if r := d.do(x.method, target(), x.body); !passed(r) {
			t.Errorf("%s as the owner: %d %s", name, r.status, r.raw)
		}
	}
}

// passed: the call got past the access check (a 409 is a name taken or a
// state already started: refused for what it asked, not for who asked).
func passed(r resp) bool {
	return r.status < 400 || r.status == 409 || r.body["code"] == "link_private"
}

// matchPath compares an OpenAPI path ("/notes/pages/{id}") with a real one.
func matchPath(pattern, real string) bool {
	a, b := strings.Split(pattern, "/"), strings.Split(real, "/")
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if strings.HasPrefix(a[i], "{") || strings.HasPrefix(b[i], "{") {
			continue
		}
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func randName() string {
	b := make([]byte, 4)
	f, _ := os.Open("/dev/urandom")
	defer f.Close()
	_, _ = f.Read(b)
	return fmt.Sprintf("%x", b)
}

// zipOfNote is the smallest Markdown export: one note in a zip.
func zipOfNote(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../notes/importer/testdata/notes-folder.zip")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestNotesImports brings each sample export in through the API and
// checks the notebooks, pages and pictures that result.
func TestNotesImports(t *testing.T) {
	w := newNotesWorld(t)
	d := w.dan
	read := func(name string) []byte {
		b, err := os.ReadFile("../notes/importer/testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cases := []struct {
		kind, file, name string
		notebooks        []string
		pages            int
		page             string // a page file that must exist
		want             string // in it
	}{
		{"joplin", "joplin.jex", "", []string{"Recipes", "Medicine"}, 3, "/Notebooks/Recipes/General/Pancakes.md", "- [x] buy flour"},
		{"markdown", "joplin-markdown.zip", "Joplin export", []string{"Joplin export"}, 3, "/Notebooks/Joplin export/Medicine - Cardiology/Murmurs.md", "*Systolic*"},
		{"markdown", "notes-folder.zip", "Notes folder", []string{"Notes folder"}, 2, "/Notebooks/Notes folder/Cardiology/Murmurs.md", "**1**"},
		{"evernote", "evernote-export.enex", "Evernote", []string{"Evernote"}, 1, "/Notebooks/Evernote/General/Sample note.md", "**bold text**"},
		{"onenote", "onenote-page.mht", "OneNote", []string{"OneNote"}, 1, "/Notebooks/OneNote/General/Ward round 24 November.md", "| 4 | Home tomorrow |"},
	}
	for _, c := range cases {
		r := must(t, d.do("POST", "/api/v1/notes/import?kind="+c.kind+"&name="+url.QueryEscape(c.name), read(c.file)), 200)
		if int(num(t, r.body, "pages")) != c.pages {
			t.Errorf("%s: %s", c.file, r.raw)
		}
		for _, nb := range c.notebooks {
			if !strings.Contains(string(r.raw), `"name":"`+nb+`"`) {
				t.Errorf("%s: no notebook %q: %s", c.file, nb, r.raw)
			}
		}
		body := fileText(t, d, c.page)
		if !strings.Contains(body, c.want) || !strings.Contains(body, "hearth-id: ") {
			t.Errorf("%s: %s:\n%s", c.file, c.page, body)
		}
	}
	// Pictures were stored and the pages point at them.
	body := fileText(t, d, "/Notebooks/Recipes/General/Pancakes.md")
	if !strings.Contains(body, "](../_resources/") {
		t.Fatalf("Pancakes' picture:\n%s", body)
	}
	// Links between imported notes became page links with backlinks.
	if r := must(t, d.do("GET", "/api/v1/notes/search?q=pancakes", nil), 200); len(r.body["pages"].([]any)) < 1 {
		t.Fatalf("search: %s", r.raw)
	}
	// A second import of the same name gets its own notebook.
	r := must(t, d.do("POST", "/api/v1/notes/import?kind=evernote&name=Evernote", read("evernote-export.enex")), 200)
	if !strings.Contains(string(r.raw), `"name":"Evernote (2)"`) {
		t.Fatalf("second import: %s", r.raw)
	}
	// A notes folder already in Files: imported from the folder.
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Notes"}), 201)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Notes/Work"}), 201)
	must(t, d.put("/Notes/Work/Standup.md", "Daily at nine"), 200)
	must(t, d.put("/Notes/Loose.txt", "Loose note"), 200)
	r = must(t, d.do("POST", "/api/v1/notes/import-folder", map[string]any{"path": "/Notes", "name": "From Files"}), 200)
	if num(t, r.body, "pages") != 2 {
		t.Fatalf("folder import: %s", r.raw)
	}
	fileText(t, d, "/Notebooks/From Files/Work/Standup.md")
	// A title longer than a file's name may be is cut, one too large for a
	// page is named, and the rest comes.
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Long"}), 201)
	must(t, d.put("/Long/A.md", "---\ntitle: "+strings.Repeat("語", 110)+"\n---\nWords"), 200)
	must(t, d.put("/Long/B.md", strings.Repeat("words ", 1_500_000)), 200)
	must(t, d.put("/Long/C.md", "Last"), 200)
	r = must(t, d.do("POST", "/api/v1/notes/import-folder", map[string]any{"path": "/Long", "name": "Long titles"}), 200)
	if num(t, r.body, "pages") != 2 || !strings.Contains(string(r.raw), "B: too large") {
		t.Fatalf("long titles: %s", r.raw)
	}
	fileText(t, d, "/Notebooks/Long titles/General/"+strings.Repeat("語", 80)+".md")
	fileText(t, d, "/Notebooks/Long titles/General/C.md")
	// A broken file is the person's mistake, not a server error.
	if r := d.do("POST", "/api/v1/notes/import?kind=joplin&name=x", []byte("not a tar")); r.status != 422 {
		t.Fatalf("bad export: %d %s", r.status, r.raw)
	}
}

// TestNotesImportOneNote brings OneNote's own files in through the API:
// a notebook package keeps its sections' order and colours, its pages'
// order, its pictures, drawings and attached files; a password-protected
// section is refused with words the person can act on.
func TestNotesImportOneNote(t *testing.T) {
	if !onenote.Built() {
		t.Skip("the OneNote reader is not built (scripts/build-onenote.sh)")
	}
	w := newNotesWorld(t)
	d := w.dan
	read := func(name string) []byte {
		b, err := os.ReadFile("../notes/importer/testdata/onenote/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	r := must(t, d.do("POST", "/api/v1/notes/import?kind=onenote&name=Lab+book", read("notebook.onepkg")), 200)
	if num(t, r.body, "pages") != 4 || num(t, r.body, "sections") != 3 || len(r.body["skipped"].([]any)) != 0 {
		t.Fatalf("package: %s", r.raw)
	}
	page := fileText(t, d, "/Notebooks/Lab book/New Section 1/Test Page.md")
	for _, want := range []string{"# ABCDEF", "- [x] ABCDEFG", "| 1 | 2 | 3 |", "](../_resources/", ".ink.svg)", "updated: 2020-10-27T"} {
		if !strings.Contains(page, want) {
			t.Errorf("Test Page lacks %q:\n%s", want, page)
		}
	}
	fileText(t, d, "/Notebooks/Lab book/New Section Group - New Section 2/Test Page 4.md")
	// Sections in OneNote's order and colours; pages in OneNote's order.
	nbs := must(t, d.do("GET", "/api/v1/notes/notebooks", nil), 200)
	var secs []any
	for _, nb := range nbs.body["notebooks"].([]any) {
		if m := nb.(map[string]any); m["name"] == "Lab book" {
			secs = m["sections"].([]any)
		}
	}
	var names []string
	for _, s := range secs {
		names = append(names, s.(map[string]any)["name"].(string)+" "+s.(map[string]any)["color"].(string))
	}
	if strings.Join(names, ", ") != "New Section 1 #8aa8e4, New Section Group - New Section 1 #9bbbd2, New Section Group - New Section 2 #ab9cb7" {
		t.Errorf("sections: %v", names)
	}
	last := secs[2].(map[string]any)
	pr := must(t, d.do("GET", fmt.Sprintf("/api/v1/notes/sections/%d/pages", int64(last["id"].(float64))), nil), 200)
	var titles []string
	for _, p := range pr.body["pages"].([]any) {
		titles = append(titles, p.(map[string]any)["title"].(string))
	}
	if strings.Join(titles, ",") != "Test Page 3,Test Page 4" {
		t.Errorf("pages: %v", titles)
	}
	// A single section, in OneDrive's packaging.
	r = must(t, d.do("POST", "/api/v1/notes/import?kind=onenote&name=Sample", read("AlternativePackaging.one")), 200)
	if num(t, r.body, "pages") != 1 {
		t.Fatalf("section: %s", r.raw)
	}
	fileText(t, d, "/Notebooks/Sample/TestSuiteSampleSection/Test Suite Sample.md")
	// A password-protected section: the person's to fix, said plainly.
	r = d.do("POST", "/api/v1/notes/import?kind=onenote&name=Locked", read("Encryption.one"))
	if r.status != 422 || !strings.Contains(string(r.raw), "password-protected") {
		t.Fatalf("encrypted: %d %s", r.status, r.raw)
	}
}

// A paste is read by the server and saved as read: a table copied with
// no heading cells and a paragraph a line (the shape that was refused,
// 2026-12-08), Markdown, and words that are neither.
func TestNotesPaste(t *testing.T) {
	w := newNotesWorld(t)
	d := w.dan
	_, sec := w.notebook(t, d, "Pastes")
	id := w.page(t, d, sec, "Pasted")["id"].(string)
	html := `<table><tr><td><p>Town</p></td><td><p>Notes</p></td></tr><tr><td><p><b>Jos</b></p></td><td><p>cool</p><p>high</p></td></tr></table>`
	r := must(t, d.do("POST", "/api/v1/notes/paste", map[string]any{"html": html, "text": "Town\tNotes"}), 200)
	if r.body["kind"] != "html" {
		t.Fatalf("a table in HTML: %s", r.raw)
	}
	must(t, d.do("PUT", "/api/v1/notes/pages/"+id, map[string]any{"doc": map[string]any{"type": "doc", "content": r.body["blocks"]}}), 200)
	if md := fileText(t, d, "/Notebooks/Pastes/General/Pasted.md"); !strings.Contains(md, "| Town | Notes |\n| --- | --- |\n| **Jos** | cool<br>high |") {
		t.Fatalf("the page's file:\n%s", md)
	}
	// The editor's own table, as it holds one pasted without the server
	// (a first row of plain cells, two paragraphs in a cell), is saved too.
	cell := func(kind string, paras ...string) map[string]any {
		var content []any
		for _, p := range paras {
			content = append(content, map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": p}}})
		}
		return map[string]any{"type": kind, "attrs": map[string]any{"colspan": 1, "rowspan": 1, "colwidth": nil}, "content": content}
	}
	row := func(cells ...any) map[string]any { return map[string]any{"type": "tableRow", "content": cells} }
	table := map[string]any{"type": "table", "content": []any{row(cell("tableCell", "A"), cell("tableCell", "B")), row(cell("tableCell", "1", "one"), cell("tableCell", "2"))}}
	must(t, d.do("PUT", "/api/v1/notes/pages/"+id, map[string]any{"doc": map[string]any{"type": "doc", "content": []any{table}}}), 200)
	if md := fileText(t, d, "/Notebooks/Pastes/General/Pasted.md"); !strings.Contains(md, "| A | B |\n| --- | --- |\n| 1<br>one | 2 |") {
		t.Fatalf("the page's file:\n%s", md)
	}
	r = must(t, d.do("POST", "/api/v1/notes/paste", map[string]any{"text": "# Title\n\n- [x] done\n"}), 200)
	if r.body["kind"] != "markdown" || !strings.Contains(string(r.raw), `"taskItem"`) || !strings.Contains(string(r.raw), `"heading"`) {
		t.Fatalf("Markdown: %s", r.raw)
	}
	r = must(t, d.do("POST", "/api/v1/notes/paste", map[string]any{"text": "Just some words."}), 200)
	if r.body["kind"] != "" || len(r.body["blocks"].([]any)) != 0 {
		t.Fatalf("plain words: %s", r.raw)
	}
}

func TestNotesClipper(t *testing.T) {
	pic := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/pic.png" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(tinyPNG())
			return
		}
		http.NotFound(w, r)
	}))
	defer pic.Close()
	w := newNotesWorld(t, func(c *config.Config) { c.Notes.ClipAllowPrivate = true })
	d := w.dan
	_, sec := w.notebook(t, d, "Web")
	html := `<html><head><title>A recipe</title><script>alert(1)</script></head><body><nav>menu</nav><article><h1>Bread</h1>
<p>Knead <b>well</b> for ten minutes, then let it rise. Bake at two hundred degrees until golden and hollow when tapped.</p>
<p>Flour, water, salt and yeast are all it needs; time does the rest of the work for you.</p>
<img src="/pic.png" alt="loaf"><img src="/missing.png" alt="gone"><a href="javascript:alert(1)">bad</a></article></body></html>`
	r := must(t, d.do("POST", "/api/v1/notes/clip", map[string]any{"sectionId": sec, "url": pic.URL + "/bread", "html": html}), 201)
	id := r.body["id"].(string)
	pg := must(t, d.do("GET", "/api/v1/notes/pages/"+id, nil), 200)
	if pg.body["title"] != "A recipe" {
		t.Fatalf("title: %s", pg.raw)
	}
	body := fileText(t, d, pg.body["path"].(string))
	for _, want := range []string{"Clipped from", "**well**", "](../_resources/", "source: " + pic.URL + "/bread"} {
		if !strings.Contains(body, want) {
			t.Errorf("clip lacks %q:\n%s", want, body)
		}
	}
	for _, bad := range []string{"alert", "javascript", "/missing.png"} {
		if strings.Contains(body, bad) {
			t.Errorf("clip keeps %q:\n%s", bad, body)
		}
	}
	// Without the test switch, private addresses are refused: the picture
	// is left out, the text kept.
	w2 := newNotesWorld(t)
	_, sec2 := w2.notebook(t, w2.dan, "Web")
	r = must(t, w2.dan.do("POST", "/api/v1/notes/clip", map[string]any{"sectionId": sec2, "url": pic.URL + "/bread", "html": html, "selection": true}), 201)
	pg = must(t, w2.dan.do("GET", "/api/v1/notes/pages/"+r.body["id"].(string), nil), 200)
	if b := fileText(t, w2.dan, pg.body["path"].(string)); strings.Contains(b, "_resources") || !strings.Contains(b, "Knead") {
		t.Fatalf("private picture fetched:\n%s", b)
	}
}

// TestNotesSaveWebPage: a page named by its address is fetched by Hearth,
// its main text and pictures kept, its letters read by the charset it
// says; what is no page, has no text or is not on the internet is
// refused in words, and nothing is made.
func TestNotesSaveWebPage(t *testing.T) {
	article := `<nav>menu</nav><article><h1>Brot</h1><p>Knete den Teig f` + "\xfc" + `r zehn Minuten, dann lass ihn gehen. Backe bei zweihundert Grad, bis er hohl klingt.</p>
<p>Mehl, Wasser, Salz und Hefe sind alles, was er braucht; die Zeit macht den Rest der Arbeit.</p><img src="pic.png" alt="Laib"></article>`
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/old":
			http.Redirect(w, r, "/deep/brot", http.StatusFound)
		case "/deep/brot":
			w.Header().Set("Content-Type", "text/html; charset=iso-8859-1")
			_, _ = w.Write([]byte("<html><head><title>Brot</title></head><body>" + article + "</body></html>"))
		case "/deep/pic.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(tinyPNG())
		case "/app":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><title>App</title></head><body><div id="root"></div><script>draw()</script></body></html>`))
		case "/file.pdf":
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("%PDF-1.7"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer site.Close()
	w := newNotesWorld(t, func(c *config.Config) { c.Notes.ClipAllowPrivate = true })
	d := w.dan
	_, sec := w.notebook(t, d, "Web")
	save := func(c *client, sec int64, u string, want int) resp {
		t.Helper()
		return must(t, c.do("POST", "/api/v1/notes/web-page", map[string]any{"sectionId": sec, "url": u}), want)
	}
	r := save(d, sec, site.URL+"/old#top", 201)
	pg := must(t, d.do("GET", "/api/v1/notes/pages/"+r.body["id"].(string), nil), 200)
	body := fileText(t, d, pg.body["path"].(string))
	for _, want := range []string{"Clipped from", "Teig für zehn Minuten", "](../_resources/", "source: " + site.URL + "/deep/brot\n"} {
		if !strings.Contains(body, want) {
			t.Errorf("the saved page lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "menu") || pg.body["title"] != "Brot" {
		t.Errorf("%v:\n%s", pg.body["title"], body)
	}
	for u, code := range map[string]string{"/app": "page_no_text", "/file.pdf": "link_not_page", "/gone": "link_status"} {
		if r := save(d, sec, site.URL+u, 422); r.body["code"] != code {
			t.Errorf("%s: %s", u, r.raw)
		}
	}
	if r := save(d, sec, "ftp://example.org/x", 422); r.body["code"] != "link_scheme" {
		t.Errorf("ftp: %s", r.raw)
	}
	if n := len(must(t, d.do("GET", fmt.Sprintf("/api/v1/notes/sections/%d/pages", sec), nil), 200).body["pages"].([]any)); n != 1 {
		t.Errorf("%d pages after one was saved and four refused", n)
	}
	// Without the test switch the site, on this machine, is not reached.
	w2 := newNotesWorld(t)
	_, sec2 := w2.notebook(t, w2.dan, "Web")
	if r := save(w2.dan, sec2, site.URL+"/deep/brot", 422); r.body["code"] != "link_private" {
		t.Errorf("a private address: %s", r.raw)
	}
}

// TestNotesSectionsShared: who a notebook is shared with to edit moves and
// merges sections in it, never out of its owner's notebooks; a page open
// elsewhere stays one; an end-to-end encrypted section is refused whole.
func TestNotesSectionsShared(t *testing.T) {
	w := newNotesWorld(t)
	d := w.dan
	ann := w.e.user("ann", false, "user")
	an := w.e.client()
	must(t, an.signin("ann", pw), 200)
	team, one := w.notebook(t, d, "Team")
	section := func(c *client, nb int64, name string) int64 {
		return num(t, must(t, c.do("POST", fmt.Sprintf("/api/v1/notes/notebooks/%d/sections", nb), map[string]string{"name": name}), 201).body, "id")
	}
	two := section(d, team, "Two")
	p := w.page(t, d, one, "Plan")
	shareTo(t, d, map[string]any{"path": "/Notebooks/Team", "type": "user", "withId": ann.ID, "permissions": 31})
	// The section itself, shared to read with eve as a folder.
	shareTo(t, d, map[string]any{"path": "/Notebooks/Team/Two", "type": "user", "withId": w.eveID, "permissions": 1})
	mine, annSec := w.notebook(t, an, "Mine")
	move := func(c *client, what string, id int64, body map[string]any, want int) resp {
		t.Helper()
		return must(t, c.do("POST", fmt.Sprintf("/api/v1/notes/sections/%d/%s", id, what), body), want)
	}
	// Into one's own notebook, or one's own section into dan's: refused.
	for _, r := range []resp{move(an, "move", two, map[string]any{"notebookId": mine}, 422), move(an, "merge", annSec, map[string]any{"into": two}, 422)} {
		if r.body["code"] != "section_elsewhere" {
			t.Errorf("across owners: %s", r.raw)
		}
	}
	// Merged by ann in dan's notebook: dan's page keeps its address, and
	// who had the section that took it reads it there.
	move(an, "merge", one, map[string]any{"into": two}, 200)
	if pg := must(t, d.do("GET", "/api/v1/notes/pages/"+p["id"].(string), nil), 200); pg.body["path"] != "/Notebooks/Team/Two/Plan.md" {
		t.Errorf("dan's page: %s", pg.raw)
	}
	must(t, w.eve.do("GET", "/api/v1/notes/pages/"+p["id"].(string), nil), 200)
	must(t, d.do("GET", fmt.Sprintf("/api/v1/notes/sections/%d/pages", one), nil), 404)

	// End to end encrypted: nothing moves in or out by a merge.
	must(t, d.do("POST", "/api/v1/files/folder", map[string]any{"path": "/Notebooks/Team/Sealed", "e2ee": true}), 201)
	var sealed int64
	for _, nb := range must(t, d.do("GET", "/api/v1/notes/notebooks", nil), 200).body["notebooks"].([]any) {
		for _, sc := range nb.(map[string]any)["sections"].([]any) {
			if m := sc.(map[string]any); m["name"] == "Sealed" {
				sealed = num(t, m, "id")
			}
		}
	}
	for _, r := range []resp{move(d, "merge", two, map[string]any{"into": sealed}, 409), move(d, "merge", sealed, map[string]any{"into": two}, 409)} {
		if r.body["code"] != "crypt_boundary" {
			t.Errorf("encrypted: %s", r.raw)
		}
	}
	// Nor an ordinary section into an encrypted notebook. (An encrypted
	// section moves whole, sealed: notes-sections.spec, with real keys.)
	vault := num(t, must(t, d.do("POST", "/api/v1/files/folder", map[string]any{"path": "/Notebooks/Vault", "e2ee": true}), 201).body, "id")
	if r := move(d, "move", two, map[string]any{"notebookId": vault}, 409); r.body["code"] != "crypt_boundary" {
		t.Errorf("into an encrypted notebook: %s", r.raw)
	}
	if pg := must(t, d.do("GET", "/api/v1/notes/pages/"+p["id"].(string), nil), 200); pg.body["path"] != "/Notebooks/Team/Two/Plan.md" {
		t.Errorf("after the refusals: %s", pg.raw)
	}
}

// TestNotesLongPageSavesAndStarts: a long page's document and co-editing
// state are larger than an ordinary request body (a 5,000-block page
// sends about 2.3 MB). Both its first co-editing state and its save are
// taken; before 2026-11-24 both were refused with 413 and the page could
// not be opened for editing at all.
func TestNotesLongPageSavesAndStarts(t *testing.T) {
	w := newNotesWorld(t)
	d := w.dan
	_, sec := w.notebook(t, d, "Long")
	p := w.page(t, d, sec, "Long page")
	id := p["id"].(string)
	blocks := make([]any, 0, 5000)
	for i := range 5000 {
		blocks = append(blocks, map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text",
			"text": fmt.Sprintf("Block %d: the ward round noted a stable fever, repeated bloods, a new plan and a review.", i)}}})
	}
	saved := must(t, d.do("PUT", "/api/v1/notes/pages/"+id, map[string]any{"doc": map[string]any{"type": "doc", "content": blocks}}), 200)
	state := make([]byte, 3<<20) // a state larger than the old 1 MB body
	must(t, d.do("POST", "/api/v1/notes/pages/"+id+"/ystate", map[string]any{"state": state, "etag": saved.body["etag"]}), 204)
	if r := must(t, d.do("GET", "/api/v1/notes/pages/"+id, nil), 200); !strings.Contains(string(r.raw), "Block 4999:") {
		t.Fatal("the long page did not come back whole")
	}
}

// TestNotesDefaultFolder: the default folder (decisions.md, 2026-12-09,
// "Notes' default folder") is made when missing, marked in the list, and
// neither it nor its notebook can be deleted or renamed; pages still move
// out of it. Other folders are as before, and a notebook named Notes that
// someone else shares is not one's default.
func TestNotesDefaultFolder(t *testing.T) {
	w := newNotesWorld(t)
	d := w.dan
	// flags reads the default marks from the notebooks list: notebook id
	// to its mark and its sections' marks by id.
	flags := func(c *client) (map[int64]bool, map[int64]bool) {
		t.Helper()
		books, secs := map[int64]bool{}, map[int64]bool{}
		for _, b := range must(t, c.do("GET", "/api/v1/notes/notebooks", nil), 200).body["notebooks"].([]any) {
			nb := b.(map[string]any)
			books[num(t, nb, "id")] = nb["default"] == true
			for _, s := range nb["sections"].([]any) {
				sc := s.(map[string]any)
				secs[num(t, sc, "id")] = sc["default"] == true
			}
		}
		return books, secs
	}
	refused := func(r resp, what string) {
		t.Helper()
		if r.status != 409 || !strings.Contains(string(r.raw), "default_folder") {
			t.Errorf("%s: %d %s, want 409 default_folder", what, r.status, r.raw)
		}
	}

	// Another notebook first: the default is made beside it, not in it.
	work, general := w.notebook(t, d, "Work")
	if b, s := flags(d); b[work] || s[general] {
		t.Fatalf("Work is marked default before any default exists: %v %v", b, s)
	}
	// Made when missing, once: a second call answers the same folder.
	def := must(t, d.do("POST", "/api/v1/notes/default", nil), 200).body
	nb, sec := num(t, def, "notebookId"), num(t, def, "sectionId")
	if again := must(t, d.do("POST", "/api/v1/notes/default", nil), 200).body; num(t, again, "notebookId") != nb || num(t, again, "sectionId") != sec {
		t.Fatalf("a second call made another default: %v, then %v", def, again)
	}
	if r := must(t, d.do("GET", "/api/v1/files/stat?path="+url.QueryEscape("/Notebooks/Notes/Notes"), nil), 200); num(t, r.body, "id") != sec {
		t.Fatalf("the default is not /Notebooks/Notes/Notes: %s", r.raw)
	}
	b, s := flags(d)
	if !b[nb] || !s[sec] || b[work] || s[general] {
		t.Fatalf("marks: notebooks %v, sections %v", b, s)
	}

	// Refused: deleting or renaming the folder or its notebook.
	refused(d.do("DELETE", fmt.Sprintf("/api/v1/notes/sections/%d", sec), nil), "delete the default section")
	refused(d.do("DELETE", fmt.Sprintf("/api/v1/notes/notebooks/%d", nb), nil), "delete the default notebook")
	refused(d.do("PATCH", fmt.Sprintf("/api/v1/notes/sections/%d", sec), map[string]any{"name": "Inbox"}), "rename the default section")
	refused(d.do("PATCH", fmt.Sprintf("/api/v1/notes/notebooks/%d", nb), map[string]any{"name": "Mine"}), "rename the default notebook")
	// Its colour and place change as any folder's, and a "rename" to its
	// own name changes nothing.
	must(t, d.do("PATCH", fmt.Sprintf("/api/v1/notes/sections/%d", sec), map[string]any{"color": "#123456", "name": "Notes"}), 204)
	must(t, d.do("PATCH", fmt.Sprintf("/api/v1/notes/notebooks/%d", nb), map[string]any{"color": "#654321", "after": 0}), 204)

	// Its pages move out and are deleted as any page: it can be emptied.
	p := w.page(t, d, sec, "Draft")
	q := w.page(t, d, sec, "Scrap")
	must(t, d.do("PATCH", "/api/v1/notes/pages/"+p["id"].(string), map[string]any{"sectionId": general}), 200)
	must(t, d.do("DELETE", "/api/v1/notes/pages/"+q["id"].(string), nil), 204)
	if r := must(t, d.do("GET", fmt.Sprintf("/api/v1/notes/sections/%d/pages", sec), nil), 200); len(r.body["pages"].([]any)) != 0 {
		t.Fatalf("the default folder did not empty: %s", r.raw)
	}

	// Other folders: renamed and deleted as before.
	other := num(t, must(t, d.do("POST", fmt.Sprintf("/api/v1/notes/notebooks/%d/sections", nb), map[string]string{"name": "Ideas"}), 201).body, "id")
	must(t, d.do("PATCH", fmt.Sprintf("/api/v1/notes/sections/%d", other), map[string]any{"name": "Plans"}), 204)
	must(t, d.do("DELETE", fmt.Sprintf("/api/v1/notes/sections/%d", other), nil), 204)
	must(t, d.do("PATCH", fmt.Sprintf("/api/v1/notes/notebooks/%d", work), map[string]any{"name": "Job"}), 204)
	must(t, d.do("DELETE", fmt.Sprintf("/api/v1/notes/sections/%d", general), nil), 204)

	// Someone else's notebook named Notes, shared with eve to edit: not
	// eve's default, so she leaves it as any shared notebook; her own
	// default is made in her own files.
	shareTo(t, d, map[string]any{"path": "/Notebooks/Notes", "type": "user", "withId": w.eveID, "permissions": 31})
	if b, s := flags(w.eve); b[nb] || s[sec] || len(b) != 1 {
		t.Fatalf("eve's marks of dan's shared Notes: notebooks %v, sections %v", b, s)
	}
	mine := must(t, w.eve.do("POST", "/api/v1/notes/default", nil), 200).body
	if num(t, mine, "notebookId") == nb || num(t, mine, "sectionId") == sec {
		t.Fatalf("eve's default is dan's shared one: %v", mine)
	}
	if b, s := flags(w.eve); b[nb] || s[sec] || !b[num(t, mine, "notebookId")] || !s[num(t, mine, "sectionId")] {
		t.Fatalf("eve's marks with her own default: notebooks %v, sections %v", b, s)
	}
	must(t, w.eve.do("DELETE", fmt.Sprintf("/api/v1/notes/notebooks/%d", nb), nil), 204)
	refused(w.eve.do("DELETE", fmt.Sprintf("/api/v1/notes/notebooks/%d", num(t, mine, "notebookId")), nil), "eve deletes her own default notebook")
	// Dan's stays his default.
	if b, s := flags(d); !b[nb] || !s[sec] {
		t.Fatalf("dan's default after eve left it: %v %v", b, s)
	}

	// A section named Notes the apps made in another notebook before
	// there was a default notebook counts; the Notes notebook wins once
	// it has one.
	w.e.user("carol", false, "user")
	c := w.e.client()
	must(t, c.signin("carol", pw), 200)
	diary, _ := w.notebook(t, c, "Diary")
	made := num(t, must(t, c.do("POST", fmt.Sprintf("/api/v1/notes/notebooks/%d/sections", diary), map[string]string{"name": "Notes"}), 201).body, "id")
	if got := must(t, c.do("POST", "/api/v1/notes/default", nil), 200).body; num(t, got, "sectionId") != made {
		t.Fatalf("carol's Notes section in Diary is not her default: %v", got)
	}
	refused(c.do("DELETE", fmt.Sprintf("/api/v1/notes/notebooks/%d", diary), nil), "carol deletes the notebook holding her default")
}
