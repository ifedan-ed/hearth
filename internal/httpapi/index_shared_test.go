package httpapi_test

import (
	"net/url"
	"strings"
	"testing"

	"hearth/internal/files"
)

// TestIndexSharedNotAdded: what is shared with someone and not yet in
// their files is found by the content index as Google Drive finds it,
// marked shared, opened at its own place without adding it; nobody else
// finds it; taken back, it is gone from the next search
// (docs/plans/sharing-and-sites.md, "Found before it is added").
func TestIndexSharedNotAdded(t *testing.T) {
	e, _, _ := indexEnv(t)
	e.user("alice", false, "user")
	bobU := e.user("bob", false, "user")
	e.user("cy", false, "user")
	al, bo, cy := e.client(), e.client(), e.client()
	must(t, al.signin("alice", pw), 200)
	must(t, bo.signin("bob", pw), 200)
	must(t, cy.signin("cy", pw), 200)
	// Bob adds shares by hand, so Lab waits under Shared (placed at
	// once, it would be in his files).
	must(t, bo.do("PUT", "/api/v1/me/share-settings", map[string]any{"addManually": true}), 200)
	must(t, al.putBytes("/Lab/assay.txt", []byte("The fluorimetry assay protocol for the cohort.")), 200)
	settle(t, e)

	sh := must(t, al.do("POST", "/api/v1/shares", map[string]any{"path": "/Lab", "type": "user", "withId": bobU.ID, "permissions": 1}), 201)
	id := int64(sh.body["id"].(float64))
	want := "/" + files.PendingPoint(id, "Lab") + "/assay.txt"
	r := search(t, bo, "fluorimetry")
	if p := hitPaths(r); len(p) != 1 || p[0] != want {
		t.Fatalf("not added: %s", r.raw)
	}
	h := r.body["hits"].([]any)[0].(map[string]any)
	if h["shared"] != true || !strings.HasPrefix(h["link"].(string), "/files/all/") {
		t.Fatalf("hit: %v", h)
	}
	// Opens without adding it; bob's top is unchanged.
	must(t, bo.do("GET", "/api/v1/files/content?path="+url.QueryEscape(want), nil), 200)
	top := must(t, bo.do("GET", "/api/v1/files/list?path=/", nil), 200)
	if strings.Contains(string(top.raw), "Lab") {
		t.Fatalf("added to bob's files: %s", top.raw)
	}
	// Recent and name search carry the mark too.
	rec := must(t, bo.do("GET", "/api/v1/files/recent?limit=10", nil), 200)
	if !strings.Contains(string(rec.raw), `"notInMyFiles":true`) {
		t.Fatalf("recent: %s", rec.raw)
	}
	// Nobody else finds it.
	if p := hitPaths(search(t, cy, "fluorimetry")); len(p) != 0 {
		t.Fatalf("cy found it: %v", p)
	}
	// Taken back: gone at once.
	must(t, al.do("DELETE", "/api/v1/shares/"+itoa(id), nil), 204)
	if p := hitPaths(search(t, bo, "fluorimetry")); len(p) != 0 {
		t.Fatalf("revoked, still found: %v", p)
	}
	must(t, bo.do("GET", "/api/v1/files/content?path="+url.QueryEscape(want), nil), 404)
}
