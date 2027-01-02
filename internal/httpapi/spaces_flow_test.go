package httpapi_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// Spaces' behaviour end to end: drafts, versions and approval of pages;
// a library's check-out, holds, retention and content approval (also
// through Files, as WebDAV and the sync apps reach it); lists with
// every column kind, views, item permissions and forms; workflows; hubs,
// news and search; and the sweep of a deleted space's files.

func list(r resp, key string) []any {
	v, _ := r.body[key].([]any)
	return v
}

func obj(v any) map[string]any { return v.(map[string]any) }

func TestSpacePagesDraftsVersionsApproval(t *testing.T) {
	w := newSpaceWorld(t)
	b := w.base
	text := func(s string) map[string]any {
		return map[string]any{"blocks": []any{map[string]any{"id": "t1", "kind": "text", "span": 3, "text": s}}}
	}
	p := must(t, w.member.do("POST", b+"/pages", map[string]any{"kind": "page", "title": "Plan", "content": text("first")}), 201)
	id := num(t, p.body, "id")
	pg := fmt.Sprintf("%s/pages/%d", b, id)
	if p.body["version"] != "0.1" || p.body["state"] != "draft" || p.body["draft"] != true {
		t.Fatalf("new page: %s", p.raw)
	}
	must(t, w.visitor.do("GET", pg, nil), 404) // a draft is the editors'
	must(t, w.member.do("POST", pg+"/publish", map[string]any{"comment": "go"}), 200)
	r := must(t, w.visitor.do("GET", pg, nil), 200)
	if r.body["version"] != "1.0" || r.body["title"] != "Plan" {
		t.Fatalf("published: %s", r.raw)
	}
	must(t, w.member.do("PUT", pg, map[string]any{"title": "Plan v2", "content": text("second")}), 200)
	r = must(t, w.visitor.do("GET", pg, nil), 200)
	if r.body["title"] != "Plan" || !strings.Contains(string(r.raw), "first") {
		t.Fatalf("reader sees the draft: %s", r.raw)
	}
	r = must(t, w.member.do("GET", pg, nil), 200)
	if r.body["version"] != "1.1" || r.body["draft"] != true || r.body["title"] != "Plan v2" {
		t.Fatalf("editor's view: %s", r.raw)
	}
	// Two people at once: the one who began from 1.0 is refused, and the
	// other's words stay; a save that names no version is taken.
	if c := must(t, w.owner.do("PUT", pg, map[string]any{"title": "Mine", "content": text("mine"), "version": "1.0"}), 409); c.body["code"] != "page_changed" {
		t.Fatalf("saved over another's edit: %s", c.raw)
	}
	if r = must(t, w.member.do("GET", pg, nil), 200); r.body["version"] != "1.1" || r.body["title"] != "Plan v2" {
		t.Fatalf("after a refused save: %s", r.raw)
	}
	must(t, w.visitor.do("GET", pg+"/versions", nil), 403)
	vs := list(must(t, w.member.do("GET", pg+"/versions", nil), 200), "versions")
	if len(vs) != 3 || obj(vs[0])["version"] != "1.1" || obj(vs[1])["published"] != true {
		t.Fatalf("versions: %v", vs)
	}
	old := must(t, w.member.do("GET", pg+"/versions/0.1", nil), 200)
	if !strings.Contains(string(old.raw), "first") {
		t.Fatalf("version 0.1: %s", old.raw)
	}
	r = must(t, w.member.do("POST", pg+"/versions/0.1/restore", nil), 200)
	if r.body["version"] != "1.2" || r.body["title"] != "Plan" {
		t.Fatalf("restored: %s", r.raw)
	}
	must(t, w.member.do("GET", pg+"/versions/9.9", nil), 404)

	// Page approval: a member's publishing waits for an owner.
	must(t, w.owner.do("PUT", b, map[string]any{"title": "Crew", "pageApproval": true}), 200)
	r = must(t, w.member.do("POST", pg+"/publish", map[string]any{"comment": "please"}), 200)
	if r.body["state"] != "pending" || r.body["approvalId"] == nil {
		t.Fatalf("not pending: %s", r.raw)
	}
	must(t, w.member.do("POST", pg+"/publish", map[string]any{}), 409)
	aps := list(must(t, w.owner.do("GET", "/api/v1/space-approvals", nil), 200), "approvals")
	if len(aps) != 1 || obj(aps[0])["mine"] != true || obj(aps[0])["purpose"] != "publish" {
		t.Fatalf("owner's approvals: %v", aps)
	}
	if n := num(t, must(t, w.owner.do("GET", "/api/v1/spaces", nil), 200).body, "approvals"); n != 1 {
		t.Fatalf("pending count %d", n)
	}
	apID := itoa(num(t, obj(aps[0]), "id"))
	must(t, w.member.do("POST", "/api/v1/space-approvals/"+apID+"/decide", map[string]any{"approve": true}), 404) // not an approver
	must(t, w.owner.do("POST", "/api/v1/space-approvals/"+apID+"/decide", map[string]any{"approve": true, "comment": "fine"}), 204)
	must(t, w.owner.do("POST", "/api/v1/space-approvals/"+apID+"/decide", map[string]any{"approve": true}), 409)
	r = must(t, w.visitor.do("GET", pg, nil), 200)
	if r.body["version"] != "2.0" {
		t.Fatalf("approved page not published: %s", r.raw)
	}
	notes := must(t, w.member.do("GET", "/api/v1/notifications", nil), 200)
	if !strings.Contains(string(notes.raw), "Olive approved Plan") && !strings.Contains(string(notes.raw), "olive approved Plan") {
		t.Fatalf("requester not told: %s", notes.raw)
	}
	// Rejected: back to draft. An owner publishes without asking.
	must(t, w.member.do("PUT", pg, map[string]any{"title": "Plan", "content": text("third")}), 200)
	r = must(t, w.member.do("POST", pg+"/publish", map[string]any{}), 200)
	ap := itoa(num(t, r.body, "approvalId"))
	must(t, w.owner.do("POST", "/api/v1/space-approvals/"+ap+"/decide", map[string]any{"approve": false, "comment": "not yet"}), 204)
	if r = must(t, w.member.do("GET", pg, nil), 200); r.body["state"] != "draft" {
		t.Fatalf("rejected: %s", r.raw)
	}
	if r = must(t, w.owner.do("POST", pg+"/publish", map[string]any{}), 200); r.body["state"] != "published" {
		t.Fatalf("owner's publish: %s", r.raw)
	}

	// Blocks are checked: no embeds without SPACES_EMBED_HOSTS; pictures
	// from this space's libraries only; known kinds.
	bad := []map[string]any{
		{"id": "e", "kind": "embed", "url": "https://www.youtube.com/embed/x"},
		{"id": "i", "kind": "image", "libraryId": 9999, "path": "/a.png"},
		{"id": "x", "kind": "script"},
		{"id": "l", "kind": "links", "links": []any{map[string]any{"title": "x", "url": "javascript:alert(1)"}}},
	}
	for _, blk := range bad {
		r := w.member.do("PUT", pg, map[string]any{"title": "Plan", "content": map[string]any{"blocks": []any{blk}}})
		if r.status != 422 {
			t.Errorf("block %v: %d", blk["kind"], r.status)
		}
	}
	two := map[string]any{"blocks": []any{map[string]any{"id": "a", "kind": "divider"}, map[string]any{"id": "a", "kind": "divider"}}}
	must(t, w.member.do("PUT", pg, map[string]any{"title": "Plan", "content": two}), 422)

	// The home page: a published page only; it cannot be deleted.
	draft := num(t, must(t, w.member.do("POST", b+"/pages", map[string]any{"kind": "page", "title": "Draft"}), 201).body, "id")
	must(t, w.owner.do("POST", fmt.Sprintf("%s/pages/%d/home", b, draft), nil), 422)
	home := num(t, must(t, w.owner.do("GET", b, nil), 200).body, "homePageId")
	must(t, w.owner.do("DELETE", fmt.Sprintf("%s/pages/%d", b, home), nil), 409)
	must(t, w.owner.do("POST", pg+"/home", nil), 204)
	must(t, w.owner.do("DELETE", fmt.Sprintf("%s/pages/%d", b, home), nil), 204)

	// News: published posts reach the feed of everyone who reads the space.
	n := must(t, w.member.do("POST", b+"/pages", map[string]any{"kind": "news", "title": "We shipped", "content": text("## Big day\nIt **works**.")}), 201)
	must(t, w.member.do("POST", fmt.Sprintf("%s/pages/%d/publish", b, num(t, n.body, "id")), map[string]any{}), 200)
	_ = must(t, w.owner.do("GET", "/api/v1/space-approvals", nil), 200)
	for _, ap := range list(must(t, w.owner.do("GET", "/api/v1/space-approvals", nil), 200), "approvals") {
		if obj(ap)["status"] == "pending" {
			must(t, w.owner.do("POST", "/api/v1/space-approvals/"+itoa(num(t, obj(ap), "id"))+"/decide", map[string]any{"approve": true}), 204)
		}
	}
	feed := list(must(t, w.visitor.do("GET", "/api/v1/spaces/news?scope=all", nil), 200), "news")
	if len(feed) != 1 || obj(feed[0])["title"] != "We shipped" || obj(feed[0])["teaser"] != "Big day · It works." || obj(feed[0])["spaceSlug"] != "crew" {
		t.Fatalf("feed: %v", feed)
	}
	if who := fmt.Sprint(obj(feed[0])["author"]); who == "" || strings.EqualFold(who, "olive") {
		t.Fatalf("the approver stands as the writer: %q", who)
	}
	if feed := list(must(t, w.stranger.do("GET", "/api/v1/spaces/news?scope=all", nil), 200), "news"); len(feed) != 0 {
		t.Fatalf("stranger's feed: %v", feed)
	}

	// Wiki: published on every save, a tree, [[links]] and backlinks.
	alpha := must(t, w.member.do("POST", b+"/pages", map[string]any{"kind": "wiki", "title": "Alpha", "content": text("root")}), 201)
	if alpha.body["state"] != "published" || alpha.body["version"] != "1.0" {
		t.Fatalf("wiki page: %s", alpha.raw)
	}
	aID := num(t, alpha.body, "id")
	beta := must(t, w.member.do("POST", b+"/pages", map[string]any{"kind": "wiki", "title": "Beta", "parentId": aID, "content": text("see [[Alpha]]")}), 201)
	bID := num(t, beta.body, "id")
	r = must(t, w.visitor.do("GET", fmt.Sprintf("%s/pages/%d", b, aID), nil), 200)
	if bl := list(r, "backlinks"); len(bl) != 1 || obj(bl[0])["title"] != "Beta" {
		t.Fatalf("backlinks: %s", r.raw)
	}
	must(t, w.member.do("PUT", fmt.Sprintf("%s/pages/%d", b, aID), map[string]any{"title": "Alpha", "parentId": bID, "content": text("x")}), 422)
	must(t, w.member.do("POST", b+"/pages", map[string]any{"kind": "page", "title": "P", "parentId": aID}), 422)
	r = must(t, w.member.do("PUT", fmt.Sprintf("%s/pages/%d", b, bID), map[string]any{"title": "Beta", "parentId": aID, "content": text("changed")}), 200)
	if r.body["version"] != "2.0" || r.body["state"] != "published" {
		t.Fatalf("wiki save: %s", r.raw)
	}
}

