package httpapi_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/files"
)

// Spaces (phase 4) end to end through the API on real Postgres, Valkey and
// storage: team spaces and the app menu, permissions on every endpoint at
// every level, pages, libraries, lists, workflows, hubs and search.

// num reads a number from a decoded JSON body by path ("space.id").
func num(t *testing.T, body map[string]any, path string) int64 {
	t.Helper()
	var cur any = body
	for _, k := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("%s: not an object at %s", path, k)
		}
		cur = m[k]
	}
	f, ok := cur.(float64)
	if !ok {
		t.Fatalf("%s: not a number: %v", path, cur)
	}
	return int64(f)
}

func appIDs(r resp) []string {
	var out []string
	for _, a := range r.body["apps"].([]any) {
		out = append(out, a.(map[string]any)["id"].(string))
	}
	return out
}

func hasApp(r resp, id string) bool {
	for _, a := range appIDs(r) {
		if a == id {
			return true
		}
	}
	return false
}

// spaceWorld is a team space with an owner (full control), a member (edit),
// a visitor given read on the space, and a stranger.
type spaceWorld struct {
	e                                *env
	owner, member, visitor, stranger *client
	ownerID, memberID, visitorID     int64
	team, space                      int64
	slug                             string
	base                             string
}

func newSpaceWorld(t *testing.T, tweak ...func(*config.Config)) *spaceWorld {
	e := newEnv(t, tweak...)
	w := &spaceWorld{e: e}
	w.ownerID = e.user("olive", false, "user").ID
	w.memberID = e.user("milo", false, "user").ID
	w.visitorID = e.user("vera", false, "user").ID
	e.user("stan", false, "user")
	w.owner, w.member, w.visitor, w.stranger = e.client(), e.client(), e.client(), e.client()
	for c, n := range map[*client]string{w.owner: "olive", w.member: "milo", w.visitor: "vera", w.stranger: "stan"} {
		must(t, c.signin(n, pw), 200)
	}
	tm := must(t, w.owner.do("POST", "/api/v1/teams", map[string]string{"name": "Crew", "description": "The crew"}), 201)
	w.team = num(t, tm.body, "team.id")
	must(t, w.owner.do("PUT", fmt.Sprintf("/api/v1/teams/%d/members/%d", w.team, w.memberID), map[string]string{"role": "member"}), 200)
	s := must(t, w.owner.do("GET", fmt.Sprintf("/api/v1/space-of-team/%d", w.team), nil), 200)
	w.space, w.slug = num(t, s.body, "id"), s.body["slug"].(string)
	w.base = fmt.Sprintf("/api/v1/spaces/%d", w.space)
	// The visitor reads the space by name.
	p := must(t, w.owner.do("GET", w.base+"/permissions?kind=space&object="+itoa(w.space), nil), 200)
	grants := p.body["grants"].([]any)
	grants = append(grants, map[string]any{"kind": "user", "id": w.visitorID, "level": "read"})
	must(t, w.owner.do("PUT", w.base+"/permissions", map[string]any{"object": map[string]any{"kind": "space", "id": w.space}, "grants": grants}), 200)
	return w
}

