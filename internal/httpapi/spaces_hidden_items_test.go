package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
)

// What a list hides from someone stays hidden from them in everything
// that tells of the list: its alerts, and the order, filters and sums of
// its rows.

// alertLines are the lines waiting in someone's daily alert on a list,
// without the name each begins with.
func alertLines(t *testing.T, w *spaceWorld, userID, listID int64) []string {
	t.Helper()
	var lines []string
	if err := w.e.app.Pool.QueryRow(t.Context(), "SELECT pending FROM space_alerts WHERE user_id = $1 AND list_id = $2",
		userID, listID).Scan(&lines); err != nil {
		t.Fatal(err)
	}
	for i, l := range lines {
		_, lines[i], _ = strings.Cut(l, " ")
	}
	return lines
}

func TestSpaceListAlertsKeepHiddenItems(t *testing.T) {
	w := newSpaceWorld(t)
	b := w.base
	newList := func(settings map[string]any) (int64, string) {
		id := num(t, must(t, w.owner.do("POST", b+"/lists", settings), 201).body, "id")
		for _, c := range []*client{w.owner, w.visitor} {
			must(t, c.do("PUT", b+"/alerts", map[string]any{"listId": id, "frequency": "daily"}), 204)
		}
		return id, b + "/lists/" + itoa(id)
	}
	add := func(c *client, lb, title string) string {
		return lb + "/items/" + itoa(num(t, must(t, c.do("POST", lb+"/items", map[string]any{"data": map[string]any{"title": title}}), 201).body, "id"))
	}
	heard := func(what string, userID, listID int64, want ...string) {
		t.Helper()
		if got := alertLines(t, w, userID, listID); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: alert has %q, want %q", what, got, want)
		}
	}

	// People read only their own items: a reader hears of their own alone,
	// whoever changes it; an owner hears of all.
	own, ob := newList(map[string]any{"title": "Requests", "itemRead": "own", "allowSubmit": true})
	secret := add(w.member, ob, "Complaint")
	must(t, w.member.do("PATCH", secret, map[string]any{"data": map[string]any{"title": "Complaint two"}}), 200)
	must(t, w.member.do("DELETE", secret, nil), 204)
	heard("another's item", w.visitorID, own)
	heard("the owner", w.ownerID, own, "added Complaint to Requests", "changed Complaint two in Requests", "deleted Complaint two from Requests")
	mine := add(w.visitor, ob, "Chair")
	must(t, w.owner.do("PATCH", mine, map[string]any{"data": map[string]any{"title": "Desk chair"}}), 200)
	heard("one's own item", w.visitorID, own, "changed Desk chair in Requests")

	// An item with permissions of its own that leave the reader out.
	open, pb := newList(map[string]any{"title": "Plans"})
	item := add(w.owner, pb, "Party")
	heard("an open item", w.visitorID, open, "added Party to Plans")
	must(t, w.owner.do("PUT", b+"/permissions", map[string]any{
		"object": map[string]any{"kind": "item", "id": num(t, must(t, w.owner.do("GET", item, nil), 200).body, "id"), "listId": open},
		"grants": []any{map[string]any{"kind": "user", "id": w.ownerID, "level": "full"}},
	}), 200)
	must(t, w.owner.do("PATCH", item, map[string]any{"data": map[string]any{"title": "Surprise party"}}), 200)
	heard("an item made private", w.visitorID, open, "added Party to Plans")

	// Content approval: readers hear of an item when it is approved.
	held, hb := newList(map[string]any{"title": "Terms", "contentApproval": true})
	add(w.member, hb, "Draft")
	heard("a draft", w.visitorID, held)
	heard("a draft, its owner", w.ownerID, held, "added Draft to Terms")
	ap := list(must(t, w.owner.do("GET", "/api/v1/space-approvals", nil), 200), "approvals")
	must(t, w.owner.do("POST", "/api/v1/space-approvals/"+itoa(num(t, obj(ap[0]), "id"))+"/decide", map[string]any{"approve": true}), 204)
	heard("once approved", w.visitorID, held, "approved Draft in Terms")
}

func TestSpaceListApprovalFollowsItemRights(t *testing.T) {
	w := newSpaceWorld(t)
	b := w.base
	list := num(t, must(t, w.owner.do("POST", b+"/lists", map[string]any{"title": "Ideas", "contentApproval": true, "allowSubmit": true}), 201).body, "id")
	lb := b + "/lists/" + itoa(list)
	item := num(t, must(t, w.visitor.do("POST", lb+"/items", map[string]any{"data": map[string]any{"title": "Idea"}}), 201).body, "id")
	total := func(c *client) int64 { return num(t, must(t, c.do("GET", lb, nil), 200).body, "total") }
	if total(w.member) != 1 {
		t.Fatal("an editor does not see an item that waits")
	}
	// Someone who edits the list but only reads this item sees it as its
	// readers do: once approved.
	must(t, w.owner.do("PUT", b+"/permissions", map[string]any{
		"object": map[string]any{"kind": "item", "id": item, "listId": list},
		"grants": []any{map[string]any{"kind": "user", "id": w.ownerID, "level": "full"}, map[string]any{"kind": "user", "id": w.memberID, "level": "read"},
			map[string]any{"kind": "user", "id": w.visitorID, "level": "read"}},
	}), 200)
	must(t, w.member.do("GET", lb+"/items/"+itoa(item), nil), 404)
	if total(w.member) != 0 || total(w.visitor) != 1 || total(w.owner) != 1 {
		t.Fatalf("waiting: the list shows %d, its maker %d, its owner %d", total(w.member), total(w.visitor), total(w.owner))
	}
	// Approval switched off: nothing waits, and nobody is still asked.
	must(t, w.owner.do("PUT", lb, map[string]any{"title": "Ideas", "contentApproval": false, "allowSubmit": true}), 200)
	if total(w.member) != 1 {
		t.Fatal("approval off: a reader does not see the item")
	}
	if n := num(t, must(t, w.owner.do("GET", "/api/v1/spaces", nil), 200).body, "approvals"); n != 0 {
		t.Fatalf("approval off: %d requests left", n)
	}
}
