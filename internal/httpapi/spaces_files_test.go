package httpapi_test

import (
	"context"
	"net/url"
	"slices"
	"testing"

	"hearth/internal/files"
)

// TestSpacesInFiles: sharing step S5. A space's library shows in Files for
// everyone who can view it, not only its editors: the visitor (Can view)
// reads it and cannot write; the member (Can edit) writes but cannot
// share until the managers let members share; a library under content
// approval leaves viewers' Files (a viewer must not sync a file waiting
// for approval) and stays with its editors.
func TestSpacesInFiles(t *testing.T) {
	w := newSpaceWorld(t)
	e := w.e
	ctx := context.Background()
	inFiles := func(id int64) *files.Node {
		t.Helper()
		_, nodes, err := e.app.Files.List(ctx, files.User{ID: id}, "/")
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range nodes {
			if n.Name == "Crew" && n.MountKind == files.MountLibrary {
				return &n
			}
		}
		return nil
	}
	v := inFiles(w.visitorID)
	if v == nil || v.Perm != files.PermRead {
		t.Fatalf("the visitor's Files: %+v", v)
	}
	if m := inFiles(w.memberID); m == nil || m.Perm.Has(files.PermShare) || !m.Perm.Has(files.PermCreate) {
		t.Fatalf("the member's Files: %+v", m)
	}
	// Who is in the space, for everyone in it.
	mem := must(t, w.visitor.do("GET", w.base+"/members", nil), 200).body["members"].([]any)
	if len(mem) != 3 || mem[0].(map[string]any)["kind"] != "team_admins" || mem[0].(map[string]any)["level"] != "full" {
		t.Fatalf("members: %v", mem)
	}

	// Files' Spaces view: the space and where its library is.
	sp := must(t, w.visitor.do("GET", "/api/v1/spaces/in-files", nil), 200).body["spaces"].([]any)
	if len(sp) != 1 {
		t.Fatalf("spaces in Files: %v", sp)
	}
	one := sp[0].(map[string]any)
	if one["space"].(map[string]any)["title"] != "Crew" || one["libraries"].([]any)[0].(map[string]any)["path"] != "/Crew" {
		t.Fatalf("space in Files: %v", one)
	}
	if got := must(t, w.stranger.do("GET", "/api/v1/spaces/in-files", nil), 200).body["spaces"].([]any); len(got) != 0 {
		t.Fatalf("a stranger's spaces in Files: %v", got)
	}
	must(t, w.member.putBytes("/Crew/plan.txt", []byte("the plan")), 200)
	if r := w.visitor.putBytes("/Crew/mine.txt", []byte("no")); r.status != 403 {
		t.Fatalf("a viewer wrote into the library: %d", r.status)
	}
	strangerID := e.user("sam", false, "user").ID
	share := map[string]any{"path": "/Crew/plan.txt", "type": "user", "withId": strangerID, "permissions": 1}
	if r := w.member.do("POST", "/api/v1/shares", share); r.status != 403 {
		t.Fatalf("a member shared before members may: %d %s", r.status, r.raw)
	}

	// The managers let members share.
	must(t, w.owner.do("PUT", w.base, map[string]any{"title": "Crew", "membersShare": true}), 200)
	if m := inFiles(w.memberID); m == nil || !m.Perm.Has(files.PermShare) {
		t.Fatalf("members may share, the member's Files: %+v", m)
	}
	shareTo(t, w.member, share)

	// The library's top cannot be deleted from Files: the refusal says
	// what it is and where to go instead (the space's address in details),
	// still 403 no_permission; the library and its files stay.
	r := must(t, w.member.do("DELETE", "/api/v1/files?path=%2FCrew", nil), 403)
	if r.body["code"] != "no_permission" || r.body["message"] != "This is the Crew space's library. Delete or leave the space instead." {
		t.Fatalf("deleting the library's top: %s", r.raw)
	}
	if d, _ := r.body["details"].(map[string]any); d["space"] != w.slug || d["need"] != "delete" {
		t.Fatalf("the refusal's details: %s", r.raw)
	}
	if inFiles(w.memberID) == nil {
		t.Fatal("the library left Files after a refused delete")
	}
	must(t, w.member.do("GET", "/api/v1/files/list?path=%2FCrew", nil), 200)

	// Content approval takes the library out of viewers' Files.
	libs := must(t, w.owner.do("GET", w.base+"/contents", nil), 200).body["libraries"].([]any)
	lib := itoa(int64(libs[0].(map[string]any)["id"].(float64)))
	must(t, w.owner.do("PUT", w.base+"/libraries/"+lib, map[string]any{"title": "Documents", "showInFiles": true, "contentApproval": true}), 200)
	if inFiles(w.visitorID) != nil {
		t.Fatal("a viewer kept a library under content approval in Files")
	}
	if inFiles(w.memberID) == nil {
		t.Fatal("an editor lost the library under content approval")
	}
}

