package httpapi_test

import (
	"context"
	"regexp"
	"sync"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/db/store"
	"hearth/internal/users"
)

// inviteLink is the token of the last invitation mailed.
func inviteLink(t *testing.T, m *codeMail) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sent) == 0 {
		t.Fatal("nothing mailed")
	}
	got := regexp.MustCompile(`/invite#([A-Za-z0-9_-]{43})`).FindStringSubmatch(m.sent[len(m.sent)-1].Text)
	if got == nil {
		t.Fatalf("no link in %q", m.sent[len(m.sent)-1].Text)
	}
	return got[1]
}

func groupID(t *testing.T, e *env, name string) int64 {
	t.Helper()
	g, err := e.app.Users.CreateGroup(context.Background(), audit.Actor{Name: "test"}, name)
	if err != nil {
		t.Fatal(err)
	}
	return g.ID
}

// TestInvites: an admin invites by address; the mail is the same for
// every address and never goes to a placeholder or an existing account;
// the link opens, makes the account in its groups, signs in, and works
// once; a resend ends the old link; a revoke ends it; every unusable
// link answers alike and counts as a wrong try.
func TestInvites(t *testing.T) {
	e := newEnv(t)
	mail := &codeMail{}
	e.app.Users.SetMailer(mail, e.base)
	ctx := context.Background()
	e.user("boss", true, "")
	e.user("taken", false, "")
	ward := groupID(t, e, "Ward 4")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)

	// A placeholder address and an address with an account are refused,
	// and nothing is mailed.
	must(t, admin.do("POST", "/api/v1/admin/invites", map[string]any{"email": "someone@example.com", "days": 7}), 422)
	if _, err := e.app.Users.UpdateProfile(ctx, mustUser(t, e, "taken").ID, "", "taken@hospital.org"); err != nil {
		t.Fatal(err)
	}
	must(t, admin.do("POST", "/api/v1/admin/invites", map[string]any{"email": "Taken@hospital.org", "days": 7}), 409)
	if len(mail.sent) != 0 {
		t.Fatalf("mailed: %+v", mail.sent)
	}

	r := must(t, admin.do("POST", "/api/v1/admin/invites", map[string]any{"email": "Ada@Hospital.org", "displayName": "Ada", "groupIds": []int64{ward}, "days": 3}), 201)
	if r.body["email"] != "ada@hospital.org" || r.body["expired"] != false {
		t.Fatal(r.raw)
	}
	id := int64(r.body["id"].(float64))
	if mail.sent[0].To != "ada@hospital.org" || mail.sent[0].Subject != "boss invited you to Hearth Suite" {
		t.Fatalf("mail: %+v", mail.sent[0])
	}
	first := inviteLink(t, mail)
	list := must(t, admin.do("GET", "/api/v1/admin/invites", nil), 200)
	if n := len(list.body["invites"].([]any)); n != 1 {
		t.Fatalf("invites: %s", list.raw)
	}

	// Resending at once waits; later it makes a new link and ends the old.
	must(t, admin.do("POST", "/api/v1/admin/invites/"+itoa(id)+"/resend", nil), 409)
	if _, err := e.app.Pool.Exec(ctx, "UPDATE invites SET sent_at = now() - interval '2 minutes'"); err != nil {
		t.Fatal(err)
	}
	must(t, admin.do("POST", "/api/v1/admin/invites/"+itoa(id)+"/resend", nil), 200)
	second := inviteLink(t, mail)
	if second == first {
		t.Fatal("the same link again")
	}
	guest := e.client()
	gone := must(t, guest.do("POST", "/api/v1/invite/open", map[string]string{"token": first}), 404)
	open := must(t, guest.do("POST", "/api/v1/invite/open", map[string]string{"token": second}), 200)
	if open.body["email"] != "ada@hospital.org" || open.body["username"] != "ada" || open.body["displayName"] != "Ada" {
		t.Fatal(open.raw)
	}

	// A short password or a taken username leaves the invitation open.
	must(t, guest.do("POST", "/api/v1/invite/accept", map[string]string{"token": second, "username": "ada", "password": "short"}), 422)
	must(t, guest.do("POST", "/api/v1/invite/accept", map[string]string{"token": second, "username": "taken", "password": pw}), 409)

	// Two tabs at once: one account, one sign-in.
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = e.client().do("POST", "/api/v1/invite/accept", map[string]string{"token": second, "username": "ada" + itoa(int64(i)), "password": pw}).status
		}()
	}
	wg.Wait()
	if !(codes[0] == 200 && codes[1] == 404 || codes[0] == 404 && codes[1] == 200) {
		t.Fatalf("two acceptances: %v", codes)
	}
	var made store.User
	for _, name := range []string{"ada0", "ada1"} {
		if u, err := e.app.Users.ByUsername(ctx, name); err == nil {
			made = store.User{ID: u.ID, Username: u.Username}
			if u.Email != "ada@hospital.org" || len(u.Groups) != 1 || u.Groups[0].ID != ward || u.DisplayName != "Ada" {
				t.Fatalf("account: %+v", u)
			}
		}
	}
	if made.ID == 0 {
		t.Fatal("no account made")
	}
	// The link is used: refused alike, and the list no longer has it.
	used := must(t, guest.do("POST", "/api/v1/invite/open", map[string]string{"token": second}), 404)
	if used.body["message"] != gone.body["message"] {
		t.Fatalf("answers differ: %s / %s", used.raw, gone.raw)
	}
	if n := len(must(t, admin.do("GET", "/api/v1/admin/invites", nil), 200).body["invites"].([]any)); n != 0 {
		t.Fatalf("%d invitations left", n)
	}
	// The new person signs in with their own password.
	must(t, e.client().signin(made.Username, pw), 200)

	// Revoked: the link stops working.
	must(t, admin.do("POST", "/api/v1/admin/invites", map[string]any{"email": "bo@hospital.org", "days": 1}), 201)
	bo := inviteLink(t, mail)
	boID := int64(must(t, admin.do("GET", "/api/v1/admin/invites", nil), 200).body["invites"].([]any)[0].(map[string]any)["id"].(float64))
	must(t, admin.do("DELETE", "/api/v1/admin/invites/"+itoa(boID), nil), 204)
	must(t, guest.do("POST", "/api/v1/invite/open", map[string]string{"token": bo}), 404)

	// Ended: the same answer.
	must(t, admin.do("POST", "/api/v1/admin/invites", map[string]any{"email": "cy@hospital.org", "days": 1}), 201)
	cy := inviteLink(t, mail)
	if _, err := e.app.Pool.Exec(ctx, "UPDATE invites SET expires_at = now() - interval '1 second' WHERE email = 'cy@hospital.org'"); err != nil {
		t.Fatal(err)
	}
	must(t, guest.do("POST", "/api/v1/invite/accept", map[string]string{"token": cy, "username": "cy", "password": pw}), 404)
	ls := must(t, admin.do("GET", "/api/v1/admin/invites", nil), 200).body["invites"].([]any)
	if len(ls) != 1 || ls[0].(map[string]any)["expired"] != true {
		t.Fatalf("expired invitation: %v", ls)
	}

	// The audit has every step.
	for _, action := range []string{audit.InviteCreated, audit.InviteResent, audit.InviteRevoked, audit.InviteAccepted} {
		var n int
		if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_log WHERE action = $1", action).Scan(&n); err != nil || n == 0 {
			t.Fatalf("no %s in the audit log (%v)", action, err)
		}
	}
}

