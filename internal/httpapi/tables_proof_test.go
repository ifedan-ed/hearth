package httpapi_test

import (
	"context"
	"fmt"
	"html"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/audit"
)

// Tables and Forms held to what they promise, each with its proof:
// every function of a table through the API at each sharing level; who
// the Respondent column names; form answers arriving while the table is
// edited, its columns deleted and changed, and the form saved; values
// typed straight into an answers' table; and tabs showing a table told
// of every change.

// colKey is a column's key by its title, from a rows page.
func colKey(t *testing.T, page resp, title string) (string, int64) {
	t.Helper()
	for _, c := range list(page, "columns") {
		if obj(c)["title"] == title {
			return obj(c)["key"].(string), int64(obj(c)["id"].(float64))
		}
	}
	t.Fatalf("no column %q", title)
	return "", 0
}

// tableRows are a table's rows (the first window) as the owner sees them.
func tableRows(t *testing.T, c *client, table int64, query string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, r := range list(must(t, c.do("GET", fmt.Sprintf("/api/v1/tables/%d/rows?limit=500%s", table, query), nil), 200), "rows") {
		out = append(out, obj(r))
	}
	return out
}

// TestTablesEveryFunction: every kind of column made and given a value
// (and refused a wrong one), a calculated column worked out, a lookup to
// another table; a column renamed, given new choices and made required;
// a column's kind cannot be changed; a column deleted takes its values
// (the Title column stays); search, a row's history, deleting rows,
// views everyone's and one's own; and the three sharing levels, each
// allowed what it may and refused the rest; deleting the table.
func TestTablesEveryFunction(t *testing.T) {
	e := newEnv(t)
	e.user("olu", false, "")
	ed := e.user("eda", false, "")
	rd := e.user("rae", false, "")
	oc, ec, rc := e.client(), e.client(), e.client()
	must(t, oc.signin("olu", pw), 200)
	must(t, ec.signin("eda", pw), 200)
	must(t, rc.signin("rae", pw), 200)

	sup := num(t, must(t, oc.do("POST", "/api/v1/tables", map[string]any{"title": "Suppliers"}), 201).body, "id")
	acme := num(t, obj(list(must(t, oc.do("POST", fmt.Sprintf("/api/v1/tables/%d/rows", sup), map[string]any{"rows": []any{map[string]any{"title": "Acme"}}}), 201), "rows")[0]), "id")
	tb := num(t, must(t, oc.do("POST", "/api/v1/tables", map[string]any{"title": "Inventory"}), 201).body, "id")
	base := fmt.Sprintf("/api/v1/tables/%d", tb)

	// Every kind the Add column dialog offers.
	kinds := []map[string]any{
		{"title": "Code", "kind": "text", "settings": map[string]any{"maxLength": 5}},
		{"title": "Notes", "kind": "note"},
		{"title": "Qty", "kind": "number", "settings": map[string]any{"min": 0}},
		{"title": "Price", "kind": "currency", "settings": map[string]any{"currency": "NGN"}},
		{"title": "Paid", "kind": "boolean"},
		{"title": "Due", "kind": "date"},
		{"title": "At", "kind": "datetime"},
		{"title": "Grade", "kind": "choice", "settings": map[string]any{"choices": []string{"A", "B"}}},
		{"title": "Tags", "kind": "multichoice", "settings": map[string]any{"choices": []string{"x", "y"}}},
		{"title": "Keeper", "kind": "person"},
		{"title": "Supplier", "kind": "lookup", "settings": map[string]any{"lookupListId": sup, "lookupColumn": "title"}},
		{"title": "Site", "kind": "url"},
		{"title": "Mail", "kind": "email"},
		{"title": "Phone", "kind": "phone"},
		{"title": "Stars", "kind": "rating"},
		{"title": "Double", "kind": "calculated", "settings": map[string]any{"formula": "[Qty] * 2", "resultKind": "number"}},
	}
	for _, k := range kinds {
		must(t, oc.do("POST", base+"/columns", k), 201)
	}
	good := map[string]any{"title": "Bolt", "code": "B1", "notes": "Long\ntext", "qty": 4, "price": 10.125, "paid": true, "due": "2026-12-31",
		"at": "2026-12-08T10:00:00+01:00", "grade": "A", "tags": []string{"y", "x"}, "keeper": ed.ID, "supplier": acme, "site": "https://example.com/a",
		"mail": "ada@example.com", "phone": "+234 801 234 5678", "stars": 5}
	row := obj(list(must(t, oc.do("POST", base+"/rows", map[string]any{"rows": []any{good}}), 201), "rows")[0])
	d := obj(row["data"])
	if d["double"] != float64(8) || d["price"] != 10.13 || d["at"] != "2026-12-08T09:00:00Z" || fmt.Sprint(d["tags"]) != "[y x]" ||
		d["keeper"] != float64(ed.ID) || d["supplier"] != float64(acme) || d["notes"] != "Long\ntext" {
		t.Fatalf("every kind kept: %v", d)
	}
	page := must(t, oc.do("GET", base+"/rows", nil), 200)
	if obj(obj(page.body["lookups"])["supplier"])[fmt.Sprint(acme)] != "Acme" || obj(page.body["people"])[fmt.Sprint(ed.ID)] == "" {
		t.Fatalf("names of people and looked-up rows: %v %v", page.body["people"], page.body["lookups"])
	}
	// A wrong value of each kind is refused, naming the column.
	for key, bad := range map[string]any{"code": "TOOLONG", "qty": "many", "price": "x", "paid": "yes", "due": "2026-13-01", "at": "tomorrow",
		"grade": "C", "tags": []string{"z"}, "keeper": 999999, "supplier": 999999, "site": "ftp://x", "mail": "not mail", "phone": "call me!",
		"stars": 6, "double": 3, "nope": 1} {
		if r := oc.do("POST", base+"/rows", map[string]any{"rows": []any{map[string]any{"title": "Bad", key: bad}}}); r.status != 422 {
			t.Errorf("a wrong %s (%v) taken: %d %s", key, bad, r.status, r.raw)
		}
	}
	if n := e.dbCount(`SELECT count(*) FROM tbl_rows WHERE table_id = $1`, tb); n != 1 {
		t.Fatalf("rows after the refusals: %d", n)
	}

	// Columns changed: renamed, a choice added, made required.
	_, grade := colKey(t, page, "Grade")
	must(t, oc.do("PUT", fmt.Sprintf("%s/columns/%d", base, grade), map[string]any{"title": "Mark", "settings": map[string]any{"choices": []string{"A", "B", "C"}}}), 200)
	must(t, oc.do("POST", base+"/rows", map[string]any{"rows": []any{map[string]any{"title": "Nut", "grade": "C", "qty": 1}}}), 201)
	_, code := colKey(t, page, "Code")
	must(t, oc.do("PUT", fmt.Sprintf("%s/columns/%d", base, code), map[string]any{"title": "Code", "required": true, "settings": map[string]any{"maxLength": 5}}), 200)
	if r := oc.do("POST", base+"/rows", map[string]any{"rows": []any{map[string]any{"title": "No code"}}}); r.status != 422 || r.code() != "item_required" {
		t.Fatalf("a required column left empty: %d %s", r.status, r.raw)
	}
	must(t, oc.do("PUT", fmt.Sprintf("%s/columns/%d", base, code), map[string]any{"title": "Code", "settings": map[string]any{"maxLength": 5}}), 200)
	// A column's kind is fixed: sent with a change, it is refused or left.
	oc.do("PUT", fmt.Sprintf("%s/columns/%d", base, grade), map[string]any{"title": "Mark", "kind": "number", "settings": map[string]any{"choices": []string{"A", "B", "C"}}})
	page = must(t, oc.do("GET", base+"/rows", nil), 200)
	for _, c := range list(page, "columns") {
		if obj(c)["title"] == "Mark" && obj(c)["kind"] != "choice" {
			t.Fatalf("a column's kind changed: %v", c)
		}
	}
	// Deleted: its values go; the Title column cannot be.
	notesKey, notes := colKey(t, page, "Notes")
	must(t, oc.do("DELETE", fmt.Sprintf("%s/columns/%d", base, notes), nil), 204)
	if n := e.dbCount(`SELECT count(*) FROM tbl_rows WHERE table_id = $1 AND data ? $2`, tb, notesKey); n != 0 {
		t.Fatalf("values of a deleted column: %d", n)
	}
	_, title := colKey(t, page, "Title")
	must(t, oc.do("DELETE", fmt.Sprintf("%s/columns/%d", base, title), nil), 409)

	// Search, a sort, a filter; a row's history; deleting rows.
	if got := tableRows(t, oc, tb, "&q=bolt"); len(got) != 1 || obj(got[0]["data"])["title"] != "Bolt" {
		t.Fatalf("search: %v", got)
	}
	if got := tableRows(t, oc, tb, "&sort="+url.QueryEscape(`[{"column":"qty"}]`)); obj(got[0]["data"])["title"] != "Nut" {
		t.Fatalf("sorted by Qty: %v", got)
	}
	ch := must(t, oc.do("PATCH", base+"/rows", map[string]any{"changes": []any{map[string]any{"id": row["id"], "version": row["version"], "data": map[string]any{"qty": 9}}}}), 200)
	if v := list(must(t, oc.do("GET", fmt.Sprintf("%s/rows/%v/versions", base, row["id"]), nil), 200), "versions"); len(v) != 1 || obj(obj(v[0])["data"])["qty"] != float64(4) {
		t.Fatalf("history: %v", v)
	}
	if obj(obj(list(ch, "rows")[0])["data"])["double"] != float64(18) {
		t.Fatalf("the calculated column after a change: %v", ch.body)
	}

	// Views: everyone's (full control), one's own (anyone who reads).
	shared := num(t, must(t, oc.do("POST", base+"/views", map[string]any{"title": "By qty", "sort": []any{map[string]any{"column": "qty", "desc": true}}}), 201).body, "id")
	must(t, oc.do("PUT", fmt.Sprintf("%s/views/%d", base, shared), map[string]any{"title": "Most first", "sort": []any{map[string]any{"column": "qty", "desc": true}}}), 200)

	// Sharing: Eda edits, Rae reads.
	grants := append(list(must(t, oc.do("GET", base+"/permissions", nil), 200), "grants"),
		map[string]any{"kind": "user", "id": ed.ID, "level": "edit"}, map[string]any{"kind": "user", "id": rd.ID, "level": "read"})
	must(t, oc.do("PUT", base+"/permissions", map[string]any{"grants": grants}), 200)
	rp := must(t, rc.do("GET", base+"/rows", nil), 200)
	if rp.body["canAdd"] != false || len(list(rp, "rows")) != 2 || obj(list(rp, "rows")[0])["canEdit"] != false {
		t.Fatalf("a reader's table: %v", rp.body)
	}
	mine := num(t, must(t, rc.do("POST", base+"/views", map[string]any{"title": "Rae's", "personal": true}), 201).body, "id")
	for _, v := range list(must(t, oc.do("GET", base+"/rows", nil), 200), "views") {
		if num(t, obj(v), "id") == mine {
			t.Fatal("the owner sees the reader's own view")
		}
	}
	seen := false
	for _, v := range list(rp, "views") {
		seen = seen || num(t, obj(v), "id") == shared
	}
	if !seen {
		t.Fatal("the reader does not see everyone's view")
	}
	// What a reader may not do.
	for _, r := range []struct {
		method, path string
		body         any
		want         int
	}{
		{"POST", base + "/rows", map[string]any{"rows": []any{map[string]any{"title": "x"}}}, 403},
		{"PATCH", base + "/rows", map[string]any{"changes": []any{map[string]any{"id": row["id"], "data": map[string]any{"qty": 1}}}}, 403},
		{"POST", base + "/rows/delete", map[string]any{"ids": []any{row["id"]}}, 403},
		{"POST", base + "/columns", map[string]any{"title": "Mine", "kind": "text"}, 403},
		{"POST", base + "/views", map[string]any{"title": "Everyone's"}, 403},
		{"GET", base + "/permissions", nil, 403},
		{"DELETE", base, nil, 403},
	} {
		if got := rc.do(r.method, r.path, r.body); got.status != r.want {
			t.Errorf("a reader's %s %s: %d, want %d: %s", r.method, r.path, got.status, r.want, got.raw)
		}
	}
	must(t, rc.do("GET", base+"/export", nil), 200)
	must(t, rc.do("DELETE", fmt.Sprintf("%s/views/%d", base, mine), nil), 204)
	// An editor works with rows, not with columns, sharing or the table.
	added := obj(list(must(t, ec.do("POST", base+"/rows", map[string]any{"rows": []any{map[string]any{"title": "Washer", "code": "W"}}}), 201), "rows")[0])
	must(t, ec.do("PATCH", base+"/rows", map[string]any{"changes": []any{map[string]any{"id": added["id"], "version": added["version"], "data": map[string]any{"qty": 3}}}}), 200)
	must(t, ec.do("POST", base+"/rows/delete", map[string]any{"ids": []any{added["id"]}}), 204)
	for _, r := range []struct {
		method, path string
		body         any
	}{
		{"POST", base + "/columns", map[string]any{"title": "Mine", "kind": "text"}},
		{"DELETE", fmt.Sprintf("%s/columns/%d", base, grade), nil},
		{"PUT", base + "/permissions", map[string]any{"grants": grants}},
		{"DELETE", fmt.Sprintf("%s/views/%d", base, shared), nil},
		{"DELETE", base, nil},
	} {
		if got := ec.do(r.method, r.path, r.body); got.status != 403 {
			t.Errorf("an editor's %s %s: %d: %s", r.method, r.path, got.status, got.raw)
		}
	}
	// The owner deletes a view, rows and the table; nobody reaches it.
	must(t, oc.do("DELETE", fmt.Sprintf("%s/views/%d", base, shared), nil), 204)
	must(t, oc.do("POST", base+"/rows/delete", map[string]any{"ids": []any{row["id"]}}), 204)
	if n := must(t, oc.do("GET", base, nil), 200).body["rows"]; n != float64(1) {
		t.Fatalf("rows after a delete: %v", n)
	}
	must(t, oc.do("DELETE", base, nil), 204)
	must(t, rc.do("GET", base+"/rows", nil), 404)
	must(t, ec.do("GET", base+"/rows", nil), 404)
}

