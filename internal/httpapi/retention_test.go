package httpapi_test

import (
	"context"
	"testing"
	"time"

	"hearth/internal/audit"
)

// TestRetentionPolicy: a group's "keep for N days" keeps its members'
// deleted files from being deleted for good (by them or by the daily
// expiry) until N days have passed, the longest policy winning; a legal
// hold on a person keeps their trash, every version of their files and
// their account until it is released, audited both ways; people neither
// covers keep Hearth's ordinary rules.
func TestRetentionPolicy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	nurse := e.user("nurse", false, "user")
	e.user("clerk", false, "user")
	ward := groupID(t, e, "Ward 4")
	if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, nurse.ID, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	c := e.client()
	must(t, c.signin("nurse", pw), 200)
	clerk := e.client()
	must(t, clerk.signin("clerk", pw), 200)
	trash := func(w *client) []any { return must(t, w.do("GET", "/api/v1/trash", nil), 200).body["items"].([]any) }
	trashed := func(w *client, name string) string {
		must(t, w.put("/"+name, "notes"), 200)
		must(t, w.do("DELETE", "/api/v1/files?path="+q("/"+name), nil), 204)
		for _, it := range trash(w) {
			if it := it.(map[string]any); it["name"] == name {
				return itoa(int64(it["id"].(float64)))
			}
		}
		t.Fatalf("%s not in the trash", name)
		return ""
	}
	age := func(days int) {
		if _, err := e.app.Pool.Exec(ctx, `UPDATE trash_items SET deleted_at = now() - make_interval(days => $1)`, days); err != nil {
			t.Fatal(err)
		}
	}

	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "keepDays": 30})
	setPolicy(t, admin, 0, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "keepDays": 0})
	id := trashed(c, "a.txt")
	if r := c.do("DELETE", "/api/v1/trash/"+id, nil); r.status != 403 || r.code() != "kept" {
		t.Fatalf("deleted for good within the kept days: %d %s", r.status, r.raw)
	}
	if r := c.do("DELETE", "/api/v1/trash", nil); r.status != 403 || len(trash(c)) != 1 {
		t.Fatalf("emptied within the kept days: %d %v", r.status, trash(c))
	}
	// Someone neither covers: as before.
	cid := trashed(clerk, "b.txt")
	must(t, clerk.do("DELETE", "/api/v1/trash/"+cid, nil), 204)

	// The daily expiry (TRASH_DAYS 30): an item 40 days old under a 60
	// day policy stays; under 30 it goes.
	setPolicy(t, admin, 0, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "keepDays": 60})
	age(40)
	if _, err := e.app.Files.ExpireTrash(ctx); err != nil {
		t.Fatal(err)
	}
	if len(trash(c)) != 1 {
		t.Fatal("expired within the longest kept days")
	}
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/0", nil), 204)
	if _, err := e.app.Files.ExpireTrash(ctx); err != nil {
		t.Fatal(err)
	}
	if len(trash(c)) != 0 {
		t.Fatalf("still there past the kept days: %v", trash(c))
	}

	// A legal hold: nothing of nurse's goes for good, whatever its age,
	// and the account stays.
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/"+itoa(ward), nil), 204)
	must(t, admin.do("PUT", "/api/v1/admin/holds/"+itoa(nurse.ID), map[string]any{"reason": "Case 12"}), 204)
	holds := must(t, admin.do("GET", "/api/v1/admin/holds", nil), 200).body["holds"].([]any)
	if len(holds) != 1 || holds[0].(map[string]any)["username"] != "nurse" || holds[0].(map[string]any)["reason"] != "Case 12" {
		t.Fatalf("holds: %v", holds)
	}
	id = trashed(c, "c.txt")
	age(400)
	if r := c.do("DELETE", "/api/v1/trash/"+id, nil); r.status != 403 || r.code() != "legal_hold" {
		t.Fatalf("deleted under a hold: %d %s", r.status, r.raw)
	}
	if _, err := e.app.Files.ExpireTrash(ctx); err != nil || len(trash(c)) != 1 {
		t.Fatalf("expired under a hold: %v %v", err, trash(c))
	}
	// Every version is kept (four writes in a moment would thin to one or
	// two), for nurse and not for clerk.
	for _, w := range []*client{c, clerk} {
		for _, body := range []string{"one", "two", "three", "four"} {
			must(t, w.put("/v.txt", body), 200)
		}
	}
	if vs := must(t, c.do("GET", "/api/v1/files/versions?path="+q("/v.txt"), nil), 200).body["versions"].([]any); len(vs) != 3 {
		t.Fatalf("versions under a hold: %d", len(vs))
	}
	if vs := must(t, clerk.do("GET", "/api/v1/files/versions?path="+q("/v.txt"), nil), 200).body["versions"].([]any); len(vs) >= 3 {
		t.Fatalf("clerk's versions were not thinned: %d", len(vs))
	}
	if r := admin.do("DELETE", "/api/v1/admin/users/"+itoa(nurse.ID), nil); r.status != 409 || r.code() != "legal_hold" {
		t.Fatalf("account deleted under a hold: %d %s", r.status, r.raw)
	}

	// Released: the ordinary rules again; both recorded.
	must(t, admin.do("DELETE", "/api/v1/admin/holds/"+itoa(nurse.ID), nil), 204)
	must(t, admin.do("DELETE", "/api/v1/admin/holds/"+itoa(nurse.ID), nil), 404)
	must(t, c.do("DELETE", "/api/v1/trash/"+id, nil), 204)
	acts := map[string]bool{}
	for _, en := range must(t, admin.do("GET", "/api/v1/admin/audit?prefix=admin.", nil), 200).body["entries"].([]any) {
		acts[en.(map[string]any)["action"].(string)] = true
	}
	if !acts[audit.LegalHoldOn] || !acts[audit.LegalHoldOff] {
		t.Fatalf("holds not audited: %v", acts)
	}
}

