package shares_test

import (
	"testing"

	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/shares"
)

// names lists the top of a person's files.
func names(t *testing.T, e *env, u files.User) map[string]bool {
	t.Helper()
	_, kids, err := e.files.List(e.ctx, u, "/")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, k := range kids {
		out[k.Name] = true
	}
	return out
}

// incoming is u's Shared, With you, by name.
func incoming(t *testing.T, e *env, u files.User) map[string]shares.Incoming {
	t.Helper()
	list, err := e.sh.SharedWithMe(e.ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]shares.Incoming{}
	for _, in := range list {
		out[in.Name] = in
	}
	return out
}

// syncPoints are the places of u's mounts given to sync clients.
func syncPoints(t *testing.T, e *env, u files.User) map[string]bool {
	t.Helper()
	ms, err := e.files.SyncMounts(e.ctx, u, false)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, m := range ms {
		out[m.Point] = true
	}
	return out
}

// TestSharePlacedAtOnce (2026-12-04): a share to a person,
// or to a group they are in, is in their files at once, at the top under
// its name or the first free " (2)" beside their own, listed with its
// place under Shared and given to their sync clients, with nothing to
// accept. One they removed from their files stays removed until Add to My
// files.
func TestSharePlacedAtOnce(t *testing.T) {
	e := newEnv(t, false)
	dan, eve := e.user("dan", "user"), e.user("eve", "user")
	e.files.Mkdir(e.ctx, dan, "/Holiday")
	e.files.Mkdir(e.ctx, dan, "/Kin")
	e.files.Mkdir(e.ctx, eve, "/Holiday") // eve's own folder of the same name
	g, _ := e.q.CreateGroup(e.ctx, "Kin")
	_ = e.q.AddGroupMember(e.ctx, store.AddGroupMemberParams{GroupID: g.ID, UserID: eve.ID})

	sh, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Holiday", Type: shares.TypeUser, WithID: eve.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Kin", Type: shares.TypeGroup, WithID: g.ID}); err != nil {
		t.Fatal(err)
	}
	if top := names(t, e, eve); !top["Holiday"] || !top["Holiday (2)"] || !top["Kin"] {
		t.Fatalf("eve's top: %v", top)
	}
	if in := incoming(t, e, eve); in["Holiday"].Path != "/Holiday (2)" || in["Holiday"].Open != "" || in["Kin"].Path != "/Kin" {
		t.Fatalf("with eve: %+v", in)
	}
	if pts := syncPoints(t, e, eve); !pts["Holiday (2)"] || !pts["Kin"] {
		t.Fatalf("eve's sync mounts: %v", pts)
	}
	// Add to My files answers where it already is.
	if n, err := e.files.PlaceShare(e.ctx, eve, sh.ID); err != nil || n.Path != "/Holiday (2)" || n.Mount != files.MountShare {
		t.Fatalf("placed: %+v %v", n, err)
	}

	// Removed from her files: it does not come back by itself.
	if err := e.files.Delete(e.ctx, eve, "/Holiday (2)", nil); err != nil {
		t.Fatal(err)
	}
	e.files.Invalidate(eve.ID)
	if names(t, e, eve)["Holiday (2)"] {
		t.Fatal("a removed share came back by itself")
	}
	if in := incoming(t, e, eve); in["Holiday"].Path != "" || in["Holiday"].Open != "" {
		t.Fatalf("removed: %+v", in["Holiday"])
	}
	if n, err := e.files.PlaceShare(e.ctx, eve, sh.ID); err != nil || n.Path != "/Holiday (2)" {
		t.Fatalf("back: %+v %v", n, err)
	}
}

