package httpapi_test

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/auth"
	"hearth/internal/auth/session"
	"hearth/internal/auth/totp"
	"hearth/internal/config"
	"hearth/internal/fault"
	"hearth/internal/kv"
	"hearth/internal/oidc/oidctest"
)

// appTrip is one sign-in of an app on the web page, as the app holds it.
type appTrip struct {
	client, platform, verifier, challenge, state, id string
}

// askSignin begins a sign-in as the app `client` on `platform`; the page's
// address holds the request's id and nothing else.
func askSignin(t *testing.T, e *env, client, platform string) appTrip {
	t.Helper()
	trip := appTrip{client: client, platform: platform}
	trip.verifier, trip.challenge = verifierPair()
	trip.state, _ = verifierPair()
	r := must(t, e.appClient().do("POST", "/api/v1/auth/app-signin/start", trip.start(platform)), 201)
	page, id, ok := strings.Cut(r.body["url"].(string), "/connect/app/")
	if !ok || page != e.base || len(id) != 43 || r.body["expiresIn"] != 600.0 {
		t.Fatalf("start: %s", r.raw)
	}
	if strings.Contains(string(r.raw), trip.state) || strings.Contains(string(r.raw), trip.challenge) {
		t.Fatalf("the page's address carries the app's values: %s", r.raw)
	}
	trip.id = id
	return trip
}

func (a appTrip) start(platform string) map[string]string {
	return map[string]string{"client": a.client, "platform": platform, "deviceName": "Dan's phone", "challenge": a.challenge, "state": a.state}
}

func (a appTrip) page(what string) string { return "/api/v1/security/app-signins/" + a.id + what }

// The browsers of the phones an app is on.
const (
	iphoneSafari  = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Mobile/15E148 Safari/604.1"
	ipadSafari    = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Safari/605.1.15"
	androidChrome = "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Mobile Safari/537.36"
	// Chrome on Android asked for desktop pages, its default on tablets.
	androidDesktop = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36"
)

// press answers the page (/allow, /cancel) in the browser of the system the
// app is on.
func (a appTrip) press(c *client, what string) resp {
	c.extra = http.Header{"User-Agent": {map[string]string{"ios": iphoneSafari, "ipados": ipadSafari, "macos": ipadSafari, "android": androidChrome}[a.platform]}}
	return c.do("POST", a.page(what), nil)
}

// answer reads the address the browser goes to: the app's own, with the
// state and this server's origin.
func (a appTrip) answer(t *testing.T, e *env, r resp, want string) url.Values {
	t.Helper()
	to := r.body["url"].(string)
	q, ok := strings.CutPrefix(to, want)
	if !ok {
		t.Fatalf("goes to %q, want %s...", to, want)
	}
	q, _, _ = strings.Cut(q, "#")
	v, err := url.ParseQuery(q)
	if err != nil || v.Get("state") != a.state || v.Get("iss") != e.base {
		t.Fatalf("answer %q: %v", to, err)
	}
	return v
}

func (a appTrip) exchange(c *client, code string) resp {
	return c.do("POST", "/api/v1/auth/app-signin/exchange", map[string]string{"client": a.client, "code": code, "verifier": a.verifier})
}

// allowed is a code b allows for a (an Apple platform's request).
func (a appTrip) allowed(t *testing.T, e *env, b *client) string {
	t.Helper()
	scheme := map[string]string{"hearth": "hearth", "talk": "hearthtalk"}[a.client]
	return a.answer(t, e, must(t, a.press(b, "/allow"), 200), scheme+"://signin?").Get("code")
}

// refusedExchange fails unless the exchange is refused and signed nobody in.
func refusedExchange(t *testing.T, r resp, why string) {
	t.Helper()
	if r.status != 401 || r.code() != "app_signin_refused" || r.body["token"] != nil {
		t.Fatalf("%s: %d %s", why, r.status, r.raw)
	}
}

// expire ends a one-time secret now, as its time would.
func expire(t *testing.T, e *env, prefix, secret string) {
	t.Helper()
	h := sha256.Sum256([]byte(secret))
	n, err := e.app.KV.Do(t.Context(), e.app.KV.B().Pexpire().Key(kv.Prefix+prefix+hex.EncodeToString(h[:])).Milliseconds(1).Build()).AsInt64()
	if err != nil || n != 1 {
		t.Fatalf("no %s to expire: %d %v", prefix, n, err)
	}
	time.Sleep(20 * time.Millisecond)
}

