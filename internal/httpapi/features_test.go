package httpapi_test

import (
	"bufio"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"hearth/internal/db/store"
)

func TestAdminManagesAccountsAndGroups(t *testing.T) {
	e := newEnv(t)
	e.user("admin", true, "user")
	a := e.client()
	must(t, a.signin("admin", pw), 200)

	g := must(t, a.do("POST", "/api/v1/admin/groups", map[string]string{"name": "Family"}), 201)
	gid := int64(g.body["id"].(float64))
	must(t, a.do("POST", "/api/v1/admin/groups", map[string]string{"name": "family"}), 409)

	r := must(t, a.do("POST", "/api/v1/admin/users", map[string]any{
		"username": "ada", "email": "ada@example.com", "displayName": "Ada", "password": pw, "groupIds": []int64{gid},
	}), 201)
	ada := int64(r.body["id"].(float64))
	if groups := r.body["groups"].([]any); len(groups) != 1 {
		t.Fatalf("groups: %v", groups)
	}
	must(t, a.do("POST", "/api/v1/admin/users", map[string]any{"username": "ADA", "password": pw}), 409)
	must(t, a.do("POST", "/api/v1/admin/users", map[string]any{"username": "has space", "password": pw}), 422)
	must(t, a.do("POST", "/api/v1/admin/users", map[string]any{"username": "short", "password": "short"}), 422)

	list := must(t, a.do("GET", "/api/v1/admin/users?q=ad", nil), 200)
	if list.body["total"].(float64) != 2 || len(list.body["users"].([]any)) != 2 {
		t.Fatalf("list: %s", list.raw)
	}
	members := must(t, a.do("GET", "/api/v1/admin/groups/"+itoa(gid)+"/members", nil), 200)
	if len(members.body["members"].([]any)) != 1 {
		t.Fatal(members.raw)
	}

	// Ada signs in by email; an admin's reset ends her session.
	c := e.client()
	must(t, c.signin("ADA@example.com", pw), 200)
	must(t, a.do("POST", "/api/v1/admin/users/"+itoa(ada)+"/password", map[string]string{"password": "reset by the admin"}), 204)
	must(t, c.do("GET", "/api/v1/auth/me", nil), 401)
	must(t, c.signin("ada", "reset by the admin"), 200)

	// Admin rights, groups, then deletion.
	must(t, a.do("PATCH", "/api/v1/admin/users/"+itoa(ada), map[string]any{"isAdmin": true, "groupIds": []int64{}}), 200)
	got := must(t, a.do("GET", "/api/v1/admin/users/"+itoa(ada), nil), 200)
	if got.body["isAdmin"] != true || len(got.body["groups"].([]any)) != 0 {
		t.Fatal(got.raw)
	}
	must(t, a.do("POST", "/api/v1/admin/users/"+itoa(ada)+"/reset-two-factor", nil), 204)
	must(t, a.do("DELETE", "/api/v1/admin/users/"+itoa(ada), nil), 204)
	must(t, c.do("GET", "/api/v1/auth/me", nil), 401)
	must(t, a.do("GET", "/api/v1/admin/users/"+itoa(ada), nil), 404)
	must(t, a.do("PATCH", "/api/v1/admin/groups/"+itoa(gid), map[string]string{"name": "Kin"}), 204)
	must(t, a.do("DELETE", "/api/v1/admin/groups/"+itoa(gid), nil), 204)

	// Everything above is in the audit log, newest first.
	log := must(t, a.do("GET", "/api/v1/admin/audit?prefix=admin.", nil), 200)
	var actions []string
	for _, x := range log.body["entries"].([]any) {
		actions = append(actions, x.(map[string]any)["action"].(string))
	}
	joined := strings.Join(actions, " ")
	for _, want := range []string{"admin.group_deleted", "admin.group_renamed", "admin.user_deleted", "admin.user_two_factor_reset",
		"admin.user_groups_changed", "admin.user_admin_changed", "admin.user_password_reset", "admin.user_created", "admin.group_created"} {
		if !strings.Contains(joined, want) {
			t.Errorf("audit log lacks %s: %v", want, actions)
		}
	}
	signins := must(t, a.do("GET", "/api/v1/admin/audit?prefix=signin.", nil), 200)
	if !strings.Contains(string(signins.raw), `"signin.ok"`) {
		t.Fatal("sign-ins not logged")
	}
	// The log never holds a secret.
	all := must(t, a.do("GET", "/api/v1/admin/audit?limit=200", nil), 200)
	if strings.Contains(string(all.raw), pw) || strings.Contains(string(all.raw), "reset by the admin") {
		t.Fatal("a password reached the audit log")
	}
}

