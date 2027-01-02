package httpapi_test

import (
	"context"
	"testing"

	"hearth/internal/audit"
)

// TestTeamPassesToSomeoneWhoCanRunIt: a deleted owner's team goes to a
// member who can sign in, before somebody disabled, and never to a guest;
// a team of guests alone stays as it is, without an owner.
func TestTeamPassesToSomeoneWhoCanRunIt(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ann, gus, dee, mo := e.user("ann", false, ""), e.user("gus@uni.ac.uk", false, "guest"), e.user("dee", false, ""), e.user("mo", false, "")
	o := e.client()
	must(t, o.signin("ann", pw), 200)
	team := num(t, obj(must(t, o.do("POST", "/api/v1/teams", map[string]string{"name": "Crew"}), 201).body["team"]), "id")
	// In this order of service: the guest, the disabled member, Mo.
	for i, id := range []int64{gus.ID, dee.ID, mo.ID} {
		if _, err := e.app.Pool.Exec(ctx, `INSERT INTO team_members (team_id, user_id, role, added_at) VALUES ($1, $2, 'member', now() + make_interval(secs => $3))`, team, id, i+1); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.app.Users.SetDisabled(ctx, audit.Actor{Name: "test"}, dee.ID, true); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ gone, owner int64 }{{ann.ID, mo.ID}, {mo.ID, dee.ID}, {dee.ID, 0}} {
		if _, err := e.app.Users.Delete(ctx, audit.Actor{Name: "test"}, step.gone); err != nil {
			t.Fatal(err)
		}
		var owner int64
		if err := e.app.Pool.QueryRow(ctx, `SELECT coalesce(max(user_id), 0) FROM team_members WHERE team_id = $1 AND role = 'owner'`, team).Scan(&owner); err != nil || owner != step.owner {
			t.Fatalf("after %d went the owner is %d, want %d (%v)", step.gone, owner, step.owner, err)
		}
	}
	if n := e.dbCount(`SELECT count(*) FROM team_members WHERE team_id = $1`, team); n != 1 {
		t.Fatalf("%d members left, want the guest", n)
	}
	// Its last member gone, so is the team.
	if _, err := e.app.Users.Delete(ctx, audit.Actor{Name: "test"}, gus.ID); err != nil {
		t.Fatal(err)
	}
	if n := e.dbCount(`SELECT count(*) FROM teams WHERE id = $1`, team); n != 0 {
		t.Fatal("a team without members stayed")
	}
}

// TestOnlyMemberOfAHeldTeam: deleting the only member of a team whose space
// is under a legal hold is refused before anything of theirs goes, and in
// the daily round neither that nor an account that fails keeps the others
// from being deleted.
func TestOnlyMemberOfAHeldTeam(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	ann, bad, last := e.user("ann", false, ""), e.user("bad", false, ""), e.user("last", false, "")
	admin, o := e.client(), e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, o.signin("ann", pw), 200)
	team := num(t, obj(must(t, o.do("POST", "/api/v1/teams", map[string]string{"name": "Crew"}), 201).body["team"]), "id")
	space := e.dbCount(`SELECT id FROM spaces WHERE team_id = $1`, team)
	must(t, admin.do("PUT", "/api/v1/admin/holds/spaces/"+itoa(space), map[string]any{"reason": "Case 7"}), 204)
	must(t, o.put("/mine.txt", "mine"), 200)
	if r := admin.do("DELETE", "/api/v1/admin/users/"+itoa(ann.ID), nil); r.status != 409 || r.code() != "legal_hold" {
		t.Fatalf("deleted under the hold: %d %s", r.status, r.raw)
	}
	must(t, o.do("GET", "/api/v1/files/content?path="+q("/mine.txt"), nil), 200)

	if _, err := e.app.Pool.Exec(ctx, `UPDATE users SET disabled_at = now(), deleted_at = now() - interval '31 days' WHERE id = ANY($1)`,
		[]int64{ann.ID, bad.ID, last.ID}); err != nil {
		t.Fatal(err)
	}
	e.app.Users.OnDelete(func(_ context.Context, id int64) error {
		if id == bad.ID {
			return context.DeadlineExceeded
		}
		return nil
	})
	if n, err := e.app.Users.FinishDeletions(ctx); n != 1 || err == nil {
		t.Fatalf("finished %d deletions (%v), want one and the failure said", n, err)
	}
	if n := e.dbCount(`SELECT count(*) FROM users WHERE id = ANY($1)`, []int64{ann.ID, bad.ID, last.ID}); n != 2 {
		t.Fatalf("%d accounts left, want 2", n)
	}
}
