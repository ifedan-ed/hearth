package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"hearth/internal/auth/totp"
)

// The phone app signs in with the same steps as a browser and gets a
// Bearer token instead of a cookie; with it every part of the API works
// without a CSRF token, including what only a browser session may do.
func TestAppSignin(t *testing.T) {
	e := newEnv(t)
	e.user("dan", true, "user")
	a := e.appClient()
	r := must(t, a.signin("dan", pw), 200)
	if r.body["signedIn"] != true || a.bearer == "" {
		t.Fatalf("no app token: %s", r.raw)
	}
	if c := r.header.Get("Set-Cookie"); c != "" {
		t.Fatalf("the app got a cookie: %s", c)
	}
	must(t, a.do("GET", "/api/v1/auth/me", nil), 200)
	// Browser-level and member operations: no CSRF token, no Origin.
	must(t, a.do("POST", "/api/v1/teams", map[string]string{"name": "Family"}), 201)
	must(t, a.do("GET", "/api/v1/notifications", nil), 200)
	// Admin, with the confirmation the sign-in just gave.
	must(t, a.do("GET", "/api/v1/admin/users", nil), 200)
	// The sessions list marks the app's.
	sec := must(t, a.do("GET", "/api/v1/me/security", nil), 200)
	if !strings.Contains(string(sec.raw), `"app":true`) {
		t.Fatalf("app session not marked: %s", sec.raw)
	}
	// Another space's page cannot use it either: Origin is still checked.
	req, _ := http.NewRequest("POST", e.base+"/api/v1/teams", strings.NewReader(`{"name":"x"}`))
	req.Header.Set("Authorization", "Bearer "+a.bearer)
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("cross-site Bearer request: %d", res.StatusCode)
	}
	// Sign-out ends the token.
	must(t, a.do("POST", "/api/v1/auth/signout", nil), 204)
	must(t, a.do("GET", "/api/v1/auth/me", nil), 401)
}

// Each kind of token works only its own way: an app token is no cookie,
// and a browser's cookie value is no Bearer token.
func TestAppAndBrowserTokensDoNotMix(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	a := e.appClient()
	must(t, a.signin("dan", pw), 200)

	req, _ := http.NewRequest("GET", e.base+"/api/v1/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: "hearth", Value: a.bearer})
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("app token as a cookie: %d", res.StatusCode)
	}

	b := e.client()
	r := must(t, b.signin("dan", pw), 200)
	if r.body["token"] != nil {
		t.Fatalf("a browser saw its token: %s", r.raw)
	}
	var cookie string
	for _, c := range r.header.Values("Set-Cookie") {
		if v, ok := strings.CutPrefix(c, "hearth="); ok {
			cookie, _, _ = strings.Cut(v, ";")
		}
	}
	if cookie == "" {
		t.Fatalf("no browser cookie: %v", r.header)
	}
	asBearer := e.appClient()
	asBearer.bearer = cookie
	must(t, asBearer.do("GET", "/api/v1/auth/me", nil), 401)
	// And the app's token never turns into a page's signed-in state.
	pageReq, _ := http.NewRequest("GET", e.base+"/", nil)
	pageReq.AddCookie(&http.Cookie{Name: "hearth", Value: a.bearer})
	pres, err := http.DefaultClient.Do(pageReq)
	if err != nil {
		t.Fatal(err)
	}
	defer pres.Body.Close()
	buf := make([]byte, 1<<16)
	n, _ := pres.Body.Read(buf)
	if strings.Contains(string(buf[:n]), `"signedIn":true`) {
		t.Fatal("an app token signed a page in")
	}
}

