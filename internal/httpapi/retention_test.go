package httpapi_test

import (
	"context"
	"testing"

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