// An app signs in on the server's web page (internal/auth appsignin.go):
// the page says who asks, Allow sends the browser to that app's own address
// with a code, and the code with the app's verifier is a session of the
// app's own, signed in the way the browser was and in the audit log.
func TestAppWebSignin(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	browser := e.client()
	must(t, browser.signin("dan", pw), 200)

	info := must(t, browser.do("GET", "/api/v1/apps/native", nil), 200).body["webSignin"].(map[string]any)
	if info["passkeys"] != true || info["sso"] != nil {
		t.Fatalf("webSignin: %v", info)
	}

	trip := askSignin(t, e, "talk", "ios")
	// Signed out, the page's read is refused, and nothing is spent.
	must(t, e.client().do("GET", trip.page(""), nil), 401)
	must(t, e.client().do("POST", trip.page("/allow"), nil), 401)
	v := must(t, browser.do("GET", trip.page(""), nil), 200)
	if v.body["app"] != "Hearth Talk" || v.body["device"] != "Dan's phone" || v.body["server"] != strings.TrimPrefix(e.base, "http://") ||
		v.body["platform"] != "ios" || v.body["sameAddress"] != true {
		t.Fatalf("the page: %s", v.raw)
	}
	if strings.Contains(string(v.raw), trip.state) || strings.Contains(string(v.raw), trip.challenge) {
		t.Fatalf("the page carries the app's values: %s", v.raw)
	}
	r := must(t, trip.press(browser, "/allow"), 200)
	if r.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("the code may be cached: %v", r.header)
	}
	code := trip.answer(t, e, r, "hearthtalk://signin?").Get("code")

	app := e.appClient()
	got := must(t, trip.exchange(app, code), 200)
	if got.body["user"].(map[string]any)["username"] != "dan" || app.bearer == "" || got.header.Get("Set-Cookie") != "" {
		t.Fatalf("exchange: %s", got.raw)
	}
	must(t, app.do("GET", "/api/v1/auth/me", nil), 200)
	// A browser signed in before the app asked stays signed in; the app's
	// session outlives it and is listed with its app and device.
	list := must(t, browser.do("GET", "/api/v1/me/security", nil), 200).body["sessions"].([]any)
	seen := false
	for _, x := range list {
		m := x.(map[string]any)
		seen = seen || (m["app"] == true && m["client"] == "talk" && m["device"] == "Dan's phone" && m["method"] == "password" && m["from"] == nil)
	}
	if !seen {
		t.Fatalf("sessions: %v", list)
	}
	must(t, browser.do("POST", "/api/v1/auth/signout", nil), 204)
	must(t, app.do("GET", "/api/v1/auth/me", nil), 200)

	var allowed, used int
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE action = 'signin.app_allowed'),
		count(*) FILTER (WHERE action = 'signin.app_from_browser') FROM audit_log`).Scan(&allowed, &used); err != nil || allowed != 1 || used != 1 {
		t.Fatalf("audit: %d allowed, %d used, %v", allowed, used, err)
	}
	// Nothing the log keeps signs anyone in.
	var leaked int
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log a WHERE strpos(a::text, $1) > 0 OR strpos(a::text, $2) > 0`,
		code, trip.id).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("the audit log holds a secret: %d %v", leaked, err)
	}
}