// openStream connects to the event stream and returns its lines.
func openStream(t *testing.T, c *client) (<-chan string, func()) {
	req, _ := http.NewRequest("GET", c.e.base+"/api/v1/events", nil)
	if c.app {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	res, err := c.hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	lines := make(chan string, 100)
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	return lines, func() { res.Body.Close() }
}

// waitFor reads lines until one contains want, and gives it.
func waitFor(t *testing.T, lines <-chan string, want string) string {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatalf("stream ended before %q", want)
			}
			if strings.Contains(l, want) {
				return l
			}
		case <-deadline:
			t.Fatalf("no %q on the stream", want)
		}
	}
}

func TestTeamsNotificationsAndLiveEvents(t *testing.T) {
	e := newEnv(t)
	e.user("owner", false, "user")
	mem := e.user("mem", false, "user")
	guest := e.user("visitor", false, "guest")
	o, m, g := e.client(), e.client(), e.client()
	must(t, o.signin("owner", pw), 200)
	must(t, m.signin("mem", pw), 200)
	must(t, g.signin("visitor", pw), 200)

	lines, stop := openStream(t, m)
	defer stop()
	waitFor(t, lines, "event: hello")

	tm := must(t, o.do("POST", "/api/v1/teams", map[string]string{"name": "Book club"}), 201)
	tid := int64(tm.body["team"].(map[string]any)["id"].(float64))
	must(t, o.do("PUT", "/api/v1/teams/"+itoa(tid)+"/members/"+itoa(mem.ID), map[string]string{"role": "admin"}), 200)

	// Mem's open tab hears of it at once, and the bell has it.
	waitFor(t, lines, "event: notification")
	n := must(t, m.do("GET", "/api/v1/notifications", nil), 200)
	if n.body["unread"].(float64) != 1 || !strings.Contains(string(n.raw), "Book club") {
		t.Fatal(n.raw)
	}
	must(t, m.do("POST", "/api/v1/notifications/read", map[string]any{}), 204)
	if n := must(t, m.do("GET", "/api/v1/notifications", nil), 200); n.body["unread"].(float64) != 0 {
		t.Fatal(n.raw)
	}
	// Mem's other tabs and apps hear of the read, with the count left.
	waitFor(t, lines, "event: notifications")
	if l := waitFor(t, lines, "data: "); !strings.Contains(l, `"t":"read"`) || !strings.Contains(l, `"unread":0`) {
		t.Fatal(l)
	}
	// Dismissed: gone from the bell, and the stream says which one;
	// nobody else's notification can be dismissed.
	id := int64(n.body["items"].([]any)[0].(map[string]any)["id"].(float64))
	must(t, o.do("DELETE", "/api/v1/notifications/"+itoa(id), nil), 204)
	if n := must(t, m.do("GET", "/api/v1/notifications", nil), 200); len(n.body["items"].([]any)) != 1 {
		t.Fatal(n.raw)
	}
	must(t, m.do("DELETE", "/api/v1/notifications/"+itoa(id), nil), 204)
	waitFor(t, lines, "event: notifications")
	if l := waitFor(t, lines, "data: "); !strings.Contains(l, `"t":"removed"`) || !strings.Contains(l, `"id":`+itoa(id)) {
		t.Fatal(l)
	}
	if n := must(t, m.do("GET", "/api/v1/notifications", nil), 200); len(n.body["items"].([]any)) != 0 {
		t.Fatal(n.raw)
	}

	// A guest can be a member, not an admin, and sees only their teams.
	// A team admin cannot appoint admins or change the owner.
	ownerRow := must(t, o.do("GET", "/api/v1/auth/me", nil), 200).body["user"].(map[string]any)
	must(t, m.do("PUT", "/api/v1/teams/"+itoa(tid)+"/members/"+itoa(int64(ownerRow["id"].(float64))), map[string]string{"role": "member"}), 403)
	must(t, o.do("PUT", "/api/v1/teams/"+itoa(tid)+"/members/"+itoa(guest.ID), map[string]string{"role": "admin"}), 422)
	must(t, m.do("PUT", "/api/v1/teams/"+itoa(tid)+"/members/"+itoa(guest.ID), map[string]string{"role": "member"}), 200)
	if r := must(t, g.do("GET", "/api/v1/teams", nil), 200); len(r.body["teams"].([]any)) != 1 {
		t.Fatal(r.raw)
	}
	must(t, g.do("POST", "/api/v1/teams", map[string]string{"name": "Mine"}), 403)
	must(t, g.do("GET", "/api/v1/people?q=o", nil), 403)
	if r := must(t, g.do("GET", "/api/v1/search?q=o", nil), 200); len(r.body["people"].([]any)) != 0 {
		t.Fatal("a guest searched the directory")
	}
	if r := must(t, m.do("GET", "/api/v1/search?q=own", nil), 200); len(r.body["people"].([]any)) != 1 {
		t.Fatal(r.raw)
	}
	// A team one is not in does not exist.
	other := must(t, o.do("POST", "/api/v1/teams", map[string]string{"name": "Private"}), 201)
	pid := int64(other.body["team"].(map[string]any)["id"].(float64))
	must(t, m.do("GET", "/api/v1/teams/"+itoa(pid), nil), 404)
	// The guest may leave; the last owner may not.
	must(t, g.do("DELETE", "/api/v1/teams/"+itoa(tid)+"/members/"+itoa(guest.ID), nil), 204)
	r := must(t, o.do("GET", "/api/v1/teams/"+itoa(tid), nil), 200)
	ownerID := int64(r.body["members"].([]any)[0].(map[string]any)["id"].(float64))
	if r := must(t, o.do("DELETE", "/api/v1/teams/"+itoa(tid)+"/members/"+itoa(ownerID), nil), 409); r.code() != "last_owner" {
		t.Fatal(r.code())
	}
	must(t, m.do("DELETE", "/api/v1/teams/"+itoa(tid), nil), 403)
	must(t, o.do("DELETE", "/api/v1/teams/"+itoa(tid), nil), 204)

	// Signed out from another tab: this tab's stream is told and closes.
	must(t, m.do("POST", "/api/v1/auth/signout", nil), 204)
	other2 := e.client()
	must(t, other2.signin("mem", pw), 200)
	lines2, stop2 := openStream(t, other2)
	defer stop2()
	waitFor(t, lines2, "event: hello")
	must(t, other2.do("POST", "/api/v1/me/password", map[string]string{"current": pw, "new": "another long password"}), 204)
	third := e.client()
	must(t, third.signin("mem", "another long password"), 200)
	must(t, third.do("DELETE", "/api/v1/me/sessions/others", nil), 204)
	waitFor(t, lines2, "event: session_ended")
}

