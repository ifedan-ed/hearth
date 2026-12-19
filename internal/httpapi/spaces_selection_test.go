package httpapi_test

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/spaces"
)

// Moving away the selected document and uploading another under its old
// name must not retarget a viewer, download, conversion or cached preview.
func TestSpaceLibrarySelection(t *testing.T) {
	w := newSpaceWorld(t)
	previewer := &fakePreviewer{}
	w.e.app.Files.SetPreviewer(previewer)
	lib := num(t, obj(list(must(t, w.owner.do("GET", w.base+"/contents", nil), 200), "libraries")[0]), "id")
	base := w.base + "/libraries/" + itoa(lib)
	create := func(body string) string {
		r := must(t, w.member.do("PUT", base+"/content?path=/paper.txt", []byte(body)), 200)
		return itoa(num(t, r.body, "id"))
	}
	first := create("first")
	read := func(op, id string, status int) resp {
		t.Helper()
		return must(t, w.visitor.do("GET", base+"/"+op+"&expectedFileId="+id, nil), status)
	}
	for i := 0; i < 2; i++ {
		if got := read("preview?path=/paper.txt", first, 200); string(got.raw) != "PNG:first" {
			t.Fatalf("thumbnail %q", got.raw)
		}
	}
	if previewer.calls != 1 {
		t.Fatalf("thumbnail generated %d times", previewer.calls)
	}
	must(t, w.member.do("POST", base+"/move", map[string]any{"from": "/paper.txt", "to": "/filed.txt"}), 200)
	second := create("second")
	if second == first {
		t.Fatal("the replacement reused the original identity")
	}
	for _, op := range []string{"doc?path=/paper.txt", "content?path=/paper.txt", "content?path=/paper.txt&download=true", "content?path=/paper.txt&asPdf=true", "preview?path=/paper.txt"} {
		read(op, first, 404)
	}
	if previewer.calls != 1 {
		t.Fatal("rendered a file before checking the selection")
	}
	if got := read("content?path=/filed.txt", first, 200); string(got.raw) != "first" {
		t.Fatalf("original %q", got.raw)
	}
	if got := read("content?path=/paper.txt", second, 200); string(got.raw) != "second" {
		t.Fatalf("replacement %q", got.raw)
	}
	if got := read("preview?path=/paper.txt", second, 200); string(got.raw) != "PNG:second" {
		t.Fatalf("replacement thumbnail %q", got.raw)
	}
	must(t, w.stranger.do("GET", base+"/content?path=/paper.txt&expectedFileId="+second, nil), 404)
	// A path copied by an older client still resolves.
	must(t, w.visitor.do("GET", base+"/content?path=/paper.txt", nil), 200)
}

// A name in a confirmation prompt may have changed hands by the time the
// editor confirms. The condition belongs on the held file, including for
// moves within the same folder and replacement without a change of ID.
func TestSpaceLibrarySelectedChange(t *testing.T) {
	w := newSpaceWorld(t)
	lib := num(t, obj(list(must(t, w.owner.do("GET", w.base+"/contents", nil), 200), "libraries")[0]), "id")
	base := w.base + "/libraries/" + itoa(lib)
	content := base + "/content?path=/paper.txt"
	upload := func(body string) (int64, string) {
		t.Helper()
		d := must(t, w.member.do("PUT", content, []byte(body)), 200)
		tag, _ := d.body["reviewEtag"].(string)
		if tag == "" {
			t.Fatal("missing revision")
		}
		return num(t, d.body, "id"), tag
	}
	move := func(id int64, tag string, status int) {
		t.Helper()
		must(t, w.member.do("POST", base+"/move", map[string]any{
			"from": "/paper.txt", "to": "/filed.txt", "expectedFileId": id, "expectedEtag": tag,
		}), status)
	}
	remove := func(id int64, tag string, status int) {
		t.Helper()
		must(t, w.member.do("DELETE", content+"&expectedFileId="+itoa(id)+"&expectedEtag="+url.QueryEscape(tag), nil), status)
	}
	id, old := upload("first")
	same, current := upload("edited")
	if id != same || current == old {
		t.Fatal("expected an edit in place")
	}
	move(id, old, 409)
	remove(id, old, 409)
	move(id, current, 200)
	next, now := upload("second")
	if next == id {
		t.Fatal("expected a replacement")
	}
	// Isolate identity from revision by passing the new file's own tag.
	remove(id, now, 409)
	move(id, now, 409)
	if r := must(t, w.member.do("GET", content, nil), 200); string(r.raw) != "second" {
		t.Fatal("replacement changed")
	}
	remove(next, now, 204)
	must(t, w.member.do("GET", content, nil), 404)
	if r := must(t, w.member.do("GET", base+"/content?path=/filed.txt", nil), 200); string(r.raw) != "edited" {
		t.Fatal("moved file changed")
	}
}

