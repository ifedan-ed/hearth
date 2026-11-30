package httpapi_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// davCall makes a request at an absolute address with an app password.
func davCall(t *testing.T, method, url, user, secret string, body string, header map[string]string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.SetBasicAuth(user, secret)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

// profileGet fetches a profile's link as Safari would: no credentials.
func profileGet(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res, string(raw)
}

const davPropfind = `<?xml version="1.0" encoding="UTF-8"?><d:propfind xmlns:d="DAV:"><d:prop><d:current-user-principal/></d:prop></d:propfind>`

// Only the native app's own session reaches the four operations that
// make or show its DAV app passwords: a browser and an app password get
// 403 app_only, nobody 401.
func TestDavAccountsAppOnly(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	a := e.appClient()
	must(t, a.signin("dan", pw), 200)
	made := must(t, a.do("POST", "/api/v1/native/dav-accounts", map[string]string{"device": "Pixel"}), 201)
	id := itoa(int64(made.body["id"].(float64)))

	b := e.client()
	must(t, b.signin("dan", pw), 200)
	ap := e.client()
	ap.basic = []string{"dan", made.body["password"].(string)}
	ops := []struct{ method, path string }{
		{"POST", "/api/v1/native/dav-accounts"}, {"POST", "/api/v1/native/dav-profile"},
		{"GET", "/api/v1/native/dav-accounts/" + id}, {"DELETE", "/api/v1/native/dav-accounts/" + id},
	}
	for _, op := range ops {
		for who, c := range map[string]*client{"browser": b, "app password": ap} {
			if r := must(t, c.do(op.method, op.path, map[string]string{"device": "x"}), 403); r.code() != "app_only" {
				t.Errorf("%s %s as %s: %s", op.method, op.path, who, r.raw)
			}
		}
		must(t, e.client().do(op.method, op.path, map[string]string{"device": "x"}), 401)
	}
}

// Android's way: an app password named for the device, its secret once,
// the DAV root; it opens DAV, shows in the app, and once revoked (by the
// app or on the web) is 404 there and 401 at DAV.
func TestDavAccountCreate(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	e.user("eve", false, "user")
	a := e.appClient()
	must(t, a.signin("dan", pw), 200)

	for _, bad := range []string{"", strings.Repeat("x", 41)} {
		must(t, a.do("POST", "/api/v1/native/dav-accounts", map[string]string{"device": bad}), 422)
	}
	r := must(t, a.do("POST", "/api/v1/native/dav-accounts", map[string]string{"device": "Dan's Pixel 9"}), 201)
	id := int64(r.body["id"].(float64))
	secret, _ := r.body["password"].(string)
	if r.body["loginName"] != "dan" || r.body["davUrl"] != e.base+"/remote.php/dav/" || len(secret) < 25 {
		t.Fatalf("answer: %s", r.raw)
	}
	// A long device name is trimmed to fit the 64 characters of a name.
	long := must(t, a.do("POST", "/api/v1/native/dav-accounts", map[string]string{"device": strings.Repeat("é", 40)}), 201)
	got := must(t, a.do("GET", "/api/v1/native/dav-accounts/"+itoa(int64(long.body["id"].(float64))), nil), 200)
	if n, _ := got.body["name"].(string); len([]rune(n)) != 64 || !strings.HasPrefix(n, "Contacts and calendars (éé") || !strings.HasSuffix(n, "é)") {
		t.Fatalf("long name: %q", n)
	}

	// The state: never used, then used once DAV has seen it.
	st := must(t, a.do("GET", "/api/v1/native/dav-accounts/"+itoa(id), nil), 200)
	if st.body["name"] != "Contacts and calendars (Dan's Pixel 9)" || st.body["lastUsedAt"] != nil || st.body["createdAt"] == nil {
		t.Fatalf("state: %s", st.raw)
	}
	if _, has := st.body["lastUsedAt"]; !has {
		t.Fatalf("lastUsedAt left out instead of null: %s", st.raw)
	}
	if code, body := davCall(t, "PROPFIND", r.body["davUrl"].(string), "dan", secret, davPropfind, map[string]string{"Depth": "0", "Content-Type": "application/xml"}); code != 207 || !strings.Contains(body, "/principals/users/dan/") {
		t.Fatalf("PROPFIND: %d %s", code, body)
	}
	if st := must(t, a.do("GET", "/api/v1/native/dav-accounts/"+itoa(id), nil), 200); st.body["lastUsedAt"] == nil {
		t.Fatalf("not marked used: %s", st.raw)
	}

	// Someone else's id is not found, to show or to revoke.
	o := e.appClient()
	must(t, o.signin("eve", pw), 200)
	must(t, o.do("GET", "/api/v1/native/dav-accounts/"+itoa(id), nil), 404)
	must(t, o.do("DELETE", "/api/v1/native/dav-accounts/"+itoa(id), nil), 404)

	must(t, a.do("DELETE", "/api/v1/native/dav-accounts/"+itoa(id), nil), 204)
	if r := must(t, a.do("GET", "/api/v1/native/dav-accounts/"+itoa(id), nil), 404); r.code() != "not_found" {
		t.Fatalf("gone: %s", r.raw)
	}
	must(t, a.do("DELETE", "/api/v1/native/dav-accounts/"+itoa(id), nil), 404)
	if code, _ := davCall(t, "PROPFIND", e.base+"/remote.php/dav/", "dan", secret, davPropfind, map[string]string{"Depth": "0"}); code != 401 {
		t.Fatalf("revoked password at DAV: %d", code)
	}
}

// Apple's way: a one-time link to the profile, which holds a fresh app
// password; the link works once, and not after the password is revoked.
func TestDavProfile(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	a := e.appClient()
	must(t, a.signin("dan", pw), 200)

	r := must(t, a.do("POST", "/api/v1/native/dav-profile", map[string]string{"device": "Dan's iPhone"}), 201)
	link, _ := r.body["url"].(string)
	id := int64(r.body["id"].(float64))
	if !strings.HasPrefix(link, e.base+"/api/v1/native/dav-profile/") || r.body["expiresIn"] != float64(600) || len(strings.TrimPrefix(link, e.base+"/api/v1/native/dav-profile/")) != 43 {
		t.Fatalf("answer: %s", r.raw)
	}
	st := must(t, a.do("GET", "/api/v1/native/dav-accounts/"+itoa(id), nil), 200)
	if st.body["name"] != "Contacts and calendars (Dan's iPhone)" {
		t.Fatalf("password: %s", st.raw)
	}

	res, body := profileGet(t, link)
	h := res.Header
	if res.StatusCode != 200 || h.Get("Content-Type") != "application/x-apple-aspen-config" || h.Get("Cache-Control") != "no-store" ||
		h.Get("Content-Disposition") != `attachment; filename="Hearth.mobileconfig"` {
		t.Fatalf("download: %d %v", res.StatusCode, h)
	}
	for _, want := range []string{"com.apple.carddav.account", "com.apple.caldav.account", "<string>localhost</string>",
		"<string>/remote.php/dav/principals/users/dan/</string>", "<string>localhost.dav.dan</string>", "<false/>"} {
		if !strings.Contains(body, want) {
			t.Errorf("profile lacks %s", want)
		}
	}
	// The password in the profile is the app password: it opens DAV.
	secret := between(body, "<key>CalDAVPassword</key>", "</string>")
	if code, _ := davCall(t, "PROPFIND", e.base+"/remote.php/dav/", "dan", secret, davPropfind, map[string]string{"Depth": "0"}); code != 207 {
		t.Fatalf("profile's password at DAV: %d (%q)", code, secret)
	}
	// Once only, and nothing said about why: Safari shows a short page,
	// not the API's JSON.
	if res, body := profileGet(t, link); res.StatusCode != 404 || strings.Contains(body, "used") ||
		!strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") || !strings.Contains(body, "This link has expired") ||
		!strings.Contains(body, "Open Hearth and tap Add again.") || strings.Contains(body, "not_found") || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("second download: %d %v %s", res.StatusCode, res.Header, body)
	}
	if res, _ := profileGet(t, e.base+"/api/v1/native/dav-profile/"+strings.Repeat("A", 43)); res.StatusCode != 404 {
		t.Fatalf("unknown token: %d", res.StatusCode)
	}
	if res, _ := profileGet(t, e.base+"/api/v1/native/dav-profile/short"); res.StatusCode != 404 {
		t.Fatalf("malformed token: %d", res.StatusCode)
	}

	// A link whose password was revoked before it was opened opens nothing.
	r = must(t, a.do("POST", "/api/v1/native/dav-profile", map[string]string{"device": "iPad"}), 201)
	must(t, a.do("DELETE", "/api/v1/native/dav-accounts/"+itoa(int64(r.body["id"].(float64))), nil), 204)
	if res, body := profileGet(t, r.body["url"].(string)); res.StatusCode != 404 || !strings.Contains(body, "This link has expired") {
		t.Fatalf("revoked password's link: %d %s", res.StatusCode, body)
	}
}

// between is the text after the first start (and its <string>) up to end.
func between(s, start, end string) string {
	_, rest, _ := strings.Cut(s, start)
	_, rest, _ = strings.Cut(rest, "<string>")
	v, _, _ := strings.Cut(rest, end)
	return v
}