// TestFormsRespondent: the Respondent column (the answers' table's first
// column) names a signed-in person by their display name (else their
// user name), a guest chosen to answer too, and nobody at all on a form
// anyone answers, even when the person filling it in is signed in: such
// an answer is made by nobody and recorded with no respondent. A name
// changed later stays as it was when the answer was given; an account
// deleted later leaves its answers and the name they were given under,
// while the row and the answer's record no longer point at it.
func TestFormsRespondent(t *testing.T) {
	e := newEnv(t)
	e.user("olu", false, "")
	ada := e.user("ada", false, "")
	e.setProfile("ada", "Ada Lovelace", "")
	bo := e.user("bo", false, "")
	gwen := e.user("gwen", false, "guest")
	e.setProfile("gwen", "Gwen Guest", "")
	oc, ac, bc, gc, anon := e.client(), e.client(), e.client(), e.client(), e.client()
	for c, n := range map[*client]string{oc: "olu", ac: "ada", bc: "bo", gc: "gwen"} {
		must(t, c.signin(n, pw), 200)
	}
	body := oneQuestion(map[string]any{"id": "a", "kind": "short", "title": "Colour"})
	id, token, table := makeForm(t, oc, "Poll", body, map[string]any{"state": "open", "audience": "signed_in"})
	base := fmt.Sprintf("/api/v1/forms/%d", id)
	send := func(c *client, colour string) {
		t.Helper()
		if st, _, page := c.formPost(t, token, map[string][]string{"q.a": {colour}}, nil); st != 303 {
			t.Fatalf("%s: %d %s", colour, st, page)
		}
	}
	send(ac, "red")  // display name
	send(bc, "blue") // no display name: the user name
	// A guest, once chosen.
	must(t, oc.do("PUT", base+"/settings", map[string]any{"state": "open", "audience": "people"}), 200)
	must(t, oc.do("PUT", base+"/people", map[string]any{"grants": []any{map[string]any{"kind": "user", "id": gwen.ID, "level": "read"}}}), 200)
	send(gc, "green")
	// Anyone with the link: nobody, a stranger or signed in.
	must(t, oc.do("PUT", base+"/settings", map[string]any{"state": "open", "audience": "anyone"}), 200)
	send(anon, "grey")
	send(ac, "white")

	who := map[string]map[string]any{}
	for _, r := range tableRows(t, oc, table, "") {
		who[obj(r["data"])["colour"].(string)] = r
	}
	for colour, want := range map[string]struct {
		name string
		by   int64
	}{"red": {"Ada Lovelace", ada.ID}, "blue": {"bo", bo.ID}, "green": {"Gwen Guest", gwen.ID}, "grey": {"", 0}, "white": {"", 0}} {
		r := who[colour]
		name, _ := obj(r["data"])["title"].(string)
		by, _ := r["createdBy"].(float64)
		if name != want.name || int64(by) != want.by {
			t.Errorf("%s: Respondent %q made by %v, want %q by %d", colour, name, r["createdBy"], want.name, want.by)
		}
	}
	if n := e.dbCount(`SELECT count(*) FROM form_answers WHERE form_id = $1 AND respondent_id IS NULL`, id); n != 2 {
		t.Fatalf("answers recorded with no respondent: %d, want 2 (the link's)", n)
	}

	// A name changed later: the answer keeps the one it was given under.
	e.setProfile("ada", "Ada King", "")
	if r := must(t, oc.do("GET", fmt.Sprintf("/api/v1/tables/%d/rows/%v", table, who["red"]["id"]), nil), 200); obj(r.body["data"])["title"] != "Ada Lovelace" {
		t.Fatalf("after a rename: %v", r.body["data"])
	}
	// An account deleted: its answers stay, under its name, made by nobody.
	if _, err := e.app.Users.Delete(context.Background(), audit.Actor{Name: "command line"}, ada.ID); err != nil {
		t.Fatal(err)
	}
	after := must(t, oc.do("GET", fmt.Sprintf("/api/v1/tables/%d/rows/%v", table, who["red"]["id"]), nil), 200)
	if obj(after.body["data"])["title"] != "Ada Lovelace" || after.body["createdBy"] != nil || obj(after.body["data"])["colour"] != "red" {
		t.Fatalf("the answer of a deleted account: %v", after.body)
	}
	if n := e.dbCount(`SELECT count(*) FROM form_answers WHERE form_id = $1 AND respondent_id IS NULL`, id); n != 3 {
		t.Fatalf("answers with no respondent after the account went: %d, want 3", n)
	}
	if sum := must(t, oc.do("GET", base+"/summary", nil), 200).body; sum["answers"] != float64(5) {
		t.Fatalf("the summary after the account went: %v", sum["answers"])
	}
}

