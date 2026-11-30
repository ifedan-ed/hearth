package httpapi_test

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/auth/totp"
)

// mailedCode is the six-digit code in the last mail.
func mailedCode(t *testing.T, m *codeMail) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sent) == 0 {
		t.Fatal("nothing mailed")
	}
	return regexp.MustCompile(`\b\d{6}\b`).FindString(m.sent[len(m.sent)-1].Subject)
}

func setPolicy(t *testing.T, admin *client, group int64, body map[string]any) {
	t.Helper()
	must(t, admin.do("PUT", "/api/v1/admin/security/policies/"+itoa(group), body), 204)
}

// TestTwoFactorPolicy: a group's two-factor policy holds its members to
// a grace period of sign-ins, then stops them at the setup step, which
// opens nothing else and signs in once a way is set up; people outside
// the group are untouched; app passwords keep working throughout.
func TestTwoFactorPolicy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	nurse := e.user("nurse", false, "")
	e.user("clerk", false, "")
	ward := groupID(t, e, "Ward 4")
	if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, nurse.ID, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)

	// An app password made before the policy.
	c := e.client()
	must(t, c.signin("nurse", pw), 200)
	ap := must(t, c.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "phone"}), 200)
	dev := e.client()
	dev.origin, dev.basic = "", []string{"nurse", ap.body["secret"].(string)}

	// No policy: nothing changes.
	if r := must(t, e.client().signin("nurse", pw), 200); r.body["twoFactorDue"] != nil || r.body["signedIn"] != true {
		t.Fatal(r.raw)
	}
	setPolicy(t, admin, ward, map[string]any{"twoFactor": true, "graceSignins": 2, "graceDays": 14})
	must(t, admin.do("PUT", "/api/v1/admin/security/policies/"+itoa(ward+100), map[string]any{"twoFactor": true, "graceSignins": 1, "graceDays": 1}), 404)

	// Two sign-ins of grace, each saying how many are left.
	for left := 1; left >= 0; left-- {
		r := must(t, e.client().signin("nurse", pw), 200)
		due, _ := r.body["twoFactorDue"].(map[string]any)
		if r.body["signedIn"] != true || due == nil || due["signins"] != float64(left) {
			t.Fatalf("grace sign-in, %d left: %s", left, r.raw)
		}
	}
	// The clerk is in no group with a policy.
	if r := must(t, e.client().signin("clerk", pw), 200); r.body["twoFactorDue"] != nil {
		t.Fatal(r.raw)
	}
	// Over: the setup step, which opens nothing but setting up.
	s := e.client()
	r := must(t, s.signin("nurse", pw), 200)
	setup, _ := r.body["setup"].(map[string]any)
	if r.body["signedIn"] != false || setup == nil || len(setup["methods"].([]any)) != 2 {
		t.Fatalf("setup step: %s", r.raw)
	}
	must(t, s.do("GET", "/api/v1/files/list?path=/", nil), 401)
	must(t, s.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "x"}), 401)
	must(t, s.do("POST", "/api/v1/auth/setup/email-code", nil), 422)
	// The app password still works: it was made from a signed-in browser
	// and is scoped to a device.
	must(t, dev.do("GET", "/api/v1/files/list?path=/", nil), 200)

	begin := must(t, s.do("POST", "/api/v1/auth/setup/totp", nil), 200)
	secret := decodeSecret(t, begin.body["secret"].(string))
	must(t, s.do("POST", "/api/v1/auth/setup/totp/confirm", map[string]string{"code": "000000"}), 401)
	done := must(t, s.do("POST", "/api/v1/auth/setup/totp/confirm", map[string]string{"code": totp.Code(secret, totp.Step(time.Now()))}), 200)
	if done.body["signedIn"] != true || len(done.body["backupCodes"].([]any)) != 10 {
		t.Fatalf("after setup: %s", done.raw)
	}
	must(t, s.do("GET", "/api/v1/files/list?path=/", nil), 200)
	// From now on the ordinary second step, and no grace left to count.
	if r := must(t, e.client().signin("nurse", pw), 200); r.body["signedIn"] != false || r.body["pending"] == nil {
		t.Fatal(r.raw)
	}
	var n int
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM two_factor_grace WHERE user_id = $1", nurse.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("grace rows: %d (%v)", n, err)
	}

	// An admin's reset: the grace is spent, the next sign-in sets up.
	must(t, admin.do("POST", "/api/v1/admin/users/"+itoa(nurse.ID)+"/reset-two-factor", nil), 204)
	if r := must(t, e.client().signin("nurse", pw), 200); r.body["setup"] == nil {
		t.Fatalf("after a reset: %s", r.raw)
	}

	// The days end a grace period too.
	clerk := mustUser(t, e, "clerk")
	setPolicy(t, admin, 0, map[string]any{"twoFactor": true, "graceSignins": 50, "graceDays": 3})
	must(t, e.client().signin("clerk", pw), 200)
	if _, err := e.app.Pool.Exec(ctx, "UPDATE two_factor_grace SET first_at = now() - interval '4 days' WHERE user_id = $1", clerk.ID); err != nil {
		t.Fatal(err)
	}
	if r := must(t, e.client().signin("clerk", pw), 200); r.body["setup"] == nil {
		t.Fatalf("after the days: %s", r.raw)
	}
	// Removing everyone's policy frees the clerk.
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/0", nil), 204)
	if r := must(t, e.client().signin("clerk", pw), 200); r.body["signedIn"] != true {
		t.Fatal(r.raw)
	}
	var changes int
	if err := e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_log WHERE action = $1", audit.PolicyChanged).Scan(&changes); err != nil || changes != 3 {
		t.Fatalf("policy changes audited: %d (%v)", changes, err)
	}

	// Only admins see or set policies.
	must(t, c.do("GET", "/api/v1/admin/security", nil), 403)
	list := must(t, admin.do("GET", "/api/v1/admin/security", nil), 200)
	if p := list.body["policies"].([]any); len(p) != 1 || p[0].(map[string]any)["groupName"] != "Ward 4" {
		t.Fatalf("policies: %s", list.raw)
	}
}

