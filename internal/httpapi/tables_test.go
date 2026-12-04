package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"hearth/internal/audit"
	"io"
	"net/url"
	"strings"
	"testing"
)

// TestTablesApp: the Tables routes on a person's table and on a space's
// list. A member makes a table (a guest cannot) and it is in their
// Tables, not in anyone else's; columns, a paste of rows, a change over
// the version read, a filter and sort sent with the window, a personal
// view, the summary row with group counts, sharing; a guest gets the app
// only once a table is shared with them. A space's list opens through the
// same routes with Spaces' levels.
func TestTablesApp(t *testing.T) {
	w := newSpaceWorld(t)
	e := w.e
	guest := e.user("gwen", false, "guest")
	gc := e.client()
	must(t, gc.signin("gwen", pw), 200)
	tablesApp := func(c *client) bool { return hasApp(must(t, c.do("GET", "/api/v1/auth/me", nil), 200), "tables") }
	if !tablesApp(w.member) || tablesApp(gc) {
		t.Fatal("the Tables app: members have it, a guest with nothing shared does not")
	}
	must(t, gc.do("POST", "/api/v1/tables", map[string]any{"title": "Mine"}), 403)
	tb := num(t, must(t, w.member.do("POST", "/api/v1/tables", map[string]any{"title": "Orders", "template": "custom"}), 201).body, "id")
	base := fmt.Sprintf("/api/v1/tables/%d", tb)
	must(t, w.owner.do("GET", base+"/rows", nil), 404)
	if n := len(list(must(t, w.member.do("GET", "/api/v1/tables", nil), 200), "tables")); n != 1 {
		t.Fatalf("the member's tables: %d", n)
	}
	status := num(t, must(t, w.member.do("POST", base+"/columns", map[string]any{"title": "Status", "kind": "choice",
		"settings": map[string]any{"choices": []string{"New", "Paid"}}}), 201).body, "id")
	must(t, w.member.do("POST", base+"/columns", map[string]any{"title": "Amount", "kind": "currency", "settings": map[string]any{"currency": "NGN"}}), 201)
	rows := list(must(t, w.member.do("POST", base+"/rows", map[string]any{"rows": []any{
		map[string]any{"title": "A", "status": "New", "amount": 10},
		map[string]any{"title": "B", "status": "Paid", "amount": 25.5},
		map[string]any{"title": "C", "status": "New", "amount": 4},
	}}), 201), "rows")
	if len(rows) != 3 {
		t.Fatalf("pasted %d", len(rows))
	}
	// A paste with one bad value writes nothing, and names the row.
	must(t, w.member.do("POST", base+"/rows", map[string]any{"rows": []any{map[string]any{"title": "D"}, map[string]any{"status": "Lost"}}}), 422)
	if n := must(t, w.member.do("GET", base, nil), 200).body["rows"]; n != float64(3) {
		t.Fatalf("rows after a refused paste: %v", n)
	}
	first := obj(rows[0])
	must(t, w.member.do("PATCH", base+"/rows", map[string]any{"changes": []any{map[string]any{"id": first["id"], "version": first["version"], "data": map[string]any{"status": "Paid"}}}}), 200)
	must(t, w.member.do("PATCH", base+"/rows", map[string]any{"changes": []any{map[string]any{"id": first["id"], "version": first["version"], "data": map[string]any{"status": "New"}}}}), 409)

	where := url.QueryEscape(`{"match":"all","filters":[{"column":"status","op":"eq","value":"Paid"}]}`)
	sort := url.QueryEscape(`[{"column":"amount","desc":true}]`)
	page := must(t, w.member.do("GET", base+"/rows?where="+where+"&sort="+sort, nil), 200)
	got := list(page, "rows")
	if len(got) != 2 || obj(obj(got[0])["data"])["title"] != "B" || page.body["total"] != float64(2) {
		t.Fatalf("filtered and sorted: %v", page.body)
	}
	must(t, w.member.do("GET", base+"/rows?where="+url.QueryEscape(`{"match":"maybe"}`), nil), 422)

	// Export: what the grid shows (its unsaved filter and sort, the columns
	// in its order) as a named, streamed file; refused before any byte.
	res, err := w.member.hc.Get(e.base + base + "/export?format=xlsx&columns=amount,title&where=" + where + "&sort=" + sort)
	if err != nil {
		t.Fatal(err)
	}
	xb, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" ||
		!strings.Contains(res.Header.Get("Content-Disposition"), `filename="Orders.xlsx"`) || !bytes.HasPrefix(xb, []byte("PK")) {
		t.Fatalf("export: %d %v", res.StatusCode, res.Header)
	}
	res, err = w.member.hc.Get(e.base + base + "/export?columns=title,amount&where=" + where + "&sort=" + sort + "&tz=Africa/Lagos")
	if err != nil {
		t.Fatal(err)
	}
	cb, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if got := strings.TrimPrefix(string(cb), "\ufeff"); got != "Title,Amount\nB,25.5\nA,10\n" {
		t.Fatalf("export as CSV: %q", got)
	}
	must(t, w.owner.do("GET", base+"/export", nil), 404)
	must(t, w.member.do("GET", base+"/export?columns=nope", nil), 422)

	view := num(t, must(t, w.member.do("POST", base+"/views", map[string]any{"title": "By status", "personal": true, "groupBy": "status",
		"settings": map[string]any{"summary": map[string]string{"amount": "sum", "title": "filled"}}}), 201).body, "id")
	sum := must(t, w.member.do("GET", fmt.Sprintf("%s/summary?view=%d", base, view), nil), 200)
	vals := obj(sum.body["values"])
	if sum.body["total"] != float64(3) || vals["amount"] != 39.5 || vals["title"] != float64(3) {
		t.Fatalf("summary %v", sum.body)
	}
	groups := list(sum, "groups")
	if len(groups) != 2 || obj(groups[0])["value"] != "New" || obj(groups[1])["count"] != float64(2) {
		t.Fatalf("groups %v", groups)
	}

	// Shared with the guest: the app appears and the table reads.
	perm := must(t, w.member.do("GET", base+"/permissions", nil), 200)
	grants := append(list(perm, "grants"), map[string]any{"kind": "user", "id": guest.ID, "level": "read"})
	must(t, w.member.do("PUT", base+"/permissions", map[string]any{"grants": grants}), 200)
	if !tablesApp(gc) {
		t.Fatal("the guest's app after a share")
	}
	gp := must(t, gc.do("GET", base+"/rows", nil), 200)
	if len(list(gp, "rows")) != 3 || gp.body["canAdd"] != false {
		t.Fatalf("the guest reading: %v", gp.body)
	}
	// The member's own view is not the guest's.
	for _, v := range list(gp, "views") {
		if num(t, obj(v), "id") == view {
			t.Fatal("the guest sees the member's own view")
		}
	}
	must(t, gc.do("POST", base+"/rows/delete", map[string]any{"ids": []any{first["id"]}}), 403)
	must(t, w.member.do("DELETE", fmt.Sprintf("%s/columns/%d", base, status), nil), 204)

	// A space's list through the same routes, with Spaces' levels.
	l := num(t, must(t, w.owner.do("POST", w.base+"/lists", map[string]any{"title": "Notices"}), 201).body, "id")
	lb := fmt.Sprintf("/api/v1/tables/%d", l)
	must(t, w.member.do("POST", lb+"/rows", map[string]any{"rows": []any{map[string]any{"title": "Hello"}}}), 201)
	if r := must(t, w.visitor.do("GET", lb+"/rows", nil), 200); len(list(r, "rows")) != 1 || r.body["canAdd"] != false {
		t.Fatalf("the visitor on the space's list: %v", r.body)
	}
	must(t, w.stranger.do("GET", lb+"/rows", nil), 404)
	must(t, w.owner.do("GET", lb+"/permissions", nil), 409)
}

