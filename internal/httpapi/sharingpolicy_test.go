package httpapi_test

import (
	"context"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/users"
)

// TestSharingPolicy: a group's sharing policy holds its members' links
// when made, changed and opened (a link made before stops working while
// it does not meet the policy, and works again once it does), refuses
// sharing with guests and other servers, leaves people outside the group
// alone, and the strictest of everyone's and the group's wins; Boot
// carries it; the admin sees how many links it stops.
func TestSharingPolicy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	nurse := e.user("nurse", false, "user")
	clerkU := e.user("clerk", false, "user")
	guest, err := e.app.Users.Create(ctx, audit.Actor{Name: "test"}, users.NewUser{Username: "ada@uni.example.ac.uk", Email: "ada@uni.example.ac.uk",
		Password: "nobody knows this one", Kind: users.KindGuest})
	if err != nil {
		t.Fatal(err)
	}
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
	for _, w := range []*client{c, clerk} {
		must(t, w.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Notes"}), 201)
		must(t, w.put("/Notes/a.txt", "hello"), 200)
	}
	link := func(w *client, body map[string]any) resp {
		body["path"], body["type"] = "/Notes", "link"
		return w.do("POST", "/api/v1/shares", body)
	}
	visitor := e.client()
	opens := func(token string) int { return visitor.do("GET", "/api/v1/public/"+token, nil).status }

	// Made before any policy: no password, no end.
	before := must(t, link(c, map[string]any{}), 201)
	old := before.body["token"].(string)
	oldID := int64(before.body["id"].(float64))
	if s := opens(old); s != 200 {
		t.Fatalf("link before the policy: %d", s)
	}

	// A password and an end within 7 days.
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "linkPassword": true, "linkDays": 7})
	if r := must(t, c.do("GET", "/api/v1/auth/me", nil), 200); r.body["sharing"] == nil {
		t.Fatalf("boot: %s", r.raw)
	}
	if s := opens(old); s != 404 {
		t.Fatalf("a link the policy stops still opens: %d", s)
	}
	if r := link(c, map[string]any{}); r.status != 422 || r.code() != "link_password_required" {
		t.Fatalf("link without a password: %d %s", r.status, r.raw)
	}
	far := time.Now().Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)
	if r := link(c, map[string]any{"password": "secret pw", "expiresAt": far}); r.status != 422 || r.code() != "link_end_required" {
		t.Fatalf("link ending too late: %d %s", r.status, r.raw)
	}
	// No end asked: it ends at the policy's limit.
	ok := must(t, link(c, map[string]any{"password": "secret pw"}), 201)
	end, _ := time.Parse(time.RFC3339, ok.body["expiresAt"].(string))
	if d := time.Until(end); d < 6*24*time.Hour || d > 7*24*time.Hour+time.Minute {
		t.Fatalf("end at the limit: %s", ok.raw)
	}
	if s := opens(ok.body["token"].(string)); s != 401 {
		t.Fatalf("a link that meets the policy: %d", s)
	}
	// A change that would break it is refused; one that meets it makes the
	// old link work again.
	if r := c.do("PATCH", "/api/v1/shares/"+itoa(int64(ok.body["id"].(float64))), map[string]any{"password": ""}); r.status != 422 {
		t.Fatalf("password taken off under the policy: %d %s", r.status, r.raw)
	}
	must(t, c.do("PATCH", "/api/v1/shares/"+itoa(oldID), map[string]any{"password": "secret pw"}), 200)
	if s := opens(old); s != 401 {
		t.Fatalf("the old link with a password and the limit's end: %d", s)
	}
	// Someone the policy does not cover.
	clerkLink := must(t, link(clerk, map[string]any{}), 201).body["token"].(string)

	// The admin sees what a stricter policy would stop: no links at all
	// stops both of nurse's links.
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "noLinks": true, "noGuests": true, "noFederation": true})
	pols := must(t, admin.do("GET", "/api/v1/admin/security", nil), 200).body["policies"].([]any)
	if p := pols[0].(map[string]any); p["linksStopped"] != float64(2) {
		t.Fatalf("links stopped: %v", p)
	}
	if r := link(c, map[string]any{"password": "secret pw"}); r.status != 403 || r.code() != "links_off" {
		t.Fatalf("a link under no links: %d %s", r.status, r.raw)
	}
	if r := c.do("POST", "/api/v1/shares", map[string]any{"path": "/Notes", "type": "email", "with": "someone@hospital.org"}); r.status != 403 {
		t.Fatalf("a link by mail under no links: %d %s", r.status, r.raw)
	}
	if s := opens(old); s != 404 {
		t.Fatalf("old link under no links: %d", s)
	}
	// Guests: neither a new address nor a guest's account.
	if r := c.do("POST", "/api/v1/shares", map[string]any{"path": "/Notes", "type": "guest", "with": "bob@uni.example.ac.uk"}); r.status != 403 || r.code() != "guests_off" {
		t.Fatalf("a guest under no guests: %d %s", r.status, r.raw)
	}
	if r := c.do("POST", "/api/v1/shares", map[string]any{"path": "/Notes", "type": "user", "withId": guest.ID}); r.status != 403 || r.code() != "guests_off" {
		t.Fatalf("a guest's account under no guests: %d %s", r.status, r.raw)
	}
	if r := c.do("POST", "/api/v1/shares", map[string]any{"path": "/Notes", "type": "remote", "with": "bob@cloud.example.org"}); r.status != 403 || r.code() != "federation_off" {
		t.Fatalf("another server under no federation: %d %s", r.status, r.raw)
	}
	// Members still share with each other; clerk is untouched.
	must(t, c.do("POST", "/api/v1/shares", map[string]any{"path": "/Notes", "type": "user", "withId": clerkU.ID}), 201)
	if s := opens(clerkLink); s != 200 {
		t.Fatalf("clerk's link: %d", s)
	}
	must(t, clerk.do("POST", "/api/v1/shares", map[string]any{"path": "/Notes", "type": "user", "withId": guest.ID}), 201)

	// Everyone's stricter than nothing: clerk's link stops too.
	setPolicy(t, admin, 0, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "noLinks": true})
	if s := opens(clerkLink); s != 404 {
		t.Fatalf("clerk's link under everyone's: %d", s)
	}
	must(t, admin.do("PUT", "/api/v1/admin/security/policies/0", map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "linkDays": 400}), 422)

	// No policy: the links made before work again.
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/0", nil), 204)
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/"+itoa(ward), nil), 204)
	if s := opens(clerkLink); s != 200 {
		t.Fatalf("clerk's link after: %d", s)
	}
	if s := opens(old); s != 401 {
		t.Fatalf("nurse's link after: %d", s)
	}
}