func TestSpaceEmbedsFollowTheSetting(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Spaces.EmbedHosts = []string{"youtube.com"} })
	e.user("ann", false, "user")
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	s := must(t, c.do("POST", "/api/v1/spaces", map[string]any{"title": "Media", "template": "blank"}), 201)
	b := "/api/v1/spaces/" + itoa(num(t, s.body, "id"))
	blk := func(u string) map[string]any {
		return map[string]any{"blocks": []any{map[string]any{"id": "e", "kind": "embed", "url": u, "height": 300}}}
	}
	must(t, c.do("POST", b+"/pages", map[string]any{"kind": "page", "title": "Video", "content": blk("https://www.youtube.com/embed/x")}), 201)
	must(t, c.do("POST", b+"/pages", map[string]any{"kind": "page", "title": "Other", "content": blk("https://evil.example/x")}), 422)
	r := must(t, c.do("GET", "/api/v1/spaces", nil), 200)
	if csp := r.header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-src 'self' blob: https://youtube.com https://*.youtube.com;") {
		t.Fatalf("CSP: %s", csp)
	}
}

func TestSpaceLibraryRules(t *testing.T) {
	w := newSpaceWorld(t)
	w.e.app.Files.SetPreviewer(&fakePreviewer{})
	b := w.base
	ctx := context.Background()
	fs := w.e.app.Files
	member, owner := files.User{ID: w.memberID}, files.User{ID: w.ownerID}
	lib := num(t, obj(list(must(t, w.owner.do("GET", b+"/contents", nil), 200), "libraries")[0]), "id")
	lb := b + "/libraries/" + itoa(lib)
	var polBase string // the Policies library, made below
	read := func(c *client, path string) string {
		base := lb
		if strings.HasPrefix(path, "/p.txt") || strings.HasPrefix(path, "/o.txt") {
			base = polBase
		}
		r := c.do("GET", base+"/content?path="+path, nil)
		if r.status != 200 {
			return fmt.Sprint(r.status)
		}
		return string(r.raw)
	}

	// Columns and values, kept by file id: they follow a rename.
	must(t, w.owner.do("POST", b+"/columns", map[string]any{"libraryId": lib, "title": "Status", "kind": "choice", "settings": map[string]any{"choices": []string{"Draft", "Final"}}}), 201)
	must(t, w.member.do("PUT", lb+"/content?path=/a.txt", []byte("v1")), 200)
	must(t, w.member.do("PUT", lb+"/values", map[string]any{"path": "/a.txt", "data": map[string]any{"status": "Final"}}), 200)
	must(t, w.member.do("PUT", lb+"/values", map[string]any{"path": "/a.txt", "data": map[string]any{"status": "Gone"}}), 422)
	must(t, w.member.do("POST", lb+"/move", map[string]any{"from": "/a.txt", "to": "/b.txt"}), 200)
	d := must(t, w.visitor.do("GET", lb+"/doc?path=/b.txt", nil), 200)
	if obj(d.body["data"])["status"] != "Final" {
		t.Fatalf("values lost on rename: %s", d.raw)
	}
	must(t, w.member.do("POST", lb+"/move", map[string]any{"from": "/b.txt", "to": "/a.txt"}), 200)
	must(t, w.member.do("PUT", lb+"/content?path=/c.txt", []byte("draft")), 200)
	v := must(t, w.owner.do("POST", b+"/views", map[string]any{"libraryId": lib, "title": "Final", "columns": []string{"name", "status"},
		"filters": []any{map[string]any{"column": "status", "op": "eq", "value": "Final"}}}), 201)
	f := must(t, w.visitor.do("GET", lb+"?path=/&view="+itoa(num(t, v.body, "id")), nil), 200)
	if items := list(f, "items"); len(items) != 1 || obj(items[0])["name"] != "a.txt" {
		t.Fatalf("view: %s", f.raw)
	}

	// Check-out: only the holder changes the file, through Spaces or Files.
	must(t, w.member.do("POST", lb+"/checkout", map[string]any{"path": "/a.txt"}), 200)
	must(t, w.owner.do("POST", lb+"/checkout", map[string]any{"path": "/a.txt"}), 423)
	if r := w.owner.do("PUT", lb+"/content?path=/a.txt", []byte("owner")); r.status != 423 {
		t.Fatalf("owner wrote a checked-out file: %d", r.status)
	}
	if _, _, err := fs.Write(ctx, owner, "/Crew/a.txt", strings.NewReader("x"), 1, files.WriteOptions{}); !locked(err) {
		t.Fatalf("Files let the owner write a checked-out file: %v", err)
	}
	if err := fs.Delete(ctx, owner, "/Crew/a.txt", nil); !locked(err) {
		t.Fatalf("Files let the owner delete a checked-out file: %v", err)
	}
	if _, _, err := fs.Write(ctx, member, "/Crew/a.txt", strings.NewReader("v2"), 2, files.WriteOptions{}); err != nil {
		t.Fatalf("the holder could not write through Files: %v", err)
	}
	d = must(t, w.member.do("POST", lb+"/checkin", map[string]any{"path": "/a.txt", "comment": "edited"}), 200)
	if d.body["checkinComment"] != "edited" || d.body["checkedOutBy"] != nil {
		t.Fatalf("check-in: %s", d.raw)
	}
	// Discarding brings the file back as it was at check-out.
	must(t, w.member.do("POST", lb+"/checkout", map[string]any{"path": "/a.txt"}), 200)
	must(t, w.member.do("PUT", lb+"/content?path=/a.txt", []byte("oops")), 200)
	must(t, w.member.do("POST", lb+"/discard", map[string]any{"path": "/a.txt"}), 200)
	if got := read(w.member, "/a.txt"); got != "v2" {
		t.Fatalf("after discard: %q", got)
	}
	// Required check-out.
	must(t, w.owner.do("PUT", lb, map[string]any{"title": "Documents", "showInFiles": true, "requireCheckout": true}), 200)
	if r := w.member.do("PUT", lb+"/content?path=/a.txt", []byte("v3")); r.status != 423 || r.code() != "check_out_first" {
		t.Fatalf("write without check-out: %d %s", r.status, r.raw)
	}
	must(t, w.member.do("PUT", lb+"/content?path=/new.txt", []byte("new")), 200) // new files are fine
	must(t, w.owner.do("PUT", lb, map[string]any{"title": "Documents", "showInFiles": true}), 200)

	// Holds and retention keep files from deletion.
	must(t, w.owner.do("POST", lb+"/hold", map[string]any{"path": "/a.txt", "on": true}), 200)
	if r := w.member.do("DELETE", lb+"/content?path=/a.txt", nil); r.status != 423 || r.code() != "held" {
		t.Fatalf("deleted a held file: %d", r.status)
	}
	must(t, w.member.do("POST", lb+"/folders", map[string]any{"path": "/Box"}), 201)
	if _, _, err := fs.Move(ctx, member, "/Crew/a.txt", "/Crew/Box/a.txt", false, nil); err == nil {
		t.Fatal("moved a held file away")
	}
	must(t, w.owner.do("POST", lb+"/hold", map[string]any{"path": "/a.txt", "on": false}), 200)
	must(t, w.owner.do("PUT", lb, map[string]any{"title": "Documents", "showInFiles": true, "retentionDays": 30}), 200)
	if r := w.member.do("DELETE", lb+"/content?path=/new.txt", nil); r.status != 423 || r.code() != "retained" {
		t.Fatalf("deleted a retained file: %d %s", r.status, r.raw)
	}
	must(t, w.owner.do("PUT", lb, map[string]any{"title": "Documents", "showInFiles": true, "hold": true}), 200)
	must(t, w.member.do("DELETE", lb+"/content?path=/c.txt", nil), 423)
	must(t, w.owner.do("DELETE", lb, nil), 423) // a held library stays
	must(t, w.owner.do("PUT", lb, map[string]any{"title": "Documents", "showInFiles": true}), 200)
	must(t, w.member.do("DELETE", lb+"/content?path=/c.txt", nil), 204)

	// Content approval: readers see approved files only, and the approved
	// version of a file changed since.
	pol := must(t, w.owner.do("POST", b+"/libraries", map[string]any{"title": "Policies", "contentApproval": true}), 201)
	pb := b + "/libraries/" + itoa(num(t, pol.body, "id"))
	polBase = pb
	must(t, w.member.do("PUT", pb+"/content?path=/p.txt", []byte("one")), 200)
	if items := list(must(t, w.visitor.do("GET", pb+"?path=/", nil), 200), "items"); len(items) != 0 {
		t.Fatalf("reader sees a pending file: %v", items)
	}
	must(t, w.visitor.do("GET", pb+"/content?path=/p.txt", nil), 404)
	thumb := pb + "/preview?path=/p.txt&w=100&h=100"
	must(t, w.visitor.do("GET", thumb, nil), 404)
	d = must(t, w.member.do("GET", pb+"/doc?path=/p.txt", nil), 200)
	if d.body["approval"] != "pending" {
		t.Fatalf("not pending: %s", d.raw)
	}
	aps := list(must(t, w.owner.do("GET", "/api/v1/space-approvals", nil), 200), "approvals")
	if len(aps) != 1 || obj(aps[0])["target"] != "file" || !strings.Contains(obj(aps[0])["link"].(string), "file=p.txt") {
		t.Fatalf("approval: %v", aps)
	}
	must(t, w.member.do("POST", pb+"/approve", map[string]any{"path": "/p.txt", "on": true}), 403)
	must(t, w.owner.do("POST", pb+"/approve", map[string]any{"path": "/p.txt", "on": true, "comment": "ok"}), 200)
	if got := read(w.visitor, "/p.txt"); got != "one" {
		t.Fatalf("reader after approval: %q", got)
	}
	if aps := list(must(t, w.owner.do("GET", "/api/v1/space-approvals", nil), 200), "approvals"); obj(aps[0])["status"] != "approved" {
		t.Fatalf("workflow not settled: %v", aps)
	}
	time.Sleep(5 * time.Millisecond)
	must(t, w.member.do("PUT", pb+"/content?path=/p.txt", []byte("two")), 200)
	if got := read(w.visitor, "/p.txt"); got != "one" {
		t.Fatalf("reader got the unapproved change: %q", got)
	}
	if got := read(w.member, "/p.txt"); got != "two" {
		t.Fatalf("editor: %q", got)
	}
	for c, want := range map[*client]string{w.visitor: "PNG:one", w.member: "PNG:two"} {
		if got := must(t, c.do("GET", thumb, nil), 200); string(got.raw) != want {
			t.Fatalf("thumbnail: got %q, want %q", got.raw, want)
		}
	}
	aps = list(must(t, w.owner.do("GET", "/api/v1/space-approvals", nil), 200), "approvals")
	must(t, w.owner.do("POST", "/api/v1/space-approvals/"+itoa(num(t, obj(aps[0]), "id"))+"/decide", map[string]any{"approve": true}), 204)
	if got := read(w.visitor, "/p.txt"); got != "two" {
		t.Fatalf("reader after the second approval: %q", got)
	}
	if got := must(t, w.visitor.do("GET", thumb, nil), 200); string(got.raw) != "PNG:two" {
		t.Fatalf("thumbnail after approval: %q", got.raw)
	}
	// An owner's own upload needs no approval.
	must(t, w.owner.do("PUT", pb+"/content?path=/o.txt", []byte("mine")), 200)
	if got := read(w.visitor, "/o.txt"); got != "mine" {
		t.Fatalf("owner's file: %q", got)
	}
}

