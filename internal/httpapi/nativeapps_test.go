package httpapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/kv"
	"hearth/internal/nativeapp"
)

// noFollow is an HTTP client that shows redirects instead of following
// them, with its own cookies: a web view as the exchange sees it.
func noFollow() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Both association files are JSON at exactly their addresses: 200, no
// redirect, never the web app's page, also for a signed-out fetcher.
func TestAssociationFiles(t *testing.T) {
	e := newEnv(t)
	hc := noFollow()
	for path, want := range map[string][]byte{
		"/.well-known/apple-app-site-association": nativeapp.AppleAppSiteAssociation(),
		"/.well-known/assetlinks.json":            nativeapp.AssetLinks(),
	} {
		res, err := hc.Get(e.base + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/json" {
			t.Fatalf("%s: %d %s", path, res.StatusCode, res.Header.Get("Content-Type"))
		}
		if !json.Valid(body) || string(body) != string(want) || strings.Contains(string(body), "<html") {
			t.Fatalf("%s: %s", path, body)
		}
	}
	// Hearth's other well-known addresses are as they were.
	res, err := hc.Get(e.base + "/.well-known/ocm")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("ocm: %d", res.StatusCode)
	}
}

// Every API answer says the API version, errors and unknown addresses
// included; the web app's pages do not.
func TestAPIVersionHeader(t *testing.T) {
	e := newEnv(t)
	c := e.client()
	for _, r := range []resp{
		must(t, c.do("GET", "/api/v1/auth/me", nil), 401),
		must(t, c.do("GET", "/api/v1/no/such/thing", nil), 404),
		must(t, c.do("GET", "/api/v1/apps/native", nil), 200),
	} {
		if r.header.Get("X-Hearth-API") != "1" {
			t.Fatalf("no X-Hearth-API: %v", r.header)
		}
	}
	res, err := http.Get(e.base + "/files")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.Header.Get("X-Hearth-API") != "" {
		t.Fatal("a page carries X-Hearth-API")
	}
}