func TestSpaceLibraryReviewSelection(t *testing.T) {
	w := newSpaceWorld(t)
	previewer := &fakePreviewer{}
	w.e.app.Files.SetPreviewer(previewer)
	lib := num(t, must(t, w.owner.do("POST", w.base+"/libraries", map[string]any{"title": "Reviews", "contentApproval": true}), 201).body, "id")
	base := w.base + "/libraries/" + itoa(lib)
	write := func(c *client, text string) (int64, string) {
		t.Helper()
		r := must(t, c.do("PUT", base+"/content?path=/review.txt", []byte(text)), 200)
		tag, _ := r.body["reviewEtag"].(string)
		if tag == "" {
			t.Fatal("editor received no review etag")
		}
		return num(t, r.body, "id"), tag
	}
	id, first := write(w.owner, "first")
	read := func(c *client, op, tag string, status int) resp {
		t.Helper()
		join := "?"
		if strings.Contains(op, "?") {
			join = "&"
		}
		query := "path=/review.txt&expectedFileId=" + itoa(id) + "&expectedEtag=" + url.QueryEscape(tag)
		return must(t, c.do("GET", base+"/"+op+join+query, nil), status)
	}
	if got := read(w.owner, "preview?w=256", first, 200); string(got.raw) != "PNG:first" {
		t.Fatalf("first thumbnail %q", got.raw)
	}
	next, second := write(w.member, "second")
	if next != id || second == first {
		t.Fatal("expected a different revision of the same file")
	}
	for _, op := range []string{"doc", "content", "content?download=true", "content?asPdf=true", "preview?w=256"} {
		read(w.owner, op, first, 404)
	}
	if previewer.calls != 1 {
		t.Fatalf("a stale request rendered the replacement, %d thumbnail calls", previewer.calls)
	}
	if got := read(w.owner, "doc", second, 200); got.body["reviewEtag"] != second {
		t.Fatalf("wrong review metadata %s", got.raw)
	}
	if got := read(w.owner, "content?download=true", second, 200); string(got.raw) != "second" {
		t.Fatalf("review download %q", got.raw)
	}
	if got := read(w.owner, "preview?w=256", second, 200); string(got.raw) != "PNG:second" {
		t.Fatalf("review thumbnail %q", got.raw)
	}
	// A reader's Office callback carries the selected historical etag.
	// Supplying the editor's tag cannot switch it to the pending bytes.
	var vid int64
	if err := w.e.app.Pool.QueryRow(context.Background(), "SELECT version_id FROM file_versions WHERE file_id=$1", id).Scan(&vid); err != nil {
		t.Fatal(err)
	}
	read(w.visitor, "content", second, 404)
	if got := read(w.visitor, "content", "version-"+itoa(vid), 200); string(got.raw) != "first" {
		t.Fatalf("historical selection %q", got.raw)
	}
}

