package nativeapp

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

// The Android origins are the base64url (unpadded) of each certificate's
// SHA-256: the download's alone while Google Play's are held back
// (docs/todo.md, "Google Play's signing keys").
func TestAndroidOrigins(t *testing.T) {
	got := strings.Join(AndroidOrigins(), " ")
	want := "android:apk-key-hash:no2EzBliXTb6FH4_va4rpGC9BlNJHgYmTsH0Uvg3je8"
	if got != want {
		t.Fatalf("origins changed:\n%s\nwant\n%s", got, want)
	}
}

// Apple's file has both parts in the current form, and no pattern that
// takes the API or WebDAV into the app.
func TestAppleAppSiteAssociation(t *testing.T) {
	var doc struct {
		Applinks struct {
			Details []struct {
				AppIDs     []string         `json:"appIDs"`
				Components []map[string]any `json:"components"`
			} `json:"details"`
		} `json:"applinks"`
		Webcredentials struct {
			Apps []string `json:"apps"`
		} `json:"webcredentials"`
	}
	if err := json.Unmarshal(AppleAppSiteAssociation(), &doc); err != nil {
		t.Fatal(err)
	}
	if strings.Join(doc.Webcredentials.Apps, " ") != "BCNM824X74.com.maintainer.hearth BCNM824X74.com.maintainer.hearth.talk" {
		t.Fatalf("webcredentials: %+v", doc.Webcredentials)
	}
	if len(doc.Applinks.Details) != 2 || doc.Applinks.Details[0].AppIDs[0] != "BCNM824X74.com.maintainer.hearth" ||
		doc.Applinks.Details[1].AppIDs[0] != "BCNM824X74.com.maintainer.hearth.talk" {
		t.Fatalf("applinks: %+v", doc.Applinks)
	}
	// A meeting's link opens Hearth Talk, never Hearth's app; Talk opens
	// nothing else.
	talkComponents := doc.Applinks.Details[1].Components
	if !opensApp(talkComponents, "/meet/abc123") || opensApp(doc.Applinks.Details[0].Components, "/meet/abc123") {
		t.Error("/meet/<token> must open Hearth Talk alone")
	}
	// Another service's meeting opens in the browser, in neither app.
	if opensApp(doc.Applinks.Details[0].Components, "/join/abc123") {
		t.Error("/join/<token> opens Hearth's app")
	}
	for _, other := range []string{"/join/abc123", "/talk/r/7", "/files", "/s/tok", "/api/v1/talk/meet/x", "/meeting"} {
		if opensApp(talkComponents, other) {
			t.Errorf("%s opens Hearth Talk", other)
		}
	}
	included := map[string]bool{}
	seenInclude := false
	for _, c := range doc.Applinks.Details[0].Components {
		p, _ := c["/"].(string)
		if c["exclude"] == true {
			if seenInclude {
				t.Fatalf("exclusion %q after an inclusion: Apple takes the first match", p)
			}
			continue
		}
		seenInclude = true
		included[p] = true
		for _, bad := range []string{"/api", "/dav", "/remote.php", "/admin", "/*", "*"} {
			if p == bad || strings.HasPrefix(p, bad+"/") {
				t.Fatalf("component %q opens %s in the app", p, bad)
			}
		}
	}
	for _, want := range []string{"/s/*", "/files", "/files/*", "/talk/*", "/calendar/*", "/reader/*", "/app/signin/*"} {
		if !included[want] {
			t.Errorf("link path %s missing: %v", want, included)
		}
	}
	// What must stay on the web never reaches the app, whatever pattern
	// is added later: matched against Apple's rule (first match decides).
	for _, web := range []string{"/admin/users", "/office/12", "/signin/code", "/connect/g_x", "/login/v2/flow/x", "/index.php/s/x", "/api/v1/auth/me", "/sign/tok", "/p/book/x", "/mail", "/mail/inbox"} {
		if opensApp(doc.Applinks.Details[0].Components, web) {
			t.Errorf("%s opens the app", web)
		}
	}
	for _, app := range []string{"/s/tok", "/files/all/Docs/a.pdf", "/files/library", "/talk/r/7", "/calendar/week/2026-11-28", "/app/signin/code"} {
		if !opensApp(doc.Applinks.Details[0].Components, app) {
			t.Errorf("%s does not open the app", app)
		}
	}
}