// With a second factor, the app gets a pending token, finishes with it as
// Bearer, and ends with a full app session.
func TestAppTwoFactor(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	setup := must(t, c.do("POST", "/api/v1/me/totp/begin", nil), 200)
	secret := decodeSecret(t, setup.body["secret"].(string))
	must(t, c.do("POST", "/api/v1/me/totp/confirm", map[string]string{"code": totp.Code(secret, totp.Step(time.Now()))}), 200)

	a := e.appClient()
	r := must(t, a.signin("dan", pw), 200)
	pending := a.bearer
	if r.body["signedIn"] != false || pending == "" || !strings.Contains(string(r.raw), `"pending":["totp","backup_code"]`) {
		t.Fatalf("not pending with a token: %s", r.raw)
	}
	// The pending token opens nothing else.
	must(t, a.do("GET", "/api/v1/auth/me", nil), 401)
	// The next step's code (the current one was used to turn TOTP on).
	next := totp.Code(secret, totp.Step(time.Now())+1)
	r = must(t, a.do("POST", "/api/v1/auth/signin/totp", map[string]string{"code": next}), 200)
	if r.body["signedIn"] != true || a.bearer == pending || r.header.Get("Set-Cookie") != "" {
		t.Fatalf("second factor: %s", r.raw)
	}
	must(t, a.do("GET", "/api/v1/auth/me", nil), 200)
	// The pending token is spent.
	old := e.appClient()
	old.bearer = pending
	must(t, old.do("GET", "/api/v1/auth/me", nil), 401)
	// A password change elsewhere ends the app's sign-in too.
	must(t, c.do("POST", "/api/v1/me/password", map[string]string{"current": pw, "new": "another long password 42"}), 204)
	must(t, a.do("GET", "/api/v1/auth/me", nil), 401)
}

// Push registration needs the app's own session and is bound to it.
func TestPushDevices(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	tok := strings.Repeat("ab", 32)

	b := e.client()
	must(t, b.signin("dan", pw), 200)
	if r := must(t, b.do("POST", "/api/v1/push/devices", map[string]string{"platform": "ios", "token": tok, "environment": "production"}), 403); r.code() != "app_only" {
		t.Fatal(r.code())
	}

	a := e.appClient()
	must(t, a.signin("dan", pw), 200)
	// An iPhone must name its APNs environment; Android must not.
	must(t, a.do("POST", "/api/v1/push/devices", map[string]string{"platform": "ios", "token": tok}), 400)
	must(t, a.do("POST", "/api/v1/push/devices", map[string]string{"platform": "android", "token": "fcm-token-abcdefghijklmnop", "environment": "production"}), 400)
	must(t, a.do("POST", "/api/v1/push/devices", map[string]string{"platform": "ios", "token": tok, "environment": "production"}), 204)
	must(t, a.do("POST", "/api/v1/push/devices", map[string]string{"platform": "android", "token": "fcm-token-abcdefghijklmnop"}), 204)
	// Hearth Talk's VoIP token (calls): a kind of its own; an unknown kind
	// is refused.
	must(t, a.do("POST", "/api/v1/push/devices", map[string]string{"platform": "ios", "token": strings.Repeat("cd", 32), "environment": "production", "kind": "voip"}), 204)
	must(t, a.do("POST", "/api/v1/push/devices", map[string]string{"platform": "ios", "token": strings.Repeat("ef", 32), "environment": "production", "kind": "pager"}), 422)
	// Registering again is no error.
	must(t, a.do("POST", "/api/v1/push/devices", map[string]string{"platform": "ios", "token": tok, "environment": "production"}), 204)
	// Neither platform is set up here: both devices count as off.
	r := must(t, a.do("POST", "/api/v1/push/test", nil), 200)
	if !strings.Contains(string(r.raw), `"ios":{"sent":0,"failed":0,"off":1}`) || !strings.Contains(string(r.raw), `"android":{"sent":0,"failed":0,"off":1}`) {
		t.Fatalf("test report: %s", r.raw)
	}
	must(t, a.do("DELETE", "/api/v1/push/devices", map[string]string{"token": "fcm-token-abcdefghijklmnop"}), 204)
	r = must(t, a.do("POST", "/api/v1/push/test", nil), 200)
	if !strings.Contains(string(r.raw), `"android":{"sent":0,"failed":0,"off":0}`) {
		t.Fatalf("after unregister: %s", r.raw)
	}
	// Signing out forgets the phone.
	must(t, a.do("POST", "/api/v1/auth/signout", nil), 204)
	r = must(t, b.do("POST", "/api/v1/push/test", nil), 200)
	if !strings.Contains(string(r.raw), `"ios":{"sent":0,"failed":0,"off":0}`) {
		t.Fatalf("after sign-out: %s", r.raw)
	}
}
