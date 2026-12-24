package httpapi_test

import (
	"encoding/base32"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"hearth/internal/auth/totp"
	"hearth/internal/config"
)

func TestSigninAndSession(t *testing.T) {
	e := newEnv(t)
	e.user("dan", true, "user")
	c := e.client()

	// Wrong password and unknown account answer alike.
	for _, login := range []string{"dan", "nobody"} {
		r := must(t, c.signin(login, "wrong password!"), 401)
		if r.code() != "wrong_credentials" {
			t.Fatal(r.code())
		}
	}
	r := must(t, c.signin("DAN", pw), 200)
	if r.body["signedIn"] != true || c.csrf == "" {
		t.Fatalf("not signed in: %s", r.raw)
	}
	// The cookie: HttpOnly and SameSite=Lax.
	setCookie := r.header.Get("Set-Cookie")
	if !strings.Contains(setCookie, "HttpOnly") || !strings.Contains(setCookie, "SameSite=Lax") {
		t.Fatalf("cookie flags: %s", setCookie)
	}
	me := must(t, c.do("GET", "/api/v1/auth/me", nil), 200)
	if me.body["user"].(map[string]any)["username"] != "dan" {
		t.Fatal(me.raw)
	}
	// The page carries the same data.
	pageReq, _ := http.NewRequest("GET", e.base+"/", nil)
	res, _ := c.hc.Do(pageReq)
	var buf [4096]byte
	n, _ := res.Body.Read(buf[:])
	res.Body.Close()
	if !strings.Contains(string(buf[:n]), `"username":"dan"`) {
		t.Fatalf("page has no first-screen data: %s", buf[:n])
	}
	// Sign out ends the session for good.
	must(t, c.do("POST", "/api/v1/auth/signout", nil), 204)
	must(t, c.do("GET", "/api/v1/auth/me", nil), 401)
}

