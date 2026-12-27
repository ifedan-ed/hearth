package httpapi_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/oidc/oidctest"
	"hearth/internal/users"
)

// A guest becomes a member (internal/users member.go): by themselves from
// their Settings, by the sign-up page or an invitation with their
// address, or by an admin.

const joinPath = "/api/v1/me/member"

// newGuest makes a guest as an invitation does (the address is the
// username), with a password so a test signs them in without the mail.
func newGuest(t *testing.T, e *env, address string) (users.User, *client) {
	t.Helper()
	u, err := e.app.Users.Create(context.Background(), audit.Actor{Name: "test"}, users.NewUser{Username: address, Email: address, DisplayName: "Gale Guest",
		Password: pw, Kind: users.KindGuest})
	if err != nil {
		t.Fatal(err)
	}
	c := e.client()
	must(t, c.signin(address, pw), 200)
	return u, c
}

// letGuestsJoin saves the switch, with domains and groups.
func letGuestsJoin(t *testing.T, admin *client, on bool, groups []int64, domains ...string) {
	t.Helper()
	if groups == nil {
		groups = []int64{}
	}
	if domains == nil {
		domains = []string{}
	}
	r := must(t, admin.do("PUT", "/api/v1/admin/signin-settings", map[string]any{"emailCodes": true, "signup": "off", "signupDomains": domains,
		"signupGroupIds": groups, "guestsJoin": on}), 200)
	if r.body["guestsJoin"] != on {
		t.Fatal(r.raw)
	}
}

// offered says whether the guest's page offers a full account.
func offered(t *testing.T, c *client) bool {
	t.Helper()
	return must(t, c.do("GET", "/api/v1/auth/me", nil), 200).body["mayJoin"] == true
}

func joinBody(username string) map[string]string {
	return map[string]string{"username": username, "displayName": "Gale", "password": newPW}
}

// boss is an admin's browser.
func bossOf(t *testing.T, e *env) *client {
	t.Helper()
	e.user("boss", true, "")
	c := e.client()
	must(t, c.signin("boss", pw), 200)
	return c
}

