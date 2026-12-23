package httpapi_test

import (
	"bytes"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"hearth/internal/savedpages/archivebox/standin"
)

const savedAPI = "/api/v1/saved-pages"

// titles are a list's titles, in order.
func titles(r resp) []string {
	out := []string{}
	items, _ := r.body["items"].([]any)
	for _, it := range items {
		out = append(out, it.(map[string]any)["title"].(string))
	}
	return out
}

const savedArchive = "https://archive.example.org"

// savedEnv is a Hearth whose administrators offer the stand-in, with ada
// connected to it and ben not.
func savedEnv(t *testing.T) (e *env, st *standin.Server, srv *httptest.Server, admin, ada, ben *client) {
	t.Helper()
	st = standin.New(standin.Options{Host: "archive.example.org", Video: []byte("0123456789")})
	srv = httptest.NewServer(st)
	t.Cleanup(srv.Close)
	e = newEnv(t)
	e.user("root", true, "user")
	e.user("ada", false, "user")
	e.user("ben", false, "user")
	admin, ada, ben = e.client(), e.client(), e.client()
	must(t, admin.signin("root", pw), 200)
	must(t, ada.signin("ada", pw), 200)
	must(t, ben.signin("ben", pw), 200)
	must(t, admin.do("PUT", "/api/v1/admin/saved-pages", map[string]any{"url": "https://Archive.example.org/", "serverUrl": srv.URL}), 200)
	must(t, ada.do("PUT", savedAPI+"/connection", map[string]string{"url": savedArchive, "key": standin.Key}), 200)
	return e, st, srv, admin, ada, ben
}

// idOfPage is a page's id by its title.
func idOfPage(t *testing.T, c *client, title string) string {
	t.Helper()
	r := must(t, c.do("GET", savedAPI+"?q="+url.QueryEscape(title), nil), 200)
	for _, it := range r.body["items"].([]any) {
		if m := it.(map[string]any); m["title"] == title {
			return m["id"].(string)
		}
	}
	t.Fatalf("no page %q: %s", title, r.raw)
	return ""
}