func TestSpacesTeamSpaceAndAppMenu(t *testing.T) {
	w := newSpaceWorld(t)
	e := w.e
	if w.slug != "crew" {
		t.Fatalf("slug %q", w.slug)
	}
	// Levels: the team's owner has full control, its member edits, the
	// visitor reads, a stranger sees nothing.
	for c, want := range map[*client]string{w.owner: "full", w.member: "edit", w.visitor: "read"} {
		r := must(t, c.do("GET", w.base, nil), 200)
		if r.body["level"] != want {
			t.Errorf("level %v, want %s", r.body["level"], want)
		}
	}
	must(t, w.stranger.do("GET", w.base, nil), 404)
	must(t, w.stranger.do("GET", "/api/v1/space-at/crew", nil), 404)

	// Members lists people, not only the grants: the team's grants are
	// opened into its owner and member, each once with their strongest
	// role (the owner is both in the team and its owners), and the
	// visitor named on the space; the stranger is not in it.
	m := must(t, w.visitor.do("GET", w.base+"/members", nil), 200)
	got := map[string]string{}
	for _, p := range m.body["people"].([]any) {
		pp := p.(map[string]any)
		got[pp["username"].(string)] = pp["level"].(string)
	}
	if want := map[string]string{"olive": "full", "milo": "edit", "vera": "read"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("members' people %v, want %v", got, want)
	}
	if len(m.body["members"].([]any)) != 3 {
		t.Errorf("members' grants: %s", m.raw)
	}

	// The app menu: Spaces for people in a team with a space or given a
	// space; not for the stranger.
	for c, want := range map[*client]bool{w.owner: true, w.member: true, w.visitor: true, w.stranger: false} {
		if got := hasApp(must(t, c.do("GET", "/api/v1/auth/me", nil), 200), "spaces"); got != want {
			t.Errorf("spaces in menu: %v, want %v", got, want)
		}
	}

	// The space's first screen in one answer: the space and its home page.
	home := must(t, w.member.do("GET", "/api/v1/space-at/crew", nil), 200)
	page := home.body["page"].(map[string]any)
	if page["title"] != "Home" || page["isHome"] != true || len(page["content"].(map[string]any)["blocks"].([]any)) != 4 {
		t.Fatalf("home: %s", home.raw)
	}

	// Its Documents library shows in Files, named after the space, for
	// those who edit and (since sharing step S5) for the visitor too.
	ctx := context.Background()
	_, nodes, err := e.app.Files.List(ctx, files.User{ID: w.memberID}, "/")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range nodes {
		if n.Name == "Crew" && n.MountKind == files.MountLibrary {
			found = true
		}
	}
	if !found {
		t.Fatalf("library not in Files: %+v", nodes)
	}
	_, nodes, _ = e.app.Files.List(ctx, files.User{ID: w.visitorID}, "/")
	if !slices.ContainsFunc(nodes, func(n files.Node) bool { return n.Name == "Crew" }) {
		t.Fatal("a viewer has not the library in Files")
	}

	// A communication space for everyone: the stranger reads it, but it
	// does not put Spaces in their menu. Guests are not "everyone".
	cs := must(t, w.member.do("POST", "/api/v1/spaces", map[string]any{"title": "Intranet", "template": "topic", "everyone": true}), 201)
	csID := num(t, cs.body, "id")
	if cs.body["level"] != "full" || cs.body["kind"] != "communication" {
		t.Fatalf("communication space: %s", cs.raw)
	}
	r := must(t, w.stranger.do("GET", "/api/v1/spaces/"+itoa(csID), nil), 200)
	if r.body["level"] != "read" {
		t.Fatalf("stranger level %v", r.body["level"])
	}
	if hasApp(must(t, w.stranger.do("GET", "/api/v1/auth/me", nil), 200), "spaces") {
		t.Fatal("everyone's intranet put Spaces in the menu")
	}
	e.user("gus", false, "guest")
	g := e.client()
	must(t, g.signin("gus", pw), 200)
	must(t, g.do("GET", "/api/v1/spaces/"+itoa(csID), nil), 404)
	must(t, g.do("POST", "/api/v1/spaces", map[string]any{"title": "Mine", "template": "blank"}), 403)

	// A team space goes with its team; a communication space can be deleted.
	must(t, w.owner.do("DELETE", w.base, nil), 409)
	must(t, w.member.do("DELETE", "/api/v1/spaces/"+itoa(csID), nil), 204)
	must(t, w.stranger.do("GET", "/api/v1/spaces/"+itoa(csID), nil), 404)
	must(t, w.owner.do("DELETE", "/api/v1/teams/"+itoa(w.team), nil), 204)
	must(t, w.owner.do("GET", w.base, nil), 404)
	if hasApp(must(t, w.member.do("GET", "/api/v1/auth/me", nil), 200), "spaces") {
		t.Fatal("Spaces stayed in the menu after the team went")
	}
}

