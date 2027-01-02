package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/files"
)

// A rename, a move and a restore from the trash leave a file's content as it
// was: what waits for a decision on it still does, and a check-out of it is
// still given back.
func TestSpaceMovedFileKeepsItsRequests(t *testing.T) {
	w, base, lib := approvalWorld(t)
	ctx, fs, member := t.Context(), w.e.app.Files, files.User{ID: w.memberID}
	const in = "/Crew - Guarded"
	move := func(from, to string) {
		t.Helper()
		must(t, w.member.do("POST", "/api/v1/files/move", map[string]any{"from": from, "to": to}), 200)
	}
	waiting := func(c *client) int64 {
		t.Helper()
		return num(t, must(t, c.do("GET", "/api/v1/spaces", nil), 200).body, "approvals")
	}
	request := func(purpose string, file int64) string {
		t.Helper()
		var id int64
		if err := w.e.app.Pool.QueryRow(ctx, "SELECT id FROM space_approvals WHERE target = 'file' AND target_id = $1 AND purpose = $2 AND status = 'pending'", file, purpose).Scan(&id); err != nil {
			t.Fatalf("the %s request: %v", purpose, err)
		}
		return "/api/v1/space-approvals/" + itoa(id) + "/decide"
	}

	id := num(t, must(t, w.member.do("PUT", base+"/content?path=/terms.txt", []byte("terms")), 200).body, "id")
	must(t, w.member.do("POST", w.base+"/signoffs", map[string]any{"target": "file", "path": "/terms.txt", "containerId": lib, "approvers": []int64{w.ownerID}, "mode": "any"}), 201)
	if n := waiting(w.owner); n != 2 {
		t.Fatalf("%d requests wait, want 2", n)
	}
	must(t, w.member.do("POST", "/api/v1/files/folder", map[string]string{"path": in + "/Set"}), 201)
	steps := map[string]func(){
		"renamed": func() { move(in+"/terms.txt", in+"/rules.txt") },
		"moved":   func() { move(in+"/rules.txt", in+"/Set/rules.txt") },
		"restored": func() {
			if err := fs.Delete(ctx, member, in+"/Set/rules.txt", nil); err != nil {
				t.Fatal(err)
			}
			items, err := fs.Trash(ctx, member)
			if err != nil || len(items) != 1 {
				t.Fatalf("the trash: %v %v", items, err)
			}
			if _, err := fs.RestoreTrash(ctx, member, items[0].ID); err != nil {
				t.Fatal(err)
			}
		},
	}
	for _, name := range []string{"renamed", "moved", "restored"} {
		steps[name]()
		if n := waiting(w.owner); n != 2 {
			t.Errorf("%s: %d requests wait, want 2", name, n)
		}
	}
	must(t, w.owner.do("POST", request("signoff", id), map[string]any{"approve": true}), 204)
	must(t, w.owner.do("POST", request("content", id), map[string]any{"approve": true}), 204)
	must(t, w.visitor.do("GET", base+"/content?path=/Set/rules.txt", nil), 200)

	// New content is not what was asked about.
	must(t, w.member.do("PUT", base+"/content?path=/Set/rules.txt", []byte("other terms")), 200)
	stale := request("content", id)
	must(t, w.member.do("PUT", base+"/content?path=/Set/rules.txt", []byte("yet other terms")), 200)
	move(in+"/Set/rules.txt", in+"/rules.txt")
	must(t, w.owner.do("POST", stale, map[string]any{"approve": true}), 409)

	// Checked out, renamed and given back.
	must(t, w.member.do("PUT", base+"/content?path=/plan.txt", []byte("plan")), 200)
	must(t, w.member.do("POST", base+"/checkout", map[string]any{"path": "/plan.txt"}), 200)
	move(in+"/plan.txt", in+"/plans.txt")
	if d := must(t, w.member.do("POST", base+"/discard", map[string]any{"path": "/plans.txt"}), 200); d.body["checkedOutBy"] != nil {
		t.Errorf("still checked out: %s", d.raw)
	}
}

