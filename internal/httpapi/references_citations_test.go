package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
)

// The panel fetches its own tree and can keep asking for the next page
// long after it opened. Each request must check current team membership.
func TestReferencesCitationPanel(t *testing.T) {
	w := newRefWorld(t)
	const tree = "/api/v1/references/tree"
	base := fmt.Sprintf("/api/v1/references/libraries/%d", w.team)
	first := w.record(t, w.dan, w.team, "First report")
	second := w.record(t, w.dan, w.team, "Second report")
	coll := num(t, must(t, w.dan.do("POST", base+"/collections", map[string]string{"name": "Reports"}), 201).body, "id")
	must(t, w.dan.do("POST", base+"/batch", map[string]any{"ids": []int64{second}, "addTo": coll}), 204)
	libraries := func(c *client) []any { return must(t, c.do("GET", tree, nil), 200).body["libraries"].([]any) }
	if got := libraries(w.carol); len(got) != 1 {
		t.Fatalf("unrelated account saw libraries %v", got)
	}
	libs := libraries(w.gus)
	if len(libs) != 2 {
		t.Fatalf("guest libraries %v", libs)
	}
	team := libs[1].(map[string]any)
	if num(t, team, "id") != w.team || team["can"] != "read" || num(t, team, "items") != 2 || team["tags"] != nil {
		t.Fatalf("guest team %v", team)
	}
	groups := team["collections"].([]any)
	if len(groups) != 1 || num(t, groups[0].(map[string]any), "id") != coll || num(t, groups[0].(map[string]any), "items") != 1 {
		t.Fatalf("collection counts %v", groups)
	}
	page := base + "/page?limit=1"
	check := func(suffix string, total, id int64) {
		t.Helper()
		body := must(t, w.gus.do("GET", page+suffix, nil), 200).body
		items := body["items"].([]any)
		if num(t, body, "total") != total || len(items) != 1 {
			t.Fatalf("page %q: %v", suffix, body)
		}
		row := items[0].(map[string]any)
		if num(t, row, "id") != id || num(t, row, "year") != 0 || row["doi"] != "" || row["pmid"] != "" || row["container"] != "" || row["authors"] != "" || len(row) != 7 {
			t.Fatalf("panel row %v", row)
		}
	}
	check("", 2, second)
	check("&offset=1", 2, first)
	check("&unfiled=true", 1, first)
	check("&collection="+itoa(coll)+"&q=second&quick=true", 1, second)
	must(t, w.dan.do("POST", base+"/trash", map[string]any{"ids": []int64{second}}), 204)
	check("", 1, first)
	end := must(t, w.gus.do("GET", page+"&offset=1", nil), 200).body
	if num(t, end, "total") != 1 || len(end["items"].([]any)) != 0 {
		t.Fatalf("past end after deletion %v", end)
	}
	for _, query := range []string{"limit=101", "limit=-1", "offset=-1", "offset=2147483648", "collection=-1"} {
		must(t, w.gus.do("GET", base+"/page?"+query, nil), 422)
	}
	must(t, w.dan.do("DELETE", fmt.Sprintf("/api/v1/teams/%d/members/%d", num(t, team, "team"), w.ids["gus"]), nil), 204)
	must(t, w.gus.do("GET", page+"&offset=1", nil), 404)
	if got := libraries(w.gus); len(got) != 1 {
		t.Fatalf("former guest saw libraries %v", got)
	}
}

// A single import gives every row the same timestamp. The id tie-breaker
// and the API's default page size must survive across Show more calls.
func TestReferencesCitationPageBoundaries(t *testing.T) {
	w := newRefWorld(t)
	base := fmt.Sprintf("/api/v1/references/libraries/%d", w.mine)
	var ris strings.Builder
	for i := 0; i < 105; i++ {
		fmt.Fprintf(&ris, "TY  - BOOK\nTI  - Study number %03d\nER  -\n\n", i)
	}
	saved := must(t, w.dan.do("POST", base+"/import?name=studies.ris&copies=true", []byte(ris.String())), 200).body
	if num(t, saved, "added") != 105 {
		t.Fatalf("imported %v records", saved["added"])
	}
	list := must(t, w.dan.do("GET", base+"/items", nil), 200).body["items"].([]any)
	if len(list) != 105 {
		t.Fatalf("library size %d", len(list))
	}
	for _, offset := range []int{0, 50, 100, 105, 999} {
		req := base + "/page"
		if offset > 0 {
			req += fmt.Sprintf("?offset=%d", offset)
		}
		got := must(t, w.dan.do("GET", req, nil), 200).body
		rows := got["items"].([]any)
		if num(t, got, "total") != 105 || len(rows) != max(0, min(50, 105-offset)) {
			t.Fatalf("offset %d had %d of %v", offset, len(rows), got["total"])
		}
		for i, r := range rows {
			if num(t, r.(map[string]any), "id") != num(t, list[offset+i].(map[string]any), "id") {
				t.Fatalf("offset %d row %d out of order", offset, i)
			}
		}
	}
}
