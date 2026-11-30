package httpapi_test

import (
	"testing"

	"hearth/internal/audit"
)

// TestWipe: an admin's wipe ends every session (browser and app), sync
// device and app password of the person and no one else's; the app that
// comes back is told device_wiped (a browser only signed out); the person
// can wipe their own devices, this browser too; both are audited.
func TestWipe(t *testing.T) {
	e := newEnv(t)
	e.user("boss", true, "")
	dan := e.user("dan", false, "user")
	e.user("eve", false, "user")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	app := e.appClient()
	must(t, app.signin("dan", pw), 200)
	ap := must(t, b.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "mail"}), 200)
	dav := e.client()
	dav.origin, dav.basic = "", []string{"dan", ap.body["secret"].(string)}
	d := connectDevice(t, e, b, "Laptop")
	ev := e.client()
	must(t, ev.signin("eve", pw), 200)
	must(t, app.do("GET", "/api/v1/auth/me", nil), 200)
	must(t, dav.do("GET", "/api/v1/files/list?path=/", nil), 200)
	must(t, d.do("GET", "/api/v1/sync/mounts", nil), 200)

	w := must(t, admin.do("POST", "/api/v1/admin/users/"+itoa(dan.ID)+"/wipe", nil), 200)
	if w.body["apps"] != float64(1) || w.body["sessions"].(float64) < 2 {
		t.Fatalf("wiped: %s", w.raw)
	}
	if r := app.do("GET", "/api/v1/auth/me", nil); r.status != 401 || r.code() != "device_wiped" {
		t.Fatalf("the app after a wipe: %d %s", r.status, r.raw)
	}
	if r := b.do("GET", "/api/v1/files/list?path=/", nil); r.status != 401 || r.code() == "device_wiped" {
		t.Fatalf("the browser after a wipe: %d %s", r.status, r.raw)
	}
	must(t, dav.do("GET", "/api/v1/files/list?path=/", nil), 401)
	must(t, d.do("GET", "/api/v1/sync/mounts", nil), 401)
	must(t, ev.do("GET", "/api/v1/files/list?path=/", nil), 200)
	// A new sign-in on the app works.
	app2 := e.appClient()
	must(t, app2.signin("dan", pw), 200)
	must(t, app2.do("GET", "/api/v1/auth/me", nil), 200)

	// The person's own wipe: this browser goes too.
	b2 := e.client()
	must(t, b2.signin("dan", pw), 200)
	must(t, b2.do("POST", "/api/v1/me/wipe", nil), 200)
	must(t, b2.do("GET", "/api/v1/files/list?path=/", nil), 401)
	if r := app2.do("GET", "/api/v1/auth/me", nil); r.code() != "device_wiped" {
		t.Fatalf("the app after the person's wipe: %d %s", r.status, r.raw)
	}
	must(t, b.do("POST", "/api/v1/admin/users/"+itoa(dan.ID)+"/wipe", nil), 401)
	n := 0
	for _, en := range must(t, admin.do("GET", "/api/v1/admin/audit?prefix=security.", nil), 200).body["entries"].([]any) {
		if en.(map[string]any)["action"] == audit.DevicesWiped {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("wipes audited: %d", n)
	}
}
