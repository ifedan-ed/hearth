package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
)

// A page is deleted only by someone who may delete the pages under it
// too, and for good only by someone who manages them; the refusal does
// not name them.
func TestSpacePageDeleteKeepsOthersPagesBelow(t *testing.T) {
	w := newSpaceWorld(t)
	b := w.base
	mk := func(title string, parent int64) int64 {
		return num(t, must(t, w.member.do("POST", b+"/pages", map[string]any{"kind": "wiki", "title": title, "parentId": parent, "content": wikiText("x")}), 201).body, "id")
	}
	grant := func(page int64, level string) {
		t.Helper()
		grants := []any{map[string]any{"kind": "user", "id": w.ownerID, "level": "full"}}
		if level != "" {
			grants = append(grants, map[string]any{"kind": "user", "id": w.memberID, "level": level})
		}
		must(t, w.owner.do("PUT", b+"/permissions", map[string]any{"object": map[string]any{"kind": "page", "id": page}, "grants": grants}), 200)
	}
	refused := func(what string, r resp) {
		t.Helper()
		if r.status != 403 || r.code() != "pages_below" || strings.Contains(string(r.raw), "Payroll") {
			t.Errorf("%s: %d %s", what, r.status, r.raw)
		}
	}
	top := mk("Top", 0)
	below := mk("Payroll", mk("Middle", top))
	page := fmt.Sprintf("%s/pages/%d", b, top)
	for _, level := range []string{"", "read"} {
		grant(below, level)
		refused("the member's delete, level "+level, w.member.do("DELETE", page, nil))
	}
	must(t, w.owner.do("GET", fmt.Sprintf("%s/pages/%d", b, below), nil), 200)
	must(t, w.member.do("GET", page, nil), 200)
	grant(below, "edit")
	must(t, w.member.do("DELETE", page, nil), 204)

	// For good: the member manages the page deleted, not the one below.
	trash := fmt.Sprintf("%s/trash/%d", b, top)
	perms := must(t, w.owner.do("GET", b+"/permissions?kind=space&object="+itoa(w.space), nil), 200)
	must(t, w.owner.do("PUT", b+"/permissions", map[string]any{"object": map[string]any{"kind": "space", "id": w.space},
		"grants": append(list(perms, "grants"), map[string]any{"kind": "user", "id": w.memberID, "level": "full"})}), 200)
	refused("the member's delete for good", w.member.do("DELETE", trash, nil))
	must(t, w.owner.do("DELETE", trash, nil), 204)
	if n := len(list(must(t, w.owner.do("GET", b+"/trash", nil), 200), "pages")); n != 0 {
		t.Errorf("%d pages left in the trash", n)
	}
}

// A list item whose approval request is withdrawn is not submitted: its
// author sends it again by saving it. An owner's own save approves it.
func TestSpaceItemWithdrawnAndOwnersSave(t *testing.T) {
	w := newSpaceWorld(t)
	lb := w.base + "/lists/" + itoa(num(t, must(t, w.owner.do("POST", w.base+"/lists", map[string]any{"title": "Notices", "contentApproval": true}), 201).body, "id"))
	item := lb + "/items/" + itoa(num(t, must(t, w.member.do("POST", lb+"/items", map[string]any{"data": map[string]any{"title": "Water off"}}), 201).body, "id"))
	save := func(c *client, data map[string]any) string {
		t.Helper()
		a, _ := must(t, c.do("PATCH", item, map[string]any{"data": data}), 200).body["approval"].(string)
		return a
	}
	state := func(what string, c *client, title, want string) {
		t.Helper()
		got := must(t, c.do("GET", item, nil), 200).body
		rows := list(must(t, c.do("GET", lb, nil), 200), "items")
		if len(rows) != 1 {
			t.Fatalf("%s: %d rows", what, len(rows))
		}
		for _, r := range []map[string]any{got, obj(rows[0])} {
			if a, _ := r["approval"].(string); a != want || obj(r["data"])["title"] != title {
				t.Errorf("%s: %q %v, want %q %s", what, a, r["data"], want, title)
			}
		}
	}
	asked := func() (ids []int64) {
		for _, ap := range list(must(t, w.owner.do("GET", "/api/v1/space-approvals", nil), 200), "approvals") {
			if obj(ap)["mine"] == true {
				ids = append(ids, num(t, obj(ap), "id"))
			}
		}
		return ids
	}
	withdraw := func() {
		t.Helper()
		ids := asked()
		if len(ids) != 1 {
			t.Fatalf("%d requests wait", len(ids))
		}
		must(t, w.member.do("POST", "/api/v1/space-approvals/"+itoa(ids[0])+"/cancel", nil), 204)
	}

	state("sent", w.member, "Water off", "pending")
	withdraw()
	state("withdrawn", w.member, "Water off", "draft")
	must(t, w.visitor.do("GET", item, nil), 404)
	if got := save(w.member, map[string]any{}); got != "pending" || len(asked()) != 1 {
		t.Fatalf("sent again: %q, %d requests", got, len(asked()))
	}

	// The owner's save, of their own change or none.
	if got := save(w.owner, map[string]any{}); got != "approved" || len(asked()) != 0 {
		t.Fatalf("the owner saved it: %q, %d requests", got, len(asked()))
	}
	state("approved by the owner's save", w.visitor, "Water off", "approved")

	// A change withdrawn leaves readers the approved item.
	save(w.member, map[string]any{"title": "Water off all week"})
	withdraw()
	state("a change withdrawn, its author", w.member, "Water off all week", "draft")
	state("a change withdrawn, a reader", w.visitor, "Water off", "approved")
	save(w.owner, map[string]any{"title": "Water off Monday"})
	state("the owner's change", w.visitor, "Water off Monday", "approved")
}