// TestGuestJoins: off, a guest is told nothing and refused; on, they
// choose a username and a password and are the same account, a member with
// what a new one gets (the default groups, the hook's plan, the folders
// for new accounts), with what was shared with them, no admin, a new
// session here and none elsewhere, and past the reach of the idle guests'
// job; every instance sees it at once.
func TestGuestJoins(t *testing.T) {
	e, mail := selfEnv(t)
	ctx := context.Background()
	hook := &recordingHook{}
	e.app.Users.SetSignupHook(hook)
	other := otherInstance(t, e)
	admin := bossOf(t, e)
	staff := groupID(t, e, "Staff")
	starterFolders(t, e, "Documents")
	e.user("eve", false, "")
	eve := e.client()
	must(t, eve.signin("eve", pw), 200)
	g, c := newGuest(t, e, "gale@uni.example.ac.uk")
	must(t, eve.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Paper"}), 201)
	must(t, eve.do("POST", "/api/v1/shares", map[string]any{"path": "/Paper", "type": "user", "withId": g.ID, "permissions": 1}), 201)

	// Off, as it is until an admin switches it on.
	if offered(t, c) {
		t.Fatal("offered while off")
	}
	if r := must(t, c.do("POST", joinPath, joinBody("gale")), 403); r.code() != "guests_stay" {
		t.Fatal(r.raw)
	}
	letGuestsJoin(t, admin, true, []int64{staff})
	if !offered(t, c) {
		t.Fatal("not offered while on")
	}
	if must(t, eve.do("GET", "/api/v1/auth/me", nil), 200).body["mayJoin"] != nil {
		t.Fatal("offered to a member")
	}

	// Not accepted: nobody's username or address, and the rules of sign-up.
	e.setProfile("eve", "", "eve@hospital.org")
	for name, status := range map[string]int{"Eve": 409, "EVE@hospital.org": 409, "has space": 422, "": 422, "nobody": 402} {
		must(t, c.do("POST", joinPath, joinBody(name)), status)
	}
	if r := must(t, c.do("POST", joinPath, map[string]string{"username": "gale", "password": "short"}), 422); r.code() != "password_too_short" {
		t.Fatal(r.raw)
	}
	if u, _ := e.app.Users.Get(ctx, g.ID); u.Kind != "guest" {
		t.Fatalf("a member after a refusal: %+v", u)
	}

	elsewhere := e.client()
	must(t, elsewhere.signin("gale@uni.example.ac.uk", pw), 200)
	if st := elsewhere.getAt(other, "/api/v1/admin/users"); st != 403 {
		t.Fatalf("the other instance: %d", st)
	}
	// Files read just before, as a guest: their own are read-only then, and
	// a member's right after.
	must(t, c.do("GET", "/api/v1/files/list?path=/", nil), 200)
	mails := mail.count()
	r := must(t, c.do("POST", joinPath, joinBody("gale")), 200)
	if u, _ := r.body["user"].(map[string]any); r.body["signedIn"] != true || u["kind"] != "user" || u["id"] != float64(g.ID) || r.body["mayJoin"] != nil {
		t.Fatalf("answer: %s", r.raw)
	}
	if mail.count() != mails {
		t.Fatalf("mailed: %+v", mail.sent[mails:])
	}
	u := mustUser(t, e, "gale")
	if u.ID != g.ID || u.Kind != "user" || u.IsAdmin || u.Email != "gale@uni.example.ac.uk" || u.DisplayName != "Gale" || u.Plan != "trial" ||
		len(u.Groups) != 1 || u.Groups[0].ID != staff || u.Quota != -1 {
		t.Fatalf("account: %+v", u)
	}
	if _, after := hook.counts(); after != 1 || hook.after[0].ID != g.ID {
		t.Fatalf("after approve: %+v", hook.after)
	}
	// This browser goes on, on every instance, with a member's rights; the
	// other one is signed out. The old password is gone.
	must(t, c.do("GET", "/api/v1/people?q=eve", nil), 200)
	soon(t, "a member on the other instance", func() bool { return c.getAt(other, "/api/v1/people?q=eve") == 200 })
	must(t, elsewhere.do("GET", "/api/v1/me/security", nil), 401)
	must(t, e.client().signin("gale", pw), 401)
	must(t, e.client().signin("gale@uni.example.ac.uk", newPW), 200)
	// What was shared stays, and the new account's folder is there.
	files := must(t, c.do("GET", "/api/v1/files/list?path=/", nil), 200)
	if !strings.Contains(string(files.raw), "Documents") {
		t.Fatalf("no folder for new accounts: %s", files.raw)
	}
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Mine"}), 201)
	if n := e.dbCount("SELECT count(*) FROM shares WHERE with_user_id = $1", g.ID); n != 1 {
		t.Fatalf("%d shares left", n)
	}
	if !hasAudit(t, e, audit.GuestMadeMember) {
		t.Fatal("not in the audit log")
	}
	// Once only, and no idle guest any more.
	must(t, c.do("POST", joinPath, joinBody("gale2")), 403)
	if _, err := e.app.Pool.Exec(ctx, "UPDATE users SET last_login_at = now() - interval '2 years', created_at = now() - interval '3 years' WHERE id = $1", g.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := e.app.Users.SwitchOffIdleGuests(ctx, 180*24*time.Hour); err != nil || n != 0 {
		t.Fatalf("switched off as an idle guest: %d %v", n, err)
	}
}

// TestGuestJoinsWithPasskey: the passkey instead of a password, made for
// the same account; it signs in alone, and there is no password. The app
// is answered with a new session of its own.
func TestGuestJoinsWithPasskey(t *testing.T) {
	e, _ := selfEnv(t)
	admin := bossOf(t, e)
	letGuestsJoin(t, admin, true, nil)
	g, c := newGuest(t, e, "gale@uni.example.ac.uk")
	names := map[string]any{"username": "gale", "displayName": "Gale"}
	must(t, c.do("POST", joinPath+"/passkey/begin", map[string]string{"username": "boss"}), 409)
	key := newSoftKey(t, e.base)
	finish := func(cred any) resp {
		return c.do("POST", joinPath+"/passkey/finish", map[string]any{"username": "gale", "displayName": "Gale", "credential": cred})
	}
	opts := must(t, c.do("POST", joinPath+"/passkey/begin", names), 200).body
	bad := key.create(opts)
	bad["response"].(map[string]any)["clientDataJSON"] = wab64.EncodeToString([]byte(`{"type":"webauthn.create","challenge":"AAAA","origin":"` + e.base + `"}`))
	must(t, finish(bad), 401)
	opts = must(t, c.do("POST", joinPath+"/passkey/begin", names), 200).body
	if r := must(t, finish(key.create(opts)), 200); r.body["signedIn"] != true {
		t.Fatal(r.raw)
	}
	if u := mustUser(t, e, "gale"); u.ID != g.ID || u.Kind != "user" || !u.NoPassword || !u.TwoFactor {
		t.Fatalf("account: %+v", u)
	}
	must(t, e.client().signin("gale", pw), 401)
	passkeySignin(t, e.client(), key, 200)

	_, _ = newGuest(t, e, "ann@uni.example.ac.uk")
	app := e.appClient()
	must(t, app.signin("ann@uni.example.ac.uk", pw), 200)
	old := app.bearer
	must(t, app.do("POST", joinPath, joinBody("ann")), 200)
	if app.bearer == old {
		t.Fatal("the app kept the guest's session")
	}
	must(t, app.do("GET", "/api/v1/me/security", nil), 200)
	app.bearer = old
	must(t, app.do("GET", "/api/v1/me/security", nil), 401)
}

// TestGuestJoinRefusals: nobody but a signed-in guest's own session, and
// not where the domains, a policy or the provider say no; two requests at
// once end in one member; held back as sign-ups are.
func TestGuestJoinRefusals(t *testing.T) {
	e, _ := selfEnv(t)
	ctx := context.Background()
	admin := bossOf(t, e)
	letGuestsJoin(t, admin, true, nil)
	g, c := newGuest(t, e, "gale@uni.example.ac.uk")

	must(t, e.client().do("POST", joinPath, joinBody("gale")), 401)
	if r := must(t, admin.do("POST", joinPath, joinBody("gale")), 403); r.code() == "guests_stay" {
		t.Fatal("a member got past the door")
	}
	basic := e.client()
	basic.origin, basic.basic = "", []string{"gale@uni.example.ac.uk", pw}
	if r := basic.do("POST", joinPath, joinBody("gale")); r.status != 401 && r.status != 403 {
		t.Fatalf("a password sent as a device's: %d", r.status)
	}
	e.user("eve", false, "")
	eve := e.client()
	must(t, eve.signin("eve", pw), 200)
	ap := must(t, eve.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "phone"}), 200)
	basic.basic = []string{"eve", ap.body["secret"].(string)}
	if r := basic.do("POST", joinPath, joinBody("gale")); r.status != 401 && r.status != 403 {
		t.Fatalf("an app password: %d", r.status)
	}
	dev := connectDevice(t, e, eve, "laptop")
	if r := dev.do("POST", joinPath, joinBody("gale")); r.status != 401 && r.status != 403 {
		t.Fatalf("a sync token: %d", r.status)
	}

	// The sign-up domains.
	letGuestsJoin(t, admin, true, nil, "hospital.org")
	if offered(t, c) {
		t.Fatal("offered to an address outside the domains")
	}
	must(t, c.do("POST", joinPath, joinBody("gale")), 403)
	letGuestsJoin(t, admin, true, nil, "uni.example.ac.uk")
	if !offered(t, c) {
		t.Fatal("not offered to an address in the domains")
	}
	// Guests off for everyone, then the provider as the only way in.
	plain := map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0}
	setPolicy(t, admin, 0, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "noGuests": true})
	if offered(t, c) {
		t.Fatal("offered while guests are off")
	}
	must(t, c.do("POST", joinPath, joinBody("gale")), 403)
	setPolicy(t, admin, 0, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "ssoOnly": true})
	p := oidctest.New(t)
	must(t, ssoSetup(t, admin, p, nil), 200)
	if offered(t, c) {
		t.Fatal("offered while the provider is the only way in")
	}
	must(t, c.do("POST", joinPath, joinBody("gale")), 403)
	if r := must(t, admin.do("POST", "/api/v1/admin/users/"+itoa(g.ID)+"/member", nil), 409); r.code() != "sso_only" {
		t.Fatal(r.raw)
	}
	// Only a default group is held to the provider: refused as a whole.
	setPolicy(t, admin, 0, plain)
	held := groupID(t, e, "Held")
	setPolicy(t, admin, held, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "ssoOnly": true})
	letGuestsJoin(t, admin, true, []int64{held})
	if r := must(t, c.do("POST", joinPath, joinBody("gale")), 409); r.code() != "sso_only" {
		t.Fatal(r.raw)
	}
	if u, _ := e.app.Users.Get(ctx, g.ID); u.Kind != "guest" || len(u.Groups) != 0 || u.Username != "gale@uni.example.ac.uk" {
		t.Fatalf("half a member: %+v", u)
	}
	letGuestsJoin(t, admin, true, nil)

	// Two at once.
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			two := &client{e: e, hc: c.hc, csrf: c.csrf, origin: c.origin}
			codes[i] = two.do("POST", joinPath, joinBody("gale"+itoa(int64(i)))).status
		}()
	}
	wg.Wait()
	if (codes[0] == 200) == (codes[1] == 200) {
		t.Fatalf("two at once: %v", codes)
	}
	if n := e.dbCount("SELECT count(*) FROM audit_log WHERE action = $1", audit.GuestMadeMember); n != 1 {
		t.Fatalf("%d changes recorded", n)
	}

	// Disabled: signed out, and no way through an admin's button either.
	off, d := newGuest(t, e, "dee@uni.example.ac.uk")
	if err := e.app.Users.SetDisabled(ctx, audit.Actor{Name: "test"}, off.ID, true); err != nil {
		t.Fatal(err)
	}
	must(t, d.do("POST", joinPath, joinBody("dee")), 401)
	if _, err := e.app.Users.Join(ctx, off.ID, users.Join{Username: "dee", Password: newPW}, ""); err == nil {
		t.Fatal("a disabled guest became a member")
	}
	if r := must(t, admin.do("POST", "/api/v1/admin/users/"+itoa(off.ID)+"/member", nil), 409); r.code() != "guest_disabled" {
		t.Fatal(r.raw)
	}

	// Counted with the sign-ups of the same network.
	_, x := newGuest(t, e, "xi@uni.example.ac.uk")
	for i := 0; ; i++ {
		r := x.do("POST", joinPath, joinBody("has space"))
		if r.status == 429 {
			break
		}
		if must(t, r, 422); i > 60 {
			t.Fatal("never held back")
		}
	}
}

