package httpapi_test

import (
	"fmt"
	"testing"
)

// The Hearth app hands Hearth Talk a sign-in on the same device
// (internal/auth handoff.go): only an app's own session makes a code; the
// code works once, from an app; Talk gets a session of its own, listed as
// handed off; signing Talk out leaves Hearth signed in; signing Hearth out,
// or ending its session from the sessions list, ends Talk's too; every
// step is in the audit log.
func TestAppHandoff(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	hearth := e.appClient()
	must(t, hearth.signin("dan", pw), 200)
	browser := e.client()
	must(t, browser.signin("dan", pw), 200)
	ask := map[string]string{"client": "talk", "deviceName": "Dan's phone", "platform": "ios"}

	// A browser makes no code; an unknown app is refused.
	if r := must(t, browser.do("POST", "/api/v1/auth/app-handoff", ask), 403); r.code() != "app_only" {
		t.Fatal(r.code())
	}
	must(t, hearth.do("POST", "/api/v1/auth/app-handoff", map[string]string{"client": "mail", "deviceName": "x", "platform": "ios"}), 422)

	r := must(t, hearth.do("POST", "/api/v1/auth/app-handoff", ask), 201)
	code := r.body["code"].(string)
	if r.body["expiresIn"] != 60.0 || len(code) < 40 {
		t.Fatalf("code: %v", r.body)
	}
	// A browser cannot exchange it (and does not spend it).
	must(t, browser.do("POST", "/api/v1/auth/app-handoff/exchange", map[string]string{"code": code}), 403)
	talk := e.appClient()
	got := must(t, talk.do("POST", "/api/v1/auth/app-handoff/exchange", map[string]string{"code": code}), 200).body
	if got["token"] == nil || got["token"] == hearth.bearer || got["user"].(map[string]any)["username"] != "dan" {
		t.Fatalf("exchange: %v", got)
	}
	must(t, talk.do("GET", "/api/v1/auth/me", nil), 200)
	// Once only.
	if r := must(t, e.appClient().do("POST", "/api/v1/auth/app-handoff/exchange", map[string]string{"code": code}), 401); r.code() != "handoff_refused" {
		t.Fatal(r.code())
	}
	// A handed-off session hands nothing on.
	must(t, talk.do("POST", "/api/v1/auth/app-handoff", ask), 403)

	// Talk's own row in the sessions list, marked as handed off.
	list := must(t, browser.do("GET", "/api/v1/me/security", nil), 200).body["sessions"].([]any)
	var row map[string]any
	for _, x := range list {
		if m := x.(map[string]any); m["client"] == "talk" {
			row = m
		}
	}
	if row == nil || row["app"] != true || row["device"] != "Dan's phone" || row["from"] == "" || row["from"] == nil {
		t.Fatalf("sessions: %v", list)
	}

	// Talk's sign-out ends Talk's alone.
	must(t, talk.do("POST", "/api/v1/auth/signout", nil), 204)
	must(t, talk.do("GET", "/api/v1/auth/me", nil), 401)
	must(t, hearth.do("GET", "/api/v1/auth/me", nil), 200)

	// Hearth's sign-out ends Talk's: Talk hears 401 unauthorized.
	talk = e.appClient()
	code = must(t, hearth.do("POST", "/api/v1/auth/app-handoff", ask), 201).body["code"].(string)
	must(t, talk.do("POST", "/api/v1/auth/app-handoff/exchange", map[string]string{"code": code}), 200)
	must(t, hearth.do("POST", "/api/v1/auth/signout", nil), 204)
	if r := must(t, talk.do("GET", "/api/v1/auth/me", nil), 401); r.code() != "unauthorized" {
		t.Fatal(r.code())
	}

	// Ending the Hearth app's session from the sessions list ends Talk's.
	hearth = e.appClient()
	must(t, hearth.signin("dan", pw), 200)
	talk = e.appClient()
	code = must(t, hearth.do("POST", "/api/v1/auth/app-handoff", ask), 201).body["code"].(string)
	must(t, talk.do("POST", "/api/v1/auth/app-handoff/exchange", map[string]string{"code": code}), 200)
	list = must(t, browser.do("GET", "/api/v1/me/security", nil), 200).body["sessions"].([]any)
	for _, x := range list {
		if m := x.(map[string]any); m["app"] == true && m["client"] == nil {
			must(t, browser.do("DELETE", fmt.Sprintf("/api/v1/me/sessions/%s", m["id"]), nil), 204)
		}
	}
	must(t, talk.do("GET", "/api/v1/auth/me", nil), 401)

	// The audit log has each code made and each sign-in with one.
	var made, used int
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE action = 'signin.app_handoff'),
		count(*) FILTER (WHERE action = 'signin.app_from_handoff') FROM audit_log`).Scan(&made, &used)
	if made != 3 || used != 3 {
		t.Fatalf("audit: %d made, %d used", made, used)
	}
}
