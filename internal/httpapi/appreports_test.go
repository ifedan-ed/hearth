package httpapi_test

import (
	"context"
	"strings"
	"testing"
)

// A native app's problem report: only the app's own session may send
// one, a request over 64 KiB is refused, admins list them newest first
// and delete them, and the purge takes those older than 30 days.
func TestAppReports(t *testing.T) {
	e := newEnv(t)
	e.user("root", true, "user")
	e.user("dan", false, "user")
	report := func(text string) map[string]any {
		return map[string]any{"platform": "ios", "version": "1.4.0", "build": 12, "device": "iPhone", "text": text}
	}

	// Signed out, and a browser's session, may not send one.
	must(t, e.client().do("POST", "/api/v1/apps/native/reports", report("x")), 401)
	b := e.client()
	must(t, b.signin("dan", pw), 200)
	if r := must(t, b.do("POST", "/api/v1/apps/native/reports", report("x")), 403); r.code() != "app_only" {
		t.Fatalf("browser: %s", r.raw)
	}

	a := e.appClient()
	must(t, a.signin("dan", pw), 200)
	// Over 64 KiB in all: 413 too_large, nothing stored.
	if r := must(t, a.do("POST", "/api/v1/apps/native/reports", report(strings.Repeat("x", 64<<10))), 413); r.code() != "too_large" {
		t.Fatalf("too large: %s", r.raw)
	}
	// What the table would refuse is refused first.
	for _, bad := range []map[string]any{
		{"platform": "windows", "version": "1", "build": 1, "device": "PC", "text": "x"},
		{"platform": "ios", "version": "1", "build": -1, "device": "iPhone", "text": "x"},
		{"platform": "ios", "version": " ", "build": 1, "device": "iPhone", "text": "x"},
		{"platform": "ios", "version": "1", "build": 1, "device": "iPhone", "text": ""},
	} {
		must(t, a.do("POST", "/api/v1/apps/native/reports", bad), 422)
	}

	first := must(t, a.do("POST", "/api/v1/apps/native/reports", report("Sync stopped\ncode: files.conflict")), 201).body["id"].(float64)
	second := map[string]any{"platform": "android", "version": "1.4.0", "build": 13, "device": "Pixel 8", "text": "Upload failed: 507"}
	secondID := must(t, a.do("POST", "/api/v1/apps/native/reports", second), 201).body["id"].(float64)

	// Admins only.
	must(t, b.do("GET", "/api/v1/admin/app-reports", nil), 403)
	admin := e.client()
	must(t, admin.signin("root", pw), 200)
	list := must(t, admin.do("GET", "/api/v1/admin/app-reports", nil), 200).body["reports"].([]any)
	if len(list) != 2 {
		t.Fatalf("reports: %v", list)
	}
	newest := list[0].(map[string]any)
	if newest["id"] != secondID || newest["platform"] != "android" || newest["build"] != 13.0 || newest["device"] != "Pixel 8" ||
		newest["text"] != "Upload failed: 507" || newest["username"] != "dan" || newest["at"] == "" {
		t.Fatalf("newest: %v", newest)
	}
	if older := list[1].(map[string]any); older["id"] != first || older["text"] != "Sync stopped\ncode: files.conflict" || older["version"] != "1.4.0" {
		t.Fatalf("older: %v", older)
	}

	// Delete one; a second delete finds nothing.
	must(t, admin.do("DELETE", "/api/v1/admin/app-reports/"+itoa(int64(secondID)), nil), 204)
	must(t, admin.do("DELETE", "/api/v1/admin/app-reports/"+itoa(int64(secondID)), nil), 404)

	// The purge takes what is older than 30 days and leaves the rest.
	ctx := context.Background()
	if _, err := e.app.Pool.Exec(ctx, `UPDATE app_reports SET created_at = now() - interval '31 days' WHERE id = $1`, int64(first)); err != nil {
		t.Fatal(err)
	}
	must(t, a.do("POST", "/api/v1/apps/native/reports", report("Fresh one")), 201)
	if n, err := e.app.AppReports.Purge(ctx); err != nil || n != 1 {
		t.Fatalf("purge: %d %v", n, err)
	}
	list = must(t, admin.do("GET", "/api/v1/admin/app-reports", nil), 200).body["reports"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["text"] != "Fresh one" {
		t.Fatalf("after the purge: %v", list)
	}
}
