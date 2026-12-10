package nativeapp

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

// The Android origin is the base64url (unpadded) of the certificate's
// SHA-256, computed here a second way from the fingerprint's text.
func TestAndroidOrigin(t *testing.T) {
	raw, err := hex.DecodeString(strings.ReplaceAll(AndroidCertSHA256, ":", ""))
	if err != nil || len(raw) != sha256.Size {
		t.Fatalf("fingerprint: %v (%d bytes)", err, len(raw))
	}
	got := AndroidOrigin()
	want := "android:apk-key-hash:" + base64.RawURLEncoding.EncodeToString(raw)
	if got != want || strings.ContainsAny(got, "=+/") {
		t.Fatalf("origin %q, want %q", got, want)
	}
	if got != "android:apk-key-hash:no2EzBliXTb6FH4_va4rpGC9BlNJHgYmTsH0Uvg3je8" {
		t.Fatalf("origin changed: %q", got)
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
	if len(doc.Webcredentials.Apps) != 1 || doc.Webcredentials.Apps[0] != "BCNM824X74.com.maintainer.hearth" {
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
	for _, other := range []string{"/talk/r/7", "/files", "/s/tok", "/api/v1/talk/meet/x", "/meeting"} {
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
			len(d.Target.Fingerprints) != 1 || d.Target.Fingerprints[0] != AndroidCertSHA256 {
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