// TestTwoFactorPolicyEmailCode: with emailed codes allowed, the setup
// step proves the address with a mailed code; later sign-ins ask for a
// mailed code after the password, bound to that sign-in. Placeholder Placeholder addresses
// are never mailed. An invited account sets up at once, without grace.
func TestTwoFactorPolicyEmailCode(t *testing.T) {
	e := newEnv(t)
	mail := &codeMail{}
	e.app.Auth.SetGuestMailer(mail)
	e.app.Users.SetMailer(mail, e.base)
	ctx := context.Background()
	e.user("boss", true, "")
	u := e.user("medic", false, "")
	if _, err := e.app.Users.UpdateProfile(ctx, u.ID, "Medic", "medic@hospital.org"); err != nil {
		t.Fatal(err)
	}
	p := e.user("temp", false, "")
	if _, err := e.app.Users.UpdateProfile(ctx, p.ID, "", "temp@example.com"); err != nil {
		t.Fatal(err)
	}
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, admin.do("PUT", "/api/v1/admin/security/methods", map[string]any{"methods": []string{}}), 422)
	must(t, admin.do("PUT", "/api/v1/admin/security/methods", map[string]any{"methods": []string{"email_code", "passkey"}}), 204)
	setPolicy(t, admin, 0, map[string]any{"twoFactor": true, "graceSignins": 0, "graceDays": 0})

	// A placeholder address: emailed codes are not offered, nothing sent.
	tc := e.client()
	r := must(t, tc.signin("temp", pw), 200)
	if m := r.body["setup"].(map[string]any)["methods"].([]any); len(m) != 1 || m[0] != "passkey" {
		t.Fatalf("methods for a placeholder address: %s", r.raw)
	}
	must(t, tc.do("POST", "/api/v1/auth/setup/email-code", nil), 409)
	must(t, tc.do("POST", "/api/v1/auth/setup/totp", nil), 422)

	s := e.client()
	r = must(t, s.signin("medic", pw), 200)
	if setup := r.body["setup"].(map[string]any); setup["email"] != "m•••@hospital.org" {
		t.Fatalf("setup: %s", r.raw)
	}
	must(t, s.do("POST", "/api/v1/auth/setup/email-code", nil), 204)
	if len(mail.sent) != 1 || mail.sent[0].To != "medic@hospital.org" {
		t.Fatalf("mail: %+v", mail.sent)
	}
	code := mailedCode(t, mail)
	// The code belongs to that sign-in: another setup session cannot use it.
	other := e.client()
	must(t, other.signin("medic", pw), 200)
	must(t, other.do("POST", "/api/v1/auth/setup/email-code/confirm", map[string]string{"code": code}), 401)
	done := must(t, s.do("POST", "/api/v1/auth/setup/email-code/confirm", map[string]string{"code": code}), 200)
	if done.body["signedIn"] != true {
		t.Fatal(done.raw)
	}

	// Next time: the password, then a mailed code.
	n := e.client()
	r = must(t, n.signin("medic", pw), 200)
	if !strings.Contains(string(r.raw), `"pending":["email_code"]`) {
		t.Fatalf("pending: %s", r.raw)
	}
	must(t, n.do("POST", "/api/v1/auth/signin/email-code/send", nil), 204)
	r = must(t, n.do("POST", "/api/v1/auth/signin/email-code", map[string]string{"code": mailedCode(t, mail)}), 200)
	if r.body["signedIn"] != true {
		t.Fatal(r.raw)
	}
	sess := must(t, n.do("GET", "/api/v1/me/security", nil), 200)
	if !strings.Contains(string(sess.raw), `"method":"password+email_code"`) {
		t.Fatalf("sessions: %s", sess.raw)
	}
	// Not a second factor for "Require two-factor" (Passwords, Talk):
	// session's TestSecondFactor.

	// A changed address is no longer proven: emailed codes are off again.
	if _, err := e.app.Users.UpdateProfile(ctx, u.ID, "Medic", "medic2@hospital.org"); err != nil {
		t.Fatal(err)
	}
	if r := must(t, e.client().signin("medic", pw), 200); r.body["setup"] == nil {
		t.Fatalf("after a new address: %s", r.raw)
	}

	// An invited account: the setup step at once.
	setPolicy(t, admin, 0, map[string]any{"twoFactor": true, "graceSignins": 10, "graceDays": 30})
	must(t, admin.do("POST", "/api/v1/admin/invites", map[string]any{"email": "new@hospital.org", "days": 7}), 201)
	r = must(t, e.client().do("POST", "/api/v1/invite/accept", map[string]string{"token": inviteLink(t, mail), "username": "newbie", "password": pw}), 200)
	if r.body["setup"] == nil || r.body["signedIn"] != false {
		t.Fatalf("invited: %s", r.raw)
	}
}