// TestGuestJoinsUnderTwoFactorPolicy: as any new member's, the first
// sign-in stops at the setup step where a policy asks for a second step.
func TestGuestJoinsUnderTwoFactorPolicy(t *testing.T) {
	e, _ := selfEnv(t)
	admin := bossOf(t, e)
	staff := groupID(t, e, "Staff")
	setPolicy(t, admin, staff, map[string]any{"twoFactor": true, "graceSignins": 3, "graceDays": 14})
	letGuestsJoin(t, admin, true, []int64{staff})
	_, c := newGuest(t, e, "gale@uni.example.ac.uk")
	if r := must(t, c.do("POST", joinPath, joinBody("gale")), 200); r.body["setup"] == nil || r.body["signedIn"] != false {
		t.Fatalf("not at the setup step: %s", r.raw)
	}
	must(t, c.do("GET", "/api/v1/me/security", nil), 401)
}

// TestGuestSignsUp: the sign-up page with a guest's address answers as for
// any other, mails the confirmation link, and the link makes the guest a
// member; where admins approve, it waits like anybody's unless guests may
// join; a disabled guest is mailed nothing.
func TestGuestSignsUp(t *testing.T) {
	e, mail := selfEnv(t)
	ctx := context.Background()
	admin := bossOf(t, e)
	setSignup(t, admin, "open")
	g, old := newGuest(t, e, "gale@uni.example.ac.uk")
	c := e.client()
	r := signup(t, e, c, "gale", "gale@uni.example.ac.uk", 200)
	stranger := signup(t, e, c, "sam", "sam@uni.example.ac.uk", 200)
	if len(r.body) != len(stranger.body) || mail.count() != 2 || mail.sent[0].Subject != mail.sent[1].Subject {
		t.Fatalf("a guest's address is told apart: %s %s", r.raw, stranger.raw)
	}
	// The link of the guest's own mail (the last is the stranger's).
	mail.sent = mail.sent[:1]
	token := mail.tokenIn(t, "/invite/confirm#")
	must(t, e.client().do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": token}), 401)
	must(t, c.do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": token, "browser": r.body["browser"].(string)}), 200)
	if u := mustUser(t, e, "gale"); u.ID != g.ID || u.Kind != "user" || u.IsAdmin {
		t.Fatalf("account: %+v", u)
	}
	must(t, old.do("GET", "/api/v1/me/security", nil), 401)
	must(t, e.client().signin("gale", pw), 200)

	// Approval: waits, and the approval makes the same account a member.
	setSignup(t, admin, "approval")
	h, _ := newGuest(t, e, "hal@uni.example.ac.uk")
	confirm := func(name string) resp {
		t.Helper()
		c := e.client()
		r := signup(t, e, c, name, name+"@uni.example.ac.uk", 200)
		return must(t, c.do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": mail.tokenIn(t, "/invite/confirm#"), "browser": r.body["browser"].(string)}), 200)
	}
	if r := confirm("hal"); r.body["waiting"] != true {
		t.Fatal(r.raw)
	}
	list := must(t, admin.do("GET", "/api/v1/admin/signups", nil), 200).body["signups"].([]any)
	must(t, admin.do("POST", "/api/v1/admin/signups/"+itoa(int64(list[0].(map[string]any)["id"].(float64)))+"/approve", nil), 200)
	if u := mustUser(t, e, "hal"); u.ID != h.ID || u.Kind != "user" {
		t.Fatalf("approved: %+v", u)
	}
	must(t, admin.do("PUT", "/api/v1/admin/signin-settings", map[string]any{"emailCodes": true, "signup": "approval", "signupDomains": []string{}, "guestsJoin": true}), 200)
	newGuest(t, e, "ivy@uni.example.ac.uk")
	if r := confirm("ivy"); r.body["waiting"] != false {
		t.Fatal(r.raw)
	}

	off, _ := newGuest(t, e, "dee@uni.example.ac.uk")
	signup(t, e, e.client(), "dee", "dee@uni.example.ac.uk", 200)
	late := mail.tokenIn(t, "/invite/confirm#")
	if err := e.app.Users.SetDisabled(ctx, audit.Actor{Name: "test"}, off.ID, true); err != nil {
		t.Fatal(err)
	}
	must(t, e.client().do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": late, "password": pw}), 404)
	before := mail.count()
	signup(t, e, e.client(), "dee", "dee@uni.example.ac.uk", 200)
	if mail.count() != before {
		t.Fatal("a disabled guest was mailed")
	}
}

// TestGuestInvited: an invitation to a guest's address is sent, and
// accepting it makes the guest a member in its groups; a disabled guest's
// is refused.
func TestGuestInvited(t *testing.T) {
	e, mail := selfEnv(t)
	ctx := context.Background()
	admin := bossOf(t, e)
	ward := groupID(t, e, "Ward 4")
	g, old := newGuest(t, e, "gale@uni.example.ac.uk")
	must(t, admin.do("POST", "/api/v1/admin/invites", map[string]any{"email": "gale@uni.example.ac.uk", "groupIds": []int64{ward}, "days": 7}), 201)
	link := inviteLink(t, mail)
	c := e.client()
	if r := must(t, c.do("POST", "/api/v1/invite/open", map[string]string{"token": link}), 200); r.body["username"] != "gale" {
		t.Fatal(r.raw)
	}
	must(t, c.do("POST", "/api/v1/invite/accept", map[string]string{"token": link, "username": "boss", "password": newPW}), 409)
	must(t, c.do("POST", "/api/v1/invite/accept", map[string]string{"token": link, "username": "gale", "password": newPW}), 200)
	if u := mustUser(t, e, "gale"); u.ID != g.ID || u.Kind != "user" || u.IsAdmin || len(u.Groups) != 1 || u.Groups[0].ID != ward || u.DisplayName != "Gale Guest" {
		t.Fatalf("account: %+v", u)
	}
	must(t, old.do("GET", "/api/v1/me/security", nil), 401)
	must(t, c.do("POST", "/api/v1/invite/accept", map[string]string{"token": link, "username": "gale", "password": newPW}), 404)
	must(t, admin.do("POST", "/api/v1/admin/invites", map[string]any{"email": "gale@uni.example.ac.uk", "days": 7}), 409)

	off, _ := newGuest(t, e, "dee@uni.example.ac.uk")
	must(t, admin.do("POST", "/api/v1/admin/invites", map[string]any{"email": "dee@uni.example.ac.uk", "days": 7}), 201)
	late := inviteLink(t, mail)
	if err := e.app.Users.SetDisabled(ctx, audit.Actor{Name: "test"}, off.ID, true); err != nil {
		t.Fatal(err)
	}
	must(t, c.do("POST", "/api/v1/invite/accept", map[string]string{"token": late, "username": "dee", "password": newPW}), 404)
	if r := must(t, admin.do("POST", "/api/v1/admin/invites", map[string]any{"email": "dee@uni.example.ac.uk", "days": 7}), 409); r.code() != "guest_disabled" {
		t.Fatal(r.raw)
	}
}

// TestMakeMember: an admin's button, whatever the switch says: the same
// account under a username of its address, mailed the link that sets its
// password.
func TestMakeMember(t *testing.T) {
	e, mail := selfEnv(t)
	admin := bossOf(t, e)
	e.user("gale", false, "")
	g, c := newGuest(t, e, "gale@uni.example.ac.uk")
	at := "/api/v1/admin/users/" + itoa(g.ID) + "/member"
	must(t, c.do("POST", at, nil), 403)
	r := must(t, admin.do("POST", at, nil), 200)
	u, _ := r.body["user"].(map[string]any)
	if u["id"] != float64(g.ID) || u["username"] != "gale2" || u["kind"] != "user" || u["isAdmin"] != false || u["noPassword"] != true || r.body["mailFailed"] != false {
		t.Fatal(r.raw)
	}
	must(t, c.do("GET", "/api/v1/me/security", nil), 401)
	if mail.count() != 1 || mail.sent[0].To != "gale@uni.example.ac.uk" {
		t.Fatalf("mail: %+v", mail.sent)
	}
	must(t, e.client().do("POST", "/api/v1/auth/reset/finish", map[string]string{"token": mail.tokenIn(t, "/invite/reset#"), "password": newPW}), 200)
	must(t, e.client().signin("gale2", newPW), 200)
	if !hasAudit(t, e, audit.GuestMadeMember) {
		t.Fatal("not in the audit log")
	}
	if r := must(t, admin.do("POST", at, nil), 409); r.code() != "already_member" {
		t.Fatal(r.raw)
	}
	bare := e.user("bare", false, "guest")
	if r := must(t, admin.do("POST", "/api/v1/admin/users/"+itoa(bare.ID)+"/member", nil), 409); r.code() != "no_address" {
		t.Fatal(r.raw)
	}
}

// TestRenamedGuestInAGroupBetweenServers: a guest in a group with people
// of another server becomes a member under a new username: the other
// server has them by their new address, and once.
func TestRenamedGuestInAGroupBetweenServers(t *testing.T) {
	here, there, admins := twoServers(t, talkOn)
	dan, gil := newTalker(t, here, "dan"), newTalkerAs(t, here, "gil.guest", "guest")
	here.setProfile("gil.guest", "", "gil@uni.example.ac.uk")
	ana := newTalker(t, there, "ana")
	at := startFar(t, dan.client, "ana@"+there.base)
	acceptFar(t, ana.client, "dan@"+here.base)
	soon(t, "accepted", func() bool { return peerOf(farRoom(t, dan.client, at))["state"] == nil })
	member := int64(peerOf(farRoom(t, dan.client, at))["user"].(float64))
	room := int64(must(t, dan.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": "Garden", "members": []int64{gil.p.User}, "standard": true}), 200).body["id"].(float64))
	must(t, dan.do("POST", roomPath(room, "/members"), map[string]any{"joiners": []map[string]any{{"user": member}}}), 204)
	in := farGroupOf(t, ana, "Garden")
	soon(t, "all three", func() bool { return inGroup(t, ana, in) == "ana member, dan owner, gil.guest member" })

	letGuestsJoin(t, admins[0], true, nil)
	must(t, gil.do("POST", joinPath, joinBody("gil")), 200)
	if got := inGroup(t, gil, room); got != "ana member, dan owner, gil member" {
		t.Fatalf("here: %s", got)
	}
	soon(t, "the new name there", func() bool { return inGroup(t, ana, in) == "ana member, dan owner, gil member" })
	gil.say(t, room, "Under my new name")
	soon(t, "their words", func() bool { return strings.Contains(chatOf(t, there, in), "Under my new name") })
}
