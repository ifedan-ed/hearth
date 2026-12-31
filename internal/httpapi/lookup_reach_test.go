package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
)

// A lookup column shows a value of another table's rows to everyone who
// reads its own table, so what it may show is held to what the person
// setting it up, or filling it in, can read themselves: a list of the same
// space with its own people, somebody else's row where each sees their own,
// a table of the same owner that was not shared.

// TestLookupsShowOnlyWhatIsRead: in a space.
func TestLookupsShowOnlyWhatIsRead(t *testing.T) {
	w := newSpaceWorld(t)
	b := w.base
	list := func(title string, more map[string]any) int64 {
		body := map[string]any{"title": title, "template": "custom"}
		for k, v := range more {
			body[k] = v
		}
		return num(t, must(t, w.owner.do("POST", b+"/lists", body), 201).body, "id")
	}
	add := func(c *client, l int64, title string) int64 {
		return num(t, must(t, c.do("POST", b+"/lists/"+itoa(l)+"/items", map[string]any{"data": map[string]any{"title": title}}), 201).body, "id")
	}
	restrict := func(l int64, grants ...any) {
		grants = append(grants, map[string]any{"kind": "team_admins", "id": w.team, "level": "full"})
		must(t, w.owner.do("PUT", b+"/permissions", map[string]any{"object": map[string]any{"kind": "list", "id": l}, "grants": grants}), 200)
	}
	pay, mine := list("Pay", nil), list("Requests", map[string]any{"itemRead": "own"})
	secret, theirs := add(w.owner, pay, "Milo gets 9100"), add(w.owner, mine, "Olive wants to leave")
	restrict(pay)
	must(t, w.member.do("GET", b+"/lists/"+itoa(pay), nil), 404)
	must(t, w.member.do("GET", b+"/lists/"+itoa(mine)+"/items/"+itoa(theirs), nil), 404)
	lookup := func(c *client, l, of int64, title string) resp {
		return c.do("POST", b+"/columns", map[string]any{"listId": l, "title": title, "kind": "lookup",
			"settings": map[string]any{"lookupListId": of, "lookupColumn": "title"}})
	}

	// Somebody with full control of one list cannot point it at another
	// they cannot read.
	own := list("Milo's", nil)
	restrict(own, map[string]any{"kind": "user", "id": w.memberID, "level": "full"})
	if r := lookup(w.member, own, pay, "Peek"); r.status != 422 {
		t.Errorf("a lookup into a list one cannot read: %d %s", r.status, r.raw)
	}

	// Lookups the owner made: the member names no row they cannot read.
	crew := list("Crew", nil)
	must(t, lookup(w.owner, crew, pay, "Grade"), 201)
	must(t, lookup(w.owner, crew, mine, "Request"), 201)
	items := b + "/lists/" + itoa(crew) + "/items"
	for col, id := range map[string]int64{"grade": secret, "request": theirs} {
		if r := w.member.do("POST", items, map[string]any{"data": map[string]any{"title": "x", col: id}}); r.status != 422 {
			t.Errorf("a new item naming a row one cannot read (%s): %d %s", col, r.status, r.raw)
		}
	}
	it := add(w.member, crew, "Milo")
	if r := w.member.do("PATCH", items+"/"+itoa(it), map[string]any{"data": map[string]any{"grade": secret}}); r.status != 422 {
		t.Errorf("an item changed to name a row one cannot read: %d %s", r.status, r.raw)
	}
	if r := must(t, w.member.do("GET", b+"/lists/"+itoa(crew), nil), 200); strings.Contains(string(r.raw), "9100") || strings.Contains(string(r.raw), "to leave") {
		t.Errorf("the rows' titles came out: %s", r.raw)
	}
	// Their own row they may name.
	req := add(w.member, mine, "Milo wants a day off")
	must(t, w.member.do("PATCH", items+"/"+itoa(it), map[string]any{"data": map[string]any{"request": req}}), 200)

	// What the owner put there stays through the member's own change, sent
	// back with the rest of the item.
	must(t, w.owner.do("PATCH", items+"/"+itoa(it), map[string]any{"data": map[string]any{"grade": secret}}), 200)
	must(t, w.member.do("PATCH", items+"/"+itoa(it), map[string]any{"data": map[string]any{"title": "Milo B", "grade": secret}}), 200)

	// A library's files likewise.
	lib := num(t, must(t, w.owner.do("POST", b+"/libraries", map[string]any{"title": "Papers"}), 201).body, "id")
	must(t, w.owner.do("PUT", fmt.Sprintf("%s/libraries/%d/content?path=/a.txt", b, lib), []byte("a")), 200)
	must(t, w.owner.do("POST", b+"/columns", map[string]any{"libraryId": lib, "title": "Grade", "kind": "lookup",
		"settings": map[string]any{"lookupListId": pay, "lookupColumn": "title"}}), 201)
	if r := w.member.do("PUT", fmt.Sprintf("%s/libraries/%d/values", b, lib), map[string]any{"path": "/a.txt", "data": map[string]any{"grade": secret}}); r.status != 422 {
		t.Errorf("a file naming a row one cannot read: %d %s", r.status, r.raw)
	}
}

// TestLookupsOfOnesTables: a person's own tables, one of them shared to edit.
func TestLookupsOfOnesTables(t *testing.T) {
	e := newEnv(t)
	e.user("ann", false, "user")
	ben := e.user("ben", false, "user")
	a, c := e.client(), e.client()
	must(t, a.signin("ann", pw), 200)
	must(t, c.signin("ben", pw), 200)
	table := func(title string) string {
		return "/api/v1/tables/" + itoa(num(t, must(t, a.do("POST", "/api/v1/tables", map[string]any{"title": title}), 201).body, "id"))
	}
	row := func(tb, title string) int64 {
		r := must(t, a.do("POST", tb+"/rows", map[string]any{"rows": []any{map[string]any{"title": title}}}), 201)
		return int64(r.body["rows"].([]any)[0].(map[string]any)["id"].(float64))
	}
	hidden, shared := table("Pay"), table("Crew")
	secret := row(hidden, "Ben gets 9100")
	var of int64
	fmt.Sscan(strings.TrimPrefix(hidden, "/api/v1/tables/"), &of)
	must(t, a.do("POST", shared+"/columns", map[string]any{"title": "Grade", "kind": "lookup",
		"settings": map[string]any{"lookupListId": of, "lookupColumn": "title"}}), 201)
	g := must(t, a.do("GET", shared+"/permissions", nil), 200).body["grants"].([]any)
	must(t, a.do("PUT", shared+"/permissions", map[string]any{"grants": append(g, map[string]any{"kind": "user", "id": ben.ID, "level": "edit"})}), 200)
	must(t, c.do("GET", hidden, nil), 404)
	if r := c.do("POST", shared+"/rows", map[string]any{"rows": []any{map[string]any{"title": "x", "grade": secret}}}); r.status != 422 {
		t.Errorf("a row naming a row one cannot read: %d %s", r.status, r.raw)
	}
	must(t, a.do("POST", shared+"/rows", map[string]any{"rows": []any{map[string]any{"title": "x", "grade": secret}}}), 201)
}