// Every misuse of the code is refused, and spends it: a second use, another
// instance of the app (its verifier), the other app, an expired one. A
// browser is refused without spending it.
func TestAppSigninCodeMisuse(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)

	// Used twice.
	trip := askSignin(t, e, "hearth", "ios")
	code := trip.allowed(t, e, b)
	must(t, trip.exchange(e.appClient(), code), 200)
	refusedExchange(t, trip.exchange(e.appClient(), code), "a replayed code")

	// Another instance's verifier; the right one afterwards is too late.
	trip = askSignin(t, e, "hearth", "ios")
	code = trip.allowed(t, e, b)
	thief := trip
	thief.verifier, _ = verifierPair()
	refusedExchange(t, thief.exchange(e.appClient(), code), "a wrong verifier")
	refusedExchange(t, trip.exchange(e.appClient(), code), "a code already tried with a wrong verifier")
	// The challenge itself is no verifier.
	trip = askSignin(t, e, "hearth", "ios")
	code = trip.allowed(t, e, b)
	thief = trip
	thief.verifier = trip.challenge
	refusedExchange(t, thief.exchange(e.appClient(), code), "the challenge as verifier")

	// The other app, with the right verifier. Android's address names the
	// one package it may be delivered to.
	trip = askSignin(t, e, "hearth", "android")
	r := must(t, trip.press(b, "/allow"), 200)
	code = trip.answer(t, e, r, "intent://signin?").Get("code")
	if !strings.HasSuffix(r.body["url"].(string), "#Intent;scheme=hearth;package=com.maintainer.hearth;end") {
		t.Fatalf("Android's address names no package: %s", r.raw)
	}
	other := trip
	other.client = "talk"
	refusedExchange(t, other.exchange(e.appClient(), code), "another client")

	trip = askSignin(t, e, "hearth", "macos")
	code = trip.allowed(t, e, b)
	if r := must(t, trip.exchange(e.client(), code), 403); r.code() != "app_only" {
		t.Fatal(r.code())
	}
	must(t, trip.exchange(e.appClient(), code), 200)

	// Expired (its minute brought forward in Valkey, where only its hash is).
	trip = askSignin(t, e, "hearth", "ios")
	code = trip.allowed(t, e, b)
	expire(t, e, "asignin-code:", code)
	refusedExchange(t, trip.exchange(e.appClient(), code), "an expired code")

	// Nonsense, and the request's own id as the code.
	trip = askSignin(t, e, "hearth", "ios")
	for _, bad := range []string{"", "x", strings.Repeat("A", 43), trip.id} {
		refusedExchange(t, trip.exchange(e.appClient(), bad), "code "+bad)
	}

	// Six exchanges at once: one session.
	trip = askSignin(t, e, "hearth", "ios")
	code = trip.allowed(t, e, b)
	var wg sync.WaitGroup
	won := make([]bool, 6)
	for i := range won {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := e.app.Auth.ExchangeAppSignin(t.Context(), auth.Client{App: true, IP: netip.MustParseAddr("192.0.2.7")}, "hearth", code, trip.verifier)
			won[i] = err == nil
		}()
	}
	wg.Wait()
	n := 0
	for _, w := range won {
		if w {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d of six exchanges of one code signed in", n)
	}
}

// The request: nobody but an app begins one, an app names itself and never
// an address, and it is decided once, in time, by a browser's own session.
func TestAppSigninRequestMisuse(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	v, ch := verifierPair()
	good := func() map[string]string {
		return map[string]string{"client": "hearth", "platform": "ios", "deviceName": "x", "challenge": ch, "state": v}
	}
	if r := must(t, b.do("POST", "/api/v1/auth/app-signin/start", good()), 403); r.code() != "app_only" {
		t.Fatal(r.code())
	}
	for name, change := range map[string]func(map[string]string){
		"an unknown app":        func(m map[string]string) { m["client"] = "mail" },
		"an unknown platform":   func(m map[string]string) { m["platform"] = "windows" },
		"an address of its own": func(m map[string]string) { m["redirect_uri"] = "https://evil.example/" },
		"another way back":      func(m map[string]string) { m["redirectUri"] = "evil://signin" },
		"no challenge":          func(m map[string]string) { delete(m, "challenge") },
		"a plain challenge":     func(m map[string]string) { m["challenge"] = strings.Repeat("!", 43) },
		"no state":              func(m map[string]string) { delete(m, "state") },
		"a short state":         func(m map[string]string) { m["state"] = "abc" },
	} {
		m := good()
		change(m)
		if r := e.appClient().do("POST", "/api/v1/auth/app-signin/start", m); r.status != 422 {
			t.Errorf("%s: %d %s", name, r.status, r.raw)
		}
	}

	// Cancelled: the app is told so with its state and no code, once.
	trip := askSignin(t, e, "hearth", "ios")
	a := trip.answer(t, e, must(t, trip.press(b, "/cancel"), 200), "hearth://signin?")
	if a.Get("error") != "access_denied" || a.Get("code") != "" {
		t.Fatalf("cancelled: %v", a)
	}
	must(t, trip.press(b, "/allow"), 404)
	must(t, trip.press(b, "/cancel"), 404)
	must(t, b.do("GET", trip.page(""), nil), 404)

	// Allowed once.
	trip = askSignin(t, e, "hearth", "ios")
	must(t, trip.press(b, "/allow"), 200)
	must(t, trip.press(b, "/allow"), 404)
	// Expired before the answer.
	trip = askSignin(t, e, "hearth", "ios")
	expire(t, e, "asignin:", trip.id)
	must(t, trip.press(b, "/allow"), 404)
	// Not a request at all.
	trip.id = "nonsense"
	must(t, trip.press(b, "/allow"), 404)

	// Another site's page cannot press Allow for the person.
	trip = askSignin(t, e, "hearth", "ios")
	evil := &client{e: e, hc: b.hc, csrf: b.csrf, origin: "https://evil.example"}
	must(t, trip.press(evil, "/allow"), 403)
	noToken := &client{e: e, hc: b.hc, origin: e.base}
	must(t, trip.press(noToken, "/allow"), 403)
	// Nor does an app's own session let a further app in.
	app := e.appClient()
	must(t, app.signin("dan", pw), 200)
	if r := must(t, trip.press(app, "/allow"), 403); r.code() != "browser_only" {
		t.Fatal(r.code())
	}
	must(t, trip.press(b, "/allow"), 200)

	// A name that would change how the page reads is shown without that.
	trip.verifier, trip.challenge = verifierPair()
	m := trip.start("android")
	m["deviceName"] = "Pixel\u202e \u2066x\n"
	r := must(t, e.appClient().do("POST", "/api/v1/auth/app-signin/start", m), 201)
	_, trip.id, _ = strings.Cut(r.body["url"].(string), "/connect/app/")
	if d := must(t, b.do("GET", trip.page(""), nil), 200).body["device"]; d != "Pixel x" {
		t.Fatalf("device %q", d)
	}
}

