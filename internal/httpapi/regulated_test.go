package httpapi_test

import (
	"testing"
)

// TestRegulatedPreset: the preset fills everyone's policy with the strict
// values, keeps what it does not set (the mail policy), sets the ways
// that count and the audit's six years, says what it set, and every value
// stays editable afterwards.
func TestRegulatedPreset(t *testing.T) {
	e := newEnv(t)
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	setPolicy(t, admin, 0, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "mailMode": "organisation"})
	lines := must(t, admin.do("GET", "/api/v1/admin/security/regulated", nil), 200).body["lines"].([]any)
	if len(lines) < 5 {
		t.Fatalf("lines: %v", lines)
	}
	must(t, admin.do("POST", "/api/v1/admin/security/regulated", nil), 200)
	sec := must(t, admin.do("GET", "/api/v1/admin/security", nil), 200)
	p := sec.body["policies"].([]any)[0].(map[string]any)
	for k, want := range map[string]any{"twoFactor": true, "graceSignins": 3.0, "idleMinutes": 15.0, "maxHours": 12.0, "e2ee": "default",
		"linkPassword": true, "linkDays": 30.0, "noGuests": true, "noFederation": true, "auditReads": true, "noWebSearch": true, "mailMode": "organisation"} {
		if p[k] != want {
			t.Errorf("%s = %v, want %v", k, p[k], want)
		}
	}
	if m := sec.body["methods"].([]any); len(m) != 2 || m[0] != "totp" || m[1] != "passkey" {
		t.Fatalf("ways: %v", m)
	}
	if r := must(t, admin.do("GET", "/api/v1/admin/audit/settings", nil), 200); r.body["keepDays"] != float64(6*365) {
		t.Fatalf("kept: %s", r.raw)
	}
	// Editable afterwards: a field changed stays changed.
	p["idleMinutes"] = 30
	delete(p, "groupId")
	delete(p, "groupName")
	delete(p, "updatedAt")
	delete(p, "plainFolders")
	delete(p, "linksStopped")
	setPolicy(t, admin, 0, p)
	if q := must(t, admin.do("GET", "/api/v1/admin/security", nil), 200).body["policies"].([]any)[0].(map[string]any); q["idleMinutes"] != 30.0 || q["auditReads"] != true {
		t.Fatalf("edited: %v", q)
	}
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/0", nil), 204)
}
