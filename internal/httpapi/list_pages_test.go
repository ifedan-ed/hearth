package httpapi_test

import (
	"context"
	"testing"
)

// TestListPages: the long lists of Administration, and the notifications,
// come a page at a time, with how many there are, and are searched over
// all of them and not a page; asked as before, they answer as before.
func TestListPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	boss := e.user("boss", true, "")
	for _, n := range []string{"ann", "ben", "cat", "dan"} {
		e.user(n, false, "user")
	}
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	ask := func(path, key string) ([]any, float64) {
		t.Helper()
		b := must(t, admin.do("GET", "/api/v1"+path, nil), 200).body
		rows, _ := b[key].([]any)
		total, _ := b["total"].(float64)
		return rows, total
	}
	all, total := ask("/admin/users", "users")
	if len(all) != int(total) || len(all) < 5 {
		t.Fatalf("users: %d of %v", len(all), total)
	}
	two, of := ask("/admin/users?limit=2&offset=2", "users")
	if len(two) != 2 || of != total || two[0].(map[string]any)["username"] != all[2].(map[string]any)["username"] {
		t.Fatalf("second page: %v of %v", two, of)
	}
	if one, of := ask("/admin/users?limit=2&q=DAN", "users"); len(one) != 1 || of != 1 {
		t.Fatalf("found %v of %v", one, of)
	}

	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO notifications (user_id, kind, subject, link)
		SELECT $1, 'share', 'Note ' || g, '/' FROM generate_series(1, 60) g`, boss.ID); err != nil {
		t.Fatal(err)
	}
	first, _ := ask("/notifications", "items")
	if len(first) != 50 || first[0].(map[string]any)["subject"] != "Note 60" {
		t.Fatalf("%d notifications, first %v", len(first), first[0])
	}
	last := first[49].(map[string]any)["id"].(float64)
	rest, _ := ask("/notifications?before="+itoa(int64(last)), "items")
	if len(rest) != 10 || rest[0].(map[string]any)["subject"] != "Note 10" {
		t.Fatalf("%d older notifications: %v", len(rest), rest)
	}

	entries, n := ask("/admin/audit?limit=200", "entries")
	if len(entries) != int(n) || len(entries) < 2 {
		t.Fatalf("audit: %d of %v", len(entries), n)
	}
	if page, of := ask("/admin/audit?limit=1&offset=1", "entries"); len(page) != 1 || of != n || page[0].(map[string]any)["id"] != entries[1].(map[string]any)["id"] {
		t.Fatalf("audit's second page: %v of %v", page, of)
	}
	if none, of := ask("/admin/audit?q=nobody-of-this-name", "entries"); len(none) != 0 || of != 0 {
		t.Fatalf("found %v of %v", none, of)
	}
	if jobs, of := ask("/admin/jobs?limit=50&q=no-such-kind", "jobs"); len(jobs) != 0 || of != 0 {
		t.Fatalf("jobs: %v of %v", jobs, of)
	}
}
