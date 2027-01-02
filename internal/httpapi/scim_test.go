package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/scim"
	"hearth/internal/users"
)

// scimClient speaks SCIM with the directory's token.
type scimClient struct {
	e     *env
	token string
}

func (c scimClient) do(t *testing.T, method, path string, body any) resp {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.e.base+"/api/v1/scim/v2"+path, rd)
	req.Header.Set("Content-Type", "application/scim+json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := resp{status: res.StatusCode, header: res.Header, raw: raw}
	_ = json.Unmarshal(raw, &out.body)
	return out
}

// TestSCIM: a directory with the token makes, finds, changes, switches
// off and removes accounts, adopts a member's account by its address but
// never an admin's, and makes groups and moves members in and out, in
// the shapes Entra and Okta send (Entra's "False" as text, attributes as
// keys, members by a filter); a wrong token or provisioning switched off
// is refused in SCIM's error shape.
func TestSCIM(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	if _, err := e.app.Users.Create(ctx, audit.Actor{Name: "test"}, users.NewUser{Username: "bob", Email: "bob@hospital.org", Password: pw}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Users.Create(ctx, audit.Actor{Name: "test"}, users.NewUser{Username: "root2", Email: "root@hospital.org", Password: pw, IsAdmin: true}); err != nil {
		t.Fatal(err)
	}
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	dir := scimClient{e: e, token: "hscim_wrong"}
	// Off: refused, in SCIM's shape.
	if r := dir.do(t, "GET", "/Users", nil); r.status != 401 || r.body["schemas"] == nil {
		t.Fatalf("off: %d %s", r.status, r.raw)
	}
	must(t, admin.do("PUT", "/api/v1/admin/scim", map[string]any{"enabled": true}), 204)
	tok := must(t, admin.do("POST", "/api/v1/admin/scim/token", nil), 200).body["token"].(string)
	if r := must(t, admin.do("GET", "/api/v1/admin/scim", nil), 200); r.body["hasToken"] != true || r.body["enabled"] != true {
		t.Fatalf("settings: %s", r.raw)
	}
	must(t, dir.do(t, "GET", "/Users", nil), 401)
	dir.token = tok
	must(t, dir.do(t, "GET", "/ServiceProviderConfig", nil), 200)

	ada := must(t, dir.do(t, "POST", "/Users", map[string]any{"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:User"},
		"userName": "ada@hospital.org", "externalId": "e-ada", "active": true, "name": map[string]any{"givenName": "Ada", "familyName": "Lovelace"},
		"emails": []any{map[string]any{"value": "ada@hospital.org", "type": "work", "primary": true}}}), 201)
	id := ada.body["id"].(string)
	if ada.body["displayName"] != "Ada Lovelace" || ada.body["active"] != true {
		t.Fatalf("made: %s", ada.raw)
	}
	if r := dir.do(t, "POST", "/Users", map[string]any{"userName": "ADA@hospital.org"}); r.status != 409 || r.body["scimType"] != "uniqueness" {
		t.Fatalf("again: %d %s", r.status, r.raw)
	}
	found := must(t, dir.do(t, "GET", "/Users?filter="+url.QueryEscape(`userName eq "ada@hospital.org"`), nil), 200)
	if found.body["totalResults"] != float64(1) {
		t.Fatalf("filter: %s", found.raw)
	}
	if r := must(t, dir.do(t, "GET", "/Users?filter="+url.QueryEscape(`externalId eq "nobody"`), nil), 200); r.body["totalResults"] != float64(0) {
		t.Fatalf("no match: %s", r.raw)
	}
	must(t, dir.do(t, "GET", "/Users?filter="+url.QueryEscape(`title co "x"`), nil), 400)

	// Entra's shapes: "False" as text, then attributes as keys.
	must(t, dir.do(t, "PATCH", "/Users/"+id, map[string]any{"Operations": []any{map[string]any{"op": "Replace", "path": "active", "value": "False"}}}), 200)
	if u := mustUser(t, e, "ada"); !u.Disabled {
		t.Fatal("not switched off")
	}
	r := must(t, dir.do(t, "PATCH", "/Users/"+id, map[string]any{"Operations": []any{map[string]any{"op": "replace",
		"value": map[string]any{"active": true, "name.givenName": "Adah", `emails[type eq "work"].value`: "adah@hospital.org"}}}}), 200)
	if r.body["active"] != true || r.body["displayName"] != "Adah Lovelace" {
		t.Fatalf("patched: %s", r.raw)
	}
	if u := mustUser(t, e, "ada"); u.Disabled || u.Email != "adah@hospital.org" {
		t.Fatalf("account: %+v", u)
	}

	// A member's account is adopted by its address; an admin's never.
	bob := must(t, dir.do(t, "POST", "/Users", map[string]any{"userName": "bob@hospital.org", "emails": []any{map[string]any{"value": "bob@hospital.org"}}}), 201)
	if bob.body["id"] != itoa(mustUser(t, e, "bob").ID) {
		t.Fatalf("not adopted: %s", bob.raw)
	}
	if r := dir.do(t, "POST", "/Users", map[string]any{"userName": "root@hospital.org", "emails": []any{map[string]any{"value": "root@hospital.org"}}}); r.status != 409 || r.body["scimType"] != "mutability" {
		t.Fatalf("an admin adopted: %d %s", r.status, r.raw)
	}

	// Groups.
	g := must(t, dir.do(t, "POST", "/Groups", map[string]any{"displayName": "Ward 4", "externalId": "g-4", "members": []any{map[string]any{"value": id}}}), 201)
	gid := g.body["id"].(string)
	if ms := g.body["members"].([]any); len(ms) != 1 {
		t.Fatalf("group: %s", g.raw)
	}
	must(t, dir.do(t, "PATCH", "/Groups/"+gid, map[string]any{"Operations": []any{map[string]any{"op": "Add", "path": "members",
		"value": []any{map[string]any{"value": bob.body["id"]}}}}}), 200)
	must(t, dir.do(t, "PATCH", "/Groups/"+gid, map[string]any{"Operations": []any{map[string]any{"op": "Remove", "path": `members[value eq "` + id + `"]`}}}), 200)
	g = must(t, dir.do(t, "GET", "/Groups/"+gid, nil), 200)
	if ms := g.body["members"].([]any); len(ms) != 1 || ms[0].(map[string]any)["value"] != bob.body["id"] {
		t.Fatalf("members: %s", g.raw)
	}
	if u := mustUser(t, e, "bob"); len(u.Groups) != 1 || u.Groups[0].Name != "Ward 4" {
		t.Fatalf("bob's groups: %+v", u.Groups)
	}
	must(t, dir.do(t, "PATCH", "/Groups/"+gid, map[string]any{"Operations": []any{map[string]any{"op": "replace", "path": "displayName", "value": "Ward Four"}}}), 200)
	if r := must(t, dir.do(t, "GET", "/Groups?filter="+url.QueryEscape(`displayName eq "Ward Four"`), nil), 200); r.body["totalResults"] != float64(1) {
		t.Fatalf("group filter: %s", r.raw)
	}

	// Removed from the directory: switched off and forgotten, kept here.
	must(t, dir.do(t, "DELETE", "/Users/"+id, nil), 204)
	must(t, dir.do(t, "GET", "/Users/"+id, nil), 404)
	if u := mustUser(t, e, "ada"); !u.Disabled {
		t.Fatal("deleted but not off")
	}
	must(t, dir.do(t, "DELETE", "/Groups/"+gid, nil), 204)
	must(t, dir.do(t, "GET", "/Groups/"+gid, nil), 404)

	// New token (admin/signin.md, "Provisioning accounts with SCIM"):
	// the new one works and the directory's old one stops at once.
	old := dir.token
	fresh := must(t, admin.do("POST", "/api/v1/admin/scim/token", nil), 200).body["token"].(string)
	if fresh == old {
		t.Fatal("the same token again")
	}
	must(t, dir.do(t, "GET", "/Users", nil), 401)
	dir.token = fresh
	must(t, dir.do(t, "GET", "/Users", nil), 200)

	// Switched off again: the token stops working.
	must(t, admin.do("PUT", "/api/v1/admin/scim", map[string]any{"enabled": false}), 204)
	must(t, dir.do(t, "GET", "/Users", nil), 401)
}