func locked(err error) bool {
	f, ok := fault.As(err)
	return ok && f.Status == 423
}

func TestSpaceListsColumnsViewsForms(t *testing.T) {
	w := newSpaceWorld(t)
	b := w.base
	cat := must(t, w.owner.do("POST", b+"/lists", map[string]any{"title": "Categories"}), 201)
	catID := num(t, cat.body, "id")
	tools := num(t, must(t, w.owner.do("POST", b+"/lists/"+itoa(catID)+"/items", map[string]any{"data": map[string]any{"title": "Tools"}}), 201).body, "id")
	inv := must(t, w.owner.do("POST", b+"/lists", map[string]any{"title": "Inventory"}), 201)
	invID := num(t, inv.body, "id")
	ib := b + "/lists/" + itoa(invID)
	cols := []map[string]any{
		{"title": "Notes", "kind": "note"},
		{"title": "Qty", "kind": "number", "settings": map[string]any{"decimals": 0, "min": 0}},
		{"title": "Price", "kind": "currency", "settings": map[string]any{"currency": "EUR"}},
		{"title": "In stock", "kind": "boolean"},
		{"title": "Bought", "kind": "date"},
		{"title": "Checked", "kind": "datetime"},
		{"title": "Colour", "kind": "choice", "settings": map[string]any{"choices": []string{"Red", "Blue"}}},
		{"title": "Tags", "kind": "multichoice", "settings": map[string]any{"choices": []string{"New", "Used"}}},
		{"title": "Owners", "kind": "person", "settings": map[string]any{"multiple": true}},
		{"title": "Category", "kind": "lookup", "settings": map[string]any{"lookupListId": catID}},
		{"title": "Space", "kind": "url"},
		{"title": "Email", "kind": "email"},
		{"title": "Phone", "kind": "phone"},
		{"title": "Rating", "kind": "rating"},
		{"title": "Total", "kind": "calculated", "settings": map[string]any{"formula": "[Qty] * [Price]", "resultKind": "number"}},
	}
	for _, c := range cols {
		c["listId"] = invID
		must(t, w.owner.do("POST", b+"/columns", c), 201)
	}
	// New columns show in the default view.
	for _, v := range list(must(t, w.owner.do("GET", ib, nil), 200), "views") {
		if obj(v)["isDefault"] == true && !strings.Contains(fmt.Sprint(obj(v)["columns"]), "total") {
			t.Fatalf("default view lacks new columns: %v", obj(v)["columns"])
		}
	}
	must(t, w.owner.do("POST", b+"/columns", map[string]any{"listId": invID, "title": "Bad", "kind": "calculated", "settings": map[string]any{"formula": "[Nope] + 1"}}), 422)
	must(t, w.owner.do("POST", b+"/columns", map[string]any{"listId": invID, "title": "qty", "kind": "text"}), 409)
	other := num(t, must(t, w.owner.do("POST", "/api/v1/spaces", map[string]any{"title": "Other", "template": "blank"}), 201).body, "id")
	otherList := num(t, must(t, w.owner.do("POST", "/api/v1/spaces/"+itoa(other)+"/lists", map[string]any{"title": "X"}), 201).body, "id")
	must(t, w.owner.do("POST", b+"/columns", map[string]any{"listId": invID, "title": "Far", "kind": "lookup", "settings": map[string]any{"lookupListId": otherList}}), 422)

	full := map[string]any{"title": "Hammer", "notes": "Heavy", "qty": 3, "price": 9.999, "in_stock": true, "bought": "2026-01-02",
		"checked": "2026-11-24T10:00:00+01:00", "colour": "Red", "tags": []string{"New"}, "owners": []int64{w.memberID, w.ownerID},
		"category": tools, "space": "https://example.org", "email": "shop@example.org", "phone": "+234 803", "rating": 4}
	it := must(t, w.member.do("POST", ib+"/items", map[string]any{"data": full}), 201)
	data := obj(it.body["data"])
	if data["price"] != 10.0 || data["total"] != 30.0 || data["checked"] != "2026-11-24T09:00:00Z" {
		t.Fatalf("item: %s", it.raw)
	}
	hammer := num(t, it.body, "id")
	for _, bad := range []map[string]any{{"title": "x", "email": "nope"}, {"title": "x", "colour": "Green"}, {"title": "x", "owners": []int64{99999}},
		{"title": "x", "category": 99999}, {"title": "x", "total": 1}, {"title": "x", "rating": 9}, {"title": "x", "unknown": 1}, {"notes": "no title"}} {
		if r := w.member.do("POST", ib+"/items", map[string]any{"data": bad}); r.status != 422 {
			t.Errorf("bad item %v: %d", bad, r.status)
		}
	}
	for i, x := range []map[string]any{{"title": "Saw", "qty": 10, "price": 2, "colour": "Blue", "owners": []int64{w.memberID}},
		{"title": "Nail", "qty": 500, "price": 0.01, "colour": "Red"}, {"title": "Glue"}} {
		_ = i
		must(t, w.member.do("POST", ib+"/items", map[string]any{"data": x}), 201)
	}
	page := must(t, w.visitor.do("GET", ib, nil), 200)
	if num(t, page.body, "total") != 4 || page.body["canAdd"] != false {
		t.Fatalf("list: %s", page.raw)
	}
	if obj(page.body["people"])[itoa(w.memberID)] == nil || obj(obj(page.body["lookups"])["category"])[itoa(tools)] != "Tools" {
		t.Fatalf("names: %s", page.raw)
	}
	titles := func(c *client, view int64) string {
		r := must(t, c.do("GET", ib+"?view="+itoa(view), nil), 200)
		var out []string
		for _, x := range list(r, "items") {
			out = append(out, obj(obj(x)["data"])["title"].(string))
		}
		return strings.Join(out, ",")
	}
	mkView := func(v map[string]any) int64 {
		v["listId"] = invID
		v["title"] = "V"
		return num(t, must(t, w.owner.do("POST", b+"/views", v), 201).body, "id")
	}
	for _, c := range []struct {
		view map[string]any
		want string
	}{
		{map[string]any{"filters": []any{map[string]any{"column": "price", "op": "gt", "value": "1"}}}, "Hammer,Saw"},
		{map[string]any{"sort": []any{map[string]any{"column": "qty", "desc": true}}}, "Nail,Saw,Hammer,Glue"},
		{map[string]any{"filters": []any{map[string]any{"column": "owners", "op": "eq", "value": "[Me]"}}}, "Hammer,Saw"},
		{map[string]any{"filters": []any{map[string]any{"column": "colour", "op": "empty"}}}, "Glue"},
		{map[string]any{"filters": []any{map[string]any{"column": "title", "op": "contains", "value": "AM"}}}, "Hammer"},
		{map[string]any{"filters": []any{map[string]any{"column": "in_stock", "op": "eq", "value": "true"}}}, "Hammer"},
		{map[string]any{"filters": []any{map[string]any{"column": "tags", "op": "eq", "value": "New"}}}, "Hammer"},
		{map[string]any{"filters": []any{map[string]any{"column": "created_by", "op": "eq", "value": "[Me]"}}, "groupBy": "colour"}, "Saw,Hammer,Nail,Glue"},
		{map[string]any{"filters": []any{map[string]any{"column": "bought", "op": "lt", "value": "[Today]"}}}, "Hammer"},
	} {
		if got := titles(w.member, mkView(c.view)); got != c.want {
			t.Errorf("view %v: %s, want %s", c.view, got, c.want)
		}
	}
	must(t, w.owner.do("POST", b+"/views", map[string]any{"listId": invID, "title": "V", "sort": []any{map[string]any{"column": "total"}}}), 422)
	if r := must(t, w.member.do("GET", ib+"?q=heav", nil), 200); num(t, r.body, "total") != 1 {
		t.Fatalf("search: %s", r.raw)
	}

	// Versions and a guard against overwriting someone's change.
	ip := ib + "/items/" + itoa(hammer)
	must(t, w.member.do("PATCH", ip, map[string]any{"version": 1, "data": map[string]any{"qty": 4}}), 200)
	must(t, w.owner.do("PATCH", ip, map[string]any{"version": 1, "data": map[string]any{"qty": 5}}), 409)
	r := must(t, w.member.do("GET", ip, nil), 200)
	if obj(r.body["data"])["total"] != 40.0 || num(t, r.body, "version") != 2 {
		t.Fatalf("after edit: %s", r.raw)
	}
	if vs := list(must(t, w.member.do("GET", ip+"/versions", nil), 200), "versions"); len(vs) != 1 || obj(obj(vs[0])["data"])["qty"] != 3.0 {
		t.Fatalf("versions: %v", vs)
	}

	// Item permissions: an item of its own the member cannot see.
	must(t, w.owner.do("PUT", b+"/permissions", map[string]any{"object": map[string]any{"kind": "item", "id": hammer, "listId": invID},
		"grants": []any{map[string]any{"kind": "user", "id": w.ownerID, "level": "full"}}}), 200)
	must(t, w.member.do("GET", ip, nil), 404)
	if r := must(t, w.member.do("GET", ib, nil), 200); num(t, r.body, "total") != 3 {
		t.Fatalf("member still lists the item: %s", r.raw)
	}
	p := must(t, w.owner.do("GET", b+"/permissions?kind=item&object="+itoa(hammer)+"&list="+itoa(invID), nil), 200)
	if p.body["inherits"] != false || len(list(p, "grants")) != 1 {
		t.Fatalf("item permissions: %s", p.raw)
	}
	must(t, w.owner.do("PUT", b+"/permissions", map[string]any{"object": map[string]any{"kind": "item", "id": hammer, "listId": invID},
		"grants": []any{map[string]any{"kind": "user", "id": w.memberID, "level": "read"}}}), 422) // someone keeps full control
	must(t, w.owner.do("PUT", b+"/permissions", map[string]any{"object": map[string]any{"kind": "item", "id": hammer, "listId": invID}, "inherits": true}), 200)
	must(t, w.member.do("GET", ip, nil), 200)
	// A list of its own: the visitor may add to it.
	must(t, w.owner.do("PUT", b+"/permissions", map[string]any{"object": map[string]any{"kind": "list", "id": invID},
		"grants": []any{map[string]any{"kind": "team_admins", "id": w.team, "level": "full"}, map[string]any{"kind": "user", "id": w.visitorID, "level": "edit"}}}), 200)
	must(t, w.visitor.do("POST", ib+"/items", map[string]any{"data": map[string]any{"title": "Drill"}}), 201)
	must(t, w.member.do("GET", ib, nil), 404) // the team's members are not in the list's own grants

	// A form: anyone who reads the space submits, and sees only their own.
	sv := must(t, w.owner.do("POST", b+"/lists", map[string]any{"title": "Survey", "template": "form", "itemRead": "own", "allowSubmit": true,
		"form": map[string]any{"intro": "Tell us", "thanks": "Thanks!"}}), 201)
	sb := b + "/lists/" + itoa(num(t, sv.body, "id"))
	must(t, w.owner.do("POST", b+"/columns", map[string]any{"listId": num(t, sv.body, "id"), "title": "Answer", "kind": "choice", "required": true,
		"settings": map[string]any{"choices": []string{"Yes", "No"}}}), 201)
	form := must(t, w.visitor.do("GET", sb+"/form", nil), 200)
	if form.body["canAdd"] != true || len(list(form, "columns")) != 2 {
		t.Fatalf("form: %s", form.raw)
	}
	must(t, w.visitor.do("POST", sb+"/items", map[string]any{"data": map[string]any{"title": "Vera", "answer": "Yes"}}), 201)
	must(t, w.member.do("POST", sb+"/items", map[string]any{"data": map[string]any{"title": "Milo", "answer": "No"}}), 201)
	must(t, w.visitor.do("POST", sb+"/items", map[string]any{"data": map[string]any{"title": "No answer"}}), 422)
	must(t, w.stranger.do("POST", sb+"/items", map[string]any{"data": map[string]any{"title": "Stan", "answer": "Yes"}}), 404)
	if r := must(t, w.visitor.do("GET", sb, nil), 200); num(t, r.body, "total") != 1 {
		t.Fatalf("own items: %s", r.raw)
	}
	if r := must(t, w.owner.do("GET", sb, nil), 200); num(t, r.body, "total") != 2 {
		t.Fatalf("owner sees all: %s", r.raw)
	}

	// Content approval on a list.
	news := must(t, w.owner.do("POST", b+"/lists", map[string]any{"title": "Notices", "contentApproval": true}), 201)
	nb := b + "/lists/" + itoa(num(t, news.body, "id"))
	n := must(t, w.member.do("POST", nb+"/items", map[string]any{"data": map[string]any{"title": "Draft notice"}}), 201)
	if n.body["approval"] != "pending" {
		t.Fatalf("not pending: %s", n.raw)
	}
	if r := must(t, w.visitor.do("GET", nb, nil), 200); num(t, r.body, "total") != 0 {
		t.Fatalf("reader sees pending: %s", r.raw)
	}
	approveAll := func() {
		for _, ap := range list(must(t, w.owner.do("GET", "/api/v1/space-approvals", nil), 200), "approvals") {
			if obj(ap)["mine"] == true {
				must(t, w.owner.do("POST", "/api/v1/space-approvals/"+itoa(num(t, obj(ap), "id"))+"/decide", map[string]any{"approve": true}), 204)
			}
		}
	}
	approveAll()
	must(t, w.member.do("PATCH", nb+"/items/"+itoa(num(t, n.body, "id")), map[string]any{"data": map[string]any{"title": "Changed notice"}}), 200)
	r = must(t, w.visitor.do("GET", nb, nil), 200)
	if items := list(r, "items"); len(items) != 1 || obj(obj(items[0])["data"])["title"] != "Draft notice" {
		t.Fatalf("reader should see the approved values: %s", r.raw)
	}
	approveAll()
	r = must(t, w.visitor.do("GET", nb, nil), 200)
	if obj(obj(list(r, "items")[0])["data"])["title"] != "Changed notice" {
		t.Fatalf("after approval: %s", r.raw)
	}

	// Columns: the Title column stays; a deleted column's values go.
	ls := must(t, w.owner.do("GET", sb, nil), 200)
	for _, c := range list(ls, "columns") {
		if obj(c)["key"] == "title" {
			must(t, w.owner.do("DELETE", b+"/columns/"+itoa(num(t, obj(c), "id")), nil), 409)
		}
		if obj(c)["key"] == "answer" {
			must(t, w.owner.do("DELETE", b+"/columns/"+itoa(num(t, obj(c), "id")), nil), 204)
		}
	}
	if strings.Contains(string(must(t, w.owner.do("GET", sb, nil), 200).raw), `"answer"`) {
		t.Fatal("a deleted column's values stayed")
	}
}