// TestSavedPagesConnection: each person connects with their own key, and
// nobody without one sees anything; only the administrators' address may
// be private; a key stays with the place it was given for.
func TestSavedPagesConnection(t *testing.T) {
	e, st, srv, admin, ada, ben := savedEnv(t)
	garden := idOfPage(t, ada, standin.Garden)
	routes := []string{"", "?q=garden", "/inside?q=garden", "/tags", "/" + garden, "/" + garden + "/text", "/" + garden + "/saved/page", "/" + garden + "/media/0"}
	refused := func(who string, c *client, code string, status int) {
		t.Helper()
		st.Requests()
		for _, p := range routes {
			if r := c.do("GET", savedAPI+p, nil); r.status != status || r.code() != code {
				t.Fatalf("%s, %s: %d %s", who, p, r.status, r.raw)
			}
		}
		if r := c.do("POST", savedAPI, map[string]string{"url": "https://example.org/x"}); r.status != status {
			t.Fatalf("%s adds: %d %s", who, r.status, r.raw)
		}
		if l := st.Requests(); len(l) != 0 {
			t.Fatalf("%s: the archive was asked %v", who, l)
		}
	}
	for who, c := range map[string]*client{"someone not connected": ben, "an administrator not connected": admin} {
		refused(who, c, "saved_pages_not_connected", 404)
		if must(t, c.do("GET", "/api/v1/auth/me", nil), 200).body["savedPages"] == true {
			t.Fatalf("%s is offered Saved pages", who)
		}
	}
	if must(t, ada.do("GET", "/api/v1/auth/me", nil), 200).body["savedPages"] != true {
		t.Fatal("the person connected is not offered Saved pages")
	}
	must(t, e.client().do("GET", savedAPI, nil), 401)
	must(t, ben.do("GET", "/api/v1/admin/saved-pages", nil), 403)
	must(t, ben.do("PUT", "/api/v1/admin/saved-pages", map[string]string{"url": "https://x.example"}), 403)
	e.user("gail", false, "guest")
	gail := e.client()
	must(t, gail.signin("gail", pw), 200)
	must(t, gail.do("PUT", savedAPI+"/connection", map[string]string{"url": savedArchive, "key": standin.Key}), 403)

	// The offered address is filled in for others; nothing of ada's is.
	if b := must(t, ben.do("GET", savedAPI+"/connection", nil), 200).body; b["connected"] != false || b["offeredUrl"] != savedArchive || b["url"] != "" {
		t.Fatalf("ben's settings: %v", b)
	}
	// A private address a person types is refused, whatever is there.
	if r := ben.do("PUT", savedAPI+"/connection", map[string]string{"url": strings.Replace(srv.URL, "http://", "https://", 1), "key": standin.Key}); r.status != 502 || r.code() != "saved_pages_private" {
		t.Fatalf("a private address typed by a person: %d %s", r.status, r.raw)
	}
	// Plain HTTP is refused before anything is sent: the key would be read
	// on the way.
	st.Requests()
	for _, plain := range []string{srv.URL, "http://archive.example.com", "HTTP://archive.example.org"} {
		if r := ben.do("PUT", savedAPI+"/connection", map[string]string{"url": plain, "key": standin.Key}); r.status != 422 || r.code() != "saved_pages_https" {
			t.Fatalf("a plain address typed by a person, %s: %d %s", plain, r.status, r.raw)
		}
	}
	if l := st.Requests(); len(l) != 0 {
		t.Fatalf("a plain address was asked %v", l)
	}
	if r := ben.do("PUT", savedAPI+"/connection", map[string]string{"url": savedArchive, "key": "wrong"}); r.status != 502 || r.code() != "saved_pages_key" {
		t.Fatalf("a wrong key: %d %s", r.status, r.raw)
	}
	refused("someone whose key was refused", ben, "saved_pages_not_connected", 404)
	for _, bad := range []string{"", "archive", "ftp://a.example", "https://a.example/path", "https://u:p@a.example"} {
		if r := ben.do("PUT", savedAPI+"/connection", map[string]string{"url": bad, "key": "k"}); r.status != 422 {
			t.Fatalf("address %q: %d %s", bad, r.status, r.raw)
		}
	}

	// The key is sealed, bound to its person, and in no answer.
	var sealed []byte
	if err := e.app.Pool.QueryRow(t.Context(), "SELECT key FROM saved_pages_connections WHERE user_id = $1", e.idOf("ada")).Scan(&sealed); err != nil || bytes.Contains(sealed, []byte(standin.Key)) {
		t.Fatalf("the key as stored: %v", err)
	}
	if r := must(t, ada.do("GET", savedAPI+"/connection", nil), 200); bytes.Contains(r.raw, []byte(standin.Key)) || r.body["connected"] != true {
		t.Fatalf("ada's settings: %s", r.raw)
	}
	if _, err := e.app.Pool.Exec(t.Context(), "INSERT INTO saved_pages_connections (user_id, url, server_url, key) SELECT $1, url, server_url, key FROM saved_pages_connections WHERE user_id = $2", e.idOf("ben"), e.idOf("ada")); err != nil {
		t.Fatal(err)
	}
	if r := ben.do("GET", savedAPI, nil); r.status != 500 {
		t.Fatalf("another person's sealed key opened: %d %s", r.status, r.raw)
	}
	must(t, ben.do("DELETE", savedAPI+"/connection", nil), 204)

	// The administrators move the archive: ada's key is not sent there.
	other := standin.New(standin.Options{})
	osrv := httptest.NewServer(other)
	t.Cleanup(osrv.Close)
	must(t, admin.do("PUT", "/api/v1/admin/saved-pages", map[string]string{"url": savedArchive, "serverUrl": osrv.URL}), 200)
	refused("ada after a move", ada, "saved_pages_moved", 409)
	if b := must(t, ada.do("GET", savedAPI+"/connection", nil), 200).body; b["moved"] != true || b["connected"] != true {
		t.Fatalf("ada's settings after a move: %v", b)
	}
	must(t, admin.do("PUT", "/api/v1/admin/saved-pages", map[string]string{"url": ""}), 200)
	refused("ada with nothing offered", ada, "saved_pages_moved", 409)
	if l := other.Requests(); len(l) != 0 {
		t.Fatalf("the new place was asked %v", l)
	}
	must(t, admin.do("PUT", "/api/v1/admin/saved-pages", map[string]string{"url": savedArchive, "serverUrl": srv.URL}), 200)
	must(t, ada.do("GET", savedAPI, nil), 200)

	// The administrators' own address may be plain HTTP (on their own
	// network); once it is offered no more, nobody's key goes there.
	must(t, admin.do("PUT", "/api/v1/admin/saved-pages", map[string]string{"url": srv.URL}), 200)
	refused("ada with another address offered", ada, "saved_pages_moved", 409)
	plain := standin.New(standin.Options{})
	psrv := httptest.NewServer(plain)
	t.Cleanup(psrv.Close)
	must(t, admin.do("PUT", "/api/v1/admin/saved-pages", map[string]string{"url": psrv.URL}), 200)
	must(t, ben.do("PUT", savedAPI+"/connection", map[string]string{"url": psrv.URL, "key": standin.Key}), 200)
	must(t, ben.do("GET", savedAPI, nil), 200)
	must(t, admin.do("PUT", "/api/v1/admin/saved-pages", map[string]string{"url": ""}), 200)
	plain.Requests()
	if r := ben.do("GET", savedAPI, nil); r.status != 409 || r.code() != "saved_pages_moved" {
		t.Fatalf("a plain address offered no more: %d %s", r.status, r.raw)
	}
	if l := plain.Requests(); len(l) != 0 {
		t.Fatalf("it was asked %v", l)
	}

	must(t, ada.do("DELETE", savedAPI+"/connection", nil), 204)
	refused("ada disconnected", ada, "saved_pages_not_connected", 404)
}

