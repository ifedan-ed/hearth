package httpapi_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/config"
)

// fetchSource reads a chosen file as the engine's server does: from the
// address alone.
func fetchSource(t *testing.T, u string) (int, string) {
	t.Helper()
	res, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// TestOfficeSources: the engine is given a list or a document of the
// person's own to fetch, at an address signed with its secret for that one
// file and a few minutes; it is refused for somebody else's file, a wrong
// kind and an end-to-end encrypted folder, and ends with the person's right.
func TestOfficeSources(t *testing.T) {
	o := newOfficeEnv(t, false, func(c *config.Config) { c.Office.JWTSecret = convertSecret })
	o.user("alice", false, "user")
	bob := o.user("bob", false, "user")
	greta := o.user("greta", false, "guest")
	al, bo, g := o.client(), o.client(), o.client()
	must(t, al.signin("alice", pw), 200)
	must(t, bo.signin("bob", pw), 200)
	must(t, g.signin("greta", pw), 200)
	ask := func(c *client, id int64, kind string, status int) resp {
		t.Helper()
		return must(t, c.do("POST", "/api/v1/office/sources", map[string]any{"fileId": id, "kind": kind}), status)
	}
	letter, list := upload(t, al, "/letter.docx", "letter"), upload(t, al, "/names.CSV", "Name\nAnn\n")
	other := upload(t, al, "/other.csv", "secret")

	r := ask(al, list, "spreadsheet", 200)
	u := r.body["url"].(string)
	claims := jwt.MapClaims{}
	if _, err := jwt.ParseWithClaims(r.body["token"].(string), claims, func(*jwt.Token) (any, error) { return []byte(convertSecret), nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired()); err != nil || claims["url"] != u || claims["fileType"] != "csv" || r.body["fileType"] != "csv" {
		t.Fatalf("the token does not sign the address: %v %v", err, claims)
	}
	if exp, _ := claims.GetExpirationTime(); time.Until(exp.Time) > 6*time.Minute {
		t.Fatalf("the address lives too long: %v", exp)
	}
	if status, body := fetchSource(t, u); status != 200 || body != "Name\nAnn\n" {
		t.Fatalf("the list: %d %q", status, body)
	}
	if status, _ := fetchSource(t, u[:len(u)-4]+"AAAA"); status != 401 {
		t.Fatalf("another key: %d", status)
	}
	// A list Excel saved in Windows letters comes as UTF-8, whole.
	ansi := upload(t, al, "/windows.csv", "Name\nJ\xfcrgen\n")
	if status, body := fetchSource(t, ask(al, ansi, "spreadsheet", 200).body["url"].(string)); status != 200 || body != "Name\nJürgen\n" {
		t.Fatalf("a list in Windows letters: %d %q", status, body)
	}
	ask(al, letter, "document", 200)
	ask(al, letter, "spreadsheet", 422)
	ask(al, list, "document", 422)

	// Bob has no right to it, then one, then none again before the fetch.
	ask(bo, list, "spreadsheet", 404)
	must(t, o.client().do("POST", "/api/v1/office/sources", map[string]any{"fileId": list, "kind": "spreadsheet"}), 401)
	sid := int64(must(t, al.do("POST", "/api/v1/shares", map[string]any{"path": "/names.CSV", "type": "user", "withId": bob.ID, "permissions": 1}), 201).body["id"].(float64))
	must(t, bo.do("POST", "/api/v1/shares/"+itoa(sid)+"/place", nil), 200)
	u = ask(bo, list, "spreadsheet", 200).body["url"].(string)
	ask(bo, other, "spreadsheet", 404)
	must(t, al.do("DELETE", "/api/v1/shares/"+itoa(sid), nil), 204)
	if status, body := fetchSource(t, u); status == 200 {
		t.Fatalf("read after the share ended: %q", body)
	}

	// A guest has no Files of their own to choose from.
	sid = int64(must(t, al.do("POST", "/api/v1/shares", map[string]any{"path": "/other.csv", "type": "user", "withId": greta.ID, "permissions": 1}), 201).body["id"].(float64))
	must(t, g.do("POST", "/api/v1/shares/"+itoa(sid)+"/place", nil), 200)
	ask(g, other, "spreadsheet", 403)

	// End-to-end encrypted: sealed to the server too.
	keys := newTestKeys(t)
	keys.register(t, al)
	folder := int64(must(t, al.do("POST", "/api/v1/files/folder", map[string]any{"path": "/Private"}), 201).body["id"].(float64))
	must(t, al.do("PUT", "/api/v1/crypt/folder", map[string]any{"path": "/Private", "mode": "e2ee", "envelope": keys.envelope(folder, 1)}), 200)
	sealed := upload(t, al, "/Private/"+strings.Repeat("0a", 16), "HRTH\x01\x01\x14\x00"+strings.Repeat("x", 4000))
	if r := ask(al, sealed, "spreadsheet", 422); r.code() != "sealed_file" {
		t.Fatalf("refusal: %v", r.body)
	}
}

// TestOfficeSourcesOffered: the editor has "From Hearth" for a list and for
// Compare where pictures have it and the engine takes signed addresses.
func TestOfficeSourcesOffered(t *testing.T) {
	for _, secret := range []string{"", convertSecret} {
		o := newOfficeEnv(t, false, func(c *config.Config) { c.Office.JWTSecret = secret })
		o.user("alice", false, "user")
		al := o.client()
		must(t, al.signin("alice", pw), 200)
		id := upload(t, al, "/letter.docx", "letter")
		for mode, want := range map[string]bool{"edit": secret != "", "view": false} {
			token, _ := o.open(t, al, id, mode)
			info := wantStatus(t, "CheckFileInfo", o.wopi(t, "GET", id, "", token, nil, nil), 200).json()
			if info["HearthFilePostMessage"] != want {
				t.Fatalf("secret %q, %s: %v, want %v", secret, mode, info["HearthFilePostMessage"], want)
			}
		}
		if secret == "" {
			must(t, al.do("POST", "/api/v1/office/sources", map[string]any{"fileId": id, "kind": "document"}), 403)
		}
	}
}
