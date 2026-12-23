package httpapi_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"slices"
	"strings"
	"testing"

	"hearth/internal/config"
	"hearth/internal/notifications"
)

// What the native Hearth apps are given of the bell: nothing of Talk's for
// a person with Hearth Talk on a phone, in the list, its count and the live
// stream, calls left over from before included, whatever the app's build
// says of itself or does not say. The browser has everything, and what an
// app marks or clears leaves alone what it never showed.
func TestNotificationsInApps(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	// Calls to iPhones are on, so a phone's Talk counts. No token here is
	// ever pushed to: Talk's alone is registered, and nobody calls.
	e := newEnv(t, func(c *config.Config) {
		c.Push.APNsKey = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
		c.Push.APNsKeyID, c.Push.APNsTeamID = "KEY1234567", "TEAM123456"
		c.Push.APNsTopic, c.Push.APNsVoIPTopic = "org.example.hearth", "org.example.talk.voip"
	})
	uid := e.user("dan", false, "user").ID
	browser, hearth, talk := e.client(), e.appClient(), e.appClient()
	for _, c := range []*client{browser, hearth, talk} {
		must(t, c.signin("dan", pw), 200)
	}
	notes := notifications.New(e.app.Pool, e.app.Hub, nil)
	notify := func(kind, subject, link string) {
		t.Helper()
		announce, err := notes.Notify(t.Context(), nil, uid, kind, subject, link)
		if err != nil {
			t.Fatal(err)
		}
		announce()
	}
	see := func(what string, c *client, listed, unread int) {
		t.Helper()
		b := must(t, c.do("GET", "/api/v1/notifications", nil), 200).body
		if n := len(b["items"].([]any)); n != listed || int(b["unread"].(float64)) != unread {
			t.Fatalf("%s: %d listed, %v unread, want %d and %d: %v", what, n, b["unread"], listed, unread, b["items"])
		}
	}
	notify("talk", "Call from Ada", "/talk/r/7")
	notify("talk", "Video call from Ada", "/talk/r/7")
	notify("share", "Ada shared Plans with you", "/files/shared")
	see("the app, no Talk on any phone", hearth, 3, 3)

	must(t, talk.do("POST", "/api/v1/push/devices", map[string]string{"platform": "ios", "token": strings.Repeat("ab", 32),
		"environment": "production", "kind": "voip"}), 204)
	see("the app with Talk", hearth, 1, 1)
	see("the browser", browser, 3, 3)
	for _, build := range []string{"ios/3", "android/9", "not a build"} {
		_, body := hearth.raw("GET", "/api/v1/notifications", nil, map[string]string{"X-Hearth-App": build, "Authorization": "Bearer " + hearth.bearer})
		if strings.Contains(string(body), "all from") {
			t.Fatalf("%s is shown Talk's: %s", build, body)
		}
	}

	// The live stream: the greeting's count, no word of a call, and what
	// comes after it.
	lines, stop := openStream(t, hearth)
	defer stop()
	waitFor(t, lines, `"unread":1`)
	web, stopWeb := openStream(t, browser)
	defer stopWeb()
	waitFor(t, web, `"unread":3`)
	notify("talk", "Call from Ben", "/talk/r/8")
	waitFor(t, web, "Call from Ben")
	notify("share", "Ben shared Notes with you", "/files/shared")
	if line := waitFor(t, lines, "Ben"); strings.Contains(line, "Call from") {
		t.Fatalf("the app's stream has Talk's: %s", line)
	}

	// Mark all read and Clear in the app: its own, and the open browser
	// tab hears of each by name.
	must(t, hearth.do("POST", "/api/v1/notifications/read", map[string]any{"id": 0}), 204)
	see("the app, all read", hearth, 2, 0)
	see("the browser after it", browser, 5, 3)
	must(t, hearth.do("DELETE", "/api/v1/notifications", nil), 204)
	see("the app, cleared", hearth, 0, 0)
	see("the browser after that", browser, 3, 3)

	// Many at once: every one is named to the open tab, in one event with
	// the count left, so an open bell of any length follows; Talk's, which
	// the app does not show, are not among them.
	for i := range 60 {
		notify("share", fmt.Sprintf("Shared %d", i), "/files/shared")
	}
	many, stopMany := openStream(t, browser)
	defer stopMany()
	waitFor(t, many, `"unread":63`)
	named := func(what string) {
		t.Helper()
		var c notifications.Change
		line := waitFor(t, many, fmt.Sprintf(`"t":%q`, what))
		if err := json.Unmarshal([]byte(line[strings.Index(line, "{"):]), &c); err != nil {
			t.Fatal(err)
		}
		if len(c.IDs) != 60 || c.ID != slices.Max(c.IDs) || c.Unread != 3 {
			t.Fatalf("%s: %d named, the newest %d, %d unread", what, len(c.IDs), c.ID, c.Unread)
		}
	}
	must(t, hearth.do("POST", "/api/v1/notifications/read", map[string]any{"id": 0}), 204)
	named("read")
	must(t, hearth.do("DELETE", "/api/v1/notifications", nil), 204)
	named("removed")

	// Signed out of Talk, Hearth's app has them again.
	must(t, talk.do("POST", "/api/v1/auth/signout", nil), 204)
	see("the app, Talk signed out", hearth, 3, 3)
}
