package httpapi_test

import (
	"context"
	"fmt"
	"testing"

	"hearth/internal/audit"
)

// TestGrantsGoWithTheirPrincipal: a space's grants, a Deck board's
// sharing and a card's assignees name a person, a group or a team by
// kind and id, with no foreign key to follow. Deleting the account
// (as `hearth user delete --now` and the admin screen do), the group or
// the team removes every such row naming it (migration 00212's
// trigger), and hearth_forget_orphan_grants() removes ones left from
// before the trigger.
func TestGrantsGoWithTheirPrincipal(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("admin", true, "user")
	e.user("dan", false, "user")
	ann := e.user("ann", false, "user")
	a, d := e.client(), e.client()
	must(t, a.signin("admin", pw), 200)
	must(t, d.signin("dan", pw), 200)
	g := num(t, must(t, a.do("POST", "/api/v1/admin/groups", map[string]any{"name": "Wardens"}), 201).body, "id")
	team := num(t, must(t, d.do("POST", "/api/v1/teams", map[string]any{"name": "Rota"}), 201).body, "team.id")

	// A space's grants: Ann, the group and the team.
	space := num(t, must(t, d.do("POST", "/api/v1/spaces", map[string]any{"title": "Garden club", "template": "blank"}), 201).body, "id")
	var scope int64
	if err := e.app.Pool.QueryRow(ctx, `SELECT scope_id FROM spaces WHERE id = $1`, space).Scan(&scope); err != nil {
		t.Fatal(err)
	}
	for _, gr := range []struct {
		kind string
		id   int64
	}{{"user", ann.ID}, {"group", g}, {"team", team}, {"team_admins", team}} {
		if _, err := e.app.Pool.Exec(ctx, `INSERT INTO acl_grants (scope_id, kind, principal_id, level) VALUES ($1, $2, $3, 1)`, scope, gr.kind, gr.id); err != nil {
			t.Fatal(err)
		}
	}
	// A board shared with Ann and the group, a card given to Ann.
	board := num(t, must(t, d.do("POST", "/api/v1/deck/boards", map[string]any{"title": "Allotment", "color": "#31CC7C"}), 201).body, "id")
	for _, sub := range []map[string]any{{"kind": "user", "id": ann.ID}, {"kind": "group", "id": g}, {"kind": "team", "id": team}} {
		must(t, d.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/acl", board), map[string]any{"subject": sub, "edit": true, "share": false, "manage": false}), 200)
	}
	stack := num(t, must(t, d.do("POST", fmt.Sprintf("/api/v1/deck/boards/%d/stacks", board), map[string]any{"title": "To do"}), 200).body, "id")
	card := num(t, must(t, d.do("POST", fmt.Sprintf("/api/v1/deck/stacks/%d/cards", stack), map[string]any{"title": "Order seeds"}), 201).body, "id")
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO deck_assignees (card_id, kind, subject_id) VALUES ($1, 'user', $2)`, card, ann.ID); err != nil {
		t.Fatal(err)
	}

	left := func(kind string, id int64) int {
		var n int
		if err := e.app.Pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM acl_grants WHERE principal_id = $2 AND (kind = $1 OR ($1 = 'team' AND kind = 'team_admins')))
		  + (SELECT count(*) FROM deck_acl WHERE kind = $1 AND subject_id = $2)
		  + (SELECT count(*) FROM deck_assignees WHERE kind = $1 AND subject_id = $2)`, kind, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// A team's own space grants it too, beyond the three made here.
	if left("user", ann.ID) != 3 || left("group", g) != 2 || left("team", team) < 3 {
		t.Fatalf("set up: user %d, group %d, team %d", left("user", ann.ID), left("group", g), left("team", team))
	}

	if err := e.app.Users.DeleteNow(ctx, audit.Actor{Name: "test"}, ann.ID); err != nil {
		t.Fatal(err)
	}
	if n := left("user", ann.ID); n != 0 {
		t.Fatalf("%d grants still name the deleted account", n)
	}
	must(t, a.do("DELETE", fmt.Sprintf("/api/v1/admin/groups/%d", g), nil), 204)
	if n := left("group", g); n != 0 {
		t.Fatalf("%d grants still name the deleted group", n)
	}
	must(t, d.do("DELETE", fmt.Sprintf("/api/v1/teams/%d", team), nil), 204)
	if n := left("team", team); n != 0 {
		t.Fatalf("%d grants still name the deleted team", n)
	}

	// Left from before the trigger: removed by the migration's cleanup.
	const gone = 987654321
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO acl_grants (scope_id, kind, principal_id, level) VALUES ($1, 'user', $2, 1)`, scope, gone); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO deck_acl (board_id, kind, subject_id) VALUES ($1, 'group', $2)`, board, gone); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Pool.Exec(ctx, `SELECT hearth_forget_orphan_grants()`); err != nil {
		t.Fatal(err)
	}
	if left("user", gone)+left("group", gone) != 0 {
		t.Fatal("orphaned grants left after the cleanup")
	}
	// The space's owner keeps theirs.
	var owners int
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM acl_grants WHERE scope_id = $1`, scope).Scan(&owners); err != nil || owners == 0 {
		t.Fatalf("the space's own grants went too: %d %v", owners, err)
	}
}

// TestTalkGoesWithItsAccount: an account's chats as it is deleted
// (migration 00212's hearth_talk_forget_user). A group it alone owned
// while someone else remains goes to the member there longest; a group
// only it was in goes, with its webhook, unless someone under a legal
// hold wrote in it; the other rooms count one member less and make a new
// generation. hearth_forget_orphan_rooms() does the same for what was
// left from before: empty rooms with their webhooks, and groups with
// members but no owner.
func TestTalkGoesWithItsAccount(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ann := e.user("ann", false, "user")
	bob := e.user("bob", false, "user")
	cat := e.user("cat", false, "user")
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := e.app.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	room := func(name string, members ...[2]any) int64 {
		t.Helper()
		var id int64
		if err := e.app.Pool.QueryRow(ctx, `INSERT INTO talk_rooms (kind, name, members) VALUES ('group', $1, $2) RETURNING id`, name, len(members)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		for i, m := range members {
			exec(`INSERT INTO talk_members (room_id, user_id, role, joined_at) VALUES ($1, $2, $3, now() - make_interval(days => $4))`, id, m[0], m[1], 10-i)
		}
		return id
	}
	webhook := func(room int64) {
		t.Helper()
		exec(`INSERT INTO talk_bots (kind, name, room_id, token_hash) VALUES ('webhook', 'Alerts', $1, sha256(random()::text::bytea))`, room)
	}
	exists := func(room int64) bool {
		var ok bool
		if err := e.app.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM talk_rooms WHERE id = $1)`, room).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	roleOf := func(room, uid int64) string {
		var r string
		_ = e.app.Pool.QueryRow(ctx, `SELECT role FROM talk_members WHERE room_id = $1 AND user_id = $2`, room, uid).Scan(&r)
		return r
	}
	shared := room("Allotment", [2]any{ann.ID, "owner"}, [2]any{cat.ID, "member"}, [2]any{bob.ID, "member"})
	alone := room("Ann's notes", [2]any{ann.ID, "owner"})
	webhook(alone)
	held := room("Evidence", [2]any{ann.ID, "owner"})
	exec(`INSERT INTO talk_messages (room_id, seq, sender_id, client_id, kind, gen, body) VALUES ($1, 1, $2, decode(md5(random()::text), 'hex'), 1, 0, '\x00')`, held, bob.ID)
	exec(`INSERT INTO legal_holds (user_id) VALUES ($1)`, bob.ID)

	if err := e.app.Users.DeleteNow(ctx, audit.Actor{Name: "test"}, ann.ID); err != nil {
		t.Fatal(err)
	}
	if roleOf(shared, cat.ID) != "owner" || roleOf(shared, bob.ID) != "member" {
		t.Fatalf("the shared group's heir: cat %q, bob %q", roleOf(shared, cat.ID), roleOf(shared, bob.ID))
	}
	var members int
	var rotate bool
	if err := e.app.Pool.QueryRow(ctx, `SELECT members, rotate FROM talk_rooms WHERE id = $1`, shared).Scan(&members, &rotate); err != nil || members != 2 || !rotate {
		t.Fatalf("the shared group: %d members, rotate %v (%v)", members, rotate, err)
	}
	if exists(alone) {
		t.Fatal("the group only Ann was in is still there")
	}
	var bots int
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM talk_bots WHERE room_id = $1`, alone).Scan(&bots); err != nil || bots != 0 {
		t.Fatalf("its webhook: %d (%v)", bots, err)
	}
	if !exists(held) {
		t.Fatal("a room with a held person's message was deleted")
	}

	// Left from before: an empty room with a webhook, and an ownerless group.
	empty := room("Old")
	webhook(empty)
	ownerless := room("Rota", [2]any{bob.ID, "member"}, [2]any{cat.ID, "member"})
	exec(`SELECT hearth_forget_orphan_rooms()`)
	if exists(empty) {
		t.Fatal("an empty room was kept")
	}
	if roleOf(ownerless, bob.ID) != "owner" {
		t.Fatalf("the ownerless group's heir: %q", roleOf(ownerless, bob.ID))
	}
	if !exists(held) {
		t.Fatal("the cleanup deleted the held room")
	}
}