// TestInviteWrongLinks: wrong links count against the network, as every
// secret does (internal/auth/tries): enough of them and even a good link
// waits.
func TestInviteWrongLinks(t *testing.T) {
	e := newEnv(t)
	mail := &codeMail{}
	e.app.Users.SetMailer(mail, e.base)
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, admin.do("POST", "/api/v1/admin/invites", map[string]any{"email": "dee@hospital.org", "days": 7}), 201)
	good := inviteLink(t, mail)
	c := e.client()
	// The test's network ceiling is 30 wrong tries in its window.
	for i := 0; i < 30; i++ {
		must(t, c.do("POST", "/api/v1/invite/open", map[string]string{"token": "x" + itoa(int64(i))}), 404)
	}
	must(t, c.do("POST", "/api/v1/invite/open", map[string]string{"token": good}), 429)
}

// TestInvitePermissions: a group's admin invites only into their groups
// and sees only those invitations; a member who is no group's admin, and
// a guest, cannot invite at all; only Hearth's admins make group admins.
func TestInvitePermissions(t *testing.T) {
	e := newEnv(t)
	mail := &codeMail{}
	e.app.Users.SetMailer(mail, e.base)
	ctx := context.Background()
	e.user("boss", true, "")
	lead := e.user("lead", false, "")
	plain := e.user("plain", false, "")
	ward, lab := groupID(t, e, "Ward 4"), groupID(t, e, "Lab")
	for _, u := range []users.User{lead, plain} {
		if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, u.ID, []int64{ward}); err != nil {
			t.Fatal(err)
		}
	}
	admin, leadC, plainC := e.client(), e.client(), e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, plainC.signin("plain", pw), 200)
	// Only an admin makes a group admin, and only of a member.
	must(t, plainC.do("PUT", "/api/v1/admin/groups/"+itoa(ward)+"/admins/"+itoa(plain.ID), map[string]bool{"admin": true}), 403)
	must(t, admin.do("PUT", "/api/v1/admin/groups/"+itoa(lab)+"/admins/"+itoa(lead.ID), map[string]bool{"admin": true}), 422)
	must(t, admin.do("PUT", "/api/v1/admin/groups/"+itoa(ward)+"/admins/"+itoa(lead.ID), map[string]bool{"admin": true}), 204)
	members := must(t, admin.do("GET", "/api/v1/admin/groups/"+itoa(ward)+"/members", nil), 200).body["members"].([]any)
	for _, m := range members {
		mm := m.(map[string]any)
		if (mm["username"] == "lead") != (mm["admin"] == true) {
			t.Fatalf("members: %v", members)
		}
	}
	must(t, leadC.signin("lead", pw), 200)
	me := must(t, leadC.do("GET", "/api/v1/auth/me", nil), 200)
	if me.body["user"].(map[string]any)["groupAdmin"] != true {
		t.Fatalf("me: %s", me.raw)
	}

	// The plain member: no list, no invitation.
	must(t, plainC.do("GET", "/api/v1/admin/invites", nil), 403)
	must(t, plainC.do("POST", "/api/v1/admin/invites", map[string]any{"email": "x@hospital.org", "groupIds": []int64{ward}, "days": 7}), 403)
	// The group admin: into Ward 4 only, never without a group or into Lab.
	must(t, leadC.do("POST", "/api/v1/admin/invites", map[string]any{"email": "x@hospital.org", "days": 7}), 403)
	must(t, leadC.do("POST", "/api/v1/admin/invites", map[string]any{"email": "x@hospital.org", "groupIds": []int64{ward, lab}, "days": 7}), 403)
	must(t, leadC.do("POST", "/api/v1/admin/invites", map[string]any{"email": "x@hospital.org", "groupIds": []int64{ward}, "days": 7}), 201)
	got := must(t, leadC.do("GET", "/api/v1/admin/invites", nil), 200)
	if g := got.body["groups"].([]any); len(g) != 1 || g[0].(map[string]any)["name"] != "Ward 4" {
		t.Fatalf("groups: %s", got.raw)
	}
	// An admin's invitation into Lab is not the group admin's to see,
	// resend, revoke or replace.
	labInv := must(t, admin.do("POST", "/api/v1/admin/invites", map[string]any{"email": "y@hospital.org", "groupIds": []int64{lab}, "days": 7}), 201)
	labID := itoa(int64(labInv.body["id"].(float64)))
	if n := len(must(t, leadC.do("GET", "/api/v1/admin/invites", nil), 200).body["invites"].([]any)); n != 1 {
		t.Fatalf("the group admin sees %d invitations", n)
	}
	must(t, leadC.do("DELETE", "/api/v1/admin/invites/"+labID, nil), 404)
	must(t, leadC.do("POST", "/api/v1/admin/invites/"+labID+"/resend", nil), 404)
	must(t, leadC.do("POST", "/api/v1/admin/invites", map[string]any{"email": "y@hospital.org", "groupIds": []int64{ward}, "days": 7}), 409)
	if n := len(must(t, admin.do("GET", "/api/v1/admin/invites", nil), 200).body["invites"].([]any)); n != 2 {
		t.Fatalf("the admin sees %d invitations", n)
	}
	// Still a member's screen elsewhere: the group admin is no admin.
	must(t, leadC.do("GET", "/api/v1/admin/users", nil), 403)
}

func mustUser(t *testing.T, e *env, name string) users.User {
	t.Helper()
	u, err := e.app.Users.ByUsername(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// TestInviteNotAnothersAddress: an account made from an invitation cannot
// take a colleague's address as its username. The username is matched
// first at sign-in, so the colleague's address would name the new account.
func TestInviteNotAnothersAddress(t *testing.T) {
	e, mail := selfEnv(t)
	e.user("boss", true, "")
	e.user("ada", false, "")
	e.setProfile("ada", "Ada", "ada@hospital.org")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, admin.do("POST", "/api/v1/admin/invites", map[string]any{"email": "eve@hospital.org", "days": 7}), 201)
	link := inviteLink(t, mail)
	r := e.client().do("POST", "/api/v1/invite/accept", map[string]string{"token": link, "username": "ada@hospital.org", "password": "some other password"})
	if r.status != 409 || r.code() != "username_taken" {
		t.Errorf("accepting as ada@hospital.org: %d %s", r.status, r.raw)
	}
	must(t, e.client().signin("ada@hospital.org", pw), 200)
}