func TestAssetLinks(t *testing.T) {
	var doc []struct {
		Relation []string `json:"relation"`
		Target   struct {
			Namespace    string   `json:"namespace"`
			Package      string   `json:"package_name"`
			Fingerprints []string `json:"sha256_cert_fingerprints"`
		} `json:"target"`
	}
	if err := json.Unmarshal(AssetLinks(), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc) != 2 {
		t.Fatalf("statements: %+v", doc)
	}
	for i, pkg := range []string{"com.maintainer.hearth", "com.maintainer.hearth.talk"} {
		d := doc[i]
		if d.Target.Namespace != "android_app" || d.Target.Package != pkg ||
			strings.Join(d.Target.Fingerprints, " ") != AndroidCertSHA256 {
			t.Fatalf("target %d: %+v", i, d)
		}
		rel := strings.Join(d.Relation, ",")
		if rel != "delegate_permission/common.handle_all_urls,delegate_permission/common.get_login_creds" {
			t.Fatalf("relations of %s: %s", pkg, rel)
		}
	}
}

func TestParseApp(t *testing.T) {
	good := map[string]App{
		"ios/412": {IOS, 412}, "ipados/1": {IPadOS, 1}, "macos/90": {MacOS, 90}, "android/30001": {Android, 30001},
	}
	for v, want := range good {
		if got, ok := ParseApp(v); !ok || got != want {
			t.Errorf("%q: %+v %v", v, got, ok)
		}
	}
	for _, v := range []string{"", "ios", "ios/", "ios/0", "ios/-3", "ios/+3", "ios/1.2", "IOS/3", "windows/3", "ios/3/4", "ios/99999999999999999999"} {
		if got, ok := ParseApp(v); ok {
			t.Errorf("%q read as %+v", v, got)
		}
	}
}

func TestMinBuilds(t *testing.T) {
	m := MinBuilds{IOS: 100, MacOS: 0, Android: 50}
	cases := []struct {
		app App
		old bool
	}{
		{App{IOS, 99}, true}, {App{IOS, 100}, false}, {App{IPadOS, 99}, true}, {App{IPadOS, 120}, false},
		{App{MacOS, 1}, false}, {App{Android, 49}, true}, {App{Android, 50}, false},
	}
	for _, c := range cases {
		if m.TooOld(c.app) != c.old {
			t.Errorf("%+v: too old %v", c.app, !c.old)
		}
	}
}

// opensApp applies Apple's components to a path: the first whose
// pattern matches decides (* any run of characters, ? one).
func opensApp(components []map[string]any, path string) bool {
	for _, c := range components {
		if globMatch(c["/"].(string), path) {
			return c["exclude"] != true
		}
	}
	return false
}

// globMatch is Apple's pattern: * matches any characters, slashes too.
func globMatch(pattern, s string) bool {
	if pattern == "" {
		return s == ""
	}
	if pattern[0] == '*' {
		for i := 0; i <= len(s); i++ {
			if globMatch(pattern[1:], s[i:]) {
				return true
			}
		}
		return false
	}
	return s != "" && (pattern[0] == '?' || pattern[0] == s[0]) && globMatch(pattern[1:], s[1:])
}

// The included paths, as the apps' Android intent filters must list
// them (docs: the native apps' link paths).
func TestAppLinkPaths(t *testing.T) {
	var in []string
	for _, c := range linkPaths {
		if c["exclude"] != true {
			in = append(in, c["/"].(string))
		}
	}
	got := strings.Join(in, " ")
	if got != "/s/* /files /files/* /reader /reader/* /talk /talk/* /calendar /calendar/* /app/signin/*" {
		t.Fatalf("app link paths: %s", got)
	}
}