// An app below its platform's minimum build is told to update, on every
// API address but the one that says so; the iPad shares the iPhone's
// minimum; a missing or unreadable X-Hearth-App is never refused.
func TestNativeMinimumBuild(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.NativeMinBuilds = nativeapp.MinBuilds{IOS: 100, Android: 7} })
	e.user("dan", false, "user")
	get := func(path, app string) resp {
		t.Helper()
		req, _ := http.NewRequest("GET", e.base+path, nil)
		if app != "" {
			req.Header.Set("X-Hearth-App", app)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		out := resp{status: res.StatusCode, header: res.Header, raw: raw}
		_ = json.Unmarshal(raw, &out.body)
		return out
	}
	for _, app := range []string{"ios/99", "ipados/1", "android/6"} {
		r := must(t, get("/api/v1/auth/me", app), 426)
		if r.code() != "app_update_required" || r.header.Get("Content-Type") != "application/problem+json" || r.header.Get("X-Hearth-API") != "1" {
			t.Fatalf("%s: %s %v", app, r.raw, r.header)
		}
		if d, _ := r.body["details"].(map[string]any); d == nil || d["minBuild"] == nil {
			t.Fatalf("%s: no details: %s", app, r.raw)
		}
	}
	// Up to date, no minimum, not an app, or an unreadable header: served.
	for _, app := range []string{"ios/100", "ipados/250", "android/7", "macos/1", "", "ios/abc", "windows/1", "ios/0"} {
		must(t, get("/api/v1/auth/me", app), 401)
	}
	// Signing in is refused to an old app too (it is under /api/v1).
	req, _ := http.NewRequest("POST", e.base+"/api/v1/auth/signin", strings.NewReader(`{"login":"dan","password":"`+pw+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Hearth-App", "ios/3")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 426 {
		t.Fatalf("old app signed in: %d", res.StatusCode)
	}
	// What to tell the person is readable however old the app is.
	r := must(t, get("/api/v1/apps/native", "ios/1"), 200)
	if string(r.raw) != `{"api":1,"minBuild":{"ios":100,"macos":0,"android":7},"signup":false,"webSignin":{"passkeys":true}}`+"\n" {
		t.Fatalf("apps/native: %q", r.raw)
	}
	// WebDAV and the pages are not the API: not refused.
	if g := get("/files", "ios/1"); g.status == 426 {
		t.Fatal("a page refused an old app")
	}
}

// exchange posts a ticket as the app's web view does: a top-level form
// post, no CSRF token, Sec-Fetch-Site none.
func exchange(t *testing.T, e *env, hc *http.Client, form url.Values, hdr map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", e.base+"/api/v1/auth/web-ticket/exchange", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "none")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res
}

// me asks who is signed in with a web view's cookies.
func me(t *testing.T, e *env, hc *http.Client) resp {
	t.Helper()
	res, err := hc.Get(e.base + "/api/v1/auth/me")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := resp{status: res.StatusCode, header: res.Header, raw: raw}
	_ = json.Unmarshal(raw, &out.body)
	return out
}

func sessionCookie(res *http.Response) *http.Cookie {
	for _, c := range res.Cookies() {
		if c.Name == "hearth" {
			return c
		}
	}
	return nil
}

func ticketOf(t *testing.T, r resp) string {
	t.Helper()
	tk, _ := r.body["ticket"].(string)
	if len(tk) != 43 || r.body["expiresIn"] != float64(60) {
		t.Fatalf("ticket answer: %s", r.raw)
	}
	return tk
}

// The app's web view signs in with a one-time ticket: only the app's
// session may ask for one, it works once and briefly, the cookie it gives
// is an ordinary browser session that ends with the app's, and nothing
// about a refusal is told.
func TestWebTicket(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	a := e.appClient()
	must(t, a.signin("dan", pw), 200)

	// A browser's session may not ask, nor may nobody.
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	if r := must(t, b.do("POST", "/api/v1/auth/web-ticket", nil), 403); r.code() != "app_only" {
		t.Fatalf("browser: %s", r.raw)
	}
	must(t, e.client().do("POST", "/api/v1/auth/web-ticket", nil), 401)
	// next must be a path of this site.
	for _, bad := range []string{"//evil.example/x", "https://evil.example", "/\\evil.example", "files"} {
		must(t, a.do("POST", "/api/v1/auth/web-ticket", map[string]string{"next": bad}), 422)
	}

	tk := ticketOf(t, must(t, a.do("POST", "/api/v1/auth/web-ticket", map[string]string{"next": "/files/all/Docs"}), 201))
	wv := noFollow()
	res := exchange(t, e, wv, url.Values{"ticket": {tk}}, nil)
	ck := sessionCookie(res)
	if res.StatusCode != 303 || res.Header.Get("Location") != "/files/all/Docs" || ck == nil || !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode {
		t.Fatalf("exchange: %d %v", res.StatusCode, res.Header)
	}
	// Never framed (the ticket page must not be put inside another site's).
	if res.Header.Get("X-Frame-Options") != "DENY" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("framable: %v", res.Header)
	}
	r := must(t, me(t, e, wv), 200)
	if r.body["signedIn"] != true || r.body["user"].(map[string]any)["username"] != "dan" || r.body["token"] != nil {
		t.Fatalf("web view session: %s", r.raw)
	}
	// An ordinary browser session: its CSRF token works for changes, and
	// it shows as a browser in the sessions list, not as the app.
	csrf := r.body["csrf"].(string)
	req, _ := http.NewRequest("POST", e.base+"/api/v1/teams", strings.NewReader(`{"name":"Web view"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", e.base)
	req.Header.Set("X-CSRF-Token", csrf)
	tr, err := wv.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	tr.Body.Close()
	if tr.StatusCode != 201 {
		t.Fatalf("change from the web view: %d", tr.StatusCode)
	}

	// Used once: the same ticket again lands on the sign-in page, with no
	// cookie, saying nothing.
	other := noFollow()
	res = exchange(t, e, other, url.Values{"ticket": {tk}, "next": {"/files"}}, nil)
	if res.StatusCode != 303 || res.Header.Get("Location") != "/" || sessionCookie(res) != nil {
		t.Fatalf("reuse: %d %v", res.StatusCode, res.Header)
	}
	must(t, me(t, e, other), 401)
	// Nonsense and unknown tickets likewise.
	for _, bad := range []string{"", "x", strings.Repeat("A", 43)} {
		res = exchange(t, e, other, url.Values{"ticket": {bad}}, nil)
		if res.StatusCode != 303 || res.Header.Get("Location") != "/" || sessionCookie(res) != nil {
			t.Fatalf("ticket %q: %d %v", bad, res.StatusCode, res.Header)
		}
	}

	// Expired: past its 60 seconds (brought forward in Valkey).
	tk = ticketOf(t, must(t, a.do("POST", "/api/v1/auth/web-ticket", nil), 201))
	h := sha256.Sum256([]byte(tk))
	if err := e.app.KV.Do(t.Context(), e.app.KV.B().Pexpire().Key(kv.Prefix+"wticket:"+hex.EncodeToString(h[:])).Milliseconds(1).Build()).Error(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if res = exchange(t, e, other, url.Values{"ticket": {tk}}, nil); res.Header.Get("Location") != "/" || sessionCookie(res) != nil {
		t.Fatalf("expired ticket: %v", res.Header)
	}

	// The form's next wins, a bad one is ignored, and with none at all
	// the web view lands on /.
	for _, c := range []struct{ ticketNext, formNext, want string }{
		{"/files", "/calendar", "/calendar"},
		{"/files", "https://evil.example/", "/files"},
		{"", "//evil.example", "/"},
		{"", "", "/"},
	} {
		body := map[string]string{}
		if c.ticketNext != "" {
			body["next"] = c.ticketNext
		}
		tk = ticketOf(t, must(t, a.do("POST", "/api/v1/auth/web-ticket", body), 201))
		f := url.Values{"ticket": {tk}}
		if c.formNext != "" {
			f.Set("next", c.formNext)
		}
		if res = exchange(t, e, noFollow(), f, nil); res.Header.Get("Location") != c.want || sessionCookie(res) == nil {
			t.Fatalf("%+v: %v", c, res.Header)
		}
	}

	// A second exchange in the same web view replaces its session.
	firstCookie := wv.Jar.Cookies(mustURL(t, e.base))
	tk = ticketOf(t, must(t, a.do("POST", "/api/v1/auth/web-ticket", nil), 201))
	if res = exchange(t, e, wv, url.Values{"ticket": {tk}}, nil); sessionCookie(res) == nil {
		t.Fatalf("second exchange: %v", res.Header)
	}
	stale := noFollow()
	stale.Jar.SetCookies(mustURL(t, e.base), firstCookie)
	must(t, me(t, e, stale), 401)
	must(t, me(t, e, wv), 200)

	// Signed in: one audit entry per exchange, and the sign-in counter.
	var n int
	if err := e.app.Pool.QueryRow(t.Context(), "SELECT count(*) FROM audit_log WHERE action = $1", audit.WebViewFromApp).Scan(&n); err != nil || n != 6 {
		t.Fatalf("audit entries: %d %v", n, err)
	}
	if got := signinCount(t, "web_ticket", "ok"); got < 6 {
		t.Fatalf("counter: %v", got)
	}
	if got := signinCount(t, "web_ticket", "refused"); got < 5 {
		t.Fatalf("refusals counted: %v", got)
	}

	// The app signs out: its web view is signed out with it.
	must(t, a.do("POST", "/api/v1/auth/signout", nil), 204)
	must(t, me(t, e, wv), 401)
}

// Another site's page cannot post a ticket (it would sign the visitor in
// to the ticket's account); the app's own navigations can, with Origin
// absent or "null".
func TestWebTicketCrossSite(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	a := e.appClient()
	must(t, a.signin("dan", pw), 200)
	for _, hdr := range []map[string]string{
		{"Sec-Fetch-Site": "cross-site"},
		{"Sec-Fetch-Site": "same-site"},
		{"Origin": "https://evil.example"},
		// No credentials come with a web view's post.
		{"Authorization": "Bearer hsd_x"},
	} {
		tk := ticketOf(t, must(t, a.do("POST", "/api/v1/auth/web-ticket", nil), 201))
		res := exchange(t, e, noFollow(), url.Values{"ticket": {tk}}, hdr)
		if res.StatusCode != 403 || sessionCookie(res) != nil {
			t.Fatalf("%v: %d", hdr, res.StatusCode)
		}
		// Refused before it was read: the app may still use it.
		if res = exchange(t, e, noFollow(), url.Values{"ticket": {tk}}, nil); sessionCookie(res) == nil {
			t.Fatalf("%v: the refused post took the ticket", hdr)
		}
	}
	for _, hdr := range []map[string]string{{"Origin": "null"}, {"Origin": e.base, "Sec-Fetch-Site": "same-origin"}, {"Sec-Fetch-Site": ""}} {
		tk := ticketOf(t, must(t, a.do("POST", "/api/v1/auth/web-ticket", nil), 201))
		if res := exchange(t, e, noFollow(), url.Values{"ticket": {tk}}, hdr); res.StatusCode != 303 || sessionCookie(res) == nil {
			t.Fatalf("%v: %d", hdr, res.StatusCode)
		}
	}
}

// Wrong tickets count against the address in the one sign-in throttle:
// past the limit even a good ticket waits.
func TestWebTicketThrottled(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Signin.PerNetwork = 3 })
	e.user("dan", false, "user")
	a := e.appClient()
	must(t, a.signin("dan", pw), 200)
	for range 3 {
		exchange(t, e, noFollow(), url.Values{"ticket": {strings.Repeat("B", 43)}}, nil)
	}
	tk := ticketOf(t, must(t, a.do("POST", "/api/v1/auth/web-ticket", nil), 201))
	if res := exchange(t, e, noFollow(), url.Values{"ticket": {tk}}, nil); res.Header.Get("Location") != "/" || sessionCookie(res) != nil {
		t.Fatalf("throttled exchange: %v", res.Header)
	}
}

// Both operations are in the API's document.
func TestNativeAppsInOpenAPI(t *testing.T) {
	e := newEnv(t)
	r := must(t, e.client().do("GET", "/api/v1/openapi.json", nil), 200)
	for _, p := range []string{`"/auth/web-ticket"`, `"/auth/web-ticket/exchange"`, `"/apps/native"`, `"application/x-www-form-urlencoded"`} {
		if !strings.Contains(string(r.raw), p) {
			t.Errorf("openapi.json lacks %s", p)
		}
	}
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// signinCount reads hearth_signin_attempts_total for a method and result.
func signinCount(t *testing.T, method, result string) float64 {
	t.Helper()
	mfs, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() != "hearth_signin_attempts_total" {
			continue
		}
		for _, m := range mf.GetMetric() {
			labels := map[string]string{}
			for _, l := range m.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}
			if labels["method"] == method && labels["result"] == result {
				return m.GetCounter().GetValue()
			}
		}
	}
	return 0
}

// TestStreamEndsWithItsSession: an open event stream stops by itself when
// its session is over without anyone telling the tab: a web view's when
// its app signed out, and a browser's that went unused past its limit.
func TestStreamEndsWithItsSession(t *testing.T) {
	e := newEnv(t)
	dan := e.user("dan", false, "user")
	ctx := t.Context()
	a := e.appClient()
	must(t, a.signin("dan", pw), 200)
	view := e.client()
	view.hc.CheckRedirect = noFollow().CheckRedirect
	if res := exchange(t, e, view.hc, url.Values{"ticket": {ticketOf(t, must(t, a.do("POST", "/api/v1/auth/web-ticket", nil), 201))}}, nil); sessionCookie(res) == nil {
		t.Fatal("no web view session")
	}
	b := e.client()
	must(t, b.signin("dan", pw), 200)

	viewLines, stopView := openStream(t, view)
	defer stopView()
	waitFor(t, viewLines, "event: hello")
	browserLines, stopBrowser := openStream(t, b)
	defer stopBrowser()
	waitFor(t, browserLines, "event: hello")

	must(t, a.do("POST", "/api/v1/auth/signout", nil), 204)
	must(t, me(t, e, view.hc), 401)
	// The browser's session runs out: its record is gone, as Valkey drops
	// it at its time.
	list, err := e.app.Auth.Sessions().List(ctx, dan.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list {
		if err := e.app.Auth.Sessions().Delete(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	must(t, me(t, e, b.hc), 401)

	over, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	for what, lines := range map[string]<-chan string{"web view": viewLines, "browser": browserLines} {
		for open := true; open; {
			select {
			case _, open = <-lines:
			case <-over.Done():
				t.Errorf("the %s's stream is still open, its session long over", what)
				open = false
			}
		}
	}
}