// What the browser session is decides what the app gets: one that began for
// this sign-in ends with it; one that has ended, or whose account is
// disabled, gives nothing; an old one is asked for the password again.
func TestAppSigninFollowsTheBrowser(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")

	// Signed in on the page after the app asked: that browser session ends
	// once the app is in, and the app stays.
	trip := askSignin(t, e, "hearth", "ios")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	code := trip.allowed(t, e, b)
	must(t, b.do("GET", "/api/v1/auth/me", nil), 200)
	app := e.appClient()
	must(t, trip.exchange(app, code), 200)
	must(t, b.do("GET", "/api/v1/auth/me", nil), 401)
	must(t, app.do("GET", "/api/v1/auth/me", nil), 200)

	// Signed out between Allow and the exchange.
	b = e.client()
	must(t, b.signin("dan", pw), 200)
	trip = askSignin(t, e, "hearth", "ios")
	code = trip.allowed(t, e, b)
	must(t, b.do("POST", "/api/v1/auth/signout", nil), 204)
	refusedExchange(t, trip.exchange(e.appClient(), code), "a code whose session ended")

	// Disabled between them.
	b = e.client()
	must(t, b.signin("dan", pw), 200)
	trip = askSignin(t, e, "hearth", "ios")
	code = trip.allowed(t, e, b)
	if _, err := e.app.Pool.Exec(t.Context(), "UPDATE users SET disabled_at = now() WHERE username = 'dan'"); err != nil {
		t.Fatal(err)
	}
	if r := trip.exchange(e.appClient(), code); r.status == 200 || r.body["token"] != nil {
		t.Fatalf("a disabled account signed an app in: %s", r.raw)
	}
}

// A browser that confirmed the password long ago gives it again first; the
// request waits meanwhile.
func TestAppSigninConfirmsAnOldBrowser(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Sessions.Confirm = time.Millisecond })
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	trip := askSignin(t, e, "hearth", "ios")
	time.Sleep(5 * time.Millisecond)
	if r := must(t, trip.press(b, "/allow"), 403); r.code() != "confirm_required" {
		t.Fatal(r.raw)
	}
	must(t, b.do("GET", trip.page(""), nil), 200)
}

// Neither end can be flooded: a network begins 60 in a minute and everybody
// together 5000, past which one waits for the minute to end; nothing that
// waits is pushed out, and the ones people walked away from hold nobody
// back. Wrong codes count against the network, as every sign-in's secret
// does.
func TestAppSigninLimits(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Signin.PerNetwork = 4 })
	ask := auth.AppSigninRequest{Client: "hearth", Platform: "ios"}
	_, ask.Challenge = verifierPair()
	ask.State, _ = verifierPair()
	begin := func(ip string) (string, error) {
		return e.app.Auth.StartAppSignin(t.Context(), auth.Client{App: true, IP: netip.MustParseAddr(ip)}, ask)
	}
	first, err := begin("2001:db8:1:2::1")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 59 {
		// One subscriber's block, a new address each time.
		if _, err := begin("2001:db8:1:2::" + strconv.FormatInt(int64(i+16), 16)); err != nil {
			t.Fatalf("start %d: %v", i+2, err)
		}
	}
	held := func(err error) bool {
		f, ok := fault.As(err)
		return ok && f.Status == 429 && f.RetryAfter > 0 && f.RetryAfter <= time.Minute
	}
	if _, err := begin("2001:db8:1:2:ffff::9"); !held(err) {
		t.Fatalf("the 61st from one network: %v", err)
	}
	if _, err := begin("2001:db8:1:3::1"); err != nil {
		t.Fatalf("another network: %v", err)
	}
	if _, err := e.app.Auth.AppSignin(t.Context(), auth.Client{}, first); err != nil {
		t.Fatalf("the first request was pushed out: %v", err)
	}
	// The minute over, with every request still open: the network begins again.
	windowsOver(t, e, "app-signin-net")
	if _, err := begin("2001:db8:1:2::1"); err != nil {
		t.Fatalf("held back by requests nobody answered: %v", err)
	}
	// Everybody's share.
	spend(t, e, "app-signin-all", 5000)
	if _, err := begin("192.0.2.9"); !held(err) {
		t.Fatalf("past the overall share: %v", err)
	}

	v, _ := verifierPair()
	body := map[string]string{"client": "hearth", "code": strings.Repeat("A", 43), "verifier": v}
	for range 4 {
		refusedExchange(t, e.appClient().do("POST", "/api/v1/auth/app-signin/exchange", body), "a guess")
	}
	must(t, e.appClient().do("POST", "/api/v1/auth/app-signin/exchange", body), 429)
}