// TestSessionLimitsPolicy: a group's idle limit reaches its members'
// sessions already signed in (the browser's page is told the minutes,
// the app its lock time and is not signed out); people outside the group
// and guests are untouched; leaving the group frees the session.
func TestSessionLimitsPolicy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	nurse := e.user("nurse", false, "")
	e.user("clerk", false, "")
	ward := groupID(t, e, "Ward 4")
	if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, nurse.ID, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	admin, browser, clerk, app := e.client(), e.client(), e.client(), e.appClient()
	must(t, admin.signin("boss", pw), 200)
	if r := must(t, browser.signin("nurse", pw), 200); r.body["idleMinutes"] != nil {
		t.Fatal(r.raw)
	}
	must(t, clerk.signin("clerk", pw), 200)
	must(t, app.signin("nurse", pw), 200)

	must(t, admin.do("PUT", "/api/v1/admin/security/policies/"+itoa(ward), map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "idleMinutes": 3, "maxHours": 0}), 422)
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "idleMinutes": 15, "maxHours": 8})
	if r := must(t, browser.do("GET", "/api/v1/auth/me", nil), 200); r.body["idleMinutes"] != float64(15) || r.body["appLock"] != nil {
		t.Fatalf("the browser after the policy: %s", r.raw)
	}
	if r := must(t, app.do("GET", "/api/v1/auth/me", nil), 200); r.body["appLock"] != float64(15) || r.body["idleMinutes"] != nil || r.body["signedIn"] != true {
		t.Fatalf("the app after the policy: %s", r.raw)
	}
	if r := must(t, clerk.do("GET", "/api/v1/auth/me", nil), 200); r.body["idleMinutes"] != nil {
		t.Fatalf("someone outside the group: %s", r.raw)
	}
	// A new sign-in is stamped at once.
	if r := must(t, e.client().signin("nurse", pw), 200); r.body["idleMinutes"] != float64(15) {
		t.Fatal(r.raw)
	}
	// Out of the group: free again.
	if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, nurse.ID, nil); err != nil {
		t.Fatal(err)
	}
	if r := must(t, browser.do("GET", "/api/v1/auth/me", nil), 200); r.body["idleMinutes"] != nil {
		t.Fatalf("after leaving the group: %s", r.raw)
	}
}