// TestSpaceLibraryAccessList: a file in a space's library says who reaches
// it and why: the space's people, groups and teams with their roles and
// the space's name ("Through the space Crew"), then its own shares. A
// viewer sees the space's rows too: they are not the owner's sharing.
func TestSpaceLibraryAccessList(t *testing.T) {
	w := newSpaceWorld(t)
	must(t, w.member.putBytes("/Crew/plan.txt", []byte("the plan")), 200)
	rows := func(c *client) map[string]map[string]any {
		t.Helper()
		r := must(t, c.do("GET", "/api/v1/shares/access?path="+url.QueryEscape("/Crew/plan.txt"), nil), 200)
		out := map[string]map[string]any{}
		for _, x := range r.body["access"].([]any) {
			a := x.(map[string]any)
			out[a["kind"].(string)+":"+itoa(int64(a["id"].(float64)))] = a
		}
		return out
	}
	for _, c := range []*client{w.member, w.visitor} {
		got := rows(c)
		for key, role := range map[string]string{"team:" + itoa(w.team): "edit", "team_admins:" + itoa(w.team): "manage",
			"user:" + itoa(w.visitorID): "view"} {
			a := got[key]
			if a == nil || a["role"] != role || a["reason"] != "space" || a["via"] != "Crew" {
				t.Fatalf("row %s: %v (all: %v)", key, a, got)
			}
		}
		if len(got) != 3 {
			t.Fatalf("rows %v", got)
		}
	}
}

// TestAdminSpaces: Administration, Spaces lists every space with its
// managers and its libraries' size and quota; a quota set there holds
// writes in Files (507), a manager added there may manage, a team's
// space cannot be deleted there and another space can. Members cannot
// reach any of it.
func TestAdminSpaces(t *testing.T) {
	w := newSpaceWorld(t)
	e := w.e
	e.user("root", true, "user")
	ad := e.client()
	must(t, ad.signin("root", pw), 200)
	must(t, w.member.do("GET", "/api/v1/admin/spaces", nil), 403)

	list := func() map[string]any {
		t.Helper()
		for _, x := range must(t, ad.do("GET", "/api/v1/admin/spaces", nil), 200).body["spaces"].([]any) {
			if s := x.(map[string]any); s["title"] == "Crew" {
				return s
			}
		}
		t.Fatal("Crew not listed")
		return nil
	}
	crew := list()
	managers := crew["managers"].([]any)
	if crew["teamName"] != "Crew" || !slices.Contains(managers, any("Crew owners")) {
		t.Fatalf("Crew: %v", crew)
	}
	lib := crew["libraries"].([]any)[0].(map[string]any)
	if lib["quota"] != float64(-1) {
		t.Fatalf("library %v", lib)
	}
	libID := itoa(int64(lib["id"].(float64)))
	must(t, w.member.do("PUT", "/api/v1/admin/libraries/"+libID+"/quota", map[string]any{"quota": 10}), 403)
	must(t, ad.do("PUT", "/api/v1/admin/libraries/"+libID+"/quota", map[string]any{"quota": 10}), 204)
	if r := w.member.putBytes("/Crew/big.txt", []byte("more than ten bytes")); r.status != 507 {
		t.Fatalf("a write over the library's quota: %d %s", r.status, r.raw)
	}
	// On the space's own page too.
	must(t, w.member.do("PUT", w.base+"/libraries/"+libID+"/content?path=/big.txt", []byte("more than ten bytes")), 507)
	if got := list()["libraries"].([]any)[0].(map[string]any)["quota"]; got != float64(10) {
		t.Fatalf("quota listed %v", got)
	}

	// A manager since deleted is left out of the names, not a failure.
	gone := e.user("gus", false, "user")
	must(t, ad.do("POST", "/api/v1/admin/spaces/"+itoa(w.space)+"/managers", map[string]any{"userId": gone.ID}), 204)
	must(t, ad.do("DELETE", "/api/v1/admin/users/"+itoa(gone.ID), nil), 204)
	if m := list()["managers"].([]any); slices.Contains(m, any("gus")) || !slices.Contains(m, any("Crew owners")) {
		t.Fatalf("managers after one was deleted: %v", m)
	}

	// A manager added by an admin may manage the space.
	sam := e.user("sam", false, "user")
	sc := e.client()
	must(t, sc.signin("sam", pw), 200)
	must(t, sc.do("GET", w.base, nil), 404)
	must(t, ad.do("POST", "/api/v1/admin/spaces/"+itoa(w.space)+"/managers", map[string]any{"userId": sam.ID}), 204)
	if r := must(t, sc.do("GET", w.base, nil), 200); r.body["level"] != "full" {
		t.Fatalf("added manager's level %v", r.body["level"])
	}

	// A team's space goes with its team; another is deleted here.
	must(t, ad.do("DELETE", "/api/v1/admin/spaces/"+itoa(w.space), nil), 409)
	other := must(t, w.member.do("POST", "/api/v1/spaces", map[string]any{"title": "Notes", "template": "blank"}), 201)
	must(t, ad.do("DELETE", "/api/v1/admin/spaces/"+itoa(num(t, other.body, "id")), nil), 204)
	must(t, w.member.do("GET", "/api/v1/spaces/"+itoa(num(t, other.body, "id")), nil), 404)
}