// TestFormsAnswersWhileTableEdited: answers sent through a form's link
// while its owner works in the answers' table: a row typed in and edited
// over and over, rows added, a question's column deleted and a column of
// the same name made again, a column's choices changed, the rows sorted,
// and the form itself saved. Every answer is taken (none refused, none
// lost, none twice), every edit of the owner's stays as made, no value
// is ever kept under a key no column has, and the new column of the
// deleted one's name holds only what the owner typed in it (on the code
// before, an answer that read the columns before the delete wrote its
// value after it, under the dead key, where the new column showed it;
// and an answer sent while the form was saved came back "The form
// changed").
func TestFormsAnswersWhileTableEdited(t *testing.T) {
	e := newEnv(t)
	e.user("olu", false, "")
	owners := make([]*client, 5)
	for i := range owners {
		owners[i] = e.client()
		must(t, owners[i].signin("olu", pw), 200)
	}
	oc := owners[0]
	body := map[string]any{"sections": []any{map[string]any{"id": "s1", "questions": []any{
		map[string]any{"id": "name", "kind": "short", "title": "Name", "required": true},
		map[string]any{"id": "qty", "kind": "number", "title": "Qty"},
		map[string]any{"id": "size", "kind": "single", "title": "Size", "choices": []string{"S", "M", "L"}},
		map[string]any{"id": "comment", "kind": "short", "title": "Comment"},
	}}}}
	id, token, table := makeForm(t, oc, "Orders", body, map[string]any{"state": "open", "audience": "anyone"})
	tbase := fmt.Sprintf("/api/v1/tables/%d", table)
	must(t, oc.do("POST", tbase+"/columns", map[string]any{"title": "Remarks", "kind": "text"}), 201)
	page := must(t, oc.do("GET", tbase+"/rows", nil), 200)
	commentKey, comment := colKey(t, page, "Comment")
	_, size := colKey(t, page, "Size")
	nameKey, _ := colKey(t, page, "Name")
	direct := func(name string) map[string]any {
		return obj(list(must(t, oc.do("POST", tbase+"/rows", map[string]any{"rows": []any{map[string]any{nameKey: name, "remarks": "typed"}}}), 201), "rows")[0])
	}
	r0, r1 := direct("Direct"), direct("Typed")

	const answers = 25 // under a public link's 30 in ten minutes
	var mu sync.Mutex
	var problems []string
	fail := func(f string, a ...any) { mu.Lock(); problems = append(problems, fmt.Sprintf(f, a...)); mu.Unlock() }
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range answers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := e.client()
			<-start
			time.Sleep(time.Duration(i*15) * time.Millisecond)
			st, _, out := c.formPost(t, token, map[string][]string{"q.name": {fmt.Sprintf("A%02d", i)}, "q.qty": {fmt.Sprint(i)}, "q.size": {"S"},
				"q.comment": {fmt.Sprintf("c%02d", i)}}, nil)
			if st != 303 {
				fail("answer %d: %d %s", i, st, formError(out))
			}
		}()
	}
	// The owner, in four tabs at once.
	lastRemark := ""
	wg.Add(4)
	go func() { // a row edited over and over, each over the version read
		defer wg.Done()
		<-start
		version := r0["version"]
		for k := range 20 {
			lastRemark = fmt.Sprintf("edit %d", k)
			r := owners[1].do("PATCH", tbase+"/rows", map[string]any{"changes": []any{map[string]any{"id": r0["id"], "version": version, "data": map[string]any{"remarks": lastRemark}}}})
			if r.status != 200 {
				fail("edit %d: %d %s", k, r.status, r.raw)
				return
			}
			version = obj(list(r, "rows")[0])["version"]
		}
	}()
	go func() { // rows typed in
		defer wg.Done()
		<-start
		for k := range 10 {
			if r := owners[2].do("POST", tbase+"/rows", map[string]any{"rows": []any{map[string]any{nameKey: fmt.Sprintf("D%02d", k)}}}); r.status != 201 {
				fail("row %d: %d %s", k, r.status, r.raw)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	go func() { // choices changed back and forth; the rows sorted
		defer wg.Done()
		<-start
		for k := range 10 {
			choices := []string{"S", "M", "L"}
			if k%2 == 0 {
				choices = append(choices, "XL")
			}
			if r := owners[4].do("PUT", fmt.Sprintf("%s/columns/%d", tbase, size), map[string]any{"title": "Size", "settings": map[string]any{"choices": choices}}); r.status != 200 {
				fail("choices %d: %d %s", k, r.status, r.raw)
			}
			if r := owners[4].do("GET", tbase+"/rows?sort="+url.QueryEscape(`[{"column":"qty","desc":true}]`), nil); r.status != 200 {
				fail("sorted: %d", r.status)
			}
			time.Sleep(30 * time.Millisecond)
		}
	}()
	go func() { // the form saved while answers come in; then the
		// question's column deleted in Tables and one of its name made
		// again, typed into by the owner (after the saves: a save makes
		// a question's lost column again, under the next free name)
		defer wg.Done()
		<-start
		for k := range 3 {
			f := owners[3].do("GET", fmt.Sprintf("/api/v1/forms/%d", id), nil)
			if r := owners[3].do("PUT", fmt.Sprintf("/api/v1/forms/%d", id), map[string]any{"version": f.body["version"], "title": "Orders",
				"description": fmt.Sprintf("Round %d", k), "body": f.body["body"]}); r.status != 200 {
				fail("form save %d: %d %s", k, r.status, r.raw)
			}
			time.Sleep(50 * time.Millisecond)
		}
		if r := owners[3].do("DELETE", fmt.Sprintf("%s/columns/%d", tbase, comment), nil); r.status != 204 {
			fail("delete Comment: %d %s", r.status, r.raw)
			return
		}
		r := owners[3].do("POST", tbase+"/columns", map[string]any{"title": "Comment", "kind": "text"})
		if r.status != 201 || r.body["key"] != commentKey {
			fail("Comment again: %d %s", r.status, r.raw)
			return
		}
		if r := owners[3].do("PATCH", tbase+"/rows", map[string]any{"changes": []any{map[string]any{"id": r1["id"], "data": map[string]any{commentKey: "typed"}}}}); r.status != 200 {
			fail("typed into Comment: %d %s", r.status, r.raw)
		}
	}()
	close(start)
	wg.Wait()
	for _, p := range problems {
		t.Error(p)
	}
	if t.Failed() {
		t.FailNow()
	}

	page = must(t, oc.do("GET", tbase+"/rows?limit=500", nil), 200)
	qtyKey, _ := colKey(t, page, "Qty")
	sizeKey, _ := colKey(t, page, "Size")
	byName := map[string][]map[string]any{}
	for _, r := range list(page, "rows") {
		d := obj(obj(r)["data"])
		n, _ := d[nameKey].(string)
		byName[n] = append(byName[n], d)
	}
	for i := range answers {
		got := byName[fmt.Sprintf("A%02d", i)]
		if len(got) != 1 || got[0][qtyKey] != float64(i) || got[0][sizeKey] != "S" {
			t.Errorf("answer %d: %v", i, got)
		}
	}
	for k := range 10 {
		if len(byName[fmt.Sprintf("D%02d", k)]) != 1 {
			t.Errorf("typed row %d: %v", k, byName[fmt.Sprintf("D%02d", k)])
		}
	}
	if got := byName["Direct"]; len(got) != 1 || got[0]["remarks"] != lastRemark {
		t.Fatalf("the row the owner edited: %v (last edit %q)", got, lastRemark)
	}
	if got := byName["Typed"]; len(got) != 1 || got[0][commentKey] != "typed" || got[0]["remarks"] != "typed" {
		t.Fatalf("the row typed into the new Comment column: %v", got)
	}
	if n := len(list(page, "rows")); n != answers+12 {
		t.Fatalf("rows: %d, want %d", n, answers+12)
	}
	if n := e.dbCount(`SELECT count(*) FROM form_answers WHERE form_id = $1`, id); n != answers {
		t.Fatalf("answers recorded: %d", n)
	}
	if n := e.dbCount(`SELECT count(*) FROM tbl_rows r, jsonb_object_keys(r.data) k WHERE r.table_id = $1
		AND k NOT IN (SELECT key FROM tbl_columns WHERE table_id = $1)`, table); n != 0 {
		t.Fatalf("values under keys no column has: %d", n)
	}
	if n := e.dbCount(`SELECT count(*) FROM tbl_rows WHERE table_id = $1 AND data ? $2`, table, commentKey); n != 1 {
		t.Fatalf("values in the new Comment column: %d, want the one typed", n)
	}
}

// TestFormsKeepTableValues: values typed into a form's answers' table,
// outside the form (a row of one's own, a value corrected in an answer,
// a column the form does not ask), are kept; the form's summary and a
// quiz's scores count them as answers; saving the form again (a question
// renamed, one added, one taken out, a kind changed) leaves them as they
// are; a person changing their own answer through the form changes only
// what the form asks, never a column of the owner's.
func TestFormsKeepTableValues(t *testing.T) {
	e := newEnv(t)
	e.user("olu", false, "")
	e.user("ada", false, "")
	oc, ac := e.client(), e.client()
	must(t, oc.signin("olu", pw), 200)
	must(t, ac.signin("ada", pw), 200)
	questions := []any{
		map[string]any{"id": "cap", "kind": "single", "title": "Capital of Ghana", "choices": []string{"Accra", "Kumasi"}, "correct": []string{"Accra"}, "points": 2},
		map[string]any{"id": "age", "kind": "number", "title": "Age"},
		map[string]any{"id": "why", "kind": "short", "title": "Why"},
	}
	id, base, token, table := formMade(t, oc, "Quiz", map[string]any{"sections": []any{map[string]any{"id": "s1", "questions": questions}}},
		map[string]any{"state": "open", "audience": "signed_in", "allowEdit": true, "quiz": true, "showScore": "now"})
	tbase := fmt.Sprintf("/api/v1/tables/%d", table)
	page := must(t, oc.do("GET", tbase+"/rows", nil), 200)
	capKey, _ := colKey(t, page, "Capital of Ghana")
	ageKey, _ := colKey(t, page, "Age")
	whyKey, _ := colKey(t, page, "Why")
	must(t, oc.do("POST", tbase+"/columns", map[string]any{"title": "Checked", "kind": "boolean"}), 201)

	// Ada answers wrongly; the owner types a paper answer in and corrects
	// a value of Ada's, and ticks a column of their own on her row.
	if st, _, out := ac.formPost(t, token, map[string][]string{"q.cap": {"Kumasi"}, "q.age": {"30"}, "q.why": {"guess"}}, nil); st != 303 {
		t.Fatalf("Ada's answer: %d %s", st, out)
	}
	ada := tableRows(t, oc, table, "")[0]
	paper := obj(list(must(t, oc.do("POST", tbase+"/rows", map[string]any{"rows": []any{map[string]any{"title": "Paper", capKey: "Accra", ageKey: 50}}}), 201), "rows")[0])
	must(t, oc.do("PATCH", tbase+"/rows", map[string]any{"changes": []any{map[string]any{"id": ada["id"], "version": ada["version"], "data": map[string]any{ageKey: 31, "checked": true}}}}), 200)

	sum := must(t, oc.do("GET", base+"/summary", nil), 200).body
	qs := list(resp{body: sum}, "questions")
	if sum["answers"] != float64(2) || fmt.Sprint(obj(qs[0])["counts"]) != "[map[n:1 value:Accra] map[n:1 value:Kumasi]]" ||
		obj(qs[1])["mean"] != float64(40.5) || obj(qs[0])["right"] != float64(1) {
		t.Fatalf("the summary with typed values: %v", sum)
	}
	// One answer through the form; the typed row is no answer's record.
	if n := e.dbCount(`SELECT count(*) FROM form_answers WHERE form_id = $1`, id); n != 1 {
		t.Fatalf("answers recorded: %d", n)
	}
	quiz := obj(sum["quiz"])
	if quiz["scored"] != float64(2) || fmt.Sprint(quiz["counts"]) != "[map[n:1 value:0] map[n:1 value:2]]" {
		t.Fatalf("the scores with a typed row: %v", quiz)
	}

	// The form saved again: a question renamed, one added, one taken out,
	// one's kind changed (its column has values: a new one is made).
	f := must(t, oc.do("GET", base, nil), 200).body
	sec := obj(obj(f["body"])["sections"].([]any)[0])
	qq := sec["questions"].([]any)
	obj(qq[0])["title"] = "Capital city of Ghana"
	obj(qq[1])["kind"] = "short"
	sec["questions"] = []any{qq[0], qq[1], map[string]any{"id": "new", "kind": "short", "title": "Town"}}
	must(t, oc.do("PUT", base, map[string]any{"version": f["version"], "title": "Quiz", "body": f["body"]}), 200)
	after := map[float64]map[string]any{}
	for _, r := range tableRows(t, oc, table, "") {
		after[r["id"].(float64)] = obj(r["data"])
	}
	a, p := after[ada["id"].(float64)], after[paper["id"].(float64)]
	if a[capKey] != "Kumasi" || a[ageKey] != float64(31) || a[whyKey] != "guess" || a["checked"] != true ||
		p[capKey] != "Accra" || p[ageKey] != float64(50) || p["title"] != "Paper" {
		t.Fatalf("typed values after the form was saved: ada %v, paper %v", a, p)
	}

	// Ada changes her answer through the form: the owner's column stays.
	row := int64(ada["id"].(float64))
	if st, _, out := ac.formPost(t, token, map[string][]string{"edit": {fmt.Sprint(row)}, "q.cap": {"Accra"}, "q.age": {"thirty-two"}}, nil); st != 303 {
		t.Fatalf("Ada's change: %d %s", st, out)
	}
	got := obj(must(t, oc.do("GET", fmt.Sprintf("%s/rows/%d", tbase, row), nil), 200).body["data"])
	if got[capKey] != "Accra" || got["checked"] != true || got["title"] != "ada" || got[ageKey] != float64(31) || got[whyKey] != "guess" {
		t.Fatalf("after Ada's change: %v", got)
	}
}

// TestTablesLiveEvents: a tab showing a table (Watch) hears of a form's
// answer, of another person's edit and of a column deleted, as a
// "tables" event naming the table; someone who cannot read the table
// cannot watch it.
func TestTablesLiveEvents(t *testing.T) {
	e := newEnv(t)
	e.user("olu", false, "")
	e.user("stan", false, "")
	oc, other, sc, anon := e.client(), e.client(), e.client(), e.client()
	must(t, oc.signin("olu", pw), 200)
	must(t, other.signin("olu", pw), 200)
	must(t, sc.signin("stan", pw), 200)
	_, token, table := makeForm(t, oc, "Live", oneQuestion(map[string]any{"id": "a", "kind": "short", "title": "Word"}),
		map[string]any{"state": "open", "audience": "anyone"})
	tbase := fmt.Sprintf("/api/v1/tables/%d", table)
	lines, stop := openStream(t, oc)
	defer stop()
	waitFor(t, lines, "hello")
	must(t, oc.do("POST", tbase+"/watch", nil), 204)
	must(t, sc.do("POST", tbase+"/watch", nil), 404)
	want := fmt.Sprintf(`"table":%d}`, table)

	if st, _, _ := anon.formPost(t, token, map[string][]string{"q.a": {"hi"}}, nil); st != 303 {
		t.Fatalf("an answer: %d", st)
	}
	waitFor(t, lines, want)
	rows := tableRows(t, other, table, "")
	must(t, other.do("PATCH", tbase+"/rows", map[string]any{"changes": []any{map[string]any{"id": rows[0]["id"], "version": rows[0]["version"], "data": map[string]any{"title": "x"}}}}), 200)
	waitFor(t, lines, want)
	col := num(t, must(t, other.do("POST", tbase+"/columns", map[string]any{"title": "Extra", "kind": "text"}), 201).body, "id")
	waitFor(t, lines, want)
	must(t, other.do("DELETE", fmt.Sprintf("%s/columns/%d", tbase, col), nil), 204)
	waitFor(t, lines, want)
}

// formError is what a fill page sent back says went wrong: its alert's
// text (the page starts with the whole form, so the first bytes say
// nothing), or the page's start when it has none.
func formError(page string) string {
	if _, rest, ok := strings.Cut(page, `id="form-error">`); ok {
		msg, _, _ := strings.Cut(rest, "</div>")
		return html.UnescapeString(msg)
	}
	return fmt.Sprintf("%.300s", page)
}
