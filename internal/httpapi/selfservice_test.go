package httpapi_test

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/auth"
	"hearth/internal/auth/password"
	"hearth/internal/oidc/oidctest"
	"hearth/internal/users"
)

// Self-service sign-in (docs/decisions.md, 2026-12-06): a forgotten
// password, a member's emailed code, creating an account, people added
// by address, and the admins' settings.

// tokenIn is the link's token in the last mail sent, for a path such as
// "/invite/reset#".
func (m *codeMail) tokenIn(t *testing.T, path string) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sent) == 0 {
		t.Fatal("nothing mailed")
	}
	got := regexp.MustCompile(regexp.QuoteMeta(path) + `([A-Za-z0-9_-]{43})`).FindStringSubmatch(m.sent[len(m.sent)-1].Text)
	if got == nil {
		t.Fatalf("no %s link in %q", path, m.sent[len(m.sent)-1].Text)
	}
	return got[1]
}

func (m *codeMail) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sent)
}

// selfEnv is a server whose sign-in and account mails are kept.
func selfEnv(t *testing.T) (*env, *codeMail) {
	e := newEnv(t)
	mail := &codeMail{}
	e.app.Auth.SetGuestMailer(mail)
	e.app.Users.SetMailer(mail, e.base)
	return e, mail
}

// askReset asks for a reset link and waits for what follows the answer.
func askReset(t *testing.T, e *env, c *client, login string) {
	t.Helper()
	must(t, c.do("POST", "/api/v1/auth/reset", map[string]string{"login": login}), 204)
	e.app.Auth.Wait()
}

const newPW = "a new long password"

