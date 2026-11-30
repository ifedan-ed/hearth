package httpapi_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"hearth/internal/audit"
)

// feedSince reads a mount's feed from cursor to more: false, holding the
// page to the contract's order (6.3: ascending seq across upserts,
// markers and policy items), and gives the changes and the new cursor.
func feedSince(t *testing.T, d *syncClient, mount, cursor string) ([]map[string]any, string) {
	t.Helper()
	var out []map[string]any
	var last float64 = -1
	for {
		r := must(t, d.do("GET", "/api/v1/sync/changes?mount="+mount+"&cursor="+cursor, nil), 200)
		for _, x := range r.body["changes"].([]any) {
			ch := x.(map[string]any)
			var seq float64
			for _, kind := range []string{"upsert", "gone", "policy"} {
				if v, ok := ch[kind].(map[string]any); ok {
					seq = v["seq"].(float64)
				}
			}
			if seq < last {
				t.Fatalf("out of order: %v after seq %v in %s", ch, last, r.raw)
			}
			last = seq
			out = append(out, ch)
		}
		cursor = r.body["cursor"].(string)
		if r.body["more"] == false {
			return out, cursor
		}
	}
}

// policyItems is the e2ee values of the policy items among changes.
func policyItems(changes []map[string]any) []string {
	var out []string
	for _, ch := range changes {
		if p, ok := ch["policy"].(map[string]any); ok {
			if len(p) != 2 || p["seq"] == nil {
				return append(out, "malformed")
			}
			out = append(out, p["e2ee"].(string))
		}
	}
	return out
}