// TestRetentionUndoneDuringTheRound: a deletion an admin undoes while the
// round removes the accounts before it is not finished.
func TestRetentionUndoneDuringTheRound(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	first, second := e.user("first", false, "user"), e.user("second", false, "user")
	if _, err := e.app.Pool.Exec(ctx, `UPDATE users SET disabled_at = now(), deleted_at = now() - interval '31 days' WHERE id = ANY($1)`,
		[]int64{first.ID, second.ID}); err != nil {
		t.Fatal(err)
	}
	e.app.Users.OnDelete(func(ctx context.Context, id int64) error {
		if id == first.ID {
			return e.app.Users.SetDisabled(ctx, audit.Actor{Name: "test"}, second.ID, false)
		}
		return nil
	})
	if n, err := e.app.Users.FinishDeletions(ctx); err != nil || n != 1 {
		t.Fatalf("finished %d deletions (%v), want 1", n, err)
	}
	if u, err := e.app.Users.Get(ctx, second.ID); err != nil || u.Disabled {
		t.Fatalf("the account whose deletion was undone: %+v %v", u, err)
	}
}

// TestRetentionKeepsDeletedAccount: deleting someone whose deleted files a
// policy keeps disables the account and keeps everything until the kept
// days pass (docs/todo.md: the deletion emptied the trash at once);
// enabling it undoes the deletion, the daily round finishes it, a legal
// hold stops the round, and someone no policy covers goes at once.
func TestRetentionKeepsDeletedAccount(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	nurse := e.user("nurse", false, "user")
	clerk := e.user("clerk", false, "user")
	ward := groupID(t, e, "Ward 4")
	if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, nurse.ID, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "keepDays": 30})
	c := e.client()
	must(t, c.signin("nurse", pw), 200)
	must(t, c.put("/a.txt", "notes"), 200)
	must(t, c.do("DELETE", "/api/v1/files?path="+q("/a.txt"), nil), 204)
	trashed := func() int {
		var n int
		if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM trash_items WHERE owner_key = 'home:' || $1::bigint`, nurse.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	finish := func(want int) {
		t.Helper()
		if n, err := e.app.Users.FinishDeletions(ctx); err != nil || n != want {
			t.Fatalf("finished %d deletions (%v), want %d", n, err, want)
		}
	}
	path := "/api/v1/admin/users/" + itoa(nurse.ID)

	r := must(t, admin.do("DELETE", path, nil), 200)
	until, err := time.Parse(time.RFC3339, r.body["keptUntil"].(string))
	if err != nil || until.Sub(time.Now().AddDate(0, 0, 30)).Abs() > time.Minute {
		t.Fatalf("kept until %v (%v)", r.body["keptUntil"], err)
	}
	if got := must(t, admin.do("GET", path, nil), 200).body; got["disabled"] != true || got["deletedAt"] == nil {
		t.Fatalf("after the deletion: %v", got)
	}
	must(t, c.do("GET", "/api/v1/trash", nil), 401)
	if r := e.client().signin("nurse", pw); r.status == 200 {
		t.Fatal("a deleted account signed in")
	}
	if trashed() != 1 {
		t.Fatal("the trash went with the deletion")
	}
	must(t, admin.do("DELETE", path, nil), 200) // again: still kept
	finish(0)

	// Enabled again: the deletion is undone.
	if got := must(t, admin.do("PATCH", path, map[string]any{"disabled": false}), 200).body; got["deletedAt"] != nil {
		t.Fatalf("enabled but still deleted: %v", got)
	}
	must(t, e.client().signin("nurse", pw), 200)

	// Deleted again and the days passed: a hold stops the round, its
	// release lets it finish, and the account goes with its trash.
	must(t, admin.do("DELETE", path, nil), 200)
	if _, err := e.app.Pool.Exec(ctx, `UPDATE users SET deleted_at = now() - interval '31 days' WHERE id = $1`, nurse.ID); err != nil {
		t.Fatal(err)
	}
	must(t, admin.do("PUT", "/api/v1/admin/holds/"+itoa(nurse.ID), map[string]any{"reason": "Case 12"}), 204)
	finish(0)
	must(t, admin.do("DELETE", "/api/v1/admin/holds/"+itoa(nurse.ID), nil), 204)
	finish(1)
	must(t, admin.do("GET", path, nil), 404)
	if trashed() != 0 {
		t.Fatal("the trash outlived the account")
	}

	// No policy covers clerk: gone at once.
	must(t, admin.do("DELETE", "/api/v1/admin/users/"+itoa(clerk.ID), nil), 204)
	must(t, admin.do("GET", "/api/v1/admin/users/"+itoa(clerk.ID), nil), 404)
	acts := map[string]bool{}
	for _, en := range must(t, admin.do("GET", "/api/v1/admin/audit?prefix=admin.", nil), 200).body["entries"].([]any) {
		acts[en.(map[string]any)["action"].(string)] = true
	}
	if !acts[audit.UserDeletionKept] || !acts[audit.UserDeleted] {
		t.Fatalf("not audited: %v", acts)
	}
}
