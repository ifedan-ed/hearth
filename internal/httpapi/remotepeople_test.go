package httpapi_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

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
