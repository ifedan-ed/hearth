package httpapi_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/fault"
	signuphook "hearth/internal/signup"
)

// Creating accounts from the sign-in page, completed (docs/decisions.md,
// 2026-12-12, "Sign-ups: groups, passkeys, plans"): the default groups,
// the sign-up hook and the plan, a passkey instead of a password, and
// what a person whose account waits reads when they sign in. TestSignup
// and TestSignupNeedsApproval (selfservice_test.go) cover the modes
// themselves: Off refusing, Open after the link, approval keeping it
// waiting, the domains.

// recordingHook is a sign-up hook that remembers its calls, refuses the
// username "nobody" and puts every other account on the plan "trial".
type recordingHook struct {
	mu     sync.Mutex
	before []signuphook.Request
	after  []signuphook.Account
}

var errNoBody = fault.New(402, "payment_required", "Choose a plan first")

func (h *recordingHook) BeforeCreate(_ context.Context, r *signuphook.Request) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.before = append(h.before, *r)
	if r.Username == "nobody" {
		return errNoBody
	}
	r.Plan = "trial"
	return nil
}

func (h *recordingHook) AfterApprove(_ context.Context, a signuphook.Account) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.after = append(h.after, a)
	if a.Username == "bo" {
		return errors.New("the payment provider is down")
	}
	return nil
}

func (h *recordingHook) counts() (int, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.before), len(h.after)
}

// setSignupGroups saves the mode with default groups.
func setSignupGroups(t *testing.T, admin *client, mode string, groups ...int64) {
	t.Helper()
	if groups == nil {
		groups = []int64{}
	}
	must(t, admin.do("PUT", "/api/v1/admin/signin-settings", map[string]any{"emailCodes": true, "signup": mode, "signupDomains": []string{}, "signupGroupIds": groups}), 200)
}