// TestForgotPassword: the link is mailed to a member's address by
// username or address and to nobody else; the answer is the same for
// every name; the link works once, ends, and is replaced by a newer
// one; using it sets the password, ends the other sessions and signs
// in; a password not accepted leaves it usable.
func TestForgotPassword(t *testing.T) {
	e, mail := selfEnv(t)
	ctx := context.Background()
	e.user("ada", false, "")
	e.setProfile("ada", "Ada", "ada@hospital.org")
	e.user("noaddr", false, "")
	e.user("holder", false, "")
	e.setProfile("holder", "", "holder@example.com") // a placeholder address
	off := e.user("off", false, "")
	e.setProfile("off", "", "off@hospital.org")
	if err := e.app.Users.SetDisabled(ctx, audit.Actor{Name: "test"}, off.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Users.Create(ctx, audit.Actor{Name: "test"}, users.NewUser{Username: "g@uni.example.ac.uk", Email: "g@uni.example.ac.uk",
		Password: "nobody knows this one", Kind: users.KindGuest}); err != nil {
		t.Fatal(err)
	}

	c := e.client()
	must(t, c.do("POST", "/api/v1/auth/reset", map[string]string{"login": " "}), 422)
	// Nobody, an account without an address, a placeholder address, a
	// disabled account and a guest: the same answer, no mail.
	for _, login := range []string{"nobody", "nobody@hospital.org", "noaddr", "holder", "off", "off@hospital.org", "g@uni.example.ac.uk"} {
		askReset(t, e, c, login)
	}
	if n := mail.count(); n != 0 {
		t.Fatalf("%d mails to accounts that get none: %+v", n, mail.sent)
	}

	// By username: mailed to the account's address.
	askReset(t, e, c, "Ada")
	if n := mail.count(); n != 1 || mail.sent[0].To != "ada@hospital.org" || mail.sent[0].Subject != "Reset your Hearth Suite password" ||
		!strings.Contains(mail.sent[0].Text, "for 30 minutes") {
		t.Fatalf("mail: %+v", mail.sent)
	}
	first := mail.tokenIn(t, "/invite/reset#")
	// By address: a new link; the one before stops working.
	askReset(t, e, c, "ADA@hospital.org")
	second := mail.tokenIn(t, "/invite/reset#")
	if second == first {
		t.Fatal("the same link again")
	}
	gone := must(t, c.do("POST", "/api/v1/auth/reset/open", map[string]string{"token": first}), 404)
	unknown := must(t, c.do("POST", "/api/v1/auth/reset/open", map[string]string{"token": strings.Repeat("A", 43)}), 404)
	if gone.body["message"] != unknown.body["message"] || gone.code() != "reset_gone" {
		t.Fatalf("answers differ: %s / %s", gone.raw, unknown.raw)
	}
	open := must(t, c.do("POST", "/api/v1/auth/reset/open", map[string]string{"token": second}), 200)
	if open.body["username"] != "ada" || open.body["first"] != false {
		t.Fatal(open.raw)
	}

	// Signed in elsewhere before the reset.
	elsewhere := e.client()
	must(t, elsewhere.signin("ada", pw), 200)
	// A password not accepted leaves the link usable.
	must(t, c.do("POST", "/api/v1/auth/reset/finish", map[string]string{"token": second, "password": ""}), 422)
	r := must(t, c.do("POST", "/api/v1/auth/reset/finish", map[string]string{"token": second, "password": newPW}), 200)
	if r.body["signedIn"] != true {
		t.Fatalf("not signed in: %s", r.raw)
	}
	must(t, c.do("GET", "/api/v1/auth/me", nil), 200)
	must(t, elsewhere.do("GET", "/api/v1/auth/me", nil), 401)
	// Once only, for opening and for setting.
	must(t, e.client().do("POST", "/api/v1/auth/reset/open", map[string]string{"token": second}), 404)
	must(t, e.client().do("POST", "/api/v1/auth/reset/finish", map[string]string{"token": second, "password": "another long password"}), 404)
	must(t, e.client().signin("ada", pw), 401)
	must(t, e.client().signin("ada", newPW), 200)
	if !hasAudit(t, e, audit.ResetSent) || !hasAudit(t, e, audit.PasswordResetByMail) {
		t.Fatal("the reset is not in the audit log")
	}

	// A link past its time.
	askReset(t, e, c, "ada")
	late := mail.tokenIn(t, "/invite/reset#")
	if _, err := e.app.Pool.Exec(ctx, "UPDATE password_resets SET expires_at = now() - interval '1 minute'"); err != nil {
		t.Fatal(err)
	}
	must(t, e.client().do("POST", "/api/v1/auth/reset/open", map[string]string{"token": late}), 404)
	must(t, e.client().do("POST", "/api/v1/auth/reset/finish", map[string]string{"token": late, "password": newPW}), 404)

	// Disabled after the link was mailed: it sets nothing.
	askReset(t, e, c, "ada")
	held := mail.tokenIn(t, "/invite/reset#")
	ada := mustUser(t, e, "ada")
	if err := e.app.Users.SetDisabled(ctx, audit.Actor{Name: "test"}, ada.ID, true); err != nil {
		t.Fatal(err)
	}
	must(t, e.client().do("POST", "/api/v1/auth/reset/finish", map[string]string{"token": held, "password": "yet another password"}), 404)
}

// hasAudit says whether the audit log has an entry of this action.
func hasAudit(t *testing.T, e *env, action string) bool {
	t.Helper()
	var n int
	if err := e.app.Pool.QueryRow(context.Background(), "SELECT count(*) FROM audit_log WHERE action = $1", action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// TestResetIsHeldBackAndOpensAClosedAccount: no more than
// auth.MailsPerAccount links an hour go to one account, whoever asks,
// with the answer unchanged; an account closed by wrong passwords opens
// with the reset.
func TestResetIsHeldBackAndOpensAClosedAccount(t *testing.T) {
	e, mail := selfEnv(t)
	e.user("ada", false, "")
	e.setProfile("ada", "", "ada@hospital.org")
	c := e.client()
	for i := 0; i < auth.MailsPerAccount+3; i++ {
		askReset(t, e, c, "ada")
	}
	if n := mail.count(); n != auth.MailsPerAccount {
		t.Fatalf("%d links mailed, want %d", n, auth.MailsPerAccount)
	}
	token := mail.tokenIn(t, "/invite/reset#")

	// A stranger closes the account's password for a while.
	x := e.client()
	for i := 0; i < 2; i++ {
		must(t, x.signin("ada", "not the password"), 401)
	}
	must(t, x.signin("ada", "not the password"), 429)
	must(t, e.client().signin("ada", pw), 429)
	// The reset opens it.
	must(t, e.client().do("POST", "/api/v1/auth/reset/finish", map[string]string{"token": token, "password": newPW}), 200)
	must(t, e.client().signin("ada", newPW), 200)
}

// TestMailRequestsPerNetwork: one network asks for no more than
// auth.MailsPerNetwork such mails an hour, whoever it names; past that
// the refusal is the same for a real name and for nobody's, and for a
// code as for a reset.
func TestMailRequestsPerNetwork(t *testing.T) {
	e, mail := selfEnv(t)
	e.user("ada", false, "")
	e.setProfile("ada", "", "ada@hospital.org")
	c := e.client()
	for i := 0; i < auth.MailsPerNetwork; i++ {
		must(t, c.do("POST", "/api/v1/auth/reset", map[string]string{"login": "nobody" + itoa(int64(i))}), 204)
	}
	e.app.Auth.Wait()
	real := must(t, c.do("POST", "/api/v1/auth/reset", map[string]string{"login": "ada"}), 429)
	nobody := must(t, c.do("POST", "/api/v1/auth/reset", map[string]string{"login": "nobody"}), 429)
	code := must(t, c.do("POST", "/api/v1/auth/signin/guest-code", map[string]string{"address": "ada"}), 429)
	if real.code() != "too_many_requests" || string(real.raw) != string(nobody.raw) || code.code() != "too_many_requests" {
		t.Fatalf("refusals: %s / %s / %s", real.raw, nobody.raw, code.raw)
	}
	e.app.Auth.Wait()
	if n := mail.count(); n != 0 {
		t.Fatalf("%d mails past the network's limit", n)
	}
}

// TestResetKeepsTheSecondStep: an account with an authenticator app is
// left at the second step after a reset; mail never replaces it.
func TestResetKeepsTheSecondStep(t *testing.T) {
	e, mail := selfEnv(t)
	e.user("dan", false, "")
	e.setProfile("dan", "", "dan@hospital.org")
	codes := totpFor(t, e, "dan")
	c := e.client()
	askReset(t, e, c, "dan")
	r := must(t, c.do("POST", "/api/v1/auth/reset/finish", map[string]string{"token": mail.tokenIn(t, "/invite/reset#"), "password": newPW}), 200)
	if r.body["signedIn"] != false || !strings.Contains(string(r.raw), `"pending":["totp","backup_code"]`) {
		t.Fatalf("not held at the second step: %s", r.raw)
	}
	must(t, c.do("GET", "/api/v1/auth/me", nil), 401)
	if r := must(t, c.do("POST", "/api/v1/auth/signin/backup-code", map[string]string{"code": codes[0]}), 200); r.body["signedIn"] != true {
		t.Fatal(r.raw)
	}
}

// totpFor turns an authenticator app on for the account and answers its
// backup codes; the account is signed out again.
func totpFor(t *testing.T, e *env, name string) []string {
	t.Helper()
	c := e.client()
	must(t, c.signin(name, pw), 200)
	codes := withTOTP(t, c)
	must(t, c.do("POST", "/api/v1/auth/signout", nil), 204)
	return codes
}

// TestSSOOnlyGetsNoMail: an account whose only way in is the
// organisation's provider gets neither a reset link nor a code; the
// answers stay the same.
func TestSSOOnlyGetsNoMail(t *testing.T) {
	e, mail := selfEnv(t)
	e.user("boss", true, "")
	e.user("nurse", false, "")
	e.setProfile("nurse", "", "nurse@hospital.org")
	p := oidctest.New(t)
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	setPolicy(t, admin, 0, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "ssoOnly": true})
	must(t, ssoSetup(t, admin, p, nil), 200)
	c := e.client()
	askReset(t, e, c, "nurse")
	must(t, c.do("POST", "/api/v1/auth/signin/guest-code", map[string]string{"address": "nurse"}), 200)
	if n := mail.count(); n != 0 {
		t.Fatalf("mailed to an account held to the provider: %+v", mail.sent)
	}
	// The provider off: the policy holds nobody, and the link is mailed.
	must(t, ssoSetup(t, admin, p, map[string]any{"enabled": false}), 200)
	askReset(t, e, c, "nurse")
	if n := mail.count(); n != 1 {
		t.Fatalf("%d mails with the provider off", n)
	}
}

// TestMemberCodeSignin: a member signs in with a code mailed to their
// address, asked for by username or address; the admins can switch it
// off (guests keep theirs); an authenticator app is still asked after
// the code, and the code never a second time.
func TestMemberCodeSignin(t *testing.T) {
	e, mail := selfEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	eve := e.user("eve", false, "")
	e.setProfile("eve", "", "eve@hospital.org")
	e.user("dan", false, "")
	e.setProfile("dan", "", "dan@hospital.org")
	codes := totpFor(t, e, "dan")

	c := e.client()
	// By username: the code goes to the account's address.
	st := must(t, c.do("POST", "/api/v1/auth/signin/guest-code", map[string]string{"address": "Eve"}), 200)
	if n := mail.count(); n != 1 || mail.sent[0].To != "eve@hospital.org" {
		t.Fatalf("mail: %+v", mail.sent)
	}
	// The mail's link carries what was typed and the state answered.
	if _, f := mail.linkOf(t); f.Get("a") != "eve" || f.Get("s") != st.body["state"] {
		t.Fatalf("link: %v", f)
	}
	code := mail.last(t)
	r := must(t, c.do("POST", "/api/v1/auth/signin/guest-code/verify", map[string]string{"address": "eve", "code": code}), 200)
	if r.body["signedIn"] != true {
		t.Fatalf("not signed in: %s", r.raw)
	}
	if u, _ := must(t, c.do("GET", "/api/v1/auth/me", nil), 200).body["user"].(map[string]any); u == nil || u["username"] != "eve" {
		t.Fatal("not eve")
	}
	// Once only.
	must(t, e.client().do("POST", "/api/v1/auth/signin/guest-code/verify", map[string]string{"address": "eve", "code": code}), 401)

	// With an authenticator app: the code leaves the second step due, and
	// a mailed code is not among its ways.
	d := e.client()
	must(t, d.do("POST", "/api/v1/auth/signin/guest-code", map[string]string{"address": "dan@hospital.org"}), 200)
	r = must(t, d.do("POST", "/api/v1/auth/signin/guest-code/verify", map[string]string{"address": "dan@hospital.org", "code": mail.last(t)}), 200)
	if r.body["signedIn"] != false || !strings.Contains(string(r.raw), `"pending":["totp","backup_code"]`) {
		t.Fatalf("not held at the second step: %s", r.raw)
	}
	must(t, d.do("POST", "/api/v1/auth/signin/email-code/send", nil), 422)
	if r := must(t, d.do("POST", "/api/v1/auth/signin/backup-code", map[string]string{"code": codes[0]}), 200); r.body["signedIn"] != true {
		t.Fatal(r.raw)
	}
	sec := must(t, d.do("GET", "/api/v1/me/security", nil), 200)
	if !strings.Contains(string(sec.raw), `"email_code+backup_code"`) {
		t.Fatalf("the session's method: %s", sec.raw)
	}

	// Switched off by the admins: members get none; the answer is the same.
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	set := must(t, admin.do("GET", "/api/v1/admin/signin-settings", nil), 200)
	if set.body["emailCodes"] != true || set.body["signup"] != "off" {
		t.Fatalf("defaults: %s", set.raw)
	}
	if page := get(t, e.base+"/"); !strings.Contains(page, `"codes":true`) {
		t.Fatalf("the signed-out page does not offer codes: %s", regexp.MustCompile(`"ways":\{[^}]*\}`).FindString(page))
	}
	must(t, admin.do("PUT", "/api/v1/admin/signin-settings", map[string]any{"emailCodes": false, "signup": "off", "signupDomains": []string{}}), 200)
	// The page stops offering Get a code once the process's copy of the
	// settings is renewed (internal/signinways keeps it 5 seconds).
	for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(250 * time.Millisecond) {
		page := get(t, e.base+"/")
		if strings.Contains(page, `"codes":false`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the signed-out page still offers codes: %s", regexp.MustCompile(`"ways":\{[^}]*\}`).FindString(page))
		}
	}
	_, _ = e.app.KV.Do(ctx, e.app.KV.B().Del().Key("auth:guestcode-sent:"+itoa(eve.ID)).Build()).AsInt64()
	before := mail.count()
	must(t, e.client().do("POST", "/api/v1/auth/signin/guest-code", map[string]string{"address": "eve"}), 200)
	if mail.count() != before {
		t.Fatal("a member was mailed a code with members' codes off")
	}
}

// TestSigninSettings: only admins read and save them; what is no mode or
// no domain is refused; a save is in the audit log.
func TestSigninSettings(t *testing.T) {
	e, _ := selfEnv(t)
	e.user("boss", true, "")
	e.user("eve", false, "")
	member := e.client()
	must(t, member.signin("eve", pw), 200)
	must(t, member.do("GET", "/api/v1/admin/signin-settings", nil), 403)
	must(t, member.do("PUT", "/api/v1/admin/signin-settings", map[string]any{"emailCodes": true, "signup": "open", "signupDomains": []string{}}), 403)
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, admin.do("PUT", "/api/v1/admin/signin-settings", map[string]any{"emailCodes": true, "signup": "everyone", "signupDomains": []string{}}), 422)
	must(t, admin.do("PUT", "/api/v1/admin/signin-settings", map[string]any{"emailCodes": true, "signup": "open", "signupDomains": []string{"not a domain"}}), 422)
	r := must(t, admin.do("PUT", "/api/v1/admin/signin-settings", map[string]any{"emailCodes": true, "signup": "approval", "signupDomains": []string{"@Hospital.org", "hospital.org"}}), 200)
	if d := r.body["signupDomains"].([]any); r.body["signup"] != "approval" || len(d) != 1 || d[0] != "hospital.org" {
		t.Fatal(r.raw)
	}
	if !hasAudit(t, e, audit.SigninSettingsChanged) {
		t.Fatal("the save is not in the audit log")
	}
}

// setSignup saves the sign-up mode and domains as an admin.
func setSignup(t *testing.T, admin *client, mode string, domains ...string) {
	t.Helper()
	if domains == nil {
		domains = []string{}
	}
	must(t, admin.do("PUT", "/api/v1/admin/signin-settings", map[string]any{"emailCodes": true, "signup": mode, "signupDomains": domains}), 200)
}

// signup asks for an account and waits for what follows the answer.
func signup(t *testing.T, e *env, c *client, username, email string, status int) resp {
	t.Helper()
	r := must(t, c.do("POST", "/api/v1/auth/signup", map[string]string{"username": username, "email": email, "displayName": "New Person", "password": pw}), status)
	e.app.Users.Wait()
	return r
}

// TestSignup: creating an account is off until the admins switch it on;
// then the account exists only once the mailed link is used, in the
// browser that asked or with the password chosen; the link works once;
// the new account is a member with no admin rights and no quota of its
// own; an address that has an account is answered alike and told by
// mail; the admins' domains are held to.
func TestSignup(t *testing.T) {
	e, mail := selfEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	e.user("taken", false, "")
	e.setProfile("taken", "", "taken@hospital.org")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)

	c := e.client()
	// Off by default: nothing kept, nothing mailed.
	if r := signup(t, e, c, "ada", "ada@hospital.org", 403); r.code() != "signup_off" {
		t.Fatal(r.raw)
	}
	setSignup(t, admin, "open", "hospital.org")

	// What is not accepted, before any mail.
	signup(t, e, c, "has space", "ada@hospital.org", 422)
	signup(t, e, c, "ada", "not an address", 422)
	signup(t, e, c, "ada", "ada@example.com", 422)
	if r := signup(t, e, c, "ada", "ada@elsewhere.org", 422); r.code() != "email_domain" {
		t.Fatal(r.raw)
	}
	must(t, c.do("POST", "/api/v1/auth/signup", map[string]string{"username": "ada", "email": "ada@hospital.org", "password": ""}), 422)
	if r := signup(t, e, c, "Taken", "ada@hospital.org", 409); r.code() != "username_taken" {
		t.Fatal(r.raw)
	}
	if n := mail.count(); n != 0 {
		t.Fatalf("mailed: %+v", mail.sent)
	}

	// Asked for: no account yet, a link in the mail.
	r := signup(t, e, c, "ada", "Ada@Hospital.org", 200)
	browser, _ := r.body["browser"].(string)
	if len(browser) != 43 || mail.count() != 1 || mail.sent[0].To != "ada@hospital.org" || mail.sent[0].Subject != "Confirm your Hearth Suite account" {
		t.Fatalf("sign-up: %s, mail %+v", r.raw, mail.sent)
	}
	if _, err := e.app.Users.ByUsername(ctx, "ada"); err == nil {
		t.Fatal("an account before the address was confirmed")
	}
	// No account yet: signing in says the address is to be confirmed.
	if r := must(t, e.client().signin("ada", pw), 403); r.code() != "account_unconfirmed" {
		t.Fatal(r.raw)
	}
	token := mail.tokenIn(t, "/invite/confirm#")

	// Another browser: the password is asked, a wrong one refused.
	other := e.client()
	if r := must(t, other.do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": token}), 401); r.code() != "password_required" {
		t.Fatal(r.raw)
	}
	if r := must(t, other.do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": token, "browser": strings.Repeat("A", 43)}), 401); r.code() != "password_required" {
		t.Fatal(r.raw)
	}
	if r := must(t, other.do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": token, "password": "not the password"}), 401); r.code() != "wrong_password" {
		t.Fatal(r.raw)
	}
	// The browser that asked: confirmed and signed in.
	r = must(t, c.do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": token, "browser": browser}), 200)
	if b, _ := r.body["boot"].(map[string]any); r.body["waiting"] != false || b == nil || b["signedIn"] != true {
		t.Fatalf("not signed in: %s", r.raw)
	}
	must(t, c.do("GET", "/api/v1/auth/me", nil), 200)
	u := mustUser(t, e, "ada")
	if u.Email != "ada@hospital.org" || u.IsAdmin || u.Kind != "user" || u.DisplayName != "New Person" || len(u.Groups) != 0 || u.Quota != -1 {
		t.Fatalf("account: %+v", u)
	}
	// Once only.
	gone := must(t, e.client().do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": token, "password": pw}), 404)
	unknown := must(t, e.client().do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": strings.Repeat("B", 43), "password": pw}), 404)
	if gone.body["message"] != unknown.body["message"] {
		t.Fatalf("answers differ: %s / %s", gone.raw, unknown.raw)
	}
	must(t, e.client().signin("ada", pw), 200)

	// The password, on another browser.
	signup(t, e, c, "bo", "bo@hospital.org", 200)
	r = must(t, e.client().do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": mail.tokenIn(t, "/invite/confirm#"), "password": pw}), 200)
	if b, _ := r.body["boot"].(map[string]any); b == nil || b["signedIn"] != true {
		t.Fatalf("not signed in with the password: %s", r.raw)
	}

	// An address that has an account: the same answer, no sign-up kept,
	// and its owner told.
	before := mail.count()
	r = signup(t, e, c, "tess", "taken@hospital.org", 200)
	if len(r.body["browser"].(string)) != 43 || mail.count() != before+1 || mail.sent[before].Subject != "You already have a Hearth Suite account" ||
		strings.Contains(mail.sent[before].Text, "/invite/confirm#") {
		t.Fatalf("an address with an account: %s, mail %+v", r.raw, mail.sent[before:])
	}
	if n := e.dbCount("SELECT count(*) FROM signups WHERE email = 'taken@hospital.org'"); n != 0 {
		t.Fatal("a sign-up was kept for an address that has an account")
	}

	// A link past its time; and one whose mode was switched off.
	signup(t, e, c, "cy", "cy@hospital.org", 200)
	late := mail.tokenIn(t, "/invite/confirm#")
	if _, err := e.app.Pool.Exec(ctx, "UPDATE signups SET expires_at = now() - interval '1 minute'"); err != nil {
		t.Fatal(err)
	}
	must(t, e.client().do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": late, "password": pw}), 404)
	signup(t, e, c, "di", "di@hospital.org", 200)
	closed := mail.tokenIn(t, "/invite/confirm#")
	setSignup(t, admin, "off")
	must(t, e.client().do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": closed, "password": pw}), 404)
}

// TestSignupNeedsApproval: where the admins approve each account, the
// confirmed sign-up waits: no account, the admins told; approving makes
// the account and mails its person; declining drops it.
func TestSignupNeedsApproval(t *testing.T) {
	e, mail := selfEnv(t)
	boss := e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	setSignup(t, admin, "approval")

	c := e.client()
	r := signup(t, e, c, "ada", "ada@hospital.org", 200)
	token := mail.tokenIn(t, "/invite/confirm#")
	// Not confirmed yet: nothing for the admins to see.
	if l := must(t, admin.do("GET", "/api/v1/admin/signups", nil), 200); len(l.body["signups"].([]any)) != 0 {
		t.Fatal(l.raw)
	}
	r = must(t, c.do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": token, "browser": r.body["browser"].(string)}), 200)
	if r.body["waiting"] != true || r.body["boot"] != nil || r.header.Get("Set-Cookie") != "" {
		t.Fatalf("not waiting: %s", r.raw)
	}
	// The link is used; there is no account and no sign-in.
	must(t, c.do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": token, "password": pw}), 404)
	if r := must(t, e.client().signin("ada", pw), 403); r.code() != "account_waiting" {
		t.Fatal(r.raw)
	}
	if n := e.dbCount("SELECT count(*) FROM notifications WHERE user_id = $1 AND subject = 'ada asks for an account'", boss.ID); n != 1 {
		t.Fatalf("the admin's bell: %d", n)
	}
	list := must(t, admin.do("GET", "/api/v1/admin/signups", nil), 200).body["signups"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["email"] != "ada@hospital.org" || list[0].(map[string]any)["username"] != "ada" {
		t.Fatalf("waiting: %v", list)
	}
	id := int64(list[0].(map[string]any)["id"].(float64))
	// Asking again for the same address does not replace a confirmed one.
	signup(t, e, e.client(), "ada2", "ada@hospital.org", 200)
	if n := e.dbCount("SELECT count(*) FROM signups WHERE username = 'ada' AND confirmed_at IS NOT NULL"); n != 1 {
		t.Fatal("a confirmed sign-up was replaced")
	}

	// Only an admin answers.
	must(t, c.do("POST", "/api/v1/admin/signups/"+itoa(id)+"/approve", nil), 401)
	before := mail.count()
	ok := must(t, admin.do("POST", "/api/v1/admin/signups/"+itoa(id)+"/approve", nil), 200)
	if ok.body["username"] != "ada" || ok.body["isAdmin"] != false {
		t.Fatal(ok.raw)
	}
	if mail.count() != before+1 || mail.sent[before].To != "ada@hospital.org" || mail.sent[before].Subject != "Your Hearth Suite account is ready" {
		t.Fatalf("approval mail: %+v", mail.sent[before:])
	}
	must(t, e.client().signin("ada", pw), 200)
	must(t, admin.do("POST", "/api/v1/admin/signups/"+itoa(id)+"/approve", nil), 404)

	// Declined: gone, no account, no mail.
	r = signup(t, e, c, "bo", "bo@hospital.org", 200)
	must(t, c.do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": mail.tokenIn(t, "/invite/confirm#"), "browser": r.body["browser"].(string)}), 200)
	list = must(t, admin.do("GET", "/api/v1/admin/signups", nil), 200).body["signups"].([]any)
	if len(list) != 1 {
		t.Fatalf("waiting: %v", list)
	}
	before = mail.count()
	must(t, admin.do("DELETE", "/api/v1/admin/signups/"+itoa(int64(list[0].(map[string]any)["id"].(float64))), nil), 204)
	must(t, e.client().signin("bo", pw), 401)
	if mail.count() != before || len(must(t, admin.do("GET", "/api/v1/admin/signups", nil), 200).body["signups"].([]any)) != 0 {
		t.Fatal("a declined sign-up was mailed or kept")
	}
	for _, a := range []string{audit.SignupWaiting, audit.SignupApproved, audit.SignupDeclined} {
		if !hasAudit(t, e, a) {
			t.Fatalf("%s is not in the audit log", a)
		}
	}
}

// TestAddByEmail: an admin adds people by address alone; each becomes an
// account without a password and is mailed a link that sets the first
// one and signs in; an address with an account and one that is none are
// said; later, Forgot password does the same.
func TestAddByEmail(t *testing.T) {
	e, mail := selfEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	e.setProfile("boss", "The Boss", "")
	e.user("taken", false, "")
	e.setProfile("taken", "", "taken@hospital.org")
	e.user("eve", false, "")
	ward := groupID(t, e, "Ward 4")
	member := e.client()
	must(t, member.signin("eve", pw), 200)
	must(t, member.do("POST", "/api/v1/admin/users/by-email", map[string]any{"emails": []string{"x@hospital.org"}}), 403)
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, admin.do("POST", "/api/v1/admin/users/by-email", map[string]any{"emails": []string{}}), 422)

	r := must(t, admin.do("POST", "/api/v1/admin/users/by-email", map[string]any{
		"emails": []string{"Ada.Lovelace@Hospital.org", "taken@hospital.org", "not an address", "bo@example.com", "ada.lovelace@hospital.org", "taken@uni.example.ac.uk"}, "groupIds": []int64{ward}}), 200)
	got := map[string]string{}
	for _, x := range r.body["results"].([]any) {
		m := x.(map[string]any)
		got[m["email"].(string)] = m["status"].(string)
	}
	want := map[string]string{"ada.lovelace@hospital.org": "added", "taken@hospital.org": "exists", "not an address": "invalid", "bo@example.com": "invalid", "taken@uni.example.ac.uk": "added"}
	if len(got) != len(want) {
		t.Fatalf("results: %s", r.raw)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s: %s, want %s (%s)", k, got[k], v, r.raw)
		}
	}
	// The username is made from the address; a taken one gets a number.
	ada := mustUser(t, e, "ada.lovelace")
	if ada.Email != "ada.lovelace@hospital.org" || !ada.NoPassword || ada.IsAdmin || len(ada.Groups) != 1 || ada.Groups[0].ID != ward {
		t.Fatalf("account: %+v", ada)
	}
	if u := mustUser(t, e, "taken2"); u.Email != "taken@uni.example.ac.uk" {
		t.Fatalf("account: %+v", u)
	}
	if row, err := e.app.Users.Row(ctx, ada.ID); err != nil || row.PasswordHash != password.None {
		t.Fatalf("a password was set: %v", err)
	}
	if mail.count() != 2 || mail.sent[0].To != "ada.lovelace@hospital.org" || mail.sent[0].Subject != "The Boss added you to Hearth Suite" || !strings.Contains(mail.sent[0].Text, "for 7 days") {
		t.Fatalf("mails: %+v", mail.sent)
	}
	token := regexp.MustCompile(`/invite/reset#([A-Za-z0-9_-]{43})`).FindStringSubmatch(mail.sent[0].Text)[1]

	// No password yet: none signs in.
	must(t, e.client().signin("ada.lovelace", "!none"), 401)
	c := e.client()
	open := must(t, c.do("POST", "/api/v1/auth/reset/open", map[string]string{"token": token}), 200)
	if open.body["username"] != "ada.lovelace" || open.body["first"] != true {
		t.Fatal(open.raw)
	}
	if r := must(t, c.do("POST", "/api/v1/auth/reset/finish", map[string]string{"token": token, "password": newPW}), 200); r.body["signedIn"] != true {
		t.Fatal(r.raw)
	}
	must(t, e.client().signin("ada.lovelace@hospital.org", newPW), 200)

	// The other one never opened the mail: Forgot password mails a link
	// to set the first password; an admin can mail one again too.
	askReset(t, e, e.client(), "taken@uni.example.ac.uk")
	if last := mail.sent[mail.count()-1]; last.Subject != "Set your Hearth Suite password" || last.To != "taken@uni.example.ac.uk" {
		t.Fatalf("mail: %+v", last)
	}
	must(t, admin.do("POST", "/api/v1/admin/users/"+itoa(mustUser(t, e, "taken2").ID)+"/password-link", nil), 204)
	if last := mail.sent[mail.count()-1]; last.Subject != "The Boss added you to Hearth Suite" {
		t.Fatalf("mail: %+v", last)
	}
	// An account without an address has no link to mail.
	must(t, admin.do("POST", "/api/v1/admin/users/"+itoa(mustUser(t, e, "eve").ID)+"/password-link", nil), 409)
	if !hasAudit(t, e, audit.UserAddedByEmail) {
		t.Fatal("not in the audit log")
	}
}

// TestResetLinkEndsWithWhatItWasFor: a link still in a mailbox stops
// working once the account's address is another one, or its password was
// set some other way.
func TestResetLinkEndsWithWhatItWasFor(t *testing.T) {
	e, mail := selfEnv(t)
	ctx := context.Background()
	ada := e.user("ada", false, "")
	admin := audit.Actor{Name: "test"}
	const another = "another long password"
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	for what, change := range map[string]func(){
		"own address change": func() {
			must(t, c.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "Ada", "email": "new@hospital.org"}), 200)
			must(t, c.do("POST", "/api/v1/me/email/confirm", map[string]string{"code": mail.last(t)}), 200)
		},
		"address taken away": func() {
			must(t, c.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "Ada", "email": ""}), 200)
		},
		"address by the directory": func() { e.setProfile("ada", "Ada", "dir@hospital.org") },
		"password changed":         func() { must(t, c.do("POST", "/api/v1/me/password", map[string]string{"current": pw, "new": pw}), 204) },
		"password set by an admin": func() {
			if err := e.app.Users.ResetPassword(ctx, admin, ada.ID, pw); err != nil {
				t.Fatal(err)
			}
			must(t, c.signin("ada", pw), 200)
		},
	} {
		e.setProfile("ada", "Ada", "old@hospital.org")
		if _, err := e.app.Pool.Exec(ctx, "DELETE FROM password_resets"); err != nil {
			t.Fatal(err)
		}
		if err := e.app.Auth.MailSetPassword(ctx, ada.ID, "test"); err != nil {
			t.Fatal(err)
		}
		link := mail.tokenIn(t, "/invite/reset#")
		must(t, e.client().do("POST", "/api/v1/auth/reset/open", map[string]string{"token": link}), 200)
		change()
		if r := e.client().do("POST", "/api/v1/auth/reset/finish", map[string]string{"token": link, "password": another}); r.status != 404 {
			t.Errorf("%s: the old link still set a password (%d)", what, r.status)
			if err := e.app.Users.ResetPassword(ctx, admin, ada.ID, pw); err != nil {
				t.Fatal(err)
			}
			must(t, c.signin("ada", pw), 200)
		}
	}
}
