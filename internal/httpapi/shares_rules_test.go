package httpapi_test

import (
	"strings"
	"testing"
	"time"
)

// TestOwnerRulesSharedOn: the owner of a file changes and ends what
// somebody else shared on from it, but gives by it no more than that
// person has; and whoever is not the owner may not touch it.
func TestOwnerRulesSharedOn(t *testing.T) {
	w := newOnward(t)
	w.folder("/Work")
	w.share(w.d, "/Work", "user", w.bob, 17)
	on := "/api/v1/shares/" + w.share(w.b, "/Work", "user", w.cy, 1)
	if r := w.d.do("PATCH", on, map[string]any{"permissions": 15}); r.status != 403 || !strings.Contains(string(r.raw), "share_maker_rights") {
		t.Fatalf("the owner gives through Bob what Bob has not: %d %s", r.status, r.raw)
	}
	must(t, w.d.do("PATCH", on, map[string]any{"permissions": 17}), 200)
	if r := w.c.do("DELETE", on, nil); r.status != 403 {
		t.Fatalf("Cy ends a share that is not theirs: %d %s", r.status, r.raw)
	}
	must(t, w.d.do("DELETE", on, nil), 204)
	if st := w.status(w.c, "/Work/a.txt"); st != 404 {
		t.Fatalf("Cy after the owner ended it: %d", st)
	}
	if st := w.status(w.b, "/Work/a.txt"); st != 200 {
		t.Fatalf("Bob keeps theirs: %d", st)
	}
}

// TestNotSharedWithItsOwner: a file is never shared with whose it is; a
// group the owner is in gives them no second copy and no notice.
func TestNotSharedWithItsOwner(t *testing.T) {
	w := newOnward(t)
	w.folder("/P1")
	w.share(w.d, "/P1", "user", w.bob, 31)
	r := w.b.do("POST", "/api/v1/shares", map[string]any{"path": "/P1", "type": "user", "withId": w.dan, "permissions": 1})
	if r.status != 422 || !strings.Contains(string(r.raw), "share_owner") {
		t.Fatalf("shared with its owner: %d %s", r.status, r.raw)
	}
	g := w.group("Both", w.dan, w.cy)
	w.share(w.b, "/P1", "group", g, 1)
	w.within("Cy has it by the group", func() bool { return w.status(w.c, "/P1/a.txt") == 200 })
	w.e.app.Files.Invalidate(w.dan)
	if r := must(t, w.d.do("GET", "/api/v1/files/list?path=/", nil), 200); strings.Contains(string(r.raw), "P1 (2)") || !strings.Contains(string(r.raw), `"name":"P1"`) {
		t.Fatalf("the owner's files: %s", r.raw)
	}
	if r := must(t, w.d.do("GET", "/api/v1/shares/with-me", nil), 200); strings.Contains(string(r.raw), "P1") {
		t.Fatalf("shared with the owner: %s", r.raw)
	}
	if r := must(t, w.d.do("GET", "/api/v1/notifications", nil), 200); strings.Contains(string(r.raw), "P1") {
		t.Fatalf("the owner is told of their own folder: %s", r.raw)
	}
}