// TestSavedPagesList: newest first in parts, a tag's, words in titles,
// addresses and tags, and the archive's search of the text.
func TestSavedPagesList(t *testing.T) {
	_, _, _, _, ada, _ := savedEnv(t)
	var walked []string
	next := ""
	for {
		r := must(t, ada.do("GET", savedAPI+"?cursor="+next, nil), 200)
		walked = append(walked, titles(r)...)
		if next, _ = r.body["next"].(string); next == "" {
			break
		}
	}
	if len(walked) != 220 || walked[0] != standin.Garden {
		t.Fatalf("%d pages, first %q", len(walked), walked[0])
	}
	for q, want := range map[string]string{"small gard": standin.Garden, "smallgardens": standin.Garden, "a-year?from": standin.Garden, "BAKING": standin.Thread, "tides.pdf": standin.Leaflet} {
		if got := titles(must(t, ada.do("GET", savedAPI+"?q="+url.QueryEscape(q), nil), 200)); len(got) != 1 || got[0] != want {
			t.Fatalf("%q: %v", q, got)
		}
	}
	if r := must(t, ada.do("GET", savedAPI+"?tag=forum", nil), 200); len(titles(r)) != 1 || r.body["total"] != 1.0 {
		t.Fatalf("a tag: %s", r.raw)
	}
	if got := titles(must(t, ada.do("GET", savedAPI+"?tag=garden&q=year", nil), 200)); len(got) != 1 {
		t.Fatalf("words in a tag: %v", got)
	}
	many := must(t, ada.do("GET", savedAPI+"?q=example", nil), 200)
	rest := must(t, ada.do("GET", savedAPI+"?q=example&cursor="+many.body["next"].(string), nil), 200)
	if n := len(titles(many)) + len(titles(rest)); n != 220 || rest.body["next"] != nil {
		t.Fatalf("a long search: %d", n)
	}
	if got := titles(must(t, ada.do("GET", savedAPI+"?q="+url.QueryEscape(standin.Hidden), nil), 200)); len(got) != 0 {
		t.Fatalf("text in the search of titles: %v", got)
	}
	if got := titles(must(t, ada.do("GET", savedAPI+"/inside?q="+url.QueryEscape(standin.Hidden), nil), 200)); len(got) != 1 || got[0] != standin.Garden {
		t.Fatalf("inside: %v", got)
	}
	tags := must(t, ada.do("GET", savedAPI+"/tags", nil), 200).body["tags"].([]any)
	if len(tags) != 6 {
		t.Fatalf("tags in use: %v", tags)
	}
	for _, bad := range []string{"?cursor=x", "?q=a&cursor=-1", "?q=a&cursor=x"} {
		must(t, ada.do("GET", savedAPI+bad, nil), 422)
	}
}

