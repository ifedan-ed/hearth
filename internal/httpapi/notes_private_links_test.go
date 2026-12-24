package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
)

// privateLinkWorld is Dan's notebook Team, shared with Eve to edit, whose
// page Plan links [[Budget]], a page of his private notebook.
func privateLinkWorld(t *testing.T) (w *notesWorld, nb, sec int64, plan, budget string) {
	t.Helper()
	w = newNotesWorld(t)
	_, private := w.notebook(t, w.dan, "HR confidential")
	budget = w.page(t, w.dan, private, "Budget")["id"].(string)
	nb, sec = w.notebook(t, w.dan, "Team")
	p := w.page(t, w.dan, sec, "Plan")
	plan = p["id"].(string)
	must(t, w.dan.do("PUT", "/api/v1/notes/pages/"+plan, map[string]any{"doc": map[string]any{"type": "doc", "content": []any{
		map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": "Budget",
			"marks": []any{map[string]any{"type": "link", "attrs": map[string]any{"href": "wiki:Budget"}}}}}}}}}), 200)
	shareTo(t, w.dan, map[string]any{"path": "/Notebooks/Team", "type": "user", "withId": w.eveID, "permissions": 31})
	return w, nb, sec, plan, budget
}

// A name that is a private page's answers as one that is nobody's.
func TestNotesResolveHidesPrivatePages(t *testing.T) {
	w, _, _, plan, budget := privateLinkWorld(t)
	resolve := func(c *client, name string) string {
		t.Helper()
		return must(t, c.do("GET", "/api/v1/notes/pages/"+plan+"/resolve?target="+name, nil), 200).body["id"].(string)
	}
	if got := resolve(w.dan, "Budget"); got != budget {
		t.Fatalf("Dan's own page: %q, want %q", got, budget)
	}
	if there, not := resolve(w.eve, "Budget"), resolve(w.eve, "Nothing"); there != "" || not != "" {
		t.Fatalf("a private page %q, no page %q", there, not)
	}
}

// Merging a section writes links anew only by names the one merging may
// see: never a private page's path into a page others read.
func TestNotesMergeKeepsPrivateNames(t *testing.T) {
	w, nb, sec, _, _ := privateLinkWorld(t)
	other := num(t, must(t, w.dan.do("POST", fmt.Sprintf("/api/v1/notes/notebooks/%d/sections", nb), map[string]string{"name": "Other"}), 201).body, "id")
	w.page(t, w.eve, other, "Budget")
	must(t, w.eve.do("POST", fmt.Sprintf("/api/v1/notes/sections/%d/merge", other), map[string]any{"into": sec}), 200)
	var path string
	if err := w.e.app.Pool.QueryRow(t.Context(), `SELECT path FROM fs_entries WHERE name = 'Plan.md'`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	if text := fileText(t, w.dan, "/"+path); strings.Contains(text, "HR confidential") || !strings.Contains(text, "[[Budget]]") {
		t.Fatalf("the shared page now reads:\n%s", text)
	}
}