func TestSpaceWorkflowsAndAlerts(t *testing.T) {
	w := newSpaceWorld(t)
	b := w.base
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.e.runJobs()
	l := num(t, must(t, w.owner.do("POST", b+"/lists", map[string]any{"title": "Contracts"}), 201).body, "id")
	lb := b + "/lists/" + itoa(l)
	item := num(t, must(t, w.member.do("POST", lb+"/items", map[string]any{"data": map[string]any{"title": "Lease"}}), 201).body, "id")

	// A sign-off from two people: both must approve.
	so := map[string]any{"target": "item", "targetId": item, "containerId": l, "approvers": []int64{w.ownerID, w.visitorID}, "mode": "all", "message": "Sign please"}
	ap := itoa(num(t, must(t, w.member.do("POST", b+"/signoffs", so), 201).body, "id"))
	must(t, w.visitor.do("POST", b+"/signoffs", so), 403) // only editors ask
	bad := map[string]any{"target": "item", "targetId": item, "containerId": l, "approvers": []int64{99999}, "mode": "any"}
	must(t, w.member.do("POST", b+"/signoffs", bad), 422)
	must(t, w.owner.do("POST", "/api/v1/space-approvals/"+ap+"/decide", map[string]any{"approve": true}), 204)
	hist := list(must(t, w.visitor.do("GET", b+"/approvals?target=item&object="+itoa(item), nil), 200), "approvals")
	if len(hist) != 1 || obj(hist[0])["status"] != "pending" || len(obj(hist[0])["responses"].([]any)) != 1 {
		t.Fatalf("after one approval: %v", hist)
	}
	must(t, w.visitor.do("POST", "/api/v1/space-approvals/"+ap+"/decide", map[string]any{"approve": true, "comment": "ok"}), 204)
	hist = list(must(t, w.visitor.do("GET", b+"/approvals?target=item&object="+itoa(item), nil), 200), "approvals")
	if obj(hist[0])["status"] != "approved" {
		t.Fatalf("after both: %v", hist)
	}
	waitNote := func(c *client, text string) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(string(must(t, c.do("GET", "/api/v1/notifications", nil), 200).raw), text) {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Fatalf("no notification %q: %s", text, must(t, c.do("GET", "/api/v1/notifications", nil), 200).raw)
	}
	waitNote(w.member, "approved Lease")
	waitNote(w.visitor, "asks you to approve a sign-off on Lease")

	// Any one approver; withdrawn by its requester.
	so["mode"] = "any"
	ap2 := itoa(num(t, must(t, w.member.do("POST", b+"/signoffs", so), 201).body, "id"))
	must(t, w.visitor.do("POST", "/api/v1/space-approvals/"+ap2+"/cancel", nil), 403)
	must(t, w.member.do("POST", "/api/v1/space-approvals/"+ap2+"/cancel", nil), 204)
	must(t, w.owner.do("POST", "/api/v1/space-approvals/"+ap2+"/decide", map[string]any{"approve": true}), 409)

	// A reminder at the due date, on the scheduler.
	so["dueAt"] = time.Now().Add(1500 * time.Millisecond).UTC().Format(time.RFC3339Nano)
	so["approvers"] = []int64{w.ownerID}
	must(t, w.member.do("POST", b+"/signoffs", so), 201)
	waitNote(w.owner, "Due now: please approve Lease")

	// Alerts: at once (gathered), and daily (queued for the summary).
	must(t, w.visitor.do("PUT", b+"/alerts", map[string]any{"listId": l, "frequency": "now"}), 204)
	must(t, w.owner.do("PUT", b+"/alerts", map[string]any{"listId": l, "frequency": "daily"}), 204)
	if al := list(must(t, w.visitor.do("GET", b+"/alerts", nil), 200), "alerts"); len(al) != 1 || obj(al[0])["frequency"] != "now" {
		t.Fatalf("alerts: %v", al)
	}
	must(t, w.member.do("POST", lb+"/items", map[string]any{"data": map[string]any{"title": "Loan"}}), 201)
	must(t, w.member.do("POST", lb+"/items", map[string]any{"data": map[string]any{"title": "Lien"}}), 201)
	waitNote(w.visitor, "2 changes in Contracts")
	var pending int
	if err := w.e.app.Pool.QueryRow(ctx, "SELECT cardinality(pending) FROM space_alerts WHERE user_id = $1", w.ownerID).Scan(&pending); err != nil || pending != 2 {
		t.Fatalf("daily alert queue: %d %v", pending, err)
	}
	must(t, w.visitor.do("PUT", b+"/alerts", map[string]any{"listId": l}), 204)
	if al := list(must(t, w.visitor.do("GET", b+"/alerts", nil), 200), "alerts"); len(al) != 0 {
		t.Fatalf("alert not removed: %v", al)
	}
}

