package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/audit"
	"hearth/internal/httpapi"
)

// TestRemotePeopleAreNoAccounts: a person of another server (kind
// 'remote', migration 00297) is somebody in Talk's chats only. Every
// address of the API that lists, searches or opens something is asked,
// by an administrator and by a member, for their name and with their id,
// and none names them; an account of the same kind of name shows that the
// walk would have found them. Nothing an administrator does to an account
// works on them, and nobody signs in as them.
func TestRemotePeopleAreNoAccounts(t *testing.T) {
	e := newEnv(t)
	e.user("ada", true, "user")
	e.user("bo", false, "user")
	yara := e.user("yara", false, "user")
	e.setProfile("yara", "Yaraqqa Here", "yara@example.org")
	var remote int64
	if err := e.app.Pool.QueryRow(context.Background(), `INSERT INTO users (username, display_name, password_hash, kind, webauthn_handle, disabled_at)
		VALUES ('@zofiaqqa@cloud.example.org', 'Zofiaqqa Elsewhere', '!none', 'remote', decode(repeat('ab', 32), 'hex'), now()) RETURNING id`).Scan(&remote); err != nil {
		t.Fatal(err)
	}

	ops := operations(httpapi.Document())
	walk := func(c *client, word string, id int64) (found []string, asked int) {
		for k, op := range ops {
			method, path, _ := strings.Cut(k, " ")
			access, _ := op.Extensions["x-access"].(string)
			if method != "GET" || slices.Contains(contractSkip, access) || strings.HasPrefix(path, "/scim/") {
				continue
			}
			if r := op.Responses["200"]; r != nil && r.Content["text/event-stream"] != nil {
				continue
			}
			url := httpapi.Prefix + pathParam.ReplaceAllString(path, itoa(id))
			sep := "?"
			for _, p := range op.Parameters {
				if p.In != "query" {
					continue
				}
				v := word
				if s := p.Schema; s != nil && (s.Type == huma.TypeInteger || s.Type == huma.TypeNumber) {
					v = itoa(id)
				} else if !p.Required && p.Name != "q" {
					continue
				}
				url += sep + p.Name + "=" + q(v)
				sep = "&"
			}
			r := c.do(method, url, nil)
			asked++
			// The word itself may come back as what was searched for.
			if strings.Contains(string(r.raw), word+" ") || strings.Contains(string(r.raw), word+"@") {
				found = append(found, k)
			}
		}
		slices.Sort(found)
		return found, asked
	}
	for _, name := range []string{"ada", "bo"} {
		c := e.client()
		c.hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		must(t, c.signin(name, pw), 200)
		found, asked := walk(c, "Zofiaqqa", remote)
		if len(found) > 0 {
			t.Errorf("%s is told of a person of another server by %v", name, found)
		}
		same, _ := walk(c, "Yaraqqa", yara.ID)
		if asked < 200 || !slices.Contains(same, "GET /shares/recipients") {
			t.Errorf("%s: %d addresses asked, an account found by %v only", name, asked, same)
		}
		t.Logf("%s: %d addresses asked, the account found by %v", name, asked, same)
	}

	ada := e.client()
	must(t, ada.signin("ada", pw), 200)
	if n := must(t, ada.do("GET", "/api/v1/admin/users", nil), 200).body["total"].(float64); n != 3 {
		t.Errorf("%v accounts counted", n)
	}
	at := "/api/v1/admin/users/" + itoa(remote)
	for what, r := range map[string]resp{
		"enabled":        ada.do("PATCH", at, map[string]any{"disabled": false}),
		"given a quota":  ada.do("PATCH", at, map[string]any{"quota": 1 << 30}),
		"put in groups":  ada.do("PATCH", at, map[string]any{"groupIds": []int64{1}}),
		"given password": ada.do("POST", at+"/password", map[string]any{"password": pw}),
		"deleted":        ada.do("DELETE", at, nil),
	} {
		if r.status != 404 {
			t.Errorf("%s: %d %s", what, r.status, r.raw)
		}
	}
	for _, login := range []string{"@zofiaqqa@cloud.example.org", "zofiaqqa@cloud.example.org"} {
		if r := e.client().signin(login, pw); r.status != 401 {
			t.Errorf("sign-in as %s: %d", login, r.status)
		}
	}
}

// TestServerOfAnAddress: an address typed in full is on another server only
// when that server says so; one that speaks no Open Cloud Mesh is asked
// once, and remembered.
func TestServerOfAnAddress(t *testing.T) {
	here, there, admins := twoServers(t)
	bo := here.user("bo", false, "user")
	c := here.client()
	must(t, c.signin("bo", pw), 200)
	var asked atomic.Int32
	mail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		http.Error(w, "<html>", http.StatusNotFound)
	}))
	t.Cleanup(mail.Close)
	is := func(address string) bool {
		t.Helper()
		return must(t, c.do("GET", "/api/v1/shares/recipients/server?address="+q(address), nil), 200).body["there"].(bool)
	}
	if !is("ana@" + there.base) {
		t.Error("another Hearth is not found")
	}
	for _, address := range []string{"ana@" + mail.URL, "ana@" + mail.URL, "ana@" + here.base, "ana", "ana@", ""} {
		if is(address) {
			t.Errorf("%q is taken for one on another server", address)
		}
	}
	if n := asked.Load(); n != 2 { // the two places a server may describe itself at
		t.Errorf("asked %d times", n)
	}
	ward := groupID(t, here, "Ward")
	if err := here.app.Users.SetGroups(context.Background(), audit.Actor{Name: "test"}, bo.ID, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	setPolicy(t, admins[0], ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "noFederation": true})
	if is("ana@" + there.base) {
		t.Error("found for somebody who may not share with other servers")
	}
}