// What is written about a draft is its editors' to read: the requests to
// publish a page or approve a file, and what a file's newer version carries.
func TestSpaceReadersDoNotReadOfDrafts(t *testing.T) {
	w := newSpaceWorld(t)
	must(t, w.owner.do("PUT", w.base, map[string]any{"title": "Crew", "pageApproval": true}), 200)
	text := func(s string) map[string]any {
		return map[string]any{"blocks": []any{map[string]any{"id": "t", "kind": "text", "span": 3, "text": s}}}
	}
	decide := func(c *client, target string, id int64) {
		t.Helper()
		var ap int64
		if err := w.e.app.Pool.QueryRow(t.Context(), "SELECT id FROM space_approvals WHERE target = $1 AND target_id = $2 AND status = 'pending'", target, id).Scan(&ap); err != nil {
			t.Fatal(err)
		}
		must(t, c.do("POST", "/api/v1/space-approvals/"+itoa(ap)+"/decide", map[string]any{"approve": false, "comment": "kumquat numbers"}), 204)
	}
	tells := func(who string, c *client, path string, want bool) {
		t.Helper()
		if got := must(t, c.do("GET", path, nil), 200); strings.Contains(string(got.raw), "kumquat") != want {
			t.Errorf("%s at %s: %s", who, path, got.raw)
		}
	}

	page := num(t, must(t, w.owner.do("POST", w.base+"/pages", map[string]any{"kind": "page", "title": "Plan", "content": text("first")}), 201).body, "id")
	pg := w.base + "/pages/" + itoa(page)
	must(t, w.owner.do("POST", pg+"/publish", map[string]any{}), 200)
	must(t, w.member.do("PUT", pg, map[string]any{"title": "Plan kumquat", "content": text("second")}), 200)
	must(t, w.member.do("POST", pg+"/publish", map[string]any{"comment": "kumquat please"}), 200)
	decide(w.owner, "page", page)

	lib := num(t, must(t, w.owner.do("POST", w.base+"/libraries", map[string]any{"title": "Papers", "contentApproval": true}), 201).body, "id")
	lb := w.base + "/libraries/" + itoa(lib)
	must(t, w.owner.do("PUT", lb+"/content?path=/a.txt", []byte("approved")), 200)
	must(t, w.member.do("POST", lb+"/checkout", map[string]any{"path": "/a.txt"}), 200)
	file := num(t, must(t, w.member.do("PUT", lb+"/content?path=/a.txt", []byte("draft")), 200).body, "id")
	must(t, w.member.do("POST", lb+"/checkin", map[string]any{"path": "/a.txt", "comment": "kumquat added"}), 200)
	tells("a reader, while it waits", w.visitor, lb+"?path=/", false)
	decide(w.owner, "file", file)

	for _, path := range []string{
		fmt.Sprintf("%s/approvals?target=page&object=%d", w.base, page), fmt.Sprintf("%s/approvals?target=file&object=%d", w.base, file),
		lb + "?path=/", lb + "/doc?path=/a.txt",
	} {
		tells("a reader", w.visitor, path, false)
		tells("an editor", w.member, path, true)
	}
	if d := must(t, w.visitor.do("GET", lb+"/doc?path=/a.txt", nil), 200); d.body["approval"] != nil {
		t.Errorf("a reader is told of the draft: %s", d.raw)
	}
	// Approved, what was said of it is the readers' too.
	must(t, w.owner.do("POST", lb+"/approve", map[string]any{"path": "/a.txt", "on": true, "comment": "fine"}), 200)
	if d := must(t, w.visitor.do("GET", lb+"/doc?path=/a.txt", nil), 200); d.body["approval"] != "approved" || d.body["approvalComment"] != "fine" {
		t.Errorf("the approved file: %s", d.raw)
	}
}