func TestSpaceLibraryApprovalBaseline(t *testing.T) {
	w := newSpaceWorld(t)
	w.e.app.Files.SetPreviewer(&fakePreviewer{})
	ctx := context.Background()
	lib := num(t, must(t, w.owner.do("POST", w.base+"/libraries", map[string]any{"title": "Policies"}), 201).body, "id")
	base := w.base + "/libraries/" + itoa(lib)
	const path = "/handbook.txt"
	put := func(body string) int64 {
		return num(t, must(t, w.member.do("PUT", base+"/content?path="+path, []byte(body)), 200).body, "id")
	}
	id := put("published")
	must(t, w.owner.do("PUT", base, map[string]any{"title": "Policies", "contentApproval": true}), 200)
	check := func(want string) {
		t.Helper()
		for _, pair := range [][2]string{{"content", want}, {"preview", "PNG:" + want}} {
			r := must(t, w.visitor.do("GET", base+"/"+pair[0]+"?path="+path, nil), 200)
			if string(r.raw) != pair[1] {
				t.Fatalf("%s got %q, want %q", pair[0], r.raw, pair[1])
			}
		}
		items := list(must(t, w.visitor.do("GET", base+"?path=/", nil), 200), "items")
		if len(items) != 1 || num(t, obj(items[0]), "size") != int64(len(want)) {
			t.Fatalf("reader metadata: %+v", items)
		}
		hits := list(must(t, w.visitor.do("GET", w.base+"/search?q=handbook", nil), 200), "hits")
		if len(hits) != 1 || !strings.Contains(obj(hits[0])["link"].(string), "expectedFileId="+itoa(id)) {
			t.Fatalf("search: %v", hits)
		}
	}
	check("published")
	if put("pending replacement") != id {
		t.Fatal("overwrite replaced the file id")
	}
	check("published")
	// Reproduce a file commit before the observer updates the old state.
	if _, err := w.e.app.Pool.Exec(ctx, "UPDATE space_doc_meta SET approval = NULL WHERE file_id=$1", id); err != nil {
		t.Fatal(err)
	}
	check("published")
	must(t, w.member.do("GET", base+"/content?path="+path, nil), 200)
	// If history no longer has the selected version, never fall back to
	// the draft. The editor can still read it and make a fresh decision.
	if _, err := w.e.app.Pool.Exec(ctx, "DELETE FROM file_versions WHERE file_id=$1", id); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"doc", "content", "preview"} {
		must(t, w.visitor.do("GET", base+"/"+op+"?path="+path, nil), 404)
	}
	if r := must(t, w.visitor.do("GET", base+"?path=/", nil), 200); len(list(r, "items")) != 0 {
		t.Fatal("lost approval was listed")
	}
	if r := must(t, w.visitor.do("GET", w.base+"/search?q=handbook", nil), 200); len(list(r, "hits")) != 0 {
		t.Fatal("lost approval appeared in search")
	}
	must(t, w.owner.do("POST", base+"/approve", map[string]any{"path": path, "on": true}), 200)
	check("pending replacement")
}

