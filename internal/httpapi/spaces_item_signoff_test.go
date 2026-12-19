package httpapi_test

import (
	"strings"
	"testing"

	"hearth/internal/db/store"
)

func TestSpaceItemSignOffVisibleRevision(t *testing.T) {
	w := newSpaceWorld(t)
	ctx := t.Context()
	listID := num(t, must(t, w.owner.do("POST", w.base+"/lists", map[string]any{
		"title": "Terms", "contentApproval": true,
	}), 201).body, "id")
	base := w.base + "/lists/" + itoa(listID)
	item := num(t, must(t, w.member.do("POST", base+"/items", map[string]any{
		"data": map[string]any{"title": "Public terms"},
	}), 201).body, "id")
	path := base + "/items/" + itoa(item)
	history := w.base + "/approvals?target=item&object=" + itoa(item)
	const inbox = "/api/v1/space-approvals"
	ask := func(status int, signers ...int64) resp {
		t.Helper()
		return must(t, w.owner.do("POST", w.base+"/signoffs", map[string]any{
			"target": "item", "targetId": item, "containerId": listID, "approvers": signers, "mode": "all",
		}), status)
	}
	vote := func(c *client, id int64, status int) {
		t.Helper()
		must(t, c.do("POST", inbox+"/"+itoa(id)+"/decide", map[string]any{"approve": true}), status)
	}
	publish := func() {
		t.Helper()
		for _, raw := range list(must(t, w.owner.do("GET", history, nil), 200), "approvals") {
			r := obj(raw)
			if r["purpose"] == "content" && r["status"] == "pending" {
				vote(w.owner, num(t, r, "id"), 204)
				return
			}
		}
		t.Fatal("no content approval to publish")
	}
	count := func(c *client, want int64) {
		t.Helper()
		if got := num(t, must(t, c.do("GET", "/api/v1/spaces", nil), 200).body, "approvals"); got != want {
			t.Fatalf("pending approvals = %d, want %d", got, want)
		}
	}
	grant := func(level string) {
		t.Helper()
		must(t, w.owner.do("PUT", w.base+"/permissions", map[string]any{
			"object": map[string]any{"kind": "item", "id": item, "listId": listID},
			"grants": []any{
				map[string]any{"kind": "user", "id": w.ownerID, "level": "full"},
				map[string]any{"kind": "user", "id": w.memberID, "level": "read"},
				map[string]any{"kind": "user", "id": w.visitorID, "level": level},
			},
		}), 200)
	}
	notes := func(want int) {
		t.Helper()
		var got int
		err := w.e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM notifications
			WHERE user_id=$1 AND subject LIKE '%Draft terms%'`, w.visitorID).Scan(&got)
		if err != nil || got != want {
			t.Fatalf("draft notifications %d, want %d: %v", got, want, err)
		}
	}
	publish()
	previous := num(t, ask(201, w.visitorID).body, "id")
	vote(w.visitor, previous, 204)
	must(t, w.member.do("PATCH", path, map[string]any{"data": map[string]any{"title": "Draft terms"}}), 200)
	ask(422, w.memberID, w.visitorID)
	notes(0)
	grant("edit")
	pending := num(t, ask(201, w.visitorID, w.visitorID).body, "id")
	notes(1)
	cancelled := num(t, ask(201, w.visitorID).body, "id")
	must(t, w.owner.do("POST", inbox+"/"+itoa(cancelled)+"/cancel", nil), 204)
	completed := num(t, ask(201, w.visitorID).body, "id")
	vote(w.visitor, completed, 204)
	count(w.visitor, 1)

	// A downgraded signer now reads only the previous approved values.
	// Keep the older public decision. Neither cancellation nor a completed
	// sign-off publishes the draft while content review is pending.
	grant("read")
	if got := must(t, w.visitor.do("GET", path, nil), 200); obj(got.body["data"])["title"] != "Public terms" {
		t.Fatalf("missing fallback: %s", got.raw)
	}
	for _, url := range []string{history, inbox} {
		got := must(t, w.visitor.do("GET", url, nil), 200)
		if strings.Contains(string(got.raw), "Draft terms") {
			t.Fatalf("pending draft visible at %s", url)
		}
		found := false
		for _, raw := range list(got, "approvals") {
			found = found || num(t, obj(raw), "id") == previous
		}
		if !found {
			t.Fatalf("lost published sign-off at %s", url)
		}
	}
	count(w.visitor, 0)
	vote(w.visitor, pending, 404)

	// A row's maker still sees its current values with a read-only grant.
	if got := must(t, w.member.do("GET", path, nil), 200); obj(got.body["data"])["title"] != "Draft terms" {
		t.Fatalf("maker lost current item: %s", got.raw)
	}
	maker := num(t, ask(201, w.memberID).body, "id")
	count(w.member, 1)
	vote(w.member, maker, 204)
	publish()
	count(w.visitor, 1)
	rows := list(must(t, w.visitor.do("GET", inbox, nil), 200), "approvals")
	if len(rows) == 0 || num(t, obj(rows[0]), "id") != pending || obj(rows[0])["mine"] != true {
		t.Fatalf("published item missing from inbox: %v", rows)
	}
	status := make(map[int64]any)
	for _, raw := range rows {
		status[num(t, obj(raw), "id")] = obj(raw)["status"]
	}
	if status[completed] != "approved" || status[cancelled] != "cancelled" || status[previous] != "approved" {
		t.Fatalf("published sign-off history: %v", status)
	}
	vote(w.visitor, pending, 204)
	count(w.visitor, 0)
}

func TestSpaceItemSignOffGrantParity(t *testing.T) {
	w := newSpaceWorld(t)
	ctx := t.Context()
	q := store.New(w.e.app.Pool)
	guest := w.e.user("guestreader", false, "guest").ID
	disabled := w.e.user("formerreader", false, "user").ID
	reader := w.e.user("newreader", false, "user").ID
	group, err := q.CreateGroup(ctx, "Reviewers")
	if err != nil {
		t.Fatal(err)
	}
	if err := q.AddGroupMember(ctx, store.AddGroupMemberParams{GroupID: group.ID, UserID: w.visitorID}); err != nil {
		t.Fatal(err)
	}
	listID := num(t, must(t, w.owner.do("POST", w.base+"/lists", map[string]any{
		"title": "Decisions",
	}), 201).body, "id")
	item := num(t, must(t, w.member.do("POST", w.base+"/lists/"+itoa(listID)+"/items", map[string]any{
		"data": map[string]any{"title": "Decision"},
	}), 201).body, "id")
	must(t, w.owner.do("PUT", w.base+"/permissions", map[string]any{
		"object": map[string]any{"kind": "list", "id": listID},
		"grants": []any{
			map[string]any{"kind": "team_admins", "id": w.team, "level": "full"},
			map[string]any{"kind": "team", "id": w.team, "level": "edit"},
			map[string]any{"kind": "user", "id": w.visitorID, "level": "read"},
			map[string]any{"kind": "group", "id": group.ID, "level": "edit"},
			map[string]any{"kind": "everyone", "id": 0, "level": "read"},
		},
	}), 200)
	if _, err := w.e.app.Pool.Exec(ctx, "UPDATE users SET disabled_at=now() WHERE id=$1", disabled); err != nil {
		t.Fatal(err)
	}
	var scope int64
	if err := w.e.app.Pool.QueryRow(ctx, "SELECT scope_id FROM tbl_tables WHERE id=$1", listID).Scan(&scope); err != nil {
		t.Fatal(err)
	}
	ids := []int64{w.ownerID, w.memberID, w.visitorID, reader, guest, disabled}
	batch, err := q.ItemSignOffLevels(ctx, store.ItemSignOffLevelsParams{SpaceID: w.space, ScopeID: scope, Ids: ids})
	if err != nil || len(batch) != 4 {
		t.Fatalf("signer levels %v: %v", batch, err)
	}
	levels := map[int64]int16{}
	for _, row := range batch {
		levels[row.UserID] = row.Level
	}
	for _, id := range ids {
		one, err := q.SpaceScopeLevels(ctx, store.SpaceScopeLevelsParams{SpaceID: w.space, UserID: id, Guest: id == guest})
		if err != nil {
			t.Fatal(err)
		}
		var want int16
		for _, row := range one {
			if row.ScopeID == scope && id != disabled {
				want = row.Level
			}
		}
		if levels[id] != want {
			t.Errorf("user %d: batched level %d, want %d", id, levels[id], want)
		}
	}
	ask := func(status int, users ...int64) {
		t.Helper()
		must(t, w.owner.do("POST", w.base+"/signoffs", map[string]any{
			"target": "item", "targetId": item, "containerId": listID, "approvers": users, "mode": "all",
		}), status)
	}
	ask(422, reader, guest)
	ask(422, reader, disabled)
	ask(201, reader, w.visitorID, w.memberID)
}