// TestViewOnlyFromAnotherServer: a change to what another server lets one
// only view is refused as that, whatever the change, and nothing changes.
func TestViewOnlyFromAnotherServer(t *testing.T) {
	here, there, _ := twoServers(t)
	here.user("dan", false, "user")
	there.user("ana", false, "user")
	d, ana := here.client(), there.client()
	must(t, d.signin("dan", pw), 200)
	must(t, ana.signin("ana", pw), 200)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Trip"}), 201)
	must(t, d.put("/Trip/a.txt", "one"), 200)
	must(t, d.put("/alone.txt", "one"), 200)
	for _, p := range []string{"/Trip", "/alone.txt"} {
		must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": p, "type": "remote", "with": "ana@" + there.base, "permissions": 1}), 201)
	}
	for _, o := range list(must(t, ana.do("GET", "/api/v1/shares/remote", nil), 200), "shares") {
		must(t, ana.do("POST", "/api/v1/shares/remote/"+itoa(int64(obj(o)["id"].(float64)))+"/accept", nil), 204)
	}
	eventually(t, "the folder and the file to be there", 10*time.Second, func() bool {
		return ana.do("GET", "/api/v1/files/list?path=/Trip", nil).status == 200 &&
			ana.do("GET", "/api/v1/files/content?path=/alone.txt", nil).status == 200
	})
	for what, r := range map[string]resp{
		"save":       ana.put("/Trip/a.txt", "two"),
		"save alone": ana.put("/alone.txt", "two"),
		"a new file": ana.put("/Trip/b.txt", "new"),
		"a folder":   ana.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Trip/Sub"}),
		"rename":     ana.do("POST", "/api/v1/files/move", map[string]string{"from": "/Trip/a.txt", "to": "/Trip/c.txt"}),
		"delete":     ana.do("DELETE", "/api/v1/files?path="+q("/Trip/a.txt"), nil),
	} {
		if r.status != 403 || !strings.Contains(string(r.raw), "You may only view this") {
			t.Errorf("%s: %d %s", what, r.status, r.raw)
		}
	}
	if r := must(t, d.do("GET", "/api/v1/files/list?path=/Trip", nil), 200); strings.Count(string(r.raw), `"name":"`) != 2 {
		t.Errorf("the owner's folder: %s", r.raw)
	}
	res, b := ana.raw("GET", "/api/v1/files/content?path="+q("/Trip/a.txt"), nil, nil)
	if res.StatusCode != 200 || string(b) != "one" {
		t.Errorf("the file afterwards: %d %q", res.StatusCode, b)
	}
}

// TestSharedTwiceIsOneItem: a file shared with a group to view and with a
// member by name to edit is one file to them, which saves; leaving it
// leaves both shares, adding it again brings both back; and when the share
// by name ends the file stays where it was, to view.
func TestSharedTwiceIsOneItem(t *testing.T) {
	w := newOnward(t)
	must(t, w.d.put("/doc.txt", "one"), 200)
	w.share(w.d, "/doc.txt", "group", w.group("Ward", w.bob), 1)
	w.within("Bob has it by the group", func() bool { return w.status(w.b, "/doc.txt") == 200 })
	if r := w.b.put("/doc.txt", "x"); r.status != 403 {
		t.Fatalf("saved with the right to view: %d", r.status)
	}
	byName := w.share(w.d, "/doc.txt", "user", w.bob, 3)
	one := func(when string) {
		t.Helper()
		if r := must(t, w.b.do("GET", "/api/v1/files/list?path=/", nil), 200); strings.Contains(string(r.raw), "doc (2)") {
			t.Fatalf("%s: twice in the files: %s", when, r.raw)
		}
		if r := must(t, w.b.do("GET", "/api/v1/shares/with-me", nil), 200); len(list(r, "shares")) != 1 {
			t.Fatalf("%s: Shared with you: %s", when, r.raw)
		}
	}
	one("both shares")
	must(t, w.b.put("/doc.txt", "two"), 200)
	must(t, w.b.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Mine"}), 201)

	must(t, w.b.do("DELETE", "/api/v1/files?path="+q("/doc.txt"), nil), 204)
	one("left")
	if st := w.status(w.b, "/doc.txt"); st != 404 {
		t.Fatalf("left, and still there: %d", st)
	}
	must(t, w.b.do("POST", "/api/v1/shares/"+byName+"/place", nil), 200)
	one("added again")
	must(t, w.b.put("/doc.txt", "three"), 200)

	must(t, w.d.do("DELETE", "/api/v1/shares/"+byName, nil), 204)
	one("by the group again")
	if st := w.status(w.b, "/doc.txt"); st != 200 {
		t.Fatalf("the group's share: %d", st)
	}
	if r := w.b.put("/doc.txt", "four"); r.status != 403 {
		t.Fatalf("saved once only the group's right to view is left: %d", r.status)
	}
}