// Both approval entry points act on exactly one revision. A stale
// request never signs off whatever happens to have the same name now.
func TestSpaceLibraryApprovalRevision(t *testing.T) {
	w := newSpaceWorld(t)
	ctx := context.Background()
	lib := num(t, must(t, w.owner.do("POST", w.base+"/libraries", map[string]any{"title": "Signatures", "contentApproval": true}), 201).body, "id")
	base := w.base + "/libraries/" + itoa(lib)
	const path = "/terms.txt"
	write := func(body string) resp {
		return must(t, w.member.do("PUT", base+"/content?path="+path, []byte(body)), 200)
	}
	first := write("revision one")
	id := num(t, first.body, "id")
	tag, ok := first.body["reviewEtag"].(string)
	if !ok || tag == "" {
		t.Fatal("missing review etag")
	}
	second := write("revision two")
	if num(t, second.body, "id") != id || second.body["reviewEtag"] == tag {
		t.Fatal("expected a new revision of the same file")
	}
	for _, bad := range []map[string]any{
		{"expectedFileId": id, "expectedEtag": tag},
		{"expectedFileId": id + 1, "expectedEtag": second.body["reviewEtag"]},
	} {
		bad["path"], bad["on"] = path, true
		if got := must(t, w.owner.do("POST", base+"/approve", bad), 409); got.code() != "file_changed" {
			t.Fatalf("stale review: %s", got.raw)
		}
	}
	// A delayed observer would otherwise allow an older, still pending
	// workflow to approve the latest bytes. Older requests can lack an
	// etag altogether, and must be reviewed directly too.
	var apID int64
	if err := w.e.app.Pool.QueryRow(ctx, "SELECT id FROM space_approvals WHERE target='file' AND target_id=$1 AND status='pending'", id).Scan(&apID); err != nil {
		t.Fatal(err)
	}
	for _, stale := range []any{tag, nil} {
		if _, err := w.e.app.Pool.Exec(ctx, "UPDATE space_approvals SET file_etag=$1 WHERE id=$2", stale, apID); err != nil {
			t.Fatal(err)
		}
		must(t, w.owner.do("POST", "/api/v1/space-approvals/"+itoa(apID)+"/decide", map[string]any{"approve": true}), 409)
		must(t, w.visitor.do("GET", base+"/content?path="+path, nil), 404)
	}
	if _, err := w.e.app.Pool.Exec(ctx, "UPDATE space_approvals SET file_etag=$1 WHERE id=$2", second.body["reviewEtag"], apID); err != nil {
		t.Fatal(err)
	}
	got := must(t, w.owner.do("POST", base+"/approve", map[string]any{"path": path, "on": true, "comment": "Reviewed revision two", "expectedFileId": id, "expectedEtag": second.body["reviewEtag"]}), 200)
	if got.body["approvalComment"] != "Reviewed revision two" || got.body["approval"] != "approved" {
		t.Fatalf("approval state: %s", got.raw)
	}
	doc := must(t, w.visitor.do("GET", base+"/doc?path="+path, nil), 200)
	if _, ok := doc.body["reviewEtag"]; ok {
		t.Fatal("reader received the editor's review etag")
	}
	if got := must(t, w.visitor.do("GET", base+"/content?path="+path, nil), 200); string(got.raw) != "revision two" {
		t.Fatalf("approved bytes: %q", got.raw)
	}
}

func TestSpaceLibraryFileSignOffRevision(t *testing.T) {
	w := newSpaceWorld(t)
	ctx := context.Background()
	lib := num(t, obj(list(must(t, w.owner.do("GET", w.base+"/contents", nil), 200), "libraries")[0]), "id")
	base := w.base + "/libraries/" + itoa(lib)
	const path = "/lease.txt"
	write := func(body string) (int64, string) {
		t.Helper()
		r := must(t, w.member.do("PUT", base+"/content?path="+path, []byte(body)), 200)
		tag, _ := r.body["reviewEtag"].(string)
		if tag == "" {
			t.Fatal("ordinary library omitted the editor's sign-off revision")
		}
		return num(t, r.body, "id"), tag
	}
	ask := func(id int64, tag string, status int) int64 {
		t.Helper()
		body := map[string]any{"target": "file", "path": path, "containerId": lib, "approvers": []int64{w.ownerID, w.visitorID}, "mode": "all"}
		if id != 0 {
			body["expectedFileId"], body["expectedEtag"] = id, tag
		}
		r := must(t, w.member.do("POST", w.base+"/signoffs", body), status)
		if status == 201 {
			return num(t, r.body, "id")
		}
		if r.code() != "file_changed" {
			t.Fatalf("wrong conflict %s", r.raw)
		}
		return 0
	}
	vote := func(c *client, ap int64, status int) {
		t.Helper()
		must(t, c.do("POST", "/api/v1/space-approvals/"+itoa(ap)+"/decide", map[string]any{"approve": true}), status)
	}
	count := func(want int64) {
		t.Helper()
		if got := num(t, must(t, w.visitor.do("GET", "/api/v1/spaces", nil), 200).body, "approvals"); got != want {
			t.Fatalf("pending sign-offs %d, want %d", got, want)
		}
	}
	id, first := write("first")
	history := w.base + "/approvals?target=file&object=" + itoa(id)
	// Older clients send only a path. Even then the request must pin
	// the bytes before the first vote.
	ap := ask(0, "", 201)
	vote(w.owner, ap, 204)
	next, second := write("second")
	if next != id || first == second {
		t.Fatal("expected a replacement revision of the same file")
	}
	vote(w.visitor, ap, 409)
	count(0)
	row := obj(list(must(t, w.visitor.do("GET", history, nil), 200), "approvals")[0])
	if row["status"] != "cancelled" || len(row["responses"].([]any)) != 1 {
		t.Fatalf("sign-off after replacement: %v", row)
	}
	ask(id, first, 409)
	ask(id+1, second, 409)
	ap = ask(id, second, 201)
	// An observer reaching the transaction after a request on the same
	// revision must leave that request intact.
	if err := store.New(w.e.app.Pool).CancelObsoleteFileApprovals(ctx, store.CancelObsoleteFileApprovalsParams{FileID: id, Etag: second}); err != nil {
		t.Fatal(err)
	}
	count(1)
	// Stale requests can also survive a delayed observer or a migration.
	// They cannot be counted, offered for signature or acted on.
	for _, stale := range []any{first, nil} {
		if _, err := w.e.app.Pool.Exec(ctx, "UPDATE space_approvals SET file_etag=$1 WHERE id=$2", stale, ap); err != nil {
			t.Fatal(err)
		}
		count(0)
		vote(w.visitor, ap, 409)
		for _, path := range []string{"/api/v1/space-approvals", history} {
			for _, r := range list(must(t, w.visitor.do("GET", path, nil), 200), "approvals") {
				if num(t, obj(r), "id") == ap {
					t.Fatalf("stale sign-off visible at %s", path)
				}
			}
		}
	}
	if _, err := w.e.app.Pool.Exec(ctx, "UPDATE space_approvals SET file_etag=$1 WHERE id=$2", second, ap); err != nil {
		t.Fatal(err)
	}
	vote(w.visitor, ap, 204)
	vote(w.owner, ap, 204)
	row = obj(list(must(t, w.visitor.do("GET", history, nil), 200), "approvals")[0])
	if row["status"] != "approved" || len(row["responses"].([]any)) != 2 {
		t.Fatalf("fresh sign-off: %v", row)
	}
}

