package httpapi_test

import "testing"

// The version visible immediately before requiring approval stays visible.
// Re-enabling approval must not restore a superseded approval from an
// earlier cycle or leave reviewers able to settle its outstanding requests.
func TestSpaceLibraryApprovalToggle(t *testing.T) {
	w := newSpaceWorld(t)
	ctx := t.Context()
	w.e.app.Files.SetPreviewer(&fakePreviewer{})
	lib := num(t, must(t, w.owner.do("POST", w.base+"/libraries", map[string]any{"title": "Forms", "contentApproval": true}), 201).body, "id")
	base := w.base + "/libraries/" + itoa(lib)
	const path = "/form.txt"
	put := func(who *client, text string) int64 {
		t.Helper()
		return num(t, must(t, who.do("PUT", base+"/content?path="+path, []byte(text)), 200).body, "id")
	}
	check := func(want string) {
		t.Helper()
		for _, pair := range [][2]string{{"content", want}, {"preview", "PNG:" + want}} {
			r := must(t, w.visitor.do("GET", base+"/"+pair[0]+"?path="+path, nil), 200)
			if string(r.raw) != pair[1] {
				t.Fatalf("%s read %q, want %q", pair[0], r.raw, pair[1])
			}
		}
	}
	mode := func(on bool) {
		t.Helper()
		must(t, w.owner.do("PUT", base, map[string]any{"title": "Forms", "contentApproval": on}), 200)
	}
	id := put(w.owner, "first")
	check("first")
	mode(false)
	if put(w.member, "visible while off") != id {
		t.Fatal("file identity changed")
	}
	check("visible while off")
	mode(true)
	check("visible while off")
	put(w.member, "needs review")
	check("visible while off")
	mode(true)
	check("visible while off")
	var request int64
	err := w.e.app.Pool.QueryRow(ctx, "SELECT id FROM space_approvals WHERE target='file' AND target_id=$1 AND purpose='content' AND status='pending'", id).Scan(&request)
	if err != nil {
		t.Fatal(err)
	}
	mode(false)
	check("needs review")
	put(w.member, "current revision")
	mode(true)
	check("current revision")
	var status string
	if err := w.e.app.Pool.QueryRow(ctx, "SELECT status FROM space_approvals WHERE id=$1", request).Scan(&status); err != nil || status != "cancelled" {
		t.Fatalf("old approval = %q, %v", status, err)
	}
	put(w.member, "next draft")
	check("current revision")
}