// TestSyncPolicyEvents: whenever a person's effective encryption policy
// changes (a group's or everyone's policy set, loosened or removed; a
// group carrying one joined, left or deleted), their home mount's feed
// carries one policy item with the new value, numbered among the other
// changes in seq order, and nothing else; a change that leaves the value
// as it was (another field, another group, a laxer policy under a
// stricter one) carries none; other people's mounts on the same storage
// never carry it; the wait wakes on it; a refused folder made again after
// the item goes through (docs/sync-api.md 6.3, 6.6 rule 10, changelog (q)).
func TestSyncPolicyEvents(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	nurse := e.user("nurse", false, "user")
	clerk := e.user("clerk", false, "user")
	ward := groupID(t, e, "Ward 4")
	other := groupID(t, e, "Pharmacy")
	setGroups := func(id int64, gids ...int64) {
		t.Helper()
		if err := e.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, id, gids); err != nil {
			t.Fatal(err)
		}
	}
	setGroups(nurse.ID, ward)
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	c := e.client()
	must(t, c.signin("nurse", pw), 200)
	cl := e.client()
	must(t, cl.signin("clerk", pw), 200)
	rules := func(e2ee string) map[string]any {
		return map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "e2ee": e2ee}
	}

	// The clerk holds a share of the nurse's: the same storage as her
	// home, another person's mount.
	must(t, c.do("POST", "/api/v1/files/folder", map[string]any{"path": "/Shared", "e2ee": false}), 201)
	sh := must(t, c.do("POST", "/api/v1/shares", map[string]any{"path": "/Shared", "type": "user", "withId": clerk.ID, "permissions": 31}), 201)
	must(t, cl.do("POST", "/api/v1/shares/"+itoa(int64(sh.body["id"].(float64)))+"/place", nil), 200)

	d := connectDevice(t, e, c, "Laptop")
	dc := connectDevice(t, e, cl, "Desk")
	tree := must(t, d.do("GET", "/api/v1/sync/tree?mount=home", nil), 200)
	cur, root := tree.body["cursor"].(string), tree.body["root"].(string)
	ctree := must(t, dc.do("GET", "/api/v1/sync/tree?mount=home", nil), 200)
	ccur := ctree.body["cursor"].(string)
	shareMount := ""
	for _, m := range must(t, dc.do("GET", "/api/v1/sync/mounts", nil), 200).body["mounts"].([]any) {
		if mm := m.(map[string]any); mm["kind"] == "share" {
			shareMount = mm["id"].(string)
		}
	}
	if shareMount == "" {
		t.Fatal("the clerk has no share mount")
	}
	scur := must(t, dc.do("GET", "/api/v1/sync/tree?mount="+shareMount, nil), 200).body["cursor"].(string)

	// expect reads the nurse's (and the clerk's) home feed on and checks
	// the policy items it carries.
	expect := func(step string, want ...string) {
		t.Helper()
		var got []map[string]any
		got, cur = feedSince(t, d, "home", cur)
		if p := policyItems(got); !slices.Equal(p, want) {
			t.Fatalf("%s: the nurse's policy items %v, want %v (%v)", step, p, want, got)
		}
	}
	expectClerk := func(step string, want ...string) {
		t.Helper()
		var got []map[string]any
		got, ccur = feedSince(t, dc, "home", ccur)
		if p := policyItems(got); !slices.Equal(p, want) {
			t.Fatalf("%s: the clerk's policy items %v, want %v", step, p, want)
		}
	}

	// Set: the group requires it. The wait on home wakes for the item.
	mtag := must(t, d.do("GET", "/api/v1/sync/mounts", nil), 200).body["mountsTag"]
	woke := make(chan resp, 1)
	go func() {
		woke <- d.do("POST", "/api/v1/sync/wait", map[string]any{"cursors": map[string]string{"home": cur}, "mountsTag": mtag, "wait": 20})
	}()
	time.Sleep(300 * time.Millisecond)
	setPolicy(t, admin, ward, rules("required"))
	select {
	case r := <-woke:
		if ch := r.body["changed"].([]any); len(ch) != 1 || ch[0] != "home" {
			t.Fatalf("wait: %s", r.raw)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the wait slept through a policy item")
	}
	expect("required set", "required")
	expectClerk("someone else's group")
	if r := d.do("POST", "/api/v1/sync/folders", map[string]string{"parent": root, "name": "Refused"}); r.status != 403 || r.code() != "e2ee_required" {
		t.Fatalf("plain top folder under required: %d %s", r.status, r.raw)
	}

	// Unrelated: another field of the same policy, a policy of a group
	// she is not in, a laxer everyone's under her group's required.
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "e2ee": "required", "auditReads": true})
	setPolicy(t, admin, other, rules("required"))
	setPolicy(t, admin, 0, rules("default"))
	expect("unrelated changes")
	expectClerk("everyone's default", "default")
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/"+itoa(other), nil), 204)
	expect("another group's policy removed")

	// Seq order: a file before and after the item come around it.
	must(t, c.putBytes("/before.txt", []byte("a")), 200)
	setPolicy(t, admin, ward, rules("default"))
	must(t, c.putBytes("/after.txt", []byte("b")), 200)
	got, next := feedSince(t, d, "home", cur)
	cur = next
	var order []string
	for _, ch := range got {
		switch {
		case ch["policy"] != nil:
			order = append(order, "policy:"+ch["policy"].(map[string]any)["e2ee"].(string))
		case ch["upsert"] != nil:
			order = append(order, ch["upsert"].(map[string]any)["name"].(string))
		}
	}
	if !slices.Equal(order, []string{"before.txt", "policy:default", "after.txt"}) {
		t.Fatalf("loosened: the feed's order %v", order)
	}
	// Loosened: the refused folder, sent again once, is made.
	must(t, d.do("POST", "/api/v1/sync/folders", map[string]string{"parent": root, "name": "Refused"}), 201)
	expect("the folder made")

	// Removed: the group's goes; everyone's default is what covers her.
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/"+itoa(ward), nil), 204)
	expect("group's default removed under everyone's default")
	must(t, admin.do("DELETE", "/api/v1/admin/security/policies/0", nil), 204)
	expect("everyone's removed", "off")
	expectClerk("everyone's removed", "off")

	// Joining and leaving a group that carries a policy.
	setPolicy(t, admin, ward, rules("required"))
	expect("required again", "required")
	setGroups(nurse.ID)
	expect("left the group", "off")
	setGroups(nurse.ID, other)
	expect("joined a group with no policy")
	setGroups(nurse.ID, other, ward)
	expect("joined the group", "required")

	// A group deleted takes its policy with it.
	if err := e.app.Users.DeleteGroup(ctx, audit.Actor{Name: "test"}, ward); err != nil {
		t.Fatal(err)
	}
	expect("group deleted", "off")
	expectClerk("not her group")

	// The share of her storage never carried an item.
	got, _ = feedSince(t, dc, shareMount, scur)
	if p := policyItems(got); len(p) != 0 {
		t.Fatalf("a share's mount carries policy items: %v", p)
	}
	hello := must(t, (&syncClient{e: e, noVersion: true}).do("GET", "/api/v1/sync/hello", nil), 200)
	found := false
	for _, f := range hello.body["features"].([]any) {
		found = found || f == "policy-events"
	}
	if !found {
		t.Fatalf("hello does not list policy-events: %s", hello.raw)
	}
}