func TestSpaceLibraryFileSignOffVisibleRevision(t *testing.T) {
	w := newSpaceWorld(t)
	lib := num(t, must(t, w.owner.do("POST", w.base+"/libraries", map[string]any{"title": "Leases", "contentApproval": true}), 201).body, "id")
	base := w.base + "/libraries/" + itoa(lib)
	const path = "/lease.txt"
	must(t, w.owner.do("PUT", base+"/content?path="+path, []byte("public")), 200)
	draft := must(t, w.member.do("PUT", base+"/content?path="+path, []byte("draft")), 200)
	id := num(t, draft.body, "id")
	ask := func(who int64, status int) resp {
		t.Helper()
		return must(t, w.owner.do("POST", w.base+"/signoffs", map[string]any{
			"target": "file", "path": path, "containerId": lib, "approvers": []int64{who}, "mode": "any",
			"expectedFileId": id, "expectedEtag": draft.body["reviewEtag"], "message": "Draft terms",
		}), status)
	}
	ask(w.visitorID, 422)
	ap := num(t, ask(w.memberID, 201).body, "id")
	must(t, w.owner.do("PUT", w.base+"/permissions", map[string]any{
		"object": map[string]any{"kind": "library", "id": lib},
		"grants": []any{map[string]any{"kind": "user", "id": w.ownerID, "level": "full"}, map[string]any{"kind": "user", "id": w.memberID, "level": "read"}},
	}), 200)
	if got := must(t, w.member.do("GET", base+"/content?path="+path, nil), 200); string(got.raw) != "public" {
		t.Fatalf("expected the previous approved copy, got %q", got.raw)
	}
	for _, path := range []string{"/api/v1/space-approvals", w.base + "/approvals?target=file&object=" + itoa(id)} {
		if got := must(t, w.member.do("GET", path, nil), 200); strings.Contains(string(got.raw), "Draft terms") {
			t.Fatalf("pending draft sign-off visible at %s", path)
		}
	}
	if got := num(t, must(t, w.member.do("GET", "/api/v1/spaces", nil), 200).body, "approvals"); got != 0 {
		t.Fatalf("pending draft count %d", got)
	}
	decide := "/api/v1/space-approvals/" + itoa(ap) + "/decide"
	must(t, w.member.do("POST", decide, map[string]any{"approve": true}), 404)
	must(t, w.owner.do("POST", base+"/approve", map[string]any{"path": path, "on": true, "expectedFileId": id, "expectedEtag": draft.body["reviewEtag"]}), 200)
	must(t, w.member.do("POST", decide, map[string]any{"approve": true}), 204)
}