// A passkey prompt is kept for minutes and anyone may ask for one: so many a
// minute from one network, and from all.
func TestPasskeySigninStartsAreBounded(t *testing.T) {
	e := newEnv(t)
	at := func(ip string) auth.Client { return auth.Client{IP: netip.MustParseAddr(ip)} }
	for i := range 300 {
		if _, _, err := e.app.Auth.BeginPasskeySignin(t.Context(), at("192.0.2.1")); err != nil {
			t.Fatalf("prompt %d: %v", i+1, err)
		}
	}
	if _, _, err := e.app.Auth.BeginPasskeySignin(t.Context(), at("192.0.2.1")); err == nil {
		t.Fatal("no bound on one network")
	}
	if _, _, err := e.app.Auth.BeginPasskeySignin(t.Context(), at("192.0.2.2")); err != nil {
		t.Fatal(err)
	}
	spend(t, e, "passkey-signin-all", 10000)
	if _, _, err := e.app.Auth.BeginPasskeySignin(t.Context(), at("192.0.2.3")); err == nil {
		t.Fatal("no bound on all")
	}
}

// The app says which system it is on, and an app may lie: an Apple app's
// address names no package, so only a browser on an Apple system is sent
// to it, and one on Android never is. The request waits on.
func TestAppSigninGoesToTheSystemItIsOn(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	press := func(trip appTrip, what string, h http.Header) resp {
		b.extra = h
		return b.do("POST", trip.page(what), nil)
	}
	for _, platform := range []string{"ios", "ipados", "macos"} {
		trip := askSignin(t, e, "hearth", platform)
		for name, h := range map[string]http.Header{
			"Chrome on Android":                      {"User-Agent": {androidChrome}},
			"Chrome on Android, desktop site":        {"User-Agent": {androidDesktop}, "Sec-Ch-Ua-Platform": {`"Linux"`}},
			"an Android browser that says Macintosh": {"User-Agent": {ipadSafari}, "Sec-Ch-Ua-Platform": {`"Linux"`}},
			"no browser anybody knows":               {"User-Agent": {"x"}},
		} {
			for _, what := range []string{"/allow", "/cancel"} {
				if r := press(trip, what, h); r.status != 409 || r.code() != "other_system" || r.body["url"] != nil {
					t.Errorf("%s for %s in %s: %d %s", what, platform, name, r.status, r.raw)
				}
			}
		}
		must(t, press(trip, "/allow", http.Header{"User-Agent": {iphoneSafari}}), 200)
	}
	trip := askSignin(t, e, "hearth", "android")
	if r := press(trip, "/allow", http.Header{"User-Agent": {iphoneSafari}}); r.code() != "other_system" {
		t.Fatal(r.raw)
	}
	r := must(t, press(trip, "/allow", http.Header{"User-Agent": {androidDesktop}}), 200)
	trip.answer(t, e, r, "intent://signin?")
}