// TestSpacesEveryEndpointChecksLevels calls every space endpoint as someone
// with no access (404), and as each level below the one it needs (403),
// then as the level it needs (allowed). New endpoints must be added here:
// the test fails if one under /spaces/{id} is missing.
func TestSpacesEveryEndpointChecksLevels(t *testing.T) {
	w := newSpaceWorld(t)
	o := w.owner
	b := w.base
	q := url.QueryEscape
	// What the endpoints work on.
	lib := num(t, must(t, o.do("GET", b+"/contents", nil), 200).body["libraries"].([]any)[0].(map[string]any), "id")
	lb := b + "/libraries/" + itoa(lib)
	must(t, o.do("PUT", lb+"/content?path=/a.txt", []byte("one")), 200)
	must(t, o.do("PUT", lb+"/content?path=/a.txt", []byte("two")), 200)
	must(t, o.do("PUT", lb+"/content?path=/pic.png", tinyPNG()), 200)
	list := num(t, must(t, o.do("POST", b+"/lists", map[string]any{"title": "Tasks", "template": "tasks"}), 201).body, "id")
	lsb := b + "/lists/" + itoa(list)
	item := num(t, must(t, o.do("POST", lsb+"/items", map[string]any{"data": map[string]any{"title": "First"}}), 201).body, "id")
	must(t, o.do("PATCH", lsb+"/items/"+itoa(item), map[string]any{"data": map[string]any{"status": "In progress"}}), 200)
	pageID := num(t, must(t, o.do("POST", b+"/pages", map[string]any{"kind": "page", "title": "About", "content": map[string]any{"blocks": []any{}}}), 201).body, "id")
	must(t, o.do("POST", fmt.Sprintf("%s/pages/%d/publish", b, pageID), map[string]any{}), 200)
	pg := fmt.Sprintf("%s/pages/%d", b, pageID)
	wk := fmt.Sprintf("%s/pages/%d", b, num(t, must(t, o.do("POST", b+"/pages", map[string]any{"kind": "wiki", "title": "Wiki one", "content": map[string]any{"blocks": []any{}}}), 201).body, "id"))
	col := num(t, must(t, o.do("POST", b+"/columns", map[string]any{"listId": list, "title": "Notes", "kind": "note", "settings": map[string]any{}}), 201).body, "id")
	view := num(t, must(t, o.do("POST", b+"/views", map[string]any{"listId": list, "title": "Mine", "columns": []string{"title"}, "filters": []any{}, "sort": []any{}}), 201).body, "id")
	versions := must(t, o.do("GET", lb+"/versions?path=/a.txt", nil), 200).body["versions"].([]any)
	vid := num(t, versions[0].(map[string]any), "id")
	fresh := func(kind string) string { // a thing to delete
		switch kind {
		case "page": // published, so readers see it
			id := itoa(num(t, must(t, o.do("POST", b+"/pages", map[string]any{"kind": "page", "title": "Tmp", "content": map[string]any{"blocks": []any{}}}), 201).body, "id"))
			must(t, o.do("POST", b+"/pages/"+id+"/publish", map[string]any{}), 200)
			return id
		case "lib":
			return itoa(num(t, must(t, o.do("POST", b+"/libraries", map[string]any{"title": "Tmp " + time.Now().Format("150405.000")}), 201).body, "id"))
		case "list":
			return itoa(num(t, must(t, o.do("POST", b+"/lists", map[string]any{"title": "Tmp " + time.Now().Format("150405.000")}), 201).body, "id"))
		case "col":
			return itoa(num(t, must(t, o.do("POST", b+"/columns", map[string]any{"listId": list, "title": "Tmp " + time.Now().Format("150405.000"), "kind": "text", "settings": map[string]any{}}), 201).body, "id"))
		case "view":
			return itoa(num(t, must(t, o.do("POST", b+"/views", map[string]any{"listId": list, "title": "Tmp", "columns": []string{}, "filters": []any{}, "sort": []any{}}), 201).body, "id"))
		case "item":
			return itoa(num(t, must(t, o.do("POST", lsb+"/items", map[string]any{"data": map[string]any{"title": "Tmp"}}), 201).body, "id"))
		case "file":
			name := "tmp" + time.Now().Format("150405.000000") + ".txt"
			must(t, o.do("PUT", lb+"/content?path=/"+name, []byte("x")), 200)
			return name
		}
		panic(kind)
	}
	comment := func(c *client) (string, any) { // a comment of c's own
		id := num(t, must(t, c.do("POST", wk+"/comments", map[string]any{"body": "Mine"}), 201).body, "id")
		return wk + "/comments/" + itoa(id), nil
	}
	trashed := func() string { // a published page in the trash
		id := fresh("page")
		must(t, o.do("DELETE", b+"/pages/"+id, nil), 204)
		return id
	}
	grants := func() []any {
		return must(t, o.do("GET", b+"/permissions?kind=space&object="+itoa(w.space), nil), 200).body["grants"].([]any)
	}()
	spaceEdit := map[string]any{"title": "Crew", "description": "", "nav": []any{}, "pageApproval": false, "isHub": false, "hubId": 0}

	type ep struct {
		method, path string
		body         any
		min          string
		// before runs (as the allowed person) before the allowed call.
		before func(c *client) (string, any)
		ok     []int
	}
	eps := []ep{
		{method: "GET", path: b, min: "read"},
		{method: "PUT", path: b, body: spaceEdit, min: "full"},
		{method: "DELETE", path: b, min: "full", ok: []int{409}},
		{method: "GET", path: b + "/contents", min: "read"},
		{method: "GET", path: b + "/members", min: "read"},
		{method: "GET", path: b + "/search?q=fi", min: "read"},
		{method: "GET", path: b + "/permissions?kind=space&object=" + itoa(w.space), min: "full"},
		{method: "PUT", path: b + "/permissions", body: map[string]any{"object": map[string]any{"kind": "space", "id": w.space}, "grants": grants}, min: "full"},
		{method: "GET", path: "/api/v1/spaces/news?scope=space&space=" + itoa(w.space), min: "read"},
		{method: "GET", path: b + "/pages", min: "read"},
		{method: "POST", path: b + "/pages", body: map[string]any{"kind": "news", "title": "Hello", "content": map[string]any{"blocks": []any{}}}, min: "edit"},
		{method: "GET", path: pg, min: "read"},
		{method: "GET", path: b + "/page-at/about", min: "read"},
		{method: "PUT", path: pg, body: map[string]any{"title": "About us", "content": map[string]any{"blocks": []any{}}}, min: "edit"},
		{method: "POST", path: pg + "/publish", body: map[string]any{}, min: "edit", before: func(c *client) (string, any) {
			must(t, c.do("PUT", pg, map[string]any{"title": "About", "content": map[string]any{"blocks": []any{}}}), 200)
			return "", nil
		}},
		{method: "POST", path: pg + "/home", min: "full"},
		{method: "GET", path: pg + "/versions", min: "edit"},
		{method: "GET", path: pg + "/versions/1.0", min: "edit"},
		{method: "POST", path: pg + "/versions/1.0/restore", min: "edit"},
		{method: "DELETE", path: b + "/pages/{fresh}", min: "edit", before: func(*client) (string, any) { return b + "/pages/" + fresh("page"), nil }},
		{method: "POST", path: b + "/libraries", body: map[string]any{"title": "Contracts"}, min: "full"},
		{method: "PUT", path: lb, body: map[string]any{"title": "Documents", "showInFiles": true}, min: "full"},
		{method: "DELETE", path: b + "/libraries/{fresh}", min: "full", before: func(*client) (string, any) { return b + "/libraries/" + fresh("lib"), nil }},
		{method: "GET", path: lb + "?path=/", min: "read"},
		{method: "GET", path: lb + "/doc?path=/a.txt", min: "read"},
		{method: "PUT", path: lb + "/content?path=/new.txt", body: []byte("new"), min: "edit"},
		{method: "GET", path: lb + "/content?path=/a.txt", min: "read"},
		// 404 "no preview" where the picture engine is not built.
		{method: "GET", path: lb + "/preview?path=/pic.png&w=64&h=64", min: "read", ok: []int{404}},
		{method: "POST", path: lb + "/folders", body: map[string]any{"path": "/Folder {n}"}, min: "edit", before: func(*client) (string, any) {
			return "", map[string]any{"path": "/Folder " + time.Now().Format("150405.000000")}
		}},
		{method: "POST", path: lb + "/move", min: "edit", body: map[string]any{"from": "/x", "to": "/y"}, before: func(*client) (string, any) {
			f := fresh("file")
			return "", map[string]any{"from": "/" + f, "to": "/moved-" + f}
		}},
		{method: "DELETE", path: lb + "/content?path={fresh}", min: "edit", before: func(*client) (string, any) { return lb + "/content?path=/" + q(fresh("file")), nil }},
		{method: "PUT", path: lb + "/values", body: map[string]any{"path": "/a.txt", "data": map[string]any{}}, min: "edit"},
		{method: "POST", path: lb + "/checkout", body: map[string]any{"path": "/a.txt"}, min: "edit", before: func(c *client) (string, any) {
			f := fresh("file")
			return "", map[string]any{"path": "/" + f}
		}},
		{method: "POST", path: lb + "/checkin", body: map[string]any{"path": "/a.txt"}, min: "edit", before: func(c *client) (string, any) {
			f := fresh("file")
			must(t, c.do("POST", lb+"/checkout", map[string]any{"path": "/" + f}), 200)
			return "", map[string]any{"path": "/" + f, "comment": "done"}
		}},
		{method: "POST", path: lb + "/discard", body: map[string]any{"path": "/a.txt"}, min: "edit", before: func(c *client) (string, any) {
			f := fresh("file")
			must(t, c.do("POST", lb+"/checkout", map[string]any{"path": "/" + f}), 200)
			return "", map[string]any{"path": "/" + f}
		}},
		{method: "POST", path: lb + "/approve", body: map[string]any{"path": "/a.txt", "on": true}, min: "full"},
		{method: "POST", path: lb + "/hold", body: map[string]any{"path": "/pic.png", "on": false}, min: "full"},
		{method: "GET", path: lb + "/versions?path=/a.txt", min: "edit"},
		{method: "POST", path: lb + "/restore", body: map[string]any{"path": "/a.txt", "version": vid}, min: "edit", before: func(c *client) (string, any) {
			vs := must(t, c.do("GET", lb+"/versions?path=/a.txt", nil), 200).body["versions"].([]any)
			return "", map[string]any{"path": "/a.txt", "version": num(t, vs[0].(map[string]any), "id")}
		}},
		{method: "POST", path: b + "/columns", body: map[string]any{"listId": list, "title": "Cost", "kind": "currency", "settings": map[string]any{"currency": "EUR"}}, min: "full"},
		{method: "PUT", path: b + "/columns/" + itoa(col), body: map[string]any{"title": "Notes", "settings": map[string]any{}}, min: "full"},
		{method: "DELETE", path: b + "/columns/{fresh}", min: "full", before: func(*client) (string, any) { return b + "/columns/" + fresh("col"), nil }},
		{method: "POST", path: b + "/views", body: map[string]any{"listId": list, "title": "V", "columns": []string{}, "filters": []any{}, "sort": []any{}}, min: "full"},
		{method: "PUT", path: b + "/views/" + itoa(view), body: map[string]any{"title": "Mine", "columns": []string{"title"}, "filters": []any{}, "sort": []any{}}, min: "full"},
		{method: "DELETE", path: b + "/views/{fresh}", min: "full", before: func(*client) (string, any) { return b + "/views/" + fresh("view"), nil }},
		{method: "POST", path: b + "/lists", body: map[string]any{"title": "Issues", "template": "issues"}, min: "full"},
		{method: "PUT", path: lsb, body: map[string]any{"title": "Tasks"}, min: "full"},
		{method: "DELETE", path: b + "/lists/{fresh}", min: "full", before: func(*client) (string, any) { return b + "/lists/" + fresh("list"), nil }},
		{method: "GET", path: lsb, min: "read"},
		{method: "GET", path: lsb + "/form", min: "read"},
		{method: "POST", path: lsb + "/items", body: map[string]any{"data": map[string]any{"title": "Two"}}, min: "edit"},
		{method: "GET", path: lsb + "/items/" + itoa(item), min: "read"},
		{method: "PATCH", path: lsb + "/items/" + itoa(item), body: map[string]any{"data": map[string]any{"priority": "High"}}, min: "edit"},
		{method: "DELETE", path: lsb + "/items/{fresh}", min: "edit", before: func(*client) (string, any) { return lsb + "/items/" + fresh("item"), nil }},
		{method: "GET", path: lsb + "/items/" + itoa(item) + "/versions", min: "edit"},
		{method: "POST", path: b + "/signoffs", body: map[string]any{"target": "item", "targetId": item, "containerId": list, "approvers": []int64{w.ownerID}, "mode": "any"}, min: "edit"},
		{method: "GET", path: b + "/approvals?target=item&object=" + itoa(item), min: "read"},
		{method: "GET", path: b + "/alerts", min: "read"},
		{method: "PUT", path: b + "/alerts", body: map[string]any{"listId": list, "frequency": "daily"}, min: "read"},
		{method: "POST", path: b + "/set-up", body: map[string]any{"use": "club"}, min: "full"},
		{method: "GET", path: b + "/set-up", min: "full"},
		{method: "GET", path: b + "/join-requests", min: "full"},
		{method: "POST", path: b + "/join-requests/999999", body: map[string]any{}, min: "full", ok: []int{404}},
		// The wiki as Collectives, and publishing to the web.
		{method: "GET", path: pg + "/export?format=md", min: "read"},
		{method: "PUT", path: wk + "/look", body: map[string]any{"icon": "📘", "isTemplate": false}, min: "edit"},
		{method: "POST", path: wk + "/move", body: map[string]any{"parentId": 0, "index": 0}, min: "edit"},
		{method: "GET", path: b + "/trash", min: "edit"},
		{method: "POST", path: b + "/trash/{fresh}/restore", min: "edit", before: func(*client) (string, any) { return b + "/trash/" + trashed() + "/restore", nil }},
		{method: "DELETE", path: b + "/trash/{fresh}", min: "full", before: func(*client) (string, any) { return b + "/trash/" + trashed(), nil }},
		// Comments under the wiki page (readers may comment by default);
		// a comment is edited or deleted by its author, so each level
		// tries its own.
		{method: "GET", path: wk + "/comments", min: "read"},
		{method: "POST", path: wk + "/comments", body: map[string]any{"body": "Looks good"}, min: "read"},
		{method: "GET", path: wk + "/comments/people?q=o", min: "read"},
		{method: "POST", path: wk + "/comments/watch", min: "read"},
		{method: "PUT", path: wk + "/comments/{fresh}", body: map[string]any{"body": "Looks fine"}, min: "read", before: comment},
		{method: "DELETE", path: wk + "/comments/{fresh}", min: "read", before: comment},
		{method: "POST", path: wk + "/comments/{fresh}/react", body: map[string]any{"reaction": "like", "on": true}, min: "read", before: func(*client) (string, any) {
			p, _ := comment(o)
			return p + "/react", nil
		}},
		{method: "GET", path: b + "/public-links", min: "full"},
		{method: "POST", path: b + "/public-links", body: map[string]any{"kind": "wiki"}, min: "full"},
		{method: "DELETE", path: b + "/public-links/{fresh}", min: "full", before: func(*client) (string, any) {
			l := must(t, o.do("POST", b+"/public-links", map[string]any{"kind": "space"}), 201)
			return b + "/public-links/" + itoa(num(t, l.body, "id")), nil
		}},
		{method: "GET", path: b + "/public-link-parts", min: "full"},
		// Choosing what a space's link includes: a link the owner made.
		{method: "PUT", path: b + "/public-links/{fresh}", body: map[string]any{"include": map[string]any{"news": true}}, min: "full", before: func(*client) (string, any) {
			l := must(t, o.do("POST", b+"/public-links", map[string]any{"kind": "space"}), 201)
			return b + "/public-links/" + itoa(num(t, l.body, "id")), nil
		}},
	}
	rank := map[string]int{"read": 1, "edit": 2, "full": 3}
	people := []struct {
		c     *client
		level int
	}{{w.stranger, 0}, {w.visitor, 1}, {w.member, 2}, {w.owner, 3}}
	covered := map[string]bool{}
	for _, x := range eps {
		key := x.method + " " + strings.SplitN(strings.Replace(x.path, b, "/spaces/{id}", 1), "?", 2)[0]
		covered[key] = true
		for _, p := range people {
			path, body := x.path, x.body
			if p.level >= rank[x.min] {
				if x.before != nil {
					if np, nb := x.before(p.c); np != "" || nb != nil {
						if np != "" {
							path = np
						}
						if nb != nil {
							body = nb
						}
					}
				}
				r := p.c.do(x.method, path, body)
				good := r.status < 300
				for _, s := range x.ok {
					good = good || r.status == s
				}
				if !good {
					t.Errorf("%s %s at level %d: %d %s", x.method, path, p.level, r.status, r.raw)
				}
				break // the lowest level allowed is enough; higher ones repeat it
			}
			if strings.Contains(path, "{fresh}") {
				path = strings.Replace(path, "{fresh}", "999999", 1)
				if x.before != nil {
					path, _ = x.before(w.owner)
				}
			}
			want := 403
			if p.level == 0 {
				want = 404
			}
			if r := p.c.do(x.method, path, body); r.status != want {
				t.Errorf("%s %s at level %d: %d, want %d: %s", x.method, path, p.level, r.status, want, r.raw)
			}
		}
	}
	// Every operation on a space is in the table above.
	spec := must(t, o.do("GET", "/api/v1/openapi.json", nil), 200)
	for path, ops := range spec.body["paths"].(map[string]any) {
		if !strings.HasPrefix(path, "/spaces/{id}") {
			continue
		}
		for method := range ops.(map[string]any) {
			k := strings.ToUpper(method) + " " + path
			if !coveredPath(covered, k) {
				t.Errorf("%s is not in the permission table", k)
			}
		}
	}
}

// coveredPath matches an OpenAPI path against the table's concrete paths.
func coveredPath(covered map[string]bool, k string) bool {
	method, path, _ := strings.Cut(k, " ")
	want := strings.Split(path, "/")
	for c := range covered {
		m, p, _ := strings.Cut(c, " ")
		if m != method {
			continue
		}
		got := strings.Split(p, "/")
		if len(got) != len(want) {
			continue
		}
		ok := true
		for i := range want {
			if !strings.HasPrefix(want[i], "{") && want[i] != got[i] {
				ok = false
			}
		}
		if ok {
			return true
		}
	}
	return false
}

var _ = errors.New