func TestCSRF(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	token := c.csrf

	// A changing request without the token is refused, with it accepted.
	c.csrf = ""
	if r := must(t, c.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "D"}), 403); r.code() != "csrf" {
		t.Fatal(r.code())
	}
	c.csrf = "wrong"
	must(t, c.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "D"}), 403)
	c.csrf = token
	must(t, c.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "D"}), 200)

	// Another site's page is refused outright, even with the token, and so
	// is a sign-in posted from it (login CSRF).
	c.origin = "https://evil.example"
	if r := must(t, c.do("PATCH", "/api/v1/me/profile", map[string]string{"displayName": "E"}), 403); r.code() != "cross_site" {
		t.Fatal(r.code())
	}
	other := e.client()
	other.origin = "https://evil.example"
	must(t, other.signin("dan", pw), 403)
	// So is a changing request the browser itself marks as another
	// site's (Sec-Fetch-Site), whatever Origin it carries or lacks: with
	// the session's cookie and the right token, and no Origin at all.
	// (The check read a header no browser sends, "Sec-Fetch-Space", from
	// 2026-11-28 until the identity audit of 2026-12-04.)
	req, err := http.NewRequest("PATCH", e.base+"/api/v1/me/profile", strings.NewReader(`{"displayName":"F"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", token)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	res, err := c.hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 403 || !strings.Contains(string(body), "cross_site") {
		t.Fatalf("Sec-Fetch-Site cross-site: %d %s", res.StatusCode, body)
	}
	// Reading needs no token.
	c.origin = e.base
	c.csrf = ""
	must(t, c.do("GET", "/api/v1/me/security", nil), 200)
}

// TestWrongTries: sign-in's count of wrong tries (internal/auth/tries)
// through the API: the ladder's first steps, the same words for an
// account that does not exist, and known devices: the owner's browser
// and app still sign in while a stranger waits, and a known-device
// cookie given for another account, or forged, counts as none.
func TestWrongTries(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	e.user("eve", false, "user")
	owner, ownerApp, eve := e.client(), e.appClient(), e.client()
	must(t, owner.signin("dan", pw), 200)
	must(t, owner.do("POST", "/api/v1/auth/signout", nil), 204)
	must(t, ownerApp.signin("dan", pw), 200)
	if ownerApp.known == "" {
		t.Fatal("the app got no known-device token")
	}
	must(t, eve.signin("eve", pw), 200)
	// The browser keeps its known-device cookie past signing out.
	u, _ := url.Parse(e.base)
	var eveKnown *http.Cookie
	for _, c := range eve.hc.Jar.Cookies(u) {
		if strings.HasSuffix(c.Name, "-known") {
			eveKnown = c
		}
	}
	if eveKnown == nil || len(owner.hc.Jar.Cookies(u)) == 0 {
		t.Fatal("no known-device cookie")
	}

	// A stranger: two wrong tries are free, the third earns a minute,
	// said at once, and then even the right password waits.
	stranger, nobody := e.client(), e.client()
	for i := 0; i < 2; i++ {
		if r := must(t, stranger.signin("dan", "not the password"), 401); r.code() != "wrong_credentials" {
			t.Fatal(r.raw)
		}
	}
	r := must(t, stranger.signin("dan", "not the password"), 429)
	if r.code() != "too_many_tries" || r.body["message"] != "Too many tries. Wait 1 minute." || r.header.Get("Retry-After") != "60" {
		t.Fatalf("%s %v", r.raw, r.header)
	}
	must(t, stranger.signin("dan", pw), 429)

	// An account that does not exist is answered in the same words.
	for i, want := range []int{401, 401, 429, 429} {
		if r := must(t, nobody.signin("nobody", "not the password"), want); want == 429 && r.body["message"] != "Too many tries. Wait 1 minute." {
			t.Fatalf("try %d: %s", i, r.raw)
		}
	}

	// A cookie Eve's browser was given, or a forged one, makes a stranger.
	borrowed := e.client()
	borrowed.hc.Jar.SetCookies(u, []*http.Cookie{eveKnown})
	must(t, borrowed.signin("dan", pw), 429)
	forged := e.client()
	parts := strings.Split(eveKnown.Value, ".")
	parts[1] = "1"
	forged.hc.Jar.SetCookies(u, []*http.Cookie{{Name: eveKnown.Name, Value: strings.Join(parts, "."), Path: "/"}})
	must(t, forged.signin("dan", pw), 429)

	// The owner's browser and app are known devices: they sign in.
	must(t, owner.signin("dan", pw), 200)
	ownerApp.bearer = ""
	must(t, ownerApp.signin("dan", pw), 200)
	// ...and their success lifts nothing for the stranger.
	must(t, stranger.signin("dan", pw), 429)

	// Wrong tries on a known device spend its own count: four free.
	for i := 0; i < 4; i++ {
		must(t, owner.signin("dan", "not the password"), 401)
	}
	must(t, owner.signin("dan", "not the password"), 429)
	must(t, ownerApp.signin("dan", pw), 200)
}

// TestAppPasswordTries: wrong app passwords are counted per app password
// sent, so a device with a revoked one never holds back the account.
func TestAppPasswordTries(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	stale := e.client()
	stale.basic = []string{"dan", "revoked-app-password-0000000000"}
	for _, want := range []int{401, 401, 429, 429} {
		must(t, stale.do("GET", "/api/v1/auth/me", nil), want)
	}
	// The account's own sign-in is untouched.
	must(t, e.client().signin("dan", pw), 200)
}

func TestDisabledAccount(t *testing.T) {
	e := newEnv(t)
	admin := e.user("admin", true, "user")
	bob := e.user("bob", false, "user")
	a, b := e.client(), e.client()
	must(t, a.signin("admin", pw), 200)
	must(t, b.signin("bob", pw), 200)
	must(t, a.do("PATCH", "/api/v1/admin/users/"+itoa(bob.ID), map[string]any{"disabled": true}), 200)
	// Bob's open session ends at once, and he cannot sign in again; only
	// with the right password is he told why.
	must(t, b.do("GET", "/api/v1/auth/me", nil), 401)
	if r := must(t, b.signin("bob", pw), 403); r.code() != "account_disabled" {
		t.Fatal(r.code())
	}
	must(t, b.signin("bob", "wrong password"), 401)
	// The last admin cannot be disabled, demoted or deleted.
	for _, body := range []map[string]any{{"disabled": true}, {"isAdmin": false}} {
		if r := must(t, a.do("PATCH", "/api/v1/admin/users/"+itoa(admin.ID), body), 409); r.code() != "last_admin" {
			t.Fatal(r.code())
		}
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

// decodeSecret reads the TOTP secret as the setup screen shows it.
func decodeSecret(t *testing.T, s string) []byte {
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ReplaceAll(s, "-", ""))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestTwoFactor(t *testing.T) {
	e := newEnv(t)
	e.user("dan", true, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	setup := must(t, c.do("POST", "/api/v1/me/totp/begin", nil), 200)
	secret := decodeSecret(t, setup.body["secret"].(string))
	if !strings.HasPrefix(setup.body["qr"].(string), "<svg") {
		t.Fatal("no QR code")
	}
	must(t, c.do("POST", "/api/v1/me/totp/confirm", map[string]string{"code": "000000"}), 401)
	conf := must(t, c.do("POST", "/api/v1/me/totp/confirm", map[string]string{"code": totp.Code(secret, totp.Step(time.Now()))}), 200)
	codes := conf.body["codes"].([]any)
	if len(codes) != 10 {
		t.Fatalf("backup codes: %v", codes)
	}
	must(t, c.do("POST", "/api/v1/auth/signout", nil), 204)

	// The password alone now leaves a pending sign-in, which opens nothing.
	// The same browser again: a known device, whose count of wrong codes
	// allows the two below before any wait (TestWrongTries has a
	// stranger's).
	p := c
	r := must(t, p.signin("dan", pw), 200)
	if r.body["signedIn"] != false || !strings.Contains(string(r.raw), `"pending":["totp","backup_code"]`) {
		t.Fatalf("not pending: %s", r.raw)
	}
	must(t, p.do("GET", "/api/v1/auth/me", nil), 401)
	must(t, p.do("GET", "/api/v1/admin/users", nil), 401)
	must(t, p.do("POST", "/api/v1/auth/signin/totp", map[string]string{"code": "123456"}), 401)
	// The code used to turn TOTP on cannot be used again.
	used := totp.Code(secret, totp.Step(time.Now()))
	must(t, p.do("POST", "/api/v1/auth/signin/totp", map[string]string{"code": used}), 401)

	// A backup code works, once.
	code := codes[0].(string)
	r = must(t, p.do("POST", "/api/v1/auth/signin/backup-code", map[string]string{"code": strings.ToUpper(code)}), 200)
	if r.body["signedIn"] != true {
		t.Fatal(r.raw)
	}
	must(t, p.do("GET", "/api/v1/auth/me", nil), 200)
	q := e.client()
	must(t, q.signin("dan", pw), 200)
	must(t, q.do("POST", "/api/v1/auth/signin/backup-code", map[string]string{"code": code}), 401)
	// A second-factor endpoint is useless without a pending sign-in.
	fresh := e.client()
	must(t, fresh.do("POST", "/api/v1/auth/signin/totp", map[string]string{"code": used}), 401)
}

func TestConfirmBeforeSecurityChanges(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Sessions.Confirm = 1500 * time.Millisecond })
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	must(t, c.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "laptop"}), 200)
	time.Sleep(1600 * time.Millisecond)
	if r := must(t, c.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "phone"}), 403); r.code() != "confirm_required" {
		t.Fatal(r.code())
	}
	must(t, c.do("POST", "/api/v1/auth/confirm", map[string]string{"password": "wrong password"}), 403)
	must(t, c.do("POST", "/api/v1/auth/confirm", map[string]string{"password": pw}), 200)
	must(t, c.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "phone"}), 200)
}

func TestAppPasswords(t *testing.T) {
	e := newEnv(t)
	e.user("dan", true, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	r := must(t, c.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "phone"}), 200)
	secret := r.body["secret"].(string)
	id := int64(r.body["appPassword"].(map[string]any)["id"].(float64))

	dev := e.client()
	dev.origin = ""
	dev.basic = []string{"dan", secret}
	must(t, dev.do("GET", "/api/v1/auth/me", nil), 200)
	// A device's password cannot reach security settings or admin.
	if r := must(t, dev.do("GET", "/api/v1/me/security", nil), 403); r.code() != "browser_only" {
		t.Fatal(r.code())
	}
	must(t, dev.do("GET", "/api/v1/admin/users", nil), 403)
	// It belongs to its account only, and the account password is no app
	// password.
	dev.basic = []string{"someone", secret}
	must(t, dev.do("GET", "/api/v1/auth/me", nil), 401)
	dev.basic = []string{"dan", pw}
	must(t, dev.do("GET", "/api/v1/auth/me", nil), 401)
	// Revoked, it stops working.
	must(t, c.do("DELETE", "/api/v1/me/app-passwords/"+itoa(id), nil), 204)
	dev.basic = []string{"dan", secret}
	must(t, dev.do("GET", "/api/v1/auth/me", nil), 401)
}

func TestSessionsEnd(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	a, b := e.client(), e.client()
	must(t, a.signin("dan", pw), 200)
	must(t, b.signin("dan", pw), 200)
	sec := must(t, a.do("GET", "/api/v1/me/security", nil), 200)
	if n := len(sec.body["sessions"].([]any)); n != 2 {
		t.Fatalf("%d sessions", n)
	}
	// Changing the password ends the other browser's session, not this one.
	must(t, a.do("POST", "/api/v1/me/password", map[string]string{"current": "wrong one!", "new": "a new long password"}), 403)
	must(t, a.do("POST", "/api/v1/me/password", map[string]string{"current": pw, "new": "short"}), 422)
	must(t, a.do("POST", "/api/v1/me/password", map[string]string{"current": pw, "new": "a new long password"}), 204)
	must(t, b.do("GET", "/api/v1/auth/me", nil), 401)
	must(t, a.do("GET", "/api/v1/auth/me", nil), 200)
	must(t, b.signin("dan", "a new long password"), 200)
	// "Sign out other browsers".
	must(t, a.do("DELETE", "/api/v1/me/sessions/others", nil), 204)
	must(t, b.do("GET", "/api/v1/auth/me", nil), 401)
}

// TestEveryRouteChecksAccess walks the OpenAPI document: every operation
// must refuse a signed-out caller unless it is public, refuse a member on
// admin routes and a guest on member routes. A new route is covered the
// moment it is registered.
func TestEveryRouteChecksAccess(t *testing.T) {
	// Every app on: one that is off is refused before anybody's access is
	// asked (TestAppsOffByServer).
	e := newEnv(t, photosOn)
	e.user("member", false, "user")
	e.user("guest", false, "guest")
	anon, member, guest := e.client(), e.client(), e.client()
	must(t, member.signin("member", pw), 200)
	must(t, guest.signin("guest", pw), 200)

	spec := must(t, anon.do("GET", "/api/v1/openapi.json", nil), 200)
	paths := spec.body["paths"].(map[string]any)
	checked := 0
	for path, ops := range paths {
		for method, raw := range ops.(map[string]any) {
			op := raw.(map[string]any)
			access, _ := op["x-access"].(string)
			if access == "" {
				t.Errorf("%s %s has no access rule", method, path)
				continue
			}
			url := "/api/v1" + strings.NewReplacer("{id}", "1", "{userId}", "1", "{n}", "1", "{vid}", "1").Replace(path)
			m := strings.ToUpper(method)
			switch access {
			case "public":
				continue
			case "meeting-callback":
				// No callback can link an account without a live, bound
				// member session. Never display an error at the code URL.
				for who, c := range map[string]*client{"nobody": anon, "member": member, "guest": guest} {
					previous := c.hc.CheckRedirect
					c.hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
					r := c.do(m, url, nil)
					c.hc.CheckRedirect = previous
					if r.status != 303 || r.header.Get("Location") != "/settings/meetings?result=failed" || len(r.raw) != 0 {
						t.Errorf("%s %s as %s did not refuse the callback: %d", m, path, who, r.status)
					}
				}
				continue
			case "web-ticket":
				// The web view's ticket exchange: nobody with no ticket lands
				// on the sign-in page with no cookie (TestWebTicket).
				if r := anon.do(m, url, map[string]any{}); r.status != 200 || strings.Contains(string(r.raw), `"signedIn":true`) {
					t.Errorf("%s %s as nobody: %d", m, path, r.status)
				}
				continue
			case "provider-post":
				// A SAML provider's message: nothing without its signature
				// (TestSAMLSignIn).
				if r := anon.do(m, url, map[string]any{}); r.status >= 500 || strings.Contains(string(r.raw), `"signedIn":true`) {
					t.Errorf("%s %s as nobody: %d", m, path, r.status)
				}
				continue
			case "sync-open", "sync-hello", "sync", "sync-register":
				// The sync API's own rules: TestSyncAccessMatrix.
				continue
			case "sign-link":
				// A signer's link: a made-up token is not found, whoever asks.
				url = "/api/v1" + strings.ReplaceAll(path, "{token}", strings.Repeat("x", 43))
				for who, c := range map[string]*client{"nobody": anon, "member": member, "guest": guest} {
					if r := c.do(m, url, map[string]any{}); r.status != 404 {
						t.Errorf("%s %s as %s: %d", m, path, who, r.status)
					}
				}
			case "pending":
				if r := anon.do(m, url, map[string]any{}); r.status != 401 {
					t.Errorf("%s %s as nobody: %d", m, path, r.status)
				}
			default:
				if r := anon.do(m, url, map[string]any{}); r.status != 401 {
					t.Errorf("%s %s as nobody: %d", m, path, r.status)
				}
				if strings.HasPrefix(access, "admin") {
					if r := member.do(m, url, map[string]any{}); r.status != 403 {
						t.Errorf("%s %s as a member: %d", m, path, r.status)
					}
				}
				// An office engine's routes take nothing a browser holds:
				// a signed-in member or guest is refused like nobody.
				if access == "wopi" || access == "engine" {
					for who, c := range map[string]*client{"member": member, "guest": guest} {
						if r := c.do(m, url, map[string]any{}); r.status != 401 {
							t.Errorf("%s %s as a %s: %d", m, path, who, r.status)
						}
					}
				}
				if access == "member" || strings.HasPrefix(access, "admin") {
					if r := guest.do(m, url, map[string]any{}); r.status != 403 {
						t.Errorf("%s %s as a guest: %d", m, path, r.status)
					}
				}
			}
			checked++
		}
	}
	if checked < 30 {
		t.Fatalf("only %d operations checked", checked)
	}
	t.Logf("%d operations checked", checked)
}

// membersOnly are the features guests have no part in, by the start of
// their paths: every operation under one refuses a guest, whichever
// access level it was registered with. External storage's write routes
// were once "fresh" (a guest's browser passes) while its reads were
// "member"; the Copilot's read-aloud and the web clipper were "browser".
var membersOnly = []string{"/me/mounts", "/me/backups", "/files/links", "/notes/clip", "/copilot/", "/me/copilot",
	"/mail/", "/passwords", "/appointments/", "/photos"}

// TestGuestsHaveNoMembersFeatures walks the OpenAPI document: a guest's
// freshly signed-in browser is refused (403) on every operation of the
// members' features that is not public, reads and writes alike.
func TestGuestsHaveNoMembersFeatures(t *testing.T) {
	e := newEnv(t)
	e.user("guest", false, "guest")
	anon, guest := e.client(), e.client()
	must(t, guest.signin("guest", pw), 200)
	spec := must(t, anon.do("GET", "/api/v1/openapi.json", nil), 200)
	param := regexp.MustCompile(`\{[^}]+\}`)
	seen := map[string]int{}
	for path, ops := range spec.body["paths"].(map[string]any) {
		feature := ""
		for _, pre := range membersOnly {
			if strings.HasPrefix(path, pre) || path == strings.TrimSuffix(pre, "/") {
				feature = pre
			}
		}
		if feature == "" {
			continue
		}
		for method, raw := range ops.(map[string]any) {
			if access, _ := raw.(map[string]any)["x-access"].(string); access == "public" {
				continue
			}
			m := strings.ToUpper(method)
			if r := guest.do(m, "/api/v1"+param.ReplaceAllString(path, "1"), map[string]any{}); r.status != 403 {
				t.Errorf("%s %s as a guest: %d", m, path, r.status)
			}
			seen[feature]++
		}
	}
	for _, pre := range membersOnly {
		if seen[pre] == 0 {
			t.Errorf("no operation found under %s", pre)
		}
	}
}