// TestSharePlacementByHand: a person who adds shares by hand (Settings,
// Files) finds a new share under Shared only, until Add to My files,
// which places it at the top under a free name; a share from before step
// S6 (auto_place) and everything shared with a guest are placed when
// first seen all the same; turning the setting off places every share
// still waiting, as the migration's default does for shares waiting today.
func TestSharePlacementByHand(t *testing.T) {
	e := newEnv(t, false)
	dan, eve := e.user("dan", "user"), e.user("eve", "user")
	e.byHand(eve)
	if st, err := e.sh.SettingsOf(e.ctx, eve); err != nil || !st.AddManually {
		t.Fatalf("eve's settings: %+v %v", st, err)
	}
	if st, err := e.sh.SettingsOf(e.ctx, dan); err != nil || st.AddManually {
		t.Fatalf("dan's settings (none saved): %+v %v", st, err)
	}
	e.files.Mkdir(e.ctx, dan, "/Holiday")
	e.files.Mkdir(e.ctx, dan, "/Old")
	e.files.Mkdir(e.ctx, dan, "/Later")
	e.files.Mkdir(e.ctx, eve, "/Holiday") // eve's own folder of the same name

	// A share from before step S6: placed when first seen, as always.
	old, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Old", Type: shares.TypeUser, WithID: eve.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, "UPDATE shares SET auto_place = true WHERE id = $1", old.ID); err != nil {
		t.Fatal(err)
	}
	e.files.Invalidate(eve.ID)

	sh, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Holiday", Type: shares.TypeUser, WithID: eve.ID})
	if err != nil {
		t.Fatal(err)
	}
	top := names(t, e, eve)
	if !top["Old"] || top["Holiday (2)"] || !top["Holiday"] {
		t.Fatalf("eve's top: %v", top)
	}
	if in := incoming(t, e, eve); in["Holiday"].Path != "" || in["Holiday"].Open == "" || in["Old"].Path != "/Old" {
		t.Fatalf("with eve: %+v", in)
	}
	if syncPoints(t, e, eve)["Holiday (2)"] {
		t.Fatal("a waiting share went to eve's sync clients")
	}

	// Add to My files: at the top, beside her own Holiday.
	n, err := e.files.PlaceShare(e.ctx, eve, sh.ID)
	if err != nil || n.Path != "/Holiday (2)" || n.Mount != files.MountShare {
		t.Fatalf("placed: %+v %v", n, err)
	}
	if again, err := e.files.PlaceShare(e.ctx, eve, sh.ID); err != nil || again.Path != n.Path {
		t.Fatalf("placed twice: %+v %v", again, err)
	}
	// Someone it does not reach cannot place it.
	cy := e.user("cy", "user")
	if _, err := e.files.PlaceShare(e.ctx, cy, sh.ID); err == nil {
		t.Fatal("cy placed a share that is not his")
	}

	// Turned off: what still waits is placed on the next request, under
	// the next free name; nothing already placed moves.
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Later", Type: shares.TypeUser, WithID: eve.ID}); err != nil {
		t.Fatal(err)
	}
	if names(t, e, eve)["Later"] {
		t.Fatal("placed while eve adds by hand")
	}
	if _, err := e.sh.SetSettings(e.ctx, eve, shares.ShareSettings{AddManually: false}); err != nil {
		t.Fatal(err)
	}
	if top := names(t, e, eve); !top["Later"] || !top["Holiday (2)"] || !top["Old"] {
		t.Fatalf("eve's top once placed at once: %v", top)
	}

	// A guest's shares are in their files at once whatever they chose
	// (they have no files of their own to keep them apart from).
	g := e.user("gus", "guest")
	e.byHand(g)
	if _, err := e.sh.Create(e.ctx, dan, shares.Request{Path: "/Holiday", Type: shares.TypeUser, WithID: g.ID}); err != nil {
		t.Fatal(err)
	}
	if !names(t, e, g)["Holiday"] {
		t.Fatal("the guest's share is not in their files")
	}
}

// TestLeaveSharesTogether: a folder that reaches somebody by two shares is
// left by both or by neither. Here the second write is refused.
func TestLeaveSharesTogether(t *testing.T) {
	e := newEnv(t, false)
	dan, eve := e.user("dan", "user"), e.user("eve", "user")
	g, err := e.q.CreateGroup(e.ctx, "Kin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO group_members (group_id, user_id) VALUES ($1, $2)`, g.ID, eve.ID); err != nil {
		t.Fatal(err)
	}
	e.files.Mkdir(e.ctx, dan, "/Trip")
	for _, r := range []shares.Request{{Path: "/Trip", Type: shares.TypeUser, WithID: eve.ID}, {Path: "/Trip", Type: shares.TypeGroup, WithID: g.ID}} {
		if _, err := e.sh.Create(e.ctx, dan, r); err != nil {
			t.Fatal(err)
		}
	}
	if !names(t, e, eve)["Trip"] {
		t.Fatal("the folder did not reach eve")
	}
	if _, err := e.pool.Exec(e.ctx, `CREATE FUNCTION test_second_hidden() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NEW.hidden AND EXISTS (SELECT 1 FROM share_mounts WHERE user_id = NEW.user_id AND hidden AND share_id <> NEW.share_id) THEN
			RAISE EXCEPTION 'refused by the test';
		END IF;
		RETURN NEW; END $$;
		CREATE TRIGGER test_second_hidden BEFORE INSERT OR UPDATE ON share_mounts FOR EACH ROW EXECUTE FUNCTION test_second_hidden()`); err != nil {
		t.Fatal(err)
	}
	if err := e.files.Delete(e.ctx, eve, "/Trip", nil); err == nil {
		t.Fatal("the second write was not refused: the folder came by one share only")
	}
	var hidden int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM share_mounts WHERE user_id = $1 AND hidden`, eve.ID).Scan(&hidden); err != nil {
		t.Fatal(err)
	}
	if hidden != 0 {
		t.Fatalf("leaving answered an error, but %d share is left already", hidden)
	}
	if _, err := e.pool.Exec(e.ctx, `DROP TRIGGER test_second_hidden ON share_mounts`); err != nil {
		t.Fatal(err)
	}
	if err := e.files.Delete(e.ctx, eve, "/Trip", nil); err != nil {
		t.Fatal(err)
	}
	if names(t, e, eve)["Trip"] {
		t.Fatal("left, and still there")
	}
}