func TestSpaceApprovalConcurrentVotesAndRevocation(t *testing.T) {
	w := newSpaceWorld(t)
	id := num(t, must(t, w.owner.do("POST", w.base+"/lists", map[string]any{"title": "Agreements"}), 201).body, "id")
	item := num(t, must(t, w.member.do("POST", w.base+"/lists/"+itoa(id)+"/items", map[string]any{"data": map[string]any{"title": "Contract"}}), 201).body, "id")
	request := func() int64 {
		return num(t, must(t, w.member.do("POST", w.base+"/signoffs", map[string]any{"target": "item", "containerId": id, "targetId": item, "approvers": []int64{w.ownerID, w.visitorID}, "mode": "all"}), 201).body, "id")
	}
	history := w.base + "/approvals?target=item&object=" + itoa(item)
	for i := 0; i < 3; i++ {
		ap := request()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		ready := make(chan struct{})
		out := make(chan error, 2)
		for _, userID := range []int64{w.ownerID, w.visitorID} {
			go func(uid int64) {
				<-ready
				out <- w.e.app.Spaces.Decide(ctx, spaces.Actor{ID: uid}, ap, true, "Agreed")
			}(userID)
		}
		close(ready)
		err1, err2 := <-out, <-out
		cancel()
		if err1 != nil || err2 != nil {
			t.Fatalf("votes: %v, %v", err1, err2)
		}
		rows := list(must(t, w.visitor.do("GET", history, nil), 200), "approvals")
		if len(rows) != i+1 {
			t.Fatalf("history length %d", len(rows))
		}
		for _, v := range rows {
			r := obj(v)
			if r["status"] != "approved" || len(r["responses"].([]any)) != 2 {
				t.Fatalf("incomplete sign-off: %v", r)
			}
		}
	}
	pending := request()
	inbox := list(must(t, w.visitor.do("GET", "/api/v1/space-approvals", nil), 200), "approvals")
	if len(inbox) != 4 || num(t, obj(inbox[0]), "id") != pending || len(obj(inbox[0])["responses"].([]any)) != 0 {
		t.Fatalf("inbox %v", inbox)
	}
	for _, v := range inbox[1:] {
		if len(obj(v)["responses"].([]any)) != 2 {
			t.Fatalf("responses assigned to the wrong approval: %v", v)
		}
	}
	must(t, w.owner.do("PUT", w.base+"/permissions", map[string]any{"object": map[string]any{"kind": "item", "id": item, "listId": id}, "grants": []any{map[string]any{"kind": "user", "id": w.ownerID, "level": "full"}}}), 200)
	must(t, w.visitor.do("GET", history, nil), 404)
	if lost := list(must(t, w.visitor.do("GET", "/api/v1/space-approvals", nil), 200), "approvals"); len(lost) != 0 {
		t.Fatalf("inbox retained private replies: %v", lost)
	}
	if count := num(t, must(t, w.visitor.do("GET", "/api/v1/spaces", nil), 200).body, "approvals"); count != 0 {
		t.Fatalf("private pending count: %d", count)
	}
	must(t, w.visitor.do("POST", "/api/v1/space-approvals/"+itoa(pending)+"/decide", map[string]any{"approve": true}), 404)
	latest := obj(list(must(t, w.owner.do("GET", history, nil), 200), "approvals")[0])
	if len(latest["responses"].([]any)) != 0 {
		t.Fatal("a stale invitation still authorised a vote")
	}
}
