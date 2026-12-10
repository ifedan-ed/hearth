package httpapi_test

import (
	"strconv"
	"strings"
	"testing"
)

// TestSyncBatchRights (the review of sync-batch, 2026-12-10, N6): every item
// of a batch is judged by the rights of the device's person, as alone.
// Another person's folder and file are not reachable through a batch, and
// a read-only share refuses writes through a batch as alone.
func TestSyncBatchRights(t *testing.T) {
	e, b, dan, root := syncHome(t)
	eveUser := e.user("eve", false, "user")
	eb := e.client()
	must(t, eb.signin("eve", pw), 200)
	eve := connectDevice(t, e, eb, "Eve's laptop")

	f := entryOfResp(t, must(t, dan.create(root, "secret.txt", []byte("dan's")), 201))

	// Eve, by ids she learnt somehow: a create in dan's root, a replace
	// of dan's file, and a read of it.
	res := results(t, must(t, eve.batchUp(batchBody(
		batchCreate(root, "planted.txt", []byte("eve's")),
		batchReplace(f.id, f.etag, []byte("eve's")),
	)), 200))
	for i, r := range res {
		if st := r["status"].(float64); st < 400 {
			t.Fatalf("item %d of eve's batch was done: %v", i, r)
		}
		t.Logf("eve's item %d: %v %v", i, r["status"], r["code"])
	}
	items, _ := eve.batchRead(t, f)
	if items[0].line["status"] == 200.0 || len(items[0].body) != 0 {
		t.Fatalf("eve read dan's file: %v %q", items[0].line, items[0].body)
	}
	t.Logf("eve's read: %v %v", items[0].line["status"], items[0].line["code"])
	if got := dan.content(t, f); string(got) != "dan's" {
		t.Fatalf("dan's file is now %q", got)
	}
	tree := must(t, dan.do("GET", "/api/v1/sync/tree?mount=home&limit=1000", nil), 200)
	if strings.Contains(string(tree.raw), "planted.txt") {
		t.Fatalf("a file was planted in dan's home: %s", tree.raw)
	}

	// A read-only share of dan's (read only: permissions 1) placed in
	// eve's home: a batch replace and a batch create there are refused.
	ro := must(t, dan.do("POST", "/api/v1/sync/folders", map[string]string{"parent": root, "name": "RO"}), 201)
	roID := ro.body["entry"].(map[string]any)["id"].(string)
	in := entryOfResp(t, must(t, dan.create(roID, "in.txt", []byte("kept")), 201))
	sh := must(t, b.do("POST", "/api/v1/shares", map[string]any{"path": "/RO", "type": "user", "withId": eveUser.ID, "permissions": 1}), 201)
	must(t, eb.do("POST", "/api/v1/shares/"+strconv.FormatInt(int64(sh.body["id"].(float64)), 10)+"/place", nil), 200)
	var mount, shareRoot string
	for _, m := range must(t, eve.do("GET", "/api/v1/sync/mounts", nil), 200).body["mounts"].([]any) {
		if mm := m.(map[string]any); mm["kind"] == "share" {
			mount, shareRoot = mm["id"].(string), mm["root"].(string)
		}
	}
	if mount == "" {
		t.Fatal("no share mount for eve")
	}
	stree := must(t, eve.do("GET", "/api/v1/sync/tree?mount="+mount+"&limit=1000", nil), 200)
	inID, inEtag := "", ""
	for _, x := range stree.body["entries"].([]any) {
		if en := x.(map[string]any); en["name"] == "in.txt" {
			inID, inEtag = en["id"].(string), en["etag"].(string)
		}
	}
	if inID == "" {
		t.Fatalf("eve does not see in.txt: %s", stree.raw)
	}
	res = results(t, must(t, eve.batchUp(batchBody(
		batchReplace(inID, inEtag, []byte("eve wrote")),
		batchCreate(shareRoot, "new.txt", []byte("eve made")),
	)), 200))
	for i, r := range res {
		if st := r["status"].(float64); st < 400 {
			t.Fatalf("item %d in a read-only share was done: %v", i, r)
		}
		t.Logf("read-only share item %d: %v %v", i, r["status"], r["code"])
	}
	if got := dan.content(t, in); string(got) != "kept" {
		t.Fatalf("the read-only file is now %q", got)
	}
}