// TestSavedPagesRead: a page's text, its copies and its media.
func TestSavedPagesRead(t *testing.T) {
	_, st, _, _, ada, _ := savedEnv(t)
	open := func(title string) (string, map[string]any) {
		t.Helper()
		id := idOfPage(t, ada, title)
		return id, must(t, ada.do("GET", savedAPI+"/"+id, nil), 200).body
	}
	garden, p := open(standin.Garden)
	if p["text"] != "clean" || p["all"] != true || p["short"] != nil || p["archive"] != "https://archive.example.org/snapshot/"+garden || p["saved"].([]any)[0] != "page" {
		t.Fatalf("garden: %v", p)
	}
	text := must(t, ada.do("GET", savedAPI+"/"+garden+"/text", nil), 200).body["html"].(string)
	if !strings.Contains(text, "<h2>The quiet months</h2>") || !strings.Contains(text, `href="https://www.smallgardens.example/plants/beans"`) {
		t.Fatalf("text: %s", text)
	}
	if all := must(t, ada.do("GET", savedAPI+"/"+garden+"/text?all=true", nil), 200).body["text"].(string); !strings.HasPrefix(all, "Home\nEssays") {
		t.Fatalf("every word: %.80s", all)
	}
	// A thread whose clean text is its first line opens on every word.
	if _, p := open(standin.Thread); p["text"] != "all" || p["clean"] != true || p["short"] != true {
		t.Fatalf("thread: %v", p)
	}

	// A page that means harm: nothing of it that acts is in the text, and
	// as saved it is locked in.
	harm, _ := open(standin.Harm)
	html := must(t, ada.do("GET", savedAPI+"/"+harm+"/text", nil), 200).body["html"].(string)
	for _, bad := range []string{"script", "onclick", "onerror", "<img", "<iframe", "<form", "javascript:", "data:", "style", "tracker.example"} {
		if strings.Contains(html, bad) {
			t.Fatalf("%q in %s", bad, html)
		}
	}
	res, body := ada.raw("GET", savedAPI+"/"+harm+"/saved/page", nil, nil)
	csp := res.Header.Get("Content-Security-Policy")
	if res.StatusCode != 200 || !strings.HasPrefix(csp, "sandbox;") || !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "allow-") || strings.Contains(csp, "http") ||
		res.Header.Get("Content-Type") != "text/html; charset=utf-8" || res.Header.Get("X-Content-Type-Options") != "nosniff" || !bytes.Contains(body, []byte("You have won")) {
		t.Fatalf("as saved: %d %v", res.StatusCode, res.Header)
	}

	leaflet, p := open(standin.Leaflet)
	if l := p["saved"].([]any); p["text"] != "" || len(l) != 1 || l[0] != "pdf" {
		t.Fatalf("leaflet: %v", p)
	}
	res, body = ada.raw("GET", savedAPI+"/"+leaflet+"/saved/pdf", nil, map[string]string{"Range": "bytes=0-4"})
	if res.StatusCode != 206 || string(body) != "%PDF-" || !strings.HasPrefix(res.Header.Get("Content-Range"), "bytes 0-4/") {
		t.Fatalf("a range of the PDF: %d %q", res.StatusCode, body)
	}
	film, p := open(standin.Film)
	if m := p["media"].([]any); len(m) != 1 || m[0].(map[string]any)["kind"] != "video" {
		t.Fatalf("media: %v", p)
	}
	st.Requests()
	for _, rg := range []string{"bytes=0-1", "bytes=2-", "bytes=-3"} {
		if res, _ := ada.raw("GET", savedAPI+"/"+film+"/media/0", nil, map[string]string{"Range": rg}); res.StatusCode != 206 || res.Header.Get("Content-Type") != "video/webm" {
			t.Fatalf("%s: %d %v", rg, res.StatusCode, res.Header)
		}
	}
	// Seeking asks for the file only, not for the page again each time.
	if l := st.Requests(); len(l) != 3 {
		t.Fatalf("three ranges: %v", l)
	}
	if res, _ := ada.raw("GET", savedAPI+"/"+film+"/media/0", nil, map[string]string{"Range": "bytes=50-60"}); res.StatusCode != 416 {
		t.Fatalf("past the end: %d", res.StatusCode)
	}
	must(t, ada.do("GET", savedAPI+"/"+film+"/media/1", nil), 404)
	must(t, ada.do("GET", savedAPI+"/"+garden+"/saved/pdf", nil), 404)
	must(t, ada.do("GET", savedAPI+"/00000000-0000-0000-0000-000000000001", nil), 404)
	must(t, ada.do("GET", savedAPI+"/not-an-id", nil), 422)
}

