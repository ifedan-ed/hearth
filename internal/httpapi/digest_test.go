package httpapi_test

import (
	"testing"
)

// The weekly summary's settings: admins only, changes need a fresh
// password, bad values refused, and a preview without mail set up says
// so rather than failing silently.
func TestDigestSettings(t *testing.T) {
	e := newEnv(t)
	e.user("root", true, "user")
	e.user("ada", false, "user")
	admin, ada := e.client(), e.client()
	must(t, admin.signin("root", pw), 200)
	must(t, ada.signin("ada", pw), 200)

	v := must(t, admin.do("GET", "/api/v1/admin/digest", nil), 200).body
	set := v["settings"].(map[string]any)
	if set["enabled"] != true || set["weekday"] != float64(1) || set["hour"] != float64(8) || set["timeZone"] != "UTC" || set["sendTo"] != "admins" ||
		v["mailEnabled"] != false || v["nextRun"] == nil {
		t.Fatalf("defaults %v", v)
	}
	must(t, ada.do("GET", "/api/v1/admin/digest", nil), 403)
	body := map[string]any{"enabled": true, "weekday": 5, "hour": 18, "timeZone": "Europe/Berlin", "sendTo": "addresses", "addresses": []string{"ops@example.org"}}
	must(t, ada.do("PUT", "/api/v1/admin/digest", body), 403)
	v = must(t, admin.do("PUT", "/api/v1/admin/digest", body), 200).body
	if v["recipients"].([]any)[0] != "ops@example.org" {
		t.Fatalf("saved %v", v)
	}
	body["timeZone"] = "Nowhere/City"
	must(t, admin.do("PUT", "/api/v1/admin/digest", body), 400)
	body["timeZone"], body["addresses"] = "UTC", []string{}
	must(t, admin.do("PUT", "/api/v1/admin/digest", body), 400)

	must(t, ada.do("POST", "/api/v1/admin/digest/preview", nil), 403)
	if r := must(t, admin.do("POST", "/api/v1/admin/digest/preview", nil), 503); r.code() != "mail_off" {
		t.Fatalf("preview without mail: %v", r.body)
	}
}
