package httpapi_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hearth/internal/config"
)

// releasesDir fills a made-up releases folder as the release script
// would: two Android builds, one iOS build, the index and Android's
// signed manifest. It returns the folder and the builds' bytes by path.
func releasesDir(t *testing.T) (string, map[string][]byte, []byte) {
	t.Helper()
	dir := t.TempDir()
	builds := map[string][]byte{
		"android/hearth-1.3.0-9.apk": []byte(strings.Repeat("new apk ", 512)),
		"android/hearth-1.2.0-8.apk": []byte("old apk"),
		"ios/hearth-1.3.0-9.ipa":     []byte(strings.Repeat("ipa ", 300)),
	}
	var entries []string
	for _, f := range []string{"android/hearth-1.3.0-9.apk", "ios/hearth-1.3.0-9.ipa", "android/hearth-1.2.0-8.apk"} {
		_ = os.MkdirAll(filepath.Join(dir, filepath.Dir(f)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, f), builds[f], 0o644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(builds[f])
		platform, _, _ := strings.Cut(f, "/")
		version, build := "1.3.0", 9
		if strings.Contains(f, "1.2.0") {
			version, build = "1.2.0", 8
		}
		entries = append(entries, fmt.Sprintf(`{"platform":%q,"version":%q,"build":%d,"commit":"abc1234","date":"2026-11-29T12:00:00Z","file":%q,"sha256":%q,"size":%d,"signer":"AA:BB","bundleId":"com.maintainer.hearth"}`,
			platform, version, build, f, hex.EncodeToString(sum[:]), len(builds[f])))
	}
	// Hearth Talk's first build, listed beside Hearth's with its own number.
	talk := []byte(strings.Repeat("talk ipa ", 100))
	builds["ios/talk-0.1.0-1.ipa"] = talk
	if err := os.WriteFile(filepath.Join(dir, "ios", "talk-0.1.0-1.ipa"), talk, 0o644); err != nil {
		t.Fatal(err)
	}
	talkSum := sha256.Sum256(talk)
	entries = append(entries, fmt.Sprintf(`{"app":"talk","platform":"ios","version":"0.1.0","build":1,"commit":"abc1234","date":"2026-12-03T12:00:00Z","file":"ios/talk-0.1.0-1.ipa","sha256":%q,"size":%d,"signer":"AA:BB","bundleId":"com.maintainer.hearth.talk"}`,
		hex.EncodeToString(talkSum[:]), len(talk)))
	// A file beside the builds that the index does not list.
	_ = os.WriteFile(filepath.Join(dir, "android", "unlisted.apk"), []byte("x"), 0o644)
	if err := os.WriteFile(filepath.Join(dir, "index.json"), []byte(`{"schema":1,"releases":[`+strings.Join(entries, ",")+`]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := []byte(`{"schema":1,"platform":"android","package":"com.maintainer.hearth","version":"1.3.0","build":9,"file":"android/hearth-1.3.0-9.apk","sha256":"00","size":4096,"date":"2026-11-29T12:00:00Z"}`)
	_ = os.WriteFile(filepath.Join(dir, "update-android.json"), manifest, 0o644)
	_ = os.WriteFile(filepath.Join(dir, "update-android.json.sig"), []byte(base64.StdEncoding.EncodeToString(make([]byte, 64))+"\n"), 0o644)
	return dir, builds, manifest
}

// addDesktop adds a Hearth build and a signed manifest for each desktop
// platform to a releasesDir folder, and an unlisted file beside them. It
// returns the builds' bytes by path and the manifests by platform.
func addDesktop(t *testing.T, dir string) (map[string][]byte, map[string][]byte) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Schema   int              `json:"schema"`
		Releases []map[string]any `json:"releases"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	builds, manifests := map[string][]byte{}, map[string][]byte{}
	for platform, ext := range map[string]string{"windows": ".msix", "macos": ".dmg", "linux": ".AppImage"} {
		f := platform + "/hearth-1.0.0-1" + ext
		body := []byte(strings.Repeat(platform+" build ", 64))
		_ = os.MkdirAll(filepath.Join(dir, platform), 0o755)
		if err := os.WriteFile(filepath.Join(dir, f), body, 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, platform, "unlisted"+ext), []byte("x"), 0o644)
		sum := sha256.Sum256(body)
		doc.Releases = append(doc.Releases, map[string]any{"platform": platform, "version": "1.0.0", "build": 1, "commit": "abc1234",
			"date": "2026-12-04T12:00:00Z", "file": f, "sha256": hex.EncodeToString(sum[:]), "size": len(body)})
		builds[f] = body
		m := []byte(fmt.Sprintf(`{"schema":1,"platform":%q,"version":"1.0.0","build":1,"file":%q}`, platform, f))
		_ = os.WriteFile(filepath.Join(dir, "update-"+platform+".json"), m, 0o644)
		_ = os.WriteFile(filepath.Join(dir, "update-"+platform+".json.sig"), []byte(base64.StdEncoding.EncodeToString(make([]byte, 64))+"\n"), 0o644)
		manifests[platform] = m
	}
	// iOS gets a manifest too, so its refusal below is the token's and
	// not a missing file's.
	_ = os.WriteFile(filepath.Join(dir, "update-ios.json"), []byte(`{"schema":1,"platform":"ios"}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "update-ios.json.sig"), []byte(base64.StdEncoding.EncodeToString(make([]byte, 64))), 0o644)
	out, _ := json.Marshal(doc)
	if err := os.WriteFile(filepath.Join(dir, "index.json"), out, 0o644); err != nil {
		t.Fatal(err)
	}
	return builds, manifests
}

// The desktop app's sync service holds a sync device's token and no
// session: the token reads the desktop platforms' manifests and listed
// builds, and nothing else of the releases; sessions keep their access.
func TestAppReleasesSyncToken(t *testing.T) {
	dir, phoneBuilds, _ := releasesDir(t)
	builds, manifests := addDesktop(t, dir)
	e := newEnv(t, func(c *config.Config) { c.AppReleasesDir = dir })
	e.user("dan", false, "user")
	person, nobody := e.client(), e.client()
	must(t, person.signin("dan", pw), 200)
	d := connectDevice(t, e, person, "Desktop")
	const api = "/api/v1/apps/native"

	for platform, m := range manifests {
		for _, c := range []interface {
			do(string, string, any) resp
		}{d, person} {
			r := must(t, c.do("GET", api+"/releases/"+platform+"/latest", nil), 200)
			got, err := base64.StdEncoding.DecodeString(r.body["manifest"].(string))
			if err != nil || string(got) != string(m) {
				t.Fatalf("%s manifest %q", platform, got)
			}
		}
	}
	for f, body := range builds {
		for _, p := range []string{f, url.PathEscape(f)} {
			r := must(t, d.do("GET", api+"/release-files/"+p, nil), 200)
			if string(r.raw) != string(body) || r.header.Get("Content-Type") != "application/octet-stream" {
				t.Fatalf("%s: %d bytes, %v", p, len(r.raw), r.header)
			}
		}
		must(t, person.do("GET", api+"/release-files/"+f, nil), 200)
	}
	// Ranges work for the token too (a resumed download).
	f := "linux/hearth-1.0.0-1.AppImage"
	d.header = http.Header{"Range": {"bytes=4-9"}}
	if r := must(t, d.do("GET", api+"/release-files/"+f, nil), 206); string(r.raw) != string(builds[f][4:10]) {
		t.Fatalf("range %q", r.raw)
	}
	d.header = nil
	// A desktop path the index does not list is 404, as for a session.
	must(t, d.do("GET", api+"/release-files/linux/unlisted.AppImage", nil), 404)

	// The phones' manifests and builds, a path out of a desktop folder,
	// the admins' list and iOS's install link: refused to the token,
	// though a session reads the phones' ones.
	refused := []string{
		api + "/releases/android/latest", api + "/releases/ios/latest", api + "/releases/symbian/latest",
		api + "/release-files/android/hearth-1.3.0-9.apk", api + "/release-files/ios/hearth-1.3.0-9.ipa",
		api + "/release-files/android%2Fhearth-1.3.0-9.apk",
		api + "/release-files/linux/..%2Fandroid%2Fhearth-1.3.0-9.apk", api + "/release-files/linux%2F..%2Fandroid%2Fhearth-1.3.0-9.apk",
		api + "/release-files/linux%2F%2E%2E%2Fios%2Fhearth-1.3.0-9.ipa", api + "/release-files/windows%2F..%2Findex.json",
		api + "/release-files/linux", api + "/release-files/update-linux.json", api + "/releases",
	}
	for _, p := range refused {
		if r := d.do("GET", p, nil); r.status != 403 || r.code() != "forbidden" {
			t.Errorf("%s with a sync token: %d %s", p, r.status, r.raw)
		}
	}
	if r := d.do("POST", api+"/releases/ios/install-link", map[string]any{}); r.status != 403 || r.code() != "forbidden" {
		t.Errorf("install link with a sync token: %d %s", r.status, r.raw)
	}
	// The same paths through a session: unchanged.
	must(t, person.do("GET", api+"/releases/ios/latest", nil), 200)
	must(t, person.do("GET", api+"/releases/android/latest", nil), 200)
	if r := must(t, person.do("GET", api+"/release-files/android/hearth-1.3.0-9.apk", nil), 200); string(r.raw) != string(phoneBuilds["android/hearth-1.3.0-9.apk"]) {
		t.Fatal("session download changed")
	}
	must(t, person.do("GET", api+"/releases", nil), 403)

	// No credentials at all: refused, desktop or not.
	for _, p := range []string{api + "/releases/linux/latest", api + "/release-files/" + f, api + "/releases/android/latest"} {
		must(t, nobody.do("GET", p, nil), 401)
		if res, _ := bareGet(t, e.base+p); res.StatusCode != 401 {
			t.Errorf("%s bare: %d", p, res.StatusCode)
		}
	}
	// A made-up token is no token.
	bad := &syncClient{e: e, token: "hsd_" + strings.Repeat("A", 43)}
	if r := bad.do("GET", api+"/releases/linux/latest", nil); r.status != 401 {
		t.Errorf("made-up token: %d %s", r.status, r.raw)
	}
}

// get fetches with no session at all (iOS's installer, a stranger).
func bareGet(t *testing.T, u string, header ...string) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest("GET", u, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res, body
}

// Admins list; any signed-in person (the app's Bearer token too) reads
// the manifest and downloads listed builds; strangers get nothing.
func TestAppReleasesAccess(t *testing.T) {
	dir, builds, manifest := releasesDir(t)
	e := newEnv(t, func(c *config.Config) { c.AppReleasesDir = dir })
	e.user("boss", true, "user")
	e.user("dan", false, "user")
	admin, person, app, nobody := e.client(), e.client(), e.appClient(), e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, person.signin("dan", pw), 200)
	must(t, app.signin("dan", pw), 200)

	list := must(t, admin.do("GET", "/api/v1/apps/native/releases", nil), 200)
	rs, _ := list.body["releases"].([]any)
	// Hearth's three entries (written with no app, listed as Hearth's) and
	// Talk's one.
	if len(rs) != 4 || rs[0].(map[string]any)["file"] != "android/hearth-1.3.0-9.apk" || rs[1].(map[string]any)["platform"] != "ios" ||
		rs[0].(map[string]any)["app"] != "hearth" || rs[3].(map[string]any)["app"] != "talk" {
		t.Fatalf("list: %s", list.raw)
	}
	must(t, person.do("GET", "/api/v1/apps/native/releases", nil), 403)
	must(t, app.do("GET", "/api/v1/apps/native/releases", nil), 403)
	must(t, nobody.do("GET", "/api/v1/apps/native/releases", nil), 401)

	// The manifest, byte for byte, for the person and the app.
	for _, c := range []*client{person, app} {
		r := must(t, c.do("GET", "/api/v1/apps/native/releases/android/latest", nil), 200)
		m, err := base64.StdEncoding.DecodeString(r.body["manifest"].(string))
		if err != nil || string(m) != string(manifest) {
			t.Fatalf("manifest %q", m)
		}
		if s, _ := base64.StdEncoding.DecodeString(r.body["signature"].(string)); len(s) != 64 {
			t.Fatalf("signature %v", r.body["signature"])
		}
	}
	must(t, person.do("GET", "/api/v1/apps/native/releases/ios/latest", nil), 404)
	must(t, person.do("GET", "/api/v1/apps/native/releases/windows/latest", nil), 404)
	must(t, person.do("GET", "/api/v1/apps/native/releases/symbian/latest", nil), 422)
	must(t, nobody.do("GET", "/api/v1/apps/native/releases/android/latest", nil), 401)

	// Downloads: listed paths only, with the build's type and ranges.
	f := "android/hearth-1.3.0-9.apk"
	for _, c := range []*client{person, app, admin} {
		r := must(t, c.do("GET", "/api/v1/apps/native/release-files/"+f, nil), 200)
		if string(r.raw) != string(builds[f]) || r.header.Get("Content-Type") != "application/vnd.android.package-archive" ||
			r.header.Get("Content-Length") != fmt.Sprint(len(builds[f])) || !strings.Contains(r.header.Get("Content-Disposition"), "attachment") {
			t.Fatalf("download: %d bytes, %v", len(r.raw), r.header)
		}
	}
	// The apps' generated client sends the path as one escaped segment.
	enc := must(t, app.do("GET", "/api/v1/apps/native/release-files/android%2Fhearth-1.3.0-9.apk", nil), 200)
	if string(enc.raw) != string(builds[f]) {
		t.Fatalf("escaped path: %d bytes", len(enc.raw))
	}
	r := must(t, person.do("GET", "/api/v1/apps/native/release-files/ios/hearth-1.3.0-9.ipa", nil), 200)
	if r.header.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("ipa type %v", r.header)
	}
	res, body := bareGet(t, e.base+"/api/v1/apps/native/release-files/"+f, "Authorization", "Bearer "+app.bearer, "X-Hearth-Client", "app", "Range", "bytes=8-15")
	if res.StatusCode != 206 || string(body) != string(builds[f][8:16]) || res.Header.Get("Content-Range") != fmt.Sprintf("bytes 8-15/%d", len(builds[f])) {
		t.Fatalf("range: %d %q %v", res.StatusCode, body, res.Header)
	}
	for _, p := range []string{"index.json", "update-android.json", "android/unlisted.apk", "android/../index.json", "android/%2e%2e/index.json",
		"..%2findex.json", "%2fetc%2fpasswd", "android/hearth-1.3.0-9.apk/", "android%2F%2E%2E%2Findex.json", "android%2F..%2Findex.json",
		"%2E%2E%2Fhearth%2Fsecrets", "android%2F%2E%2E%2F%2E%2E%2Fetc%2Fpasswd", "android%5Chearth-1.3.0-9.apk", "android%2F%2Fhearth-1.3.0-9.apk",
		"android%2F.%2Fhearth-1.3.0-9.apk", "android%2Fhearth-1.3.0-9.apk%00"} {
		res, body := bareGet(t, e.base+"/api/v1/apps/native/release-files/"+p, "Authorization", "Bearer "+app.bearer, "X-Hearth-Client", "app")
		if res.StatusCode == 200 || res.StatusCode == 206 {
			t.Fatalf("%s served: %q", p, body)
		}
	}
	must(t, nobody.do("GET", "/api/v1/apps/native/release-files/"+f, nil), 401)
}

// No folder set, a folder that is missing and one that is empty: empty
// lists and 404s, never an error.
func TestAppReleasesNone(t *testing.T) {
	for name, dir := range map[string]string{"unset": "", "missing": filepath.Join(t.TempDir(), "gone"), "empty": t.TempDir()} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, func(c *config.Config) { c.AppReleasesDir = dir })
			e.user("boss", true, "user")
			c := e.client()
			must(t, c.signin("boss", pw), 200)
			r := must(t, c.do("GET", "/api/v1/apps/native/releases", nil), 200)
			if string(r.raw) != `{"releases":[]}`+"\n" {
				t.Fatalf("list %q", r.raw)
			}
			must(t, c.do("GET", "/api/v1/apps/native/releases/android/latest", nil), 404)
			must(t, c.do("GET", "/api/v1/apps/native/release-files/android/a.apk", nil), 404)
			must(t, c.do("POST", "/api/v1/apps/native/releases/ios/install-link", map[string]any{}), 404)
		})
	}
}

// iOS's ad hoc install: the link's token opens the manifest and the IPA
// with no session; a changed or foreign token opens nothing.
func TestAppReleasesInstall(t *testing.T) {
	dir, builds, _ := releasesDir(t)
	var origin string
	e := newEnv(t, func(c *config.Config) {
		c.AppReleasesDir = dir
		// iOS installs only from https: the address people use is https,
		// while this test reaches the same server over http.
		u := *c.PublicURL
		u.Scheme = "https"
		c.PublicURL = &u
		origin = u.String()
	})
	e.user("dan", false, "user")
	app := e.appClient()
	must(t, app.signin("dan", pw), 200)
	r := must(t, app.do("POST", "/api/v1/apps/native/releases/ios/install-link", nil), 200)
	link, _ := r.body["url"].(string)
	const lead = "itms-services://?action=download-manifest&url="
	if !strings.HasPrefix(link, lead) || r.body["expiresAt"] == nil {
		t.Fatalf("link %s", r.raw)
	}
	manifestURL, err := url.QueryUnescape(strings.TrimPrefix(link, lead))
	if err != nil || !strings.HasPrefix(manifestURL, origin+"/app-install/") || !strings.HasSuffix(manifestURL, "/manifest.plist") {
		t.Fatalf("manifest address %q", manifestURL)
	}
	plain := "http" + strings.TrimPrefix(manifestURL, "https")
	res, body := bareGet(t, plain)
	ipaURL := strings.TrimSuffix(manifestURL, "manifest.plist") + "Hearth.ipa"
	if res.StatusCode != 200 || !strings.Contains(string(body), "<string>"+ipaURL+"</string>") ||
		!strings.Contains(string(body), "<string>com.maintainer.hearth</string>") || !strings.Contains(string(body), "<string>1.3.0</string>") {
		t.Fatalf("manifest.plist: %d %s", res.StatusCode, body)
	}
	res, body = bareGet(t, "http"+strings.TrimPrefix(ipaURL, "https"))
	if res.StatusCode != 200 || string(body) != string(builds["ios/hearth-1.3.0-9.ipa"]) || res.Header.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("ipa: %d %d bytes", res.StatusCode, len(body))
	}
	// Hearth Talk's build installs by its app's own number, under its own
	// name; Hearth's build 1 does not exist.
	r = must(t, app.do("POST", "/api/v1/apps/native/releases/ios/install-link", map[string]any{"app": "talk", "build": 1}), 200)
	talkLink, _ := r.body["url"].(string)
	talkManifest, _ := url.QueryUnescape(strings.TrimPrefix(talkLink, lead))
	res, body = bareGet(t, "http"+strings.TrimPrefix(talkManifest, "https"))
	if res.StatusCode != 200 || !strings.Contains(string(body), "<string>com.maintainer.hearth.talk</string>") || !strings.Contains(string(body), "<string>Hearth Talk</string>") {
		t.Fatalf("talk manifest.plist: %d %s", res.StatusCode, body)
	}
	must(t, app.do("POST", "/api/v1/apps/native/releases/ios/install-link", map[string]any{"build": 1}), 404)
	must(t, app.do("POST", "/api/v1/apps/native/releases/ios/install-link", map[string]any{"app": "mail"}), 422)
	// A token changed by one character, or made up, opens nothing.
	token := strings.TrimSuffix(strings.TrimPrefix(plain, e.base+"/app-install/"), "/manifest.plist")
	flip := []byte(token)
	if flip[3] == 'A' {
		flip[3] = 'B'
	} else {
		flip[3] = 'A'
	}
	for _, tok := range []string{string(flip), "nothing", strings.Repeat("A", len(token))} {
		for _, leaf := range []string{"manifest.plist", "Hearth.ipa"} {
			if res, _ := bareGet(t, e.base+"/app-install/"+tok+"/"+leaf); res.StatusCode != 404 {
				t.Fatalf("%s/%s: %d", tok, leaf, res.StatusCode)
			}
		}
	}
	// A build no longer in the index: its token stops working.
	_ = os.WriteFile(filepath.Join(dir, "index.json"), []byte(`{"schema":1,"releases":[]}`), 0o644)
	if res, _ := bareGet(t, plain); res.StatusCode != 404 {
		t.Fatalf("removed build: %d", res.StatusCode)
	}
	must(t, e.appClient().do("POST", "/api/v1/apps/native/releases/ios/install-link", nil), 401)
}

// On a Hearth on plain http there is no install link (iOS refuses it).
func TestAppReleasesInstallNeedsHTTPS(t *testing.T) {
	dir, _, _ := releasesDir(t)
	e := newEnv(t, func(c *config.Config) { c.AppReleasesDir = dir })
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	if r := must(t, c.do("POST", "/api/v1/apps/native/releases/ios/install-link", map[string]any{"build": 9}), 409); r.code() != "https_required" {
		t.Fatalf("%s", r.raw)
	}
	must(t, c.do("POST", "/api/v1/apps/native/releases/ios/install-link", map[string]any{"build": 77}), 404)
}

// An app too old to be served may still update: the updater's addresses
// are open to it.
func TestAppReleasesOpenToOldApps(t *testing.T) {
	dir, _, _ := releasesDir(t)
	e := newEnv(t, func(c *config.Config) {
		c.AppReleasesDir = dir
		c.NativeMinBuilds.Android = 50
	})
	e.user("dan", false, "user")
	app := e.appClient()
	must(t, app.signin("dan", pw), 200)
	for _, p := range []string{"/api/v1/apps/native/releases/android/latest", "/api/v1/apps/native/release-files/android/hearth-1.3.0-9.apk"} {
		res, _ := bareGet(t, e.base+p, "Authorization", "Bearer "+app.bearer, "X-Hearth-Client", "app", "X-Hearth-App", "android/9")
		if res.StatusCode != 200 {
			t.Fatalf("%s: %d", p, res.StatusCode)
		}
	}
	res, _ := bareGet(t, e.base+"/api/v1/auth/me", "Authorization", "Bearer "+app.bearer, "X-Hearth-Client", "app", "X-Hearth-App", "android/9")
	if res.StatusCode != 426 {
		t.Fatalf("me: %d", res.StatusCode)
	}
}
