package httpapi_test

import (
	"context"
	"strings"
	"testing"

	"hearth/internal/files"
)

// TestStorageQuotas: the default quota, group quotas and a person's own
// (internal/quota) through the admin API, and the effective one enforced
// and shown at every door: the files API, WebDAV, the sync feed's mounts,
// the person's storage view, and a share that counts against its owner.
func TestStorageQuotas(t *testing.T) {
	e := newEnv(t)
	e.user("root", true, "user")
	ana := e.user("ana", false, "user") // in Small and Big
	e.user("bob", false, "user")        // in no group: the default
	cat := e.user("cat", false, "user") // own quota, in Big
	dan := e.user("dan", false, "user") // own No limit
	admin := e.client()
	must(t, admin.signin("root", pw), 200)
	people := map[string]*client{}
	for _, n := range []string{"ana", "bob", "cat", "dan"} {
		people[n] = e.client()
		must(t, people[n].signin(n, pw), 200)
	}

	// Only admins set quotas.
	must(t, people["ana"].do("PUT", "/api/v1/admin/default-quota", map[string]any{"quota": 1}), 403)

	group := func(name string, quota int64) int64 {
		t.Helper()
		id := int64(must(t, admin.do("POST", "/api/v1/admin/groups", map[string]string{"name": name}), 201).body["id"].(float64))
		must(t, admin.do("PUT", "/api/v1/admin/groups/"+itoa(id)+"/quota", map[string]any{"quota": quota}), 204)
		return id
	}
	small, big := group("Small", 1000), group("Big", 2000)
	must(t, admin.do("PATCH", "/api/v1/admin/users/"+itoa(ana.ID), map[string]any{"groupIds": []int64{small, big}}), 200)
	must(t, admin.do("PATCH", "/api/v1/admin/users/"+itoa(cat.ID), map[string]any{"groupIds": []int64{big}, "quota": 100}), 200)
	d := must(t, admin.do("PATCH", "/api/v1/admin/users/"+itoa(dan.ID), map[string]any{"quota": -2}), 200)
	if d.body["quota"] != float64(-2) || d.body["effectiveQuota"].(map[string]any)["source"] != "own" {
		t.Fatalf("own no limit: %s", d.raw)
	}
	must(t, admin.do("PATCH", "/api/v1/admin/users/"+itoa(dan.ID), map[string]any{"quota": -3}), 422)
	must(t, admin.do("PUT", "/api/v1/admin/default-quota", map[string]any{"quota": 300}), 204)
	must(t, admin.do("PUT", "/api/v1/admin/groups/999999/quota", map[string]any{"quota": 1}), 404)

	// The admin list says what applies and where it comes from.
	list := must(t, admin.do("GET", "/api/v1/admin/users", nil), 200)
	if list.body["defaultQuota"] != float64(300) {
		t.Fatalf("default: %s", list.raw)
	}
	want := map[string]string{"ana": "2000 group Big", "bob": "300 default ", "cat": "100 own ", "dan": "-1 own ", "root": "300 default "}
	for _, raw := range list.body["users"].([]any) {
		u := raw.(map[string]any)
		q := u["effectiveQuota"].(map[string]any)
		g, _ := q["group"].(string)
		got := itoa(int64(q["limit"].(float64))) + " " + q["source"].(string) + " " + g
		if want[u["username"].(string)] != got {
			t.Errorf("%s: %s, want %s", u["username"], got, want[u["username"].(string)])
		}
	}
	// What cat would have without her own: Big's.
	c := must(t, admin.do("GET", "/api/v1/admin/users/"+itoa(cat.ID), nil), 200)
	if inh := c.body["inheritedQuota"].(map[string]any); inh["limit"] != float64(2000) || inh["group"] != "Big" {
		t.Fatalf("inherited: %s", c.raw)
	}
	// The groups list carries the quota.
	if g := string(must(t, admin.do("GET", "/api/v1/admin/groups", nil), 200).raw); !strings.Contains(g, `"name":"Big","members":2,"quota":2000`) {
		t.Fatalf("groups: %s", g)
	}

	blob := func(n int) string { return strings.Repeat("x", n) }
	// The files API: each person's effective quota.
	must(t, people["ana"].put("/a.bin", blob(1500)), 200) // Big's 2000, not Small's or the default
	if r := people["bob"].put("/b.bin", blob(400)); r.status != 507 {
		t.Fatalf("bob over the default: %d %s", r.status, r.raw)
	}
	must(t, people["bob"].put("/b.bin", blob(250)), 200)
	if r := people["cat"].put("/c.bin", blob(150)); r.status != 507 {
		t.Fatalf("cat over her own: %d %s", r.status, r.raw)
	}
	must(t, people["dan"].put("/d.bin", blob(5000)), 200) // own No limit

	// WebDAV: the same limit, and the same figures in PROPFIND.
	ap := must(t, people["bob"].do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "laptop"}), 200)
	dav := e.client()
	dav.origin, dav.basic = "", []string{"bob", ap.body["secret"].(string)}
	if res, b := dav.raw("PUT", "/remote.php/dav/files/bob/w.bin", strings.NewReader(blob(100)), nil); res.StatusCode != 507 {
		t.Fatalf("WebDAV over the default: %d %s", res.StatusCode, b)
	}
	res, b := dav.raw("PROPFIND", "/remote.php/dav/files/bob/", strings.NewReader(`<?xml version="1.0"?><d:propfind xmlns:d="DAV:"><d:prop><d:quota-available-bytes/></d:prop></d:propfind>`),
		map[string]string{"Depth": "0", "Content-Type": "application/xml"})
	if res.StatusCode != 207 || !strings.Contains(string(b), ">50<") {
		t.Fatalf("WebDAV quota-available-bytes: %d %s", res.StatusCode, b)
	}

	// The person's own views: the boot's quota and the Files list's.
	if q := must(t, people["bob"].do("GET", "/api/v1/auth/me", nil), 200).body["quota"].(map[string]any); q["limit"] != float64(300) || q["used"] != float64(250) {
		t.Fatalf("boot quota: %v", q)
	}
	if q := must(t, people["ana"].do("GET", "/api/v1/files/list?path=/", nil), 200).body["quota"].(map[string]any); q["limit"] != float64(2000) {
		t.Fatalf("files quota: %v", q)
	}

	// The sync feed's mounts.
	ctx := context.Background()
	sms, err := e.app.Files.SyncMounts(ctx, files.User{ID: ana.ID, Username: "ana"}, true)
	if err != nil {
		t.Fatal(err)
	}
	home := false
	for _, m := range sms {
		if m.ID == "home" {
			home = m.QuotaTotal == 2000 && m.QuotaUsed == 1500
		}
	}
	if !home {
		t.Fatalf("sync mounts: %+v", sms)
	}

	// A share counts against its owner's effective quota: dan writing
	// into ana's folder is held to Big's 2000, whatever his own.
	must(t, people["ana"].do("POST", "/api/v1/files/folder", map[string]string{"path": "/Team"}), 201)
	shareTo(t, people["ana"], map[string]any{"path": "/Team", "type": "user", "withId": dan.ID, "permissions": 15})
	if r := people["dan"].put("/Team/big.bin", blob(600)); r.status != 507 {
		t.Fatalf("share over its owner's group quota: %d %s", r.status, r.raw)
	}
	must(t, people["dan"].put("/Team/ok.bin", blob(400)), 200)

	// A group's quota taken away: ana falls back to Small's, then the
	// default; changes apply at once.
	must(t, admin.do("PUT", "/api/v1/admin/groups/"+itoa(big)+"/quota", map[string]any{"quota": -1}), 204)
	if r := people["ana"].put("/more.bin", blob(10)); r.status != 507 {
		t.Fatalf("ana under Small's 1000 with 1900 used: %d %s", r.status, r.raw)
	}
	a := must(t, admin.do("GET", "/api/v1/admin/users/"+itoa(ana.ID), nil), 200).body["effectiveQuota"].(map[string]any)
	if a["limit"] != float64(1000) || a["group"] != "Small" {
		t.Fatalf("after Big's quota went: %v", a)
	}
	// Her own quota wins over everything; giving it up follows the groups again.
	must(t, admin.do("PATCH", "/api/v1/admin/users/"+itoa(ana.ID), map[string]any{"quota": 5000}), 200)
	must(t, people["ana"].put("/more.bin", blob(10)), 200)
	a = must(t, admin.do("PATCH", "/api/v1/admin/users/"+itoa(ana.ID), map[string]any{"quota": -1}), 200).body
	if a["quota"] != float64(-1) || a["effectiveQuota"].(map[string]any)["group"] != "Small" {
		t.Fatalf("own quota cleared: %v", a)
	}
	// No default: bob has no limit again.
	must(t, admin.do("PUT", "/api/v1/admin/default-quota", map[string]any{"quota": -1}), 204)
	must(t, people["bob"].put("/b2.bin", blob(1000)), 200)

	// Each change is in the audit log.
	log := string(must(t, admin.do("GET", "/api/v1/admin/audit?prefix=admin.", nil), 200).raw)
	for _, action := range []string{"admin.default_quota_changed", "admin.group_quota_changed", "admin.user_quota_changed"} {
		if !strings.Contains(log, action) {
			t.Errorf("audit lacks %s", action)
		}
	}
}