// TestSavedPagesAdd: an address is asked for once and arrives saved.
func TestSavedPagesAdd(t *testing.T) {
	_, st, _, _, ada, _ := savedEnv(t)
	st.Requests()
	for _, bad := range []string{"nonsense", "http://127.0.0.1/admin", "http://hearth-postgres:5432/", "file:///etc/passwd"} {
		if r := ada.do("POST", savedAPI, map[string]string{"url": bad}); r.status != 422 || r.code() != "saved_pages_address" {
			t.Fatalf("%s: %d %s", bad, r.status, r.raw)
		}
	}
	if l := st.Requests(); len(l) != 0 {
		t.Fatalf("the archive was asked %v", l)
	}
	r := must(t, ada.do("POST", savedAPI, map[string]string{"url": "https://www.smallgardens.example/essays/a-year?from=home"}), 200)
	if r.body["id"] != idOfPage(t, ada, standin.Garden) || strings.Contains(strings.Join(st.Requests(), " "), "cli/add") {
		t.Fatalf("an address it has: %s", r.raw)
	}
	if r := must(t, ada.do("POST", savedAPI, map[string]string{"url": "example.org/new"}), 200); r.body["id"] != nil {
		t.Fatalf("a new address: %s", r.raw)
	}
	if got := titles(must(t, ada.do("GET", savedAPI, nil), 200)); got[0] != "A page just saved" {
		t.Fatalf("the newest: %v", got[0])
	}
}

// TestSavedPagesDown: an archive that does not answer is Saved pages'
// trouble only, and not waited for again and again. The connection test
// names what is wrong, and a key that ends is told of.
func TestSavedPagesDown(t *testing.T) {
	e, st, _, _, ada, _ := savedEnv(t)
	test := func() map[string]any {
		t.Helper()
		return must(t, ada.do("POST", savedAPI+"/connection/test", nil), 200).body
	}
	if b := test(); b["ok"] != true || b["version"] != standin.Version || b["pages"] != 220.0 || b["keyState"] != nil {
		t.Fatalf("test: %v", b)
	}
	// The key's end is heard with any answer, and shown in Settings.
	st.SetKeyEnds(time.Now().Add(3 * 24 * time.Hour))
	must(t, ada.do("GET", savedAPI, nil), 200)
	if b := must(t, ada.do("GET", savedAPI+"/connection", nil), 200).body; b["keyState"] != "soon" || b["keyExpires"] == nil {
		t.Fatalf("a key that ends soon: %v", b)
	}
	st.SetKeyEnds(time.Now().Add(-time.Minute))
	// The end last heard of is three days away: the refusal alone says it
	// is wrong or has ended.
	if r := ada.do("GET", savedAPI, nil); r.status != 502 || r.code() != "saved_pages_key" {
		t.Fatalf("a refused key: %d %s", r.status, r.raw)
	}
	if b := test(); b["ok"] != false || b["problem"] != "The key is wrong or has expired" {
		t.Fatalf("test with a refused key: %v", b)
	}
	// One whose end is known says so.
	if _, err := e.app.Pool.Exec(t.Context(), "UPDATE saved_pages_connections SET key_expires = now() - interval '1 minute', updated_at = now()"); err != nil {
		t.Fatal(err)
	}
	if r := ada.do("GET", savedAPI, nil); r.code() != "saved_pages_key_expired" {
		t.Fatalf("a key known to have ended: %d %s", r.status, r.raw)
	}
	if b := test(); b["problem"] != "The key has expired" || b["keyState"] != "expired" {
		t.Fatalf("test with a key known to have ended: %v", b)
	}
	st.SetKeyEnds(time.Time{})

	garden := idOfPage(t, ada, standin.Garden)
	st.SetDown(true)
	st.Requests()
	for range 5 {
		if r := ada.do("GET", savedAPI+"/"+garden, nil); r.status != 502 || r.code() != "saved_pages_down" {
			t.Fatalf("a page while down: %d %s", r.status, r.raw)
		}
	}
	// The client's own second try on a broken connection aside, one asked.
	if l := st.Requests(); len(l) > 2 {
		t.Fatalf("asked again while down: %v", l)
	}
	must(t, ada.do("GET", "/api/v1/files/list?path=/", nil), 200)
	if must(t, ada.do("GET", "/api/v1/auth/me", nil), 200).body["savedPages"] != true {
		t.Fatal("Saved pages gone from the first screen while down")
	}
	if b := test(); b["problem"] != "The archive could not be reached at that address" {
		t.Fatalf("test while down: %v", b)
	}
	st.SetDown(false)
	if b := test(); b["ok"] != true {
		t.Fatalf("test when back: %v", b)
	}
	must(t, ada.do("GET", savedAPI+"/"+garden, nil), 200)
}