// Two owners leaving a team at the same moment: the second waits for the
// first, then is the last owner and may not leave.
func TestTwoOwnersLeavingAtOnce(t *testing.T) {
	e := newEnv(t)
	first, second := e.user("first", false, "user"), e.user("second", false, "user")
	o, s := e.client(), e.client()
	must(t, o.signin("first", pw), 200)
	must(t, s.signin("second", pw), 200)
	tm := must(t, o.do("POST", "/api/v1/teams", map[string]string{"name": "Pair"}), 201)
	tid := int64(tm.body["team"].(map[string]any)["id"].(float64))
	must(t, o.do("PUT", "/api/v1/teams/"+itoa(tid)+"/members/"+itoa(second.ID), map[string]string{"role": "owner"}), 200)

	// The first's leaving, stopped before it is committed.
	ctx := context.Background()
	tx, err := e.app.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := store.New(tx)
	if err := q.LockTeam(ctx, tid); err != nil {
		t.Fatal(err)
	}
	if err := q.RemoveTeamMember(ctx, store.RemoveTeamMemberParams{TeamID: tid, UserID: first.ID}); err != nil {
		t.Fatal(err)
	}
	left := make(chan resp, 1)
	go func() {
		left <- s.do("DELETE", "/api/v1/teams/"+itoa(tid)+"/members/"+itoa(second.ID), nil)
	}()
	select {
	case r := <-left:
		t.Fatalf("the second did not wait: %d %s", r.status, r.raw)
	case <-time.After(500 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if r := must(t, <-left, 409); r.code() != "last_owner" {
		t.Fatal(r.code())
	}
}

// Clear all removes every notification up to the newest one the asker
// had listed, tells the person's other tabs and apps, and leaves one
// that arrived since.
func TestNotificationsClearedThroughTheNewestListed(t *testing.T) {
	e := newEnv(t)
	e.user("owner", false, "user")
	mem := e.user("mem", false, "user")
	o, m := e.client(), e.client()
	must(t, o.signin("owner", pw), 200)
	must(t, m.signin("mem", pw), 200)
	lines, stop := openStream(t, m)
	defer stop()
	waitFor(t, lines, "event: hello")
	for _, name := range []string{"Choir", "Chess"} {
		tm := must(t, o.do("POST", "/api/v1/teams", map[string]string{"name": name}), 201)
		id := int64(tm.body["team"].(map[string]any)["id"].(float64))
		must(t, o.do("PUT", "/api/v1/teams/"+itoa(id)+"/members/"+itoa(mem.ID), map[string]string{"role": "admin"}), 200)
		waitFor(t, lines, "event: notification")
	}
	two := must(t, m.do("GET", "/api/v1/notifications", nil), 200).body["items"].([]any)
	if len(two) != 2 {
		t.Fatal(two)
	}
	older := int64(two[1].(map[string]any)["id"].(float64))
	must(t, m.do("DELETE", "/api/v1/notifications?through="+itoa(older), nil), 204)
	waitFor(t, lines, "event: notifications")
	if l := waitFor(t, lines, "data: "); !strings.Contains(l, `"t":"cleared"`) || !strings.Contains(l, `"unread":1`) {
		t.Fatal(l)
	}
	if n := must(t, m.do("GET", "/api/v1/notifications", nil), 200); len(n.body["items"].([]any)) != 1 || !strings.Contains(string(n.raw), "Chess") {
		t.Fatal(n.raw)
	}
	must(t, m.do("DELETE", "/api/v1/notifications", nil), 204)
	if n := must(t, m.do("GET", "/api/v1/notifications", nil), 200); len(n.body["items"].([]any)) != 0 {
		t.Fatal(n.raw)
	}
}

func TestOwnerDeletionPassesTeamOn(t *testing.T) {
	e := newEnv(t)
	e.user("admin", true, "user")
	owner := e.user("owner", false, "user")
	heir := e.user("heir", false, "user")
	a, o := e.client(), e.client()
	must(t, a.signin("admin", pw), 200)
	must(t, o.signin("owner", pw), 200)
	tm := must(t, o.do("POST", "/api/v1/teams", map[string]string{"name": "Club"}), 201)
	tid := itoa(int64(tm.body["team"].(map[string]any)["id"].(float64)))
	must(t, o.do("PUT", "/api/v1/teams/"+tid+"/members/"+itoa(heir.ID), map[string]string{"role": "member"}), 200)
	must(t, a.do("DELETE", "/api/v1/admin/users/"+itoa(owner.ID), nil), 204)
	h := e.client()
	must(t, h.signin("heir", pw), 200)
	r := must(t, h.do("GET", "/api/v1/teams/"+tid, nil), 200)
	if r.body["team"].(map[string]any)["role"] != "owner" {
		t.Fatalf("team not passed on: %s", r.raw)
	}
}