// An app's sign-in here passes the gate every other passes: a browser that
// signed in with a password before a two-factor policy, or an
// organisation-only one, gives no app a session the policy would not.
func TestAppSigninPassesTheGate(t *testing.T) {
	strict := map[string]any{"twoFactor": true, "graceSignins": 0, "graceDays": 0}
	none := map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0}
	e := newEnv(t)
	e.user("boss", true, "")
	e.user("nurse", false, "")
	admin, b := e.client(), e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, b.signin("nurse", pw), 200)

	// At Allow, with the reason, and the request still there.
	setPolicy(t, admin, 0, strict)
	trip := askSignin(t, e, "hearth", "ios")
	if r := must(t, trip.press(b, "/allow"), 403); r.code() != "two_factor_setup_required" || !strings.Contains(r.body["message"].(string), "Settings") {
		t.Fatal(r.raw)
	}
	must(t, b.do("GET", trip.page(""), nil), 200)

	// Saved between Allow and the exchange: held at the setup step, as a
	// sign-in in the app itself is.
	setPolicy(t, admin, 0, none)
	code := trip.allowed(t, e, b)
	setPolicy(t, admin, 0, strict)
	app := e.appClient()
	r := must(t, trip.exchange(app, code), 200)
	if r.body["setup"] == nil || r.body["user"] != nil {
		t.Fatalf("not held at the setup step: %s", r.raw)
	}
	must(t, app.do("GET", "/api/v1/me/security", nil), 401)

	// In the grace period each app is a sign-in of its own from a browser
	// that was there before, and none more from one that signed in for it.
	setPolicy(t, admin, 0, map[string]any{"twoFactor": true, "graceSignins": 3, "graceDays": 30})
	if _, err := e.app.Pool.Exec(t.Context(), "DELETE FROM two_factor_grace"); err != nil {
		t.Fatal(err)
	}
	used := func() (n int) {
		_ = e.app.Pool.QueryRow(t.Context(), "SELECT coalesce(max(signins), 0) FROM two_factor_grace").Scan(&n)
		return n
	}
	in := func(from *client) {
		t.Helper()
		x := e.appClient()
		must(t, trip.exchange(x, trip.allowed(t, e, from)), 200)
		must(t, x.do("GET", "/api/v1/me/security", nil), 200)
	}
	trip = askSignin(t, e, "hearth", "ios")
	in(b)
	if used() != 1 {
		t.Fatalf("an app let in by an old browser: %d counted", used())
	}
	trip = askSignin(t, e, "hearth", "ios")
	page := e.client()
	must(t, page.signin("nurse", pw), 200)
	in(page)
	if used() != 2 {
		t.Fatalf("a browser that signed in for the app, and the app: %d counted", used())
	}
	trip = askSignin(t, e, "hearth", "ios")
	in(b)
	trip = askSignin(t, e, "hearth", "ios")
	if r := must(t, trip.press(b, "/allow"), 403); r.code() != "two_factor_setup_required" || used() != 3 {
		t.Fatalf("past the grace period: %s, %d counted", r.raw, used())
	}
}

// A second step set up after the browser signed in: that browser proved a
// password only, and gives no app more than it proved.
func TestAppSigninAsksForTheSecondStepSetUpSince(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	b, other := e.client(), e.client()
	must(t, b.signin("dan", pw), 200)
	must(t, other.signin("dan", pw), 200)
	trip := askSignin(t, e, "hearth", "ios")
	early := trip.allowed(t, e, b)
	secret := decodeSecret(t, must(t, other.do("POST", "/api/v1/me/totp/begin", nil), 200).body["secret"].(string))
	must(t, other.do("POST", "/api/v1/me/totp/confirm", map[string]string{"code": totp.Code(secret, totp.Step(time.Now()))}), 200)
	app := e.appClient()
	if r := trip.exchange(app, early); r.status == 200 || r.body["token"] != nil {
		t.Fatalf("allowed before, exchanged after: %d %s", r.status, r.raw)
	}
	trip = askSignin(t, e, "hearth", "ios")
	if r := must(t, trip.press(b, "/allow"), 403); r.code() != "sign_in_again" {
		t.Fatal(r.raw)
	}
	// Signed in again with it, on the same request.
	again := e.client()
	must(t, again.signin("dan", pw), 200)
	must(t, again.do("POST", "/api/v1/auth/signin/totp", map[string]string{"code": totp.Code(secret, totp.Step(time.Now())+1)}), 200)
	r := must(t, trip.exchange(app, trip.allowed(t, e, again)), 200)
	if r.body["user"] == nil {
		t.Fatal(r.raw)
	}
}