// Where a sign-in on the web page goes back to is fixed for each app and
// platform; nothing else has an address. Android's names the app's package,
// so no other app that claims the scheme is handed the code.
func TestSigninReturn(t *testing.T) {
	q := url.Values{"code": {"a;b#c&d"}, "iss": {"https://hearth.example.com:8443"}}
	const query = "code=a%3Bb%23c%26d&iss=https%3A%2F%2Fhearth.example.com%3A8443"
	for _, c := range [][3]string{
		{"hearth", IOS, "hearth://signin?" + query}, {"hearth", IPadOS, "hearth://signin?" + query}, {"hearth", MacOS, "hearth://signin?" + query},
		{"talk", IOS, "hearthtalk://signin?" + query}, {"talk", IPadOS, "hearthtalk://signin?" + query},
		{"hearth", Android, "intent://signin?" + query + "#Intent;scheme=hearth;package=com.maintainer.hearth;end"},
		{"talk", Android, "intent://signin?" + query + "#Intent;scheme=hearthtalk;package=com.maintainer.hearth.talk;end"},
	} {
		back, ok := SigninReturn(c[0], c[1])
		if !ok || back(q) != c[2] {
			t.Errorf("%s on %s: %v", c[0], c[1], ok)
		}
	}
	for _, c := range [][2]string{{"", IOS}, {"Hearth", IOS}, {"mail", IOS}, {"hearth", ""}, {"hearth", "windows"}, {"https://evil.example", Android}} {
		if _, ok := SigninReturn(c[0], c[1]); ok {
			t.Errorf("%q on %q has an address", c[0], c[1])
		}
	}
}

// Which browser may be sent back to an app on which system.
func TestReturnFits(t *testing.T) {
	apple := map[string]string{
		"Safari on iPhone":  "Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Mobile/15E148 Safari/604.1",
		"Chrome on iPhone":  "Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/140.0.7339.39 Mobile/15E148 Safari/604.1",
		"Firefox on iPhone": "Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) FxiOS/142.0 Mobile/15E148 Safari/605.1.15",
		"Safari on iPad":    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Safari/605.1.15",
		"Chrome on iPad":    "Mozilla/5.0 (iPad; CPU OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/140.0.7339.39 Mobile/15E148 Safari/604.1",
		"Firefox on iPad":   "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:142.0) AppleWebKit/605.1.15 (KHTML, like Gecko) FxiOS/142.0 Safari/605.1.15",
		"Chrome on a Mac":   "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36",
		"Firefox on a Mac":  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:142.0) Gecko/20100101 Firefox/142.0",
	}
	android := map[string]string{
		"Chrome":                "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Mobile Safari/537.36",
		"Firefox":               "Mozilla/5.0 (Android 15; Mobile; rv:142.0) Gecko/142.0 Firefox/142.0",
		"Samsung":               "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/28.0 Chrome/130.0.0.0 Mobile Safari/537.36",
		"Chrome, desktop site":  "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36",
		"Firefox, desktop site": "Mozilla/5.0 (X11; Linux x86_64; rv:142.0) Gecko/20100101 Firefox/142.0",
	}
	for name, ua := range apple {
		for _, p := range []string{IOS, IPadOS, MacOS} {
			if !ReturnFits(p, ua, "") {
				t.Errorf("%s is not sent back to %s", name, p)
			}
		}
		if ReturnFits(Android, ua, "") || !ReturnFits(MacOS, ua, `"macOS"`) || !ReturnFits(IOS, ua, `"iOS"`) {
			t.Errorf("%s is taken for Android's", name)
		}
		// Named by a browser on another system: its own word decides.
		for _, other := range []string{`"Android"`, `"Linux"`, `"Chrome OS"`, `"Windows"`, `"Unknown"`, "x"} {
			if ReturnFits(IOS, ua, other) {
				t.Errorf("%s with platform %s is sent to the bare scheme", name, other)
			}
		}
	}
	for name, ua := range android {
		if !ReturnFits(Android, ua, "") || !ReturnFits(Android, ua, `"Android"`) {
			t.Errorf("%s on Android is not sent back", name)
		}
		for _, p := range []string{IOS, IPadOS, MacOS} {
			if ReturnFits(p, ua, "") {
				t.Errorf("%s on Android is sent to %s's bare scheme", name, p)
			}
		}
	}
	for _, p := range []string{IOS, IPadOS, MacOS} {
		if ReturnFits(p, "", "") {
			t.Errorf("a browser that says nothing is sent to %s's bare scheme", p)
		}
	}
}