// A page's link shows no page its maker could not publish alone, and the
// space's list of links names none of a page that is not for the reader of
// the list.
func TestSpacePageLinksKeepToTheirPages(t *testing.T) {
	w := newSpaceWorld(t)
	page := func(title string, parent int64) (int64, string) {
		r := must(t, w.owner.do("POST", w.base+"/pages", map[string]any{"kind": "wiki", "title": title, "parentId": parent, "content": wikiText(title + " words")}), 201)
		return num(t, r.body, "id"), r.body["slug"].(string)
	}
	only := func(id int64, who ...int64) {
		t.Helper()
		grants := []any{}
		for _, u := range who {
			grants = append(grants, map[string]any{"kind": "user", "id": u, "level": "full"})
		}
		must(t, w.owner.do("PUT", w.base+"/permissions", map[string]any{"object": map[string]any{"kind": "page", "id": id}, "grants": grants}), 200)
	}
	publish := func(c *client, id int64) string {
		t.Helper()
		return must(t, c.do("POST", w.base+"/public-links", map[string]any{"kind": "page", "pageId": id}), 201).body["path"].(string)
	}
	anon := newVisitor(t, w.e)

	// The member has full control of the page alone; the one under it is
	// the space's.
	theirs, _ := page("Theirs", 0)
	_, below := page("Below", theirs)
	only(theirs, w.ownerID, w.memberID)
	link := publish(w.member, theirs)
	if status, body, _ := anon.get(link); status != 200 || !strings.Contains(body, "Theirs words") || strings.Contains(body, "Below") {
		t.Errorf("the member's link: %d %s", status, body)
	}
	if status, _, _ := anon.get(link + "/" + below); status != 404 {
		t.Errorf("the page below through the member's link: %d", status)
	}
	if status, _, _ := anon.get(publish(w.owner, theirs) + "/" + below); status != 200 {
		t.Errorf("the page below through the owner's link: %d", status)
	}

	// Members may share: they list the space's links, not the private
	// page's.
	private, _ := page("Private", 0)
	only(private, w.ownerID)
	token := strings.TrimPrefix(publish(w.owner, private), "/p/s/")
	must(t, w.owner.do("PUT", w.base, map[string]any{"title": "Crew", "membersShare": true}), 200)
	for who, c := range map[string]*client{"owner": w.owner, "member": w.member} {
		got := must(t, c.do("GET", w.base+"/public-links", nil), 200)
		if strings.Contains(string(got.raw), token) != (who == "owner") || strings.Contains(string(got.raw), "Private") != (who == "owner") || !strings.Contains(string(got.raw), "Theirs") {
			t.Errorf("the %s's list: %s", who, got.raw)
		}
	}
}

// A template is found by its editors alone.
func TestSpaceTemplatesAreEditorsAlone(t *testing.T) {
	w := newSpaceWorld(t)
	guide := num(t, must(t, w.owner.do("POST", w.base+"/pages", map[string]any{"kind": "wiki", "title": "Guide", "content": wikiText("Start")}), 201).body, "id")
	must(t, w.owner.do("POST", w.base+"/pages", map[string]any{"kind": "wiki", "title": "Outline", "isTemplate": true, "content": wikiText("mangoword, see [[Guide]]")}), 201)
	for c, want := range map[*client]bool{w.visitor: false, w.member: true} {
		for _, path := range []string{"/search?q=mangoword", "/pages/" + itoa(guide)} {
			if got := must(t, c.do("GET", w.base+path, nil), 200); strings.Contains(string(got.raw), "Outline") != want {
				t.Errorf("%s, editor %v: %s", path, want, got.raw)
			}
		}
	}
}

// A page being put under one that is deleted at the same moment goes to the
// trash with it, never out of sight under it.
func TestSpaceWikiDeleteWaitsForAMove(t *testing.T) {
	w := newSpaceWorld(t)
	ctx := t.Context()
	page := func(title string) int64 {
		return num(t, must(t, w.owner.do("POST", w.base+"/pages", map[string]any{"kind": "wiki", "title": title, "content": wikiText(title)}), 201).body, "id")
	}
	parent, child := page("Parent"), page("Child")
	tx, err := w.e.app.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT id FROM spaces WHERE id = $1 FOR NO KEY UPDATE", w.space); err != nil {
		t.Fatal(err)
	}
	// As a move does it: no lock on the parent's row beyond the key's.
	if _, err := tx.Exec(ctx, "UPDATE space_pages SET parent_id = $1 WHERE id = $2", parent, child); err != nil {
		t.Fatal(err)
	}
	done := make(chan resp, 1)
	go func() { done <- w.owner.do("DELETE", w.base+"/pages/"+itoa(parent), nil) }()
	time.Sleep(300 * time.Millisecond)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	must(t, <-done, 204)
	must(t, w.owner.do("GET", w.base+"/pages/"+itoa(child), nil), 404)
}