func TestSpaceHubsNewsSearch(t *testing.T) {
	w := newSpaceWorld(t)
	b := w.base
	hub := must(t, w.owner.do("POST", "/api/v1/spaces", map[string]any{"title": "Intranet", "template": "topic", "everyone": true}), 201)
	hubID := num(t, hub.body, "id")
	hb := "/api/v1/spaces/" + itoa(hubID)
	must(t, w.owner.do("PUT", hb, map[string]any{"title": "Intranet", "isHub": true, "nav": []any{map[string]any{"title": "Policies", "url": "/spaces/intranet"}}}), 200)
	must(t, w.owner.do("PUT", hb, map[string]any{"title": "Intranet", "nav": []any{map[string]any{"title": "Bad", "url": "javascript:x"}}}), 422)
	if hubs := list(must(t, w.member.do("GET", "/api/v1/spaces/hubs", nil), 200), "spaces"); len(hubs) != 1 {
		t.Fatalf("hubs: %v", hubs)
	}
	must(t, w.owner.do("PUT", b, map[string]any{"title": "Crew", "hubId": hubID}), 200)
	must(t, w.owner.do("PUT", b, map[string]any{"title": "Crew", "hubId": w.space}), 422)
	home := must(t, w.member.do("GET", "/api/v1/space-at/crew", nil), 200)
	if h := obj(home.body["hub"]); h["title"] != "Intranet" || len(h["nav"].([]any)) != 1 {
		t.Fatalf("hub: %s", home.raw)
	}
	post := func(c *client, base, title, body string) int64 {
		id := num(t, must(t, c.do("POST", base+"/pages", map[string]any{"kind": "news", "title": title,
			"content": map[string]any{"blocks": []any{map[string]any{"id": "t", "kind": "text", "text": body}}}}), 201).body, "id")
		must(t, c.do("POST", fmt.Sprintf("%s/pages/%d/publish", base, id), map[string]any{}), 200)
		return id
	}
	post(w.owner, hb, "Holiday hours", "Closed Friday")
	post(w.member, b, "Crew news", "Boat repaired")
	feed := list(must(t, w.member.do("GET", "/api/v1/spaces/news?scope=hub&space="+itoa(w.space), nil), 200), "news")
	if len(feed) != 2 || obj(feed[0])["title"] != "Crew news" {
		t.Fatalf("hub feed: %v", feed)
	}
	if feed := list(must(t, w.stranger.do("GET", "/api/v1/spaces/news?scope=hub&space="+itoa(hubID), nil), 200), "news"); len(feed) != 1 {
		t.Fatalf("a stranger's hub feed has the team's news: %v", feed)
	}
	// A hub no more: its spaces leave it.
	must(t, w.owner.do("PUT", hb, map[string]any{"title": "Intranet"}), 200)
	if r := must(t, w.member.do("GET", b, nil), 200); r.body["hubId"] != nil {
		t.Fatalf("still in the hub: %s", r.raw)
	}

	// Search within a space.
	lib := num(t, obj(list(must(t, w.owner.do("GET", b+"/contents", nil), 200), "libraries")[0]), "id")
	must(t, w.member.do("PUT", b+"/libraries/"+itoa(lib)+"/content?path=/boat-plan.pdf", []byte("%PDF")), 200)
	l := num(t, must(t, w.owner.do("POST", b+"/lists", map[string]any{"title": "Parts"}), 201).body, "id")
	must(t, w.member.do("POST", b+"/lists/"+itoa(l)+"/items", map[string]any{"data": map[string]any{"title": "Boat hook"}}), 201)
	must(t, w.member.do("POST", b+"/pages", map[string]any{"kind": "page", "title": "Boat draft"}), 201)
	kinds := func(c *client) string {
		var ks []string
		for _, h := range list(must(t, c.do("GET", b+"/search?q=boat", nil), 200), "hits") {
			ks = append(ks, obj(h)["kind"].(string)+":"+obj(h)["title"].(string))
		}
		return strings.Join(ks, ",")
	}
	if got := kinds(w.member); got != "page:Boat draft,page:Crew news,item:Boat hook,file:boat-plan.pdf" {
		t.Errorf("member's search: %s", got)
	}
	if got := kinds(w.visitor); got != "page:Crew news,item:Boat hook,file:boat-plan.pdf" {
		t.Errorf("visitor's search: %s", got)
	}
	must(t, w.stranger.do("GET", b+"/search?q=boat", nil), 404)
	must(t, w.member.do("GET", b+"/search?q=b", nil), 422)
}