// TestTablesOwnerDeleted: an account with tables of its own, rows in them
// and a row in someone else's table can be deleted; its tables go, its row
// elsewhere stays, made by nobody.
func TestTablesOwnerDeleted(t *testing.T) {
	e := newEnv(t)
	gone := e.user("gone", false, "user")
	e.user("stays", false, "user")
	g, s := e.client(), e.client()
	must(t, g.signin("gone", pw), 200)
	must(t, s.signin("stays", pw), 200)
	mine := num(t, must(t, g.do("POST", "/api/v1/tables", map[string]any{"title": "Mine"}), 201).body, "id")
	must(t, g.do("POST", fmt.Sprintf("/api/v1/tables/%d/rows", mine), map[string]any{"rows": []any{map[string]any{"title": "a"}}}), 201)
	theirs := num(t, must(t, s.do("POST", "/api/v1/tables", map[string]any{"title": "Theirs"}), 201).body, "id")
	perm := must(t, s.do("GET", fmt.Sprintf("/api/v1/tables/%d/permissions", theirs), nil), 200)
	grants := append(list(perm, "grants"), map[string]any{"kind": "user", "id": gone.ID, "level": "edit"})
	must(t, s.do("PUT", fmt.Sprintf("/api/v1/tables/%d/permissions", theirs), map[string]any{"grants": grants}), 200)
	must(t, g.do("POST", fmt.Sprintf("/api/v1/tables/%d/rows", theirs), map[string]any{"rows": []any{map[string]any{"title": "b"}}}), 201)
	if _, err := e.app.Users.Delete(context.Background(), audit.Actor{Name: "command line"}, gone.ID); err != nil {
		t.Fatalf("deleting the account: %v", err)
	}
	if n := len(list(must(t, s.do("GET", fmt.Sprintf("/api/v1/tables/%d/rows", theirs), nil), 200), "rows")); n != 1 {
		t.Fatalf("their table's rows: %d", n)
	}
}
