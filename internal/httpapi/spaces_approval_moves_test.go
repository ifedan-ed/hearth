package httpapi_test

import (
	"strings"
	"testing"
)

// approvalWorld is a space's library under content approval shown in Files
// ("/Crew - Guarded" for its editors), and a second space of the member's
// own, whose library ("/Own") approves what they put there.
func approvalWorld(t *testing.T) (w *spaceWorld, base string, lib int64) {
	t.Helper()
	w = newSpaceWorld(t)
	lib = num(t, must(t, w.owner.do("POST", w.base+"/libraries", map[string]any{"title": "Guarded", "contentApproval": true, "showInFiles": true}), 201).body, "id")
	tm := must(t, w.member.do("POST", "/api/v1/teams", map[string]string{"name": "Own", "description": ""}), 201)
	own := must(t, w.member.do("GET", "/api/v1/space-of-team/"+itoa(num(t, tm.body, "team.id")), nil), 200)
	b := "/api/v1/spaces/" + itoa(num(t, own.body, "id"))
	docs := itoa(num(t, obj(list(must(t, w.member.do("GET", b+"/contents", nil), 200), "libraries")[0]), "id"))
	must(t, w.member.do("PUT", b+"/libraries/"+docs, map[string]any{"title": "Documents", "contentApproval": true, "showInFiles": true}), 200)
	return w, w.base + "/libraries/" + itoa(lib), lib
}

// A file that comes to a library under content approval is judged there: a
// decision made in another library does not come with it, alone or inside
// a folder. Renaming a file inside the library keeps its approval.
func TestSpaceApprovalOfMovedFiles(t *testing.T) {
	w, base, lib := approvalWorld(t)
	move := func(who *client, from, to string, overwrite bool) {
		t.Helper()
		must(t, who.do("POST", "/api/v1/files/move", map[string]any{"from": from, "to": to, "overwrite": overwrite}), 200)
	}
	put := func(path, text string) {
		t.Helper()
		if r := w.member.do("PUT", "/api/v1/files/content?path="+q(path), []byte(text)); r.status >= 300 {
			t.Fatalf("put %s: %d %s", path, r.status, r.raw)
		}
	}
	reads := func(path string, status int, want string) {
		t.Helper()
		r := must(t, w.visitor.do("GET", base+"/content?path="+q(path), nil), status)
		if want != "" && string(r.raw) != want {
			t.Fatalf("%s reads %q, want %q", path, r.raw, want)
		}
	}
	// waits counts the requests for the owner's decision on a file.
	waits := func(name string, want int) {
		t.Helper()
		var n int
		if err := w.e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM space_approvals WHERE container_id = $1 AND purpose = 'content'
			AND status = 'pending' AND title = $2`, lib, name).Scan(&n); err != nil || n != want {
			t.Fatalf("%d requests for %s (%v), want %d", n, name, err, want)
		}
	}

	must(t, w.owner.do("PUT", base+"/content?path=/Policy.txt", []byte("approved")), 200)
	reads("/Policy.txt", 200, "approved")

	put("/Own/Policy.txt", "not reviewed")
	move(w.member, "/Own/Policy.txt", "/Crew - Guarded/Policy.txt", true)
	reads("/Policy.txt", 404, "")
	waits("Policy.txt", 1)
	must(t, w.owner.do("POST", base+"/approve", map[string]any{"path": "/Policy.txt", "on": true}), 200)
	reads("/Policy.txt", 200, "not reviewed")
	waits("Policy.txt", 0)

	// Renamed inside the library: as approved as before.
	move(w.member, "/Crew - Guarded/Policy.txt", "/Crew - Guarded/Rules.txt", false)
	reads("/Rules.txt", 200, "not reviewed")
	waits("Rules.txt", 0)

	// Out, changed, and back.
	move(w.member, "/Crew - Guarded/Rules.txt", "/Rules.txt", false)
	put("/Rules.txt", "changed at home")
	move(w.member, "/Rules.txt", "/Crew - Guarded/Rules.txt", false)
	waits("Rules.txt", 1)
	if r := w.visitor.do("GET", base+"/content?path=/Rules.txt", nil); strings.Contains(string(r.raw), "changed at home") {
		t.Fatalf("a reader gets content nobody approved: %s", r.raw)
	}

	// Inside a folder, from another library and from home.
	must(t, w.member.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Own/Set"}), 201)
	put("/Own/Set/a.txt", "a")
	move(w.member, "/Own/Set", "/Crew - Guarded/Set", false)
	reads("/Set/a.txt", 404, "")
	waits("a.txt", 1)
	put("/b.txt", "b")
	move(w.member, "/b.txt", "/Crew - Guarded/b.txt", false)
	reads("/b.txt", 404, "")
	waits("b.txt", 1)

	// Someone who may approve brings a file in: approved.
	must(t, w.owner.do("PUT", "/api/v1/files/content?path=/c.txt", []byte("c")), 200)
	move(w.owner, "/c.txt", "/Crew - Guarded/c.txt", false)
	reads("/c.txt", 200, "c")
}

// Until a file is approved, only the library's editors hear of it: its
// name and the comments on it are in nobody else's activity or alerts.
func TestSpaceApprovalDraftsStayWithEditors(t *testing.T) {
	w, base, lib := approvalWorld(t)
	ctx := t.Context()
	must(t, w.visitor.do("PUT", w.base+"/alerts", map[string]any{"libraryId": lib, "frequency": "daily"}), 204)
	must(t, w.owner.do("PUT", w.base+"/alerts", map[string]any{"libraryId": lib, "frequency": "daily"}), 204)
	hears := func(who *client, id int64, text string) (activity, alert bool) {
		t.Helper()
		var pending string
		if err := w.e.app.Pool.QueryRow(ctx, "SELECT array_to_string(pending, '; ') FROM space_alerts WHERE user_id = $1", id).Scan(&pending); err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(must(t, who.do("GET", "/api/v1/activity", nil), 200).raw), text), strings.Contains(pending, text)
	}
	must(t, w.member.do("PUT", base+"/content?path=/Plans.txt", []byte("draft")), 200)
	must(t, w.member.do("POST", "/api/v1/files/comments", map[string]string{"path": "/Crew - Guarded/Plans.txt", "body": "wait for June"}), 201)
	for _, text := range []string{"Plans.txt", "wait for June"} {
		if act, alert := hears(w.visitor, w.visitorID, text); act || alert {
			t.Errorf("a reader hears %q of a draft (activity %v, alert %v)", text, act, alert)
		}
		if act, _ := hears(w.owner, w.ownerID, text); !act {
			t.Errorf("the owner's activity lacks %q", text)
		}
	}
	if _, alert := hears(w.owner, w.ownerID, "Plans.txt"); !alert {
		t.Error("the owner's alert lacks the draft")
	}
	// Approved, the readers are told, and hear of what follows.
	must(t, w.owner.do("POST", base+"/approve", map[string]any{"path": "/Plans.txt", "on": true}), 200)
	if _, alert := hears(w.visitor, w.visitorID, "approved Plans.txt"); !alert {
		t.Error("a reader's alert lacks the approved file")
	}
	must(t, w.owner.do("PUT", base+"/content?path=/Open.txt", []byte("for all")), 200)
	if act, alert := hears(w.visitor, w.visitorID, "Open.txt"); !act || !alert {
		t.Errorf("a reader does not hear of an approved file (activity %v, alert %v)", act, alert)
	}
}