func TestSpaceDeleteSweepsFilesAndTeamsGetSpaces(t *testing.T) {
	e := newEnv(t)
	e.user("ann", false, "user")
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	s := must(t, c.do("POST", "/api/v1/spaces", map[string]any{"title": "Temp", "template": "blank"}), 201)
	b := "/api/v1/spaces/" + itoa(num(t, s.body, "id"))
	lib := num(t, obj(list(must(t, c.do("GET", b+"/contents", nil), 200), "libraries")[0]), "id")
	must(t, c.do("PUT", b+"/libraries/"+itoa(lib)+"/content?path=/a.txt", []byte("one")), 200)
	must(t, c.do("PUT", b+"/libraries/"+itoa(lib)+"/content?path=/a.txt", []byte("two")), 200)
	must(t, c.do("PUT", b+"/libraries/"+itoa(lib)+"/content?path=/gone.txt", []byte("x")), 200)
	must(t, c.do("DELETE", b+"/libraries/"+itoa(lib)+"/content?path=/gone.txt", nil), 204)
	must(t, c.do("DELETE", b, nil), 204)
	ctx := context.Background()
	if err := e.app.Spaces.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	var rows int
	key := files.LibraryKey(lib)
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM fs_entries WHERE storage_key = $1 OR storage_key LIKE 'trash:%'", key).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("rows left: %d %v", rows, err)
	}
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM trash_items WHERE owner_key = $1", key).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("trash left: %d %v", rows, err)
	}
	if _, err := e.app.Files.Primary().Stat(ctx, fmt.Sprintf("sites/libraries/%d/files/a.txt", lib)); err == nil {
		t.Fatal("the library's files are still on storage")
	}
	vs, _ := e.app.Files.Primary().List(ctx, "versions")
	if len(vs) != 0 {
		t.Fatalf("versions left: %v", vs)
	}

	// A team made before Spaces (no space) gets one at start-up.
	if _, err := e.app.Pool.Exec(ctx, "INSERT INTO teams (name) VALUES ('Old team')"); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Spaces.EnsureTeamSpaces(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Spaces.EnsureTeamSpaces(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM spaces s JOIN teams t ON t.id = s.team_id WHERE t.name = 'Old team' AND s.slug = 'old-team'").Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("old team's space: %d %v", rows, err)
	}
	_ = io.EOF
	_ = errors.New
}