// Under an organisation-only policy a password's browser lets no app in; one
// that came through the provider does, and the app is signed in that way.
func TestAppSigninThroughTheOrganisation(t *testing.T) {
	e := newEnv(t)
	e.user("boss", true, "")
	nurse := e.user("nurse", false, "")
	p := oidctest.New(t)
	p.Add(oidctest.Person{Username: "gil", Email: "gil@hospital.org", EmailVerified: true})
	admin, b := e.client(), e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, b.signin("nurse", pw), 200)
	ward := groupID(t, e, "Ward 4")
	if err := e.app.Users.SetGroups(t.Context(), audit.Actor{Name: "test"}, nurse.ID, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	must(t, ssoSetup(t, admin, p, map[string]any{"groups": []any{map[string]any{"value": "ward-4", "groupId": ward}}}), 200)
	only := map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "ssoOnly": true}
	trip := askSignin(t, e, "talk", "android")
	r := must(t, trip.press(b, "/allow"), 200)
	early := trip.answer(t, e, r, "intent://signin?").Get("code")
	setPolicy(t, admin, 0, only)
	if r := must(t, e.appClient().signin("nurse", pw), 403); r.code() != "sso_required" {
		t.Fatal(r.raw)
	}
	if r := must(t, trip.exchange(e.appClient(), early), 403); r.code() != "sso_required" {
		t.Fatalf("allowed before the policy: %s", r.raw)
	}
	trip = askSignin(t, e, "talk", "android")
	if r := must(t, trip.press(b, "/allow"), 403); r.code() != "sso_required" {
		t.Fatal(r.raw)
	}

	// The provider's round trip comes back to the page.
	p.SignInAs("sub-gil")
	g := e.client()
	if loc := ssoTrip(t, g, "/api/v1/auth/sso/start?next="+url.QueryEscape("/connect/app/"+trip.id)); loc.Path != "/connect/app/"+trip.id {
		t.Fatalf("comes back to %s", loc)
	}
	g.csrf = ssoMe(t, g).body["csrf"].(string)
	code := trip.answer(t, e, must(t, trip.press(g, "/allow"), 200), "intent://signin?").Get("code")
	app := e.appClient()
	if r := must(t, trip.exchange(app, code), 200); r.body["user"].(map[string]any)["username"] != "gil" {
		t.Fatal(r.raw)
	}
	var method string
	if err := e.app.Pool.QueryRow(t.Context(), "SELECT details->>'method' FROM audit_log WHERE action = 'signin.app_from_browser'").Scan(&method); err != nil || method != "sso" {
		t.Fatalf("signed in by %q: %v", method, err)
	}
	must(t, app.do("GET", "/api/v1/auth/me", nil), 200)
}

// Between Allow and the exchange, ending the person's sessions ends the
// sign-in under way too, also from the very browser that allowed it, which
// stays signed in.
func TestAppSigninEndsWithTheSessions(t *testing.T) {
	const next = "another long password 42"
	for name, end := range map[string]func(t *testing.T, c *client){
		"a new password": func(t *testing.T, c *client) {
			must(t, c.do("POST", "/api/v1/me/password", map[string]string{"current": pw, "new": next}), 204)
		},
		"sign out everywhere": func(t *testing.T, c *client) { must(t, c.do("DELETE", "/api/v1/me/sessions/others", nil), 204) },
	} {
		for _, same := range []bool{true, false} {
			e := newEnv(t)
			e.user("dan", false, "user")
			b, other := e.client(), e.client()
			must(t, b.signin("dan", pw), 200)
			must(t, other.signin("dan", pw), 200)
			trip := askSignin(t, e, "hearth", "ios")
			code := trip.allowed(t, e, b)
			by := other
			if same {
				by = b
			}
			end(t, by)
			refusedExchange(t, trip.exchange(e.appClient(), code), name)
			// Allowed afterwards, it works.
			time.Sleep(5 * time.Millisecond)
			trip = askSignin(t, e, "hearth", "ios")
			must(t, trip.exchange(e.appClient(), trip.allowed(t, e, by)), 200)
		}
	}
}

// A guest, whose only way in is a mailed code, lets an app in as anybody.
func TestAppSigninOfAGuest(t *testing.T) {
	e := newEnv(t)
	mail := &codeMail{}
	e.app.Auth.SetGuestMailer(mail)
	e.user("ada", false, "guest")
	e.setProfile("ada", "Ada", "ada@uni.example.ac.uk")
	trip := askSignin(t, e, "talk", "ios")
	b := e.client()
	must(t, b.do("POST", "/api/v1/auth/signin/guest-code", map[string]string{"address": "ada@uni.example.ac.uk"}), 200)
	must(t, b.do("POST", "/api/v1/auth/signin/guest-code/verify", map[string]string{"address": "ada@uni.example.ac.uk", "code": mail.last(t)}), 200)
	app := e.appClient()
	r := must(t, trip.exchange(app, trip.allowed(t, e, b)), 200)
	if r.body["user"].(map[string]any)["kind"] != "guest" {
		t.Fatal(r.raw)
	}
	// Still a guest: no member's operation opens.
	must(t, app.do("GET", "/api/v1/passwords", nil), 403)
}