// TestSCIMGroupsSideBySide: changes of several groups sent together, as a
// directory does, all hold: none takes another's back.
func TestSCIMGroupsSideBySide(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	name := "ada"
	ada, err := e.app.SCIM.CreateUser(ctx, scim.UserChange{UserName: &name})
	if err != nil {
		t.Fatal(err)
	}
	var in, out []int64
	for i := range 6 {
		g, err := e.app.SCIM.CreateGroup(ctx, "In "+itoa(int64(i)), "", nil)
		if err != nil {
			t.Fatal(err)
		}
		in = append(in, g.ID)
		g, err = e.app.SCIM.CreateGroup(ctx, "Out "+itoa(int64(i)), "", nil)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, g.ID)
	}
	for range 5 {
		for i := range in {
			if err := errors.Join(e.app.SCIM.Members(ctx, in[i], nil, []int64{ada.ID}), e.app.SCIM.Members(ctx, out[i], []int64{ada.ID}, nil)); err != nil {
				t.Fatal(err)
			}
		}
		errs := make([]error, 2*len(in))
		var wg sync.WaitGroup
		for i := range in {
			wg.Add(2)
			go func() { defer wg.Done(); errs[2*i] = e.app.SCIM.Members(ctx, in[i], []int64{ada.ID}, nil) }()
			go func() { defer wg.Done(); errs[2*i+1] = e.app.SCIM.Members(ctx, out[i], nil, []int64{ada.ID}) }()
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		u := mustUser(t, e, "ada")
		if len(u.Groups) != len(in) {
			t.Fatalf("groups after changes side by side: %+v", u.Groups)
		}
		for _, g := range u.Groups {
			if !slices.Contains(in, g.ID) {
				t.Fatalf("a removed group came back: %+v", u.Groups)
			}
		}
	}
}

