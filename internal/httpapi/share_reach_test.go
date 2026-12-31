package httpapi_test

import (
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestStrangersTeamsStayUnnamed: a team is its members' business (GET
// /teams/{id} is not there for anyone else, and Files shares with one's own
// teams only): a calendar or a board is not shared with a team one is not
// in, which would put it before people nobody chose and answer its name.
func TestStrangersTeamsStayUnnamed(t *testing.T) {
	e := newEnv(t)
	e.user("ann", false, "user")
	e.user("ben", false, "user")
	a, b := e.client(), e.client()
	must(t, a.signin("ann", pw), 200)
	must(t, b.signin("ben", pw), 200)
	team := num(t, must(t, a.do("POST", "/api/v1/teams", map[string]string{"name": "Merger talks"}), 201).body, "team.id")
	must(t, b.do("GET", "/api/v1/teams/"+itoa(team), nil), 404)

	cal := func(c *client) string {
		list := must(t, c.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)
		return "/api/v1/pim/collections/" + itoa(int64(list[0].(map[string]any)["id"].(float64))) + "/shares"
	}
	in := map[string]any{"type": "team", "withId": team, "writable": false}
	if r := b.do("POST", cal(b), in); r.status != 422 || strings.Contains(string(r.raw), "Merger") {
		t.Errorf("a calendar shared with a stranger's team: %d %s", r.status, r.raw)
	}
	must(t, a.do("POST", cal(a), in), 200)

	board := func(c *client) string {
		return fmt.Sprintf("/api/v1/deck/boards/%d/acl", num(t, must(t, c.do("POST", "/api/v1/deck/boards", map[string]any{"title": "B", "color": "#31CC7C"}), 201).body, "id"))
	}
	with := map[string]any{"subject": map[string]any{"kind": "team", "id": team}, "edit": false, "share": false, "manage": false}
	if r := b.do("POST", board(b), with); r.status != 422 || strings.Contains(string(r.raw), "Merger") {
		t.Errorf("a board shared with a stranger's team: %d %s", r.status, r.raw)
	}
	must(t, a.do("POST", board(a), with), 200)
}

// TestDeckSharerChangesNobodysRights: what somebody may do on a board is
// its managers' to change; one with the share right alone lets people in
// and takes nothing from those already there.
func TestDeckSharerChangesNobodysRights(t *testing.T) {
	w := newDeckWorld(t)
	w.share(t, "user", w.ids["carol"], false, true, false)
	w.share(t, "user", w.ids["ann"], true, true, true)
	acl := fmt.Sprintf("/api/v1/deck/boards/%d/acl", w.board)
	r := w.carol.do("POST", acl, map[string]any{"subject": map[string]any{"kind": "user", "id": w.ids["ann"]}, "edit": false, "share": false, "manage": false})
	if r.status != 403 {
		t.Errorf("a sharer set a manager's rights: %d %s", r.status, r.raw)
	}
	p := must(t, w.ann.do("GET", fmt.Sprintf("/api/v1/deck/boards/%d", w.board), nil), 200).body["board"].(map[string]any)["perm"].(map[string]any)
	if p["manage"] != true || p["edit"] != true {
		t.Errorf("the manager lost their rights: %v", p)
	}
}

// TestDisabledPersonsCalendarIsClosed: a disabled account's public pages
// are closed while it is disabled (its links, spaces' links and booking
// page); its published calendar is one of them. Ann's calendar is empty,
// which is no error for those who subscribe to it.
func TestDisabledPersonsCalendarIsClosed(t *testing.T) {
	e := newEnv(t)
	ann := e.user("ann", false, "user")
	a := e.client()
	must(t, a.signin("ann", pw), 200)
	list := must(t, a.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)
	r := must(t, a.do("POST", "/api/v1/pim/collections/"+itoa(int64(list[0].(map[string]any)["id"].(float64)))+"/publish", map[string]any{"on": true}), 200)
	page := r.body["url"].(string)
	page = page[strings.Index(page, "/p/calendar/"):]
	get := func(p string) (int, string) {
		res, err := http.Get(e.srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	for _, off := range []bool{false, true, false} {
		if _, err := e.app.Pool.Exec(t.Context(), "UPDATE users SET disabled_at = CASE WHEN $2 THEN now() END WHERE id = $1", ann.ID, off); err != nil {
			t.Fatal(err)
		}
		want := 200
		if off {
			want = 404
		}
		for _, p := range []string{page, page + ".ics"} {
			if code, body := get(p); code != want {
				t.Errorf("%s with the account disabled=%v: %d %s", p, off, code, body)
			}
		}
	}
}

// TestE2EELinkEndsWithItsMakersShareRight: an end-to-end link of something
// that is not its maker's own is worth what its maker may share on now, as
// every other link is (files.Standing).
func TestE2EELinkEndsWithItsMakersShareRight(t *testing.T) {
	e := newEnv(t)
	e.user("ann", false, "user")
	bob := e.user("bob", false, "user")
	a, b := e.client(), e.client()
	must(t, a.signin("ann", pw), 200)
	must(t, b.signin("bob", pw), 200)
	keys := newTestKeys(t)
	keys.register(t, a)
	folder := num(t, must(t, a.do("POST", "/api/v1/files/folder", map[string]any{"path": "/Vault", "e2ee": true}), 201).body, "id")
	must(t, a.do("PUT", "/api/v1/crypt/folder", map[string]any{"path": "/Vault", "mode": "e2ee", "envelope": keys.envelope(folder, 1)}), 200)
	file := hex.EncodeToString(random(16))
	a.put("/Vault/"+file, "HRTH\x01\x01\x14\x00"+string(random(100)))
	id := num(t, shareTo(t, a, map[string]any{"path": "/Vault", "type": "user", "withId": bob.ID, "permissions": 31}).body, "id")
	l := newTestLink(t, false)
	made := b.do("POST", "/api/v1/crypt/links", l.body("/Vault/"+file, 1, nil))
	if made.status != 200 {
		t.Fatalf("bob's link: %d %s", made.status, made.raw)
	}
	v := e.client()
	unlock := func() resp {
		return v.do("POST", "/api/v1/elink/"+l.token+"/unlock", map[string]any{"proof": l.proof})
	}
	must(t, unlock(), 200)
	must(t, a.do("PATCH", "/api/v1/shares/"+itoa(id), map[string]any{"permissions": 1}), 200)
	if r := unlock(); r.status != 404 {
		t.Errorf("a link whose maker may no longer share the folder: %d %s", r.status, r.raw)
	}
	if res, _ := v.raw("GET", "/api/v1/elink/"+l.token+"/content", nil, nil); res.StatusCode != 404 {
		t.Errorf("its bytes: %d", res.StatusCode)
	}
}