// Two presses of Allow at once make one code.
func TestAppSigninAllowedOnce(t *testing.T) {
	e := newEnv(t)
	dan := e.user("dan", false, "user")
	_, sess, err := e.app.Auth.Sessions().Create(t.Context(), dan.ID, session.Full, session.SigninPassword, "192.0.2.7", iphoneSafari, false)
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		trip := askSignin(t, e, "hearth", "ios")
		var wg sync.WaitGroup
		won := make([]bool, 6)
		for i := range won {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := e.app.Auth.DecideAppSignin(t.Context(), auth.Client{UserAgent: iphoneSafari}, "", sess, trip.id, i%3 != 2)
				won[i] = err == nil
			}()
		}
		wg.Wait()
		n := 0
		for _, w := range won {
			if w {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("%d of six answers to one request counted", n)
		}
	}
}

// Whatever way "sign out everywhere" and an exchange fall together, no app
// allowed before it is signed in after it.
func TestAppSigninRacesTheEndOfSessions(t *testing.T) {
	e := newEnv(t)
	dan := e.user("dan", false, "user")
	for i := range 40 {
		_, sess, err := e.app.Auth.Sessions().Create(t.Context(), dan.ID, session.Full, session.SigninPassword, "192.0.2.7", iphoneSafari, false)
		if err != nil {
			t.Fatal(err)
		}
		if i%20 == 0 {
			windowsOver(t, e, "app-signin-net")
		}
		trip := askSignin(t, e, "hearth", "ios")
		to, err := e.app.Auth.DecideAppSignin(t.Context(), auth.Client{UserAgent: iphoneSafari}, "", sess, trip.id, true)
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(to)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = e.app.Auth.ExchangeAppSignin(t.Context(), auth.Client{App: true, IP: netip.MustParseAddr("192.0.2.7")}, "hearth", u.Query().Get("code"), trip.verifier)
		}()
		go func() {
			defer wg.Done()
			time.Sleep(time.Duration(i%10) * time.Millisecond)
			// Kept: the browser that asks, which is the one that allowed.
			if err := e.app.Auth.EndSessions(t.Context(), dan.ID, sess.ID); err != nil {
				t.Error(err)
			}
		}()
		wg.Wait()
		all, err := e.app.Auth.Sessions().List(t.Context(), dan.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range all {
			if x.App {
				t.Fatalf("round %d: an app is signed in after sign out everywhere", i)
			}
		}
	}
}

// Cancel ends a browser session made only for this; one from before stays.
func TestAppSigninCancelLeavesNobodySignedIn(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	before, after := e.client(), e.client()
	must(t, before.signin("dan", pw), 200)
	trip := askSignin(t, e, "hearth", "ios")
	must(t, trip.press(before, "/cancel"), 200)
	must(t, before.do("GET", "/api/v1/auth/me", nil), 200)
	trip = askSignin(t, e, "hearth", "ios")
	must(t, after.signin("dan", pw), 200)
	must(t, trip.press(after, "/cancel"), 200)
	must(t, after.do("GET", "/api/v1/auth/me", nil), 401)
}

// Browsers give passkeys to https and a host name only: another server says
// it has none, and still signs the apps in on its page.
func TestWebSigninPasskeysNeedAHostAndHTTPS(t *testing.T) {
	for address, want := range map[string]bool{
		"https://hearth.example.com": true, "https://hearth.example.com:8443": true, "https://a.b.example.com": true,
		"http://hearth.example.com": false,
	} {
		e := newEnv(t, func(c *config.Config) { c.PublicURL, _ = url.Parse(address) })
		info := must(t, e.client().do("GET", "/api/v1/apps/native", nil), 200).body["webSignin"].(map[string]any)
		if info["passkeys"] != want {
			t.Errorf("%s: %v", address, info)
		}
	}
}

// windowsOver ends the minute of a start limit (internal/auth
// startlimit.go) for every network.
func windowsOver(t *testing.T, e *env, limit string) {
	t.Helper()
	keys, err := e.app.KV.Do(t.Context(), e.app.KV.B().Keys().Pattern(kv.Prefix+limit+":rl:*").Build()).AsStrSlice()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if err := e.app.KV.Do(t.Context(), e.app.KV.B().Del().Key(k).Build()).Error(); err != nil {
			t.Fatal(err)
		}
	}
}

// spend uses up an overall start limit for the minute.
func spend(t *testing.T, e *env, limit string, n int64) {
	t.Helper()
	k := kv.Prefix + limit + ":rl:all"
	if err := e.app.KV.Do(t.Context(), e.app.KV.B().Set().Key(k).Value(strconv.FormatInt(n, 10)).Px(time.Minute).Build()).Error(); err != nil {
		t.Fatal(err)
	}
}