// TestSCIMOddRequests: a filter with an empty value finds nobody, a PATCH
// with an operation that is none is refused and changes nothing, and the
// whole name and the primary of several addresses are taken as sent.
func TestSCIMOddRequests(t *testing.T) {
	e := newEnv(t)
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, admin.do("PUT", "/api/v1/admin/scim", map[string]any{"enabled": true}), 204)
	dir := scimClient{e: e, token: must(t, admin.do("POST", "/api/v1/admin/scim/token", nil), 200).body["token"].(string)}
	ada := must(t, dir.do(t, "POST", "/Users", map[string]any{"userName": "ada", "displayName": "A"}), 201).body["id"].(string)
	group := must(t, dir.do(t, "POST", "/Groups", map[string]any{"displayName": "Ward 4", "members": []any{map[string]any{"value": ada}}}), 201).body["id"].(string)

	for _, path := range []string{"/Users?filter=" + url.QueryEscape(`externalId eq ""`), "/Users?filter=" + url.QueryEscape(`userName eq ""`),
		"/Groups?filter=" + url.QueryEscape(`displayName eq ""`), "/Groups?filter=" + url.QueryEscape(`externalId eq ""`)} {
		if r := must(t, dir.do(t, "GET", path, nil), 200); r.body["totalResults"] != float64(0) || len(r.body["Resources"].([]any)) != 0 {
			t.Fatalf("%s: %s", path, r.raw)
		}
	}
	op := func(op, path string, value any) map[string]any {
		return map[string]any{"Operations": []any{map[string]any{"op": op, "path": path, "value": value}}}
	}
	must(t, dir.do(t, "PATCH", "/Groups/"+group, op("ad", "members", []any{})), 400)
	if r := must(t, dir.do(t, "GET", "/Groups/"+group, nil), 200); len(r.body["members"].([]any)) != 1 {
		t.Fatalf("a misspelt operation emptied the group: %s", r.raw)
	}
	r := must(t, dir.do(t, "PATCH", "/Users/"+ada, op("replace", "name", map[string]any{"givenName": "Ada", "familyName": "Obi"})), 200)
	if r.body["displayName"] != "Ada Obi" {
		t.Fatalf("the whole name: %s", r.raw)
	}
	must(t, dir.do(t, "PATCH", "/Users/"+ada, op("replace", "emails", []any{map[string]any{"value": "home@hospital.org"},
		map[string]any{"value": "ada@hospital.org", "primary": true}})), 200)
	if u := mustUser(t, e, "ada"); u.Email != "ada@hospital.org" {
		t.Fatalf("address %s, not the primary one", u.Email)
	}
}

// TestSCIMLeavesAdminsAlone: an account the directory made and that is an
// admin's since cannot be switched off by the directory, nor given another
// address (a password reset would go there); the rest still syncs.
func TestSCIMLeavesAdminsAlone(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, admin.do("PUT", "/api/v1/admin/scim", map[string]any{"enabled": true}), 204)
	dir := scimClient{e: e, token: must(t, admin.do("POST", "/api/v1/admin/scim/token", nil), 200).body["token"].(string)}
	id := must(t, dir.do(t, "POST", "/Users", map[string]any{"userName": "ada@hospital.org", "displayName": "Ada",
		"emails": []any{map[string]any{"value": "ada@hospital.org"}}}), 201).body["id"].(string)
	if err := e.app.Users.SetAdmin(ctx, audit.Actor{Name: "test"}, mustUser(t, e, "ada").ID, true); err != nil {
		t.Fatal(err)
	}
	patch := func(path string, value any) resp {
		return dir.do(t, "PATCH", "/Users/"+id, map[string]any{"Operations": []any{map[string]any{"op": "replace", "path": path, "value": value}}})
	}
	if r := patch(`emails[type eq "work"].value`, "eve@elsewhere.org"); r.status != 409 || r.body["scimType"] != "mutability" {
		t.Errorf("another address: %d %s", r.status, r.raw)
	}
	if r := patch("active", false); r.status != 409 {
		t.Errorf("switched off: %d %s", r.status, r.raw)
	}
	if r := dir.do(t, "DELETE", "/Users/"+id, nil); r.status != 409 {
		t.Errorf("deleted: %d %s", r.status, r.raw)
	}
	if u := mustUser(t, e, "ada"); u.Disabled || u.Email != "ada@hospital.org" {
		t.Errorf("the admin's account: %+v", u)
	}
	if r := patch("displayName", "Ada Lovelace"); r.status != 200 || r.body["displayName"] != "Ada Lovelace" {
		t.Errorf("a name: %d %s", r.status, r.raw)
	}
	if r := patch("active", true); r.status != 200 {
		t.Errorf("nothing changed: %d %s", r.status, r.raw)
	}
}