// TestSignupGroupsAndHook: an account made from the sign-in page joins
// the default groups that still exist; the hook's BeforeCreate runs at
// the asking (its refusal is the answer, nothing is mailed) and sets the
// plan; AfterApprove runs once the account exists, at the link where
// sign-ups are open and at the approval where they need one, and its
// error leaves the account. Unknown groups are refused at saving.
func TestSignupGroupsAndHook(t *testing.T) {
	e, mail := selfEnv(t)
	ctx := context.Background()
	hook := &recordingHook{}
	e.app.Users.SetSignupHook(hook)
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	staff, err := e.app.Users.CreateGroup(ctx, audit.Actor{Name: "test"}, "Staff")
	if err != nil {
		t.Fatal(err)
	}
	gone, err := e.app.Users.CreateGroup(ctx, audit.Actor{Name: "test"}, "Gone")
	if err != nil {
		t.Fatal(err)
	}
	if r := must(t, admin.do("PUT", "/api/v1/admin/signin-settings", map[string]any{"emailCodes": true, "signup": "open", "signupDomains": []string{}, "signupGroupIds": []int64{staff.ID, 999999}}), 422); r.code() != "group_unknown" {
		t.Fatal(r.raw)
	}
	setSignupGroups(t, admin, "open", staff.ID, gone.ID, staff.ID)
	got := must(t, admin.do("GET", "/api/v1/admin/signin-settings", nil), 200).body["signupGroupIds"].([]any)
	if len(got) != 2 {
		t.Fatalf("groups kept: %v", got)
	}
	// The settings saved without the groups (an older page) keep none.
	must(t, admin.do("PUT", "/api/v1/admin/signin-settings", map[string]any{"emailCodes": true, "signup": "open", "signupDomains": []string{}}), 200)
	setSignupGroups(t, admin, "open", staff.ID, gone.ID)
	if err := e.app.Users.DeleteGroup(ctx, audit.Actor{Name: "test"}, gone.ID); err != nil {
		t.Fatal(err)
	}

	// Refused by the hook: its message, nothing kept or mailed.
	c := e.client()
	if r := signup(t, e, c, "nobody", "nobody@hospital.org", 402); r.code() != "payment_required" || r.body["message"] != "Choose a plan first" {
		t.Fatal(r.raw)
	}
	if mail.count() != 0 || e.dbCount("SELECT count(*) FROM signups") != 0 {
		t.Fatal("a refused sign-up was kept or mailed")
	}

	// Open: the link makes the account in the group still there, on the
	// hook's plan, and AfterApprove hears of it.
	r := signup(t, e, c, "ada", "ada@hospital.org", 200)
	if b, a := hook.counts(); b != 2 || a != 0 {
		t.Fatalf("hook calls before the link: %d, %d", b, a)
	}
	must(t, c.do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": mail.tokenIn(t, "/invite/confirm#"), "browser": r.body["browser"].(string)}), 200)
	u := mustUser(t, e, "ada")
	if len(u.Groups) != 1 || u.Groups[0].ID != staff.ID || u.Plan != "trial" {
		t.Fatalf("account: groups %v, plan %q", u.Groups, u.Plan)
	}
	if _, a := hook.counts(); a != 1 || hook.after[0].ID != u.ID || hook.after[0].Plan != "trial" || hook.after[0].Email != "ada@hospital.org" {
		t.Fatalf("after approve: %+v", hook.after)
	}
	// The admins see the plan, and may change it (audited).
	if p := must(t, admin.do("GET", "/api/v1/admin/users/"+itoa(u.ID), nil), 200).body["plan"]; p != "trial" {
		t.Fatalf("plan shown: %v", p)
	}
	must(t, admin.do("PATCH", "/api/v1/admin/users/"+itoa(u.ID), map[string]any{"plan": strings.Repeat("x", 65)}), 422)
	if p := must(t, admin.do("PATCH", "/api/v1/admin/users/"+itoa(u.ID), map[string]any{"plan": "paid"}), 200).body["plan"]; p != "paid" {
		t.Fatalf("plan set: %v", p)
	}
	if !hasAudit(t, e, audit.UserPlanChanged) {
		t.Fatal("the plan's change is not in the audit log")
	}

	// Needs approval: the hook's AfterApprove waits for the admin, the
	// plan waits with the sign-up, and an error of the hook leaves the
	// account made.
	setSignupGroups(t, admin, "approval", staff.ID)
	c = e.client() // the last one is signed in as ada now
	r = signup(t, e, c, "bo", "bo@hospital.org", 200)
	must(t, c.do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": mail.tokenIn(t, "/invite/confirm#"), "browser": r.body["browser"].(string)}), 200)
	if _, a := hook.counts(); a != 1 {
		t.Fatal("AfterApprove before the approval")
	}
	list := must(t, admin.do("GET", "/api/v1/admin/signups", nil), 200).body["signups"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["plan"] != "trial" || list[0].(map[string]any)["passkey"] != false {
		t.Fatalf("waiting: %v", list)
	}
	must(t, admin.do("POST", "/api/v1/admin/signups/"+itoa(int64(list[0].(map[string]any)["id"].(float64)))+"/approve", nil), 200)
	if _, a := hook.counts(); a != 2 {
		t.Fatal("AfterApprove not called at the approval")
	}
	bo := mustUser(t, e, "bo")
	if len(bo.Groups) != 1 || bo.Plan != "trial" {
		t.Fatalf("approved account: %+v", bo)
	}
	must(t, e.client().signin("bo", pw), 200)
}

// TestSignupWaitingSignin: someone whose account is not made yet reads
// why when they sign in with the password they chose: their address is
// still to be confirmed, or an admin's approval is awaited. Only the
// right password is told so: a wrong one, and a name nobody has, answer
// as any wrong sign-in, so the page tells nothing about who asked.
// Approved, the same password signs in.
func TestSignupWaitingSignin(t *testing.T) {
	e, mail := selfEnv(t)
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	// The apps' sign-in links to Create account only while it is on.
	if on := must(t, e.client().do("GET", "/api/v1/apps/native", nil), 200).body["signup"]; on != false {
		t.Fatalf("apps told sign-ups are %v while off", on)
	}
	setSignup(t, admin, "approval")
	if on := must(t, e.client().do("GET", "/api/v1/apps/native", nil), 200).body["signup"]; on != true {
		t.Fatalf("apps told sign-ups are %v while on", on)
	}

	c := e.client()
	r := signup(t, e, c, "ada", "ada@hospital.org", 200)
	token := mail.tokenIn(t, "/invite/confirm#")
	wrong := must(t, e.client().do("POST", "/api/v1/auth/signin", map[string]string{"login": "ada", "password": "not the password"}), 401)
	nobody := must(t, e.client().do("POST", "/api/v1/auth/signin", map[string]string{"login": "nobody-here", "password": pw}), 401)
	if wrong.code() != "wrong_credentials" || wrong.body["message"] != nobody.body["message"] || wrong.code() != nobody.code() {
		t.Fatalf("a wrong password for a sign-up reads otherwise than an unknown name: %s / %s", wrong.raw, nobody.raw)
	}
	for _, login := range []string{"ada", "ADA", "ada@hospital.org"} {
		if r := must(t, e.client().do("POST", "/api/v1/auth/signin", map[string]string{"login": login, "password": pw}), 403); r.code() != "account_unconfirmed" {
			t.Fatalf("%s: %s", login, r.raw)
		}
	}
	must(t, c.do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": token, "browser": r.body["browser"].(string)}), 200)
	res := must(t, e.client().do("POST", "/api/v1/auth/signin", map[string]string{"login": "ada@hospital.org", "password": pw}), 403)
	if res.code() != "account_waiting" || res.header.Get("Set-Cookie") != "" {
		t.Fatalf("waiting: %s", res.raw)
	}
	must(t, e.client().do("POST", "/api/v1/auth/signin", map[string]string{"login": "ada", "password": "not the password"}), 401)

	id := int64(must(t, admin.do("GET", "/api/v1/admin/signups", nil), 200).body["signups"].([]any)[0].(map[string]any)["id"].(float64))
	must(t, admin.do("POST", "/api/v1/admin/signups/"+itoa(id)+"/approve", nil), 200)
	must(t, e.client().signin("ada", pw), 200)
}

// TestSignupMailsAdmins: a sign-up that waits is mailed to every admin
// as well as put under their bell (which their phones are pushed).
func TestSignupMailsAdmins(t *testing.T) {
	e, mail := selfEnv(t)
	e.app.Notifications().SetMail(mail, e.base, slog.Default())
	e.user("boss", true, "")
	e.setProfile("boss", "", "boss@hospital.org")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	setSignup(t, admin, "approval")
	c := e.client()
	r := signup(t, e, c, "ada", "ada@hospital.org", 200)
	must(t, c.do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": mail.tokenIn(t, "/invite/confirm#"), "browser": r.body["browser"].(string)}), 200)
	eventually(t, "the admin's mail", 10*time.Second, func() bool {
		mail.mu.Lock()
		defer mail.mu.Unlock()
		for _, m := range mail.sent {
			if m.To == "boss@hospital.org" && m.Subject == "ada asks for an account" && strings.Contains(m.Text, "/admin/users") {
				return true
			}
		}
		return false
	})
}

// TestSignupPasskey: a sign-up may choose a passkey instead of a
// password. Its link asks for the passkey in any browser (no password to
// ask, the browser's token not enough), and whoever opens it makes the
// passkey: Open makes the account with it and signs in as a passkey
// sign-in; Needs approval keeps the passkey with the waiting sign-up, a
// passkey sign-in reads that the account waits, and the approved account
// signs in with it. A password with a passkey sign-up is refused, and a
// passkey answer that does not verify makes nothing.
func TestSignupPasskey(t *testing.T) {
	e, mail := selfEnv(t)
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	setSignup(t, admin, "open")

	c := e.client()
	must(t, c.do("POST", "/api/v1/auth/signup", map[string]any{"username": "ada", "email": "ada@hospital.org", "password": pw, "passkey": true}), 422)
	r := must(t, c.do("POST", "/api/v1/auth/signup", map[string]any{"username": "ada", "email": "ada@hospital.org", "displayName": "Ada", "passkey": true}), 200)
	e.app.Users.Wait()
	token := mail.tokenIn(t, "/invite/confirm#")
	for _, body := range []map[string]string{{"token": token, "browser": r.body["browser"].(string)}, {"token": token, "password": pw}} {
		if r := must(t, c.do("POST", "/api/v1/auth/signup/confirm", body), 401); r.code() != "passkey_required" {
			t.Fatal(r.raw)
		}
	}
	// Unknown links read as every link that cannot be used.
	must(t, c.do("POST", "/api/v1/auth/signup/passkey/begin", map[string]string{"token": strings.Repeat("C", 43)}), 404)

	// Another browser makes the passkey: a bad answer first.
	other := e.client()
	opts := must(t, other.do("POST", "/api/v1/auth/signup/passkey/begin", map[string]string{"token": token}), 200).body
	key := newSoftKey(t, e.base)
	bad := key.create(opts)
	bad["response"].(map[string]any)["clientDataJSON"] = wab64.EncodeToString([]byte(`{"type":"webauthn.create","challenge":"AAAA","origin":"` + e.base + `"}`))
	if r := must(t, other.do("POST", "/api/v1/auth/signup/passkey/finish", map[string]any{"token": token, "credential": bad}), 401); r.code() != "passkey_failed" {
		t.Fatal(r.raw)
	}
	if _, err := e.app.Users.ByUsername(context.Background(), "ada"); err == nil {
		t.Fatal("an account from a passkey that did not verify")
	}
	opts = must(t, other.do("POST", "/api/v1/auth/signup/passkey/begin", map[string]string{"token": token}), 200).body
	cred := key.create(opts)
	done := must(t, other.do("POST", "/api/v1/auth/signup/passkey/finish", map[string]any{"token": token, "credential": cred}), 200)
	if b, _ := done.body["boot"].(map[string]any); b == nil || b["signedIn"] != true {
		t.Fatalf("not signed in: %s", done.raw)
	}
	u := mustUser(t, e, "ada")
	if !u.NoPassword || !u.TwoFactor {
		t.Fatalf("passkey account: %+v", u)
	}
	// The link is used; the passkey signs in alone.
	must(t, e.client().do("POST", "/api/v1/auth/signup/passkey/begin", map[string]string{"token": token}), 404)
	passkeySignin(t, e.client(), key, 200)

	// Needs approval: the passkey waits with the sign-up.
	setSignup(t, admin, "approval")
	must(t, c.do("POST", "/api/v1/auth/signup", map[string]any{"username": "bo", "email": "bo@hospital.org", "passkey": true}), 200)
	e.app.Users.Wait()
	token = mail.tokenIn(t, "/invite/confirm#")
	bo := newSoftKey(t, e.base)
	opts = must(t, c.do("POST", "/api/v1/auth/signup/passkey/begin", map[string]string{"token": token}), 200).body
	waiting := must(t, c.do("POST", "/api/v1/auth/signup/passkey/finish", map[string]any{"token": token, "credential": bo.create(opts)}), 200)
	if waiting.body["waiting"] != true || waiting.body["boot"] != nil {
		t.Fatalf("not waiting: %s", waiting.raw)
	}
	if r := passkeySignin(t, e.client(), bo, 403); r.code() != "account_waiting" {
		t.Fatalf("a waiting passkey: %s", r.raw)
	}
	// A passkey nobody registered still reads as any failed passkey.
	stranger := newSoftKey(t, e.base)
	stranger.handle = bo.handle
	if r := passkeySignin(t, e.client(), stranger, 401); r.code() != "passkey_failed" {
		t.Fatalf("a stranger's passkey with a waiting handle: %s", r.raw)
	}
	list := must(t, admin.do("GET", "/api/v1/admin/signups", nil), 200).body["signups"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["passkey"] != true {
		t.Fatalf("waiting: %v", list)
	}
	must(t, admin.do("POST", "/api/v1/admin/signups/"+itoa(int64(list[0].(map[string]any)["id"].(float64)))+"/approve", nil), 200)
	passkeySignin(t, e.client(), bo, 200)
}
