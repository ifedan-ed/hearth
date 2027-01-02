package webdav_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"hearth/internal/app"
	"hearth/internal/audit"
	"hearth/internal/auth"
	"hearth/internal/config"
	"hearth/internal/davns"
	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/testenv"
	"hearth/internal/users"
)

const pw = "correct horse battery"

type env struct {
	t    *testing.T
	app  *app.App
	base string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := testenv.Postgres(t)
	_ = pool
	testenv.Valkey(t)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := strings.Cut(srv.Listener.Addr().String(), ":")
	u, _ := url.Parse("http://localhost:" + port)
	cfg := &config.Config{
		PublicURL: u, DatabaseURL: os.Getenv("TEST_DATABASE_URL"), DatabaseMaxConns: 10,
		ValkeyURL: os.Getenv("TEST_VALKEY_URL"), MasterKey: key, LogLevel: "error",
		Storage:  config.Storage{Kind: "local", Dir: t.TempDir()},
		Files:    config.Files{SyncGoneDays: 90, SyncHashRate: 16 << 20, SyncRestoreGuard: config.RestoreGuardFolder, SyncLineageDir: t.TempDir()},
		Sessions: config.Sessions{Idle: time.Hour, Max: 24 * time.Hour, Confirm: 30 * time.Minute, AppIdle: 180 * 24 * time.Hour},
		Signin:   config.Signin{PerNetwork: 1000, Window: 15 * time.Minute, HashesAtOnce: 4},
	}
	ctx, cancel := context.WithCancel(context.Background())
	a, err := app.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	page := fstest.MapFS{"index.html": {Data: []byte(`<html data-theme="system"><head><link rel="icon" href="/favicon.svg" type="image/svg+xml" /><!--hearth:boot--></head></html>`)}}
	h, err := a.Handler(page)
	if err != nil {
		t.Fatal(err)
	}
	go a.Hub.Run(ctx)
	srv.Config.Handler = h
	srv.Start()
	t.Cleanup(func() {
		srv.Close()
		cancel()
		a.Close()
	})
	return &env{t: t, app: a, base: u.String()}
}

// user makes an account and an app password for it.
func (e *env) user(name string) (users.User, string) {
	e.t.Helper()
	u, err := e.app.Users.Create(context.Background(), audit.Actor{Name: "test"}, users.NewUser{Username: name, Password: pw})
	if err != nil {
		e.t.Fatal(err)
	}
	_, secret, err := e.app.Auth.CreateAppPassword(context.Background(), u.ID, "test", auth.ScopeDAV)
	if err != nil {
		e.t.Fatal(err)
	}
	return u, secret
}

type resp struct {
	status int
	header http.Header
	body   string
}

func (e *env) do(method, path, user, secret string, body string, headers map[string]string) resp {
	e.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, e.base+path, rd)
	if user != "" {
		req.SetBasicAuth(user, secret)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{res.StatusCode, res.Header, string(b)}
}

func want(t *testing.T, r resp, status int) resp {
	t.Helper()
	if r.status != status {
		t.Fatalf("status %d, want %d: %s", r.status, status, r.body)
	}
	return r
}

func TestAuth(t *testing.T) {
	e := newEnv(t)
	e.user("dan")
	_, eveSecret := e.user("eve")
	r := want(t, e.do("PROPFIND", "/remote.php/dav/files/dan/", "", "", "", nil), 401)
	if !strings.Contains(r.header.Get("WWW-Authenticate"), "Basic") {
		t.Fatal("no Basic challenge")
	}
	// The account password is never accepted, only app passwords.
	want(t, e.do("PROPFIND", "/remote.php/dav/files/dan/", "dan", pw, "", map[string]string{"Depth": "0"}), 401)
	// Eve cannot reach Dan's tree, even with a good app password.
	want(t, e.do("PROPFIND", "/remote.php/dav/files/dan/", "eve", eveSecret, "", map[string]string{"Depth": "0"}), 404)
	want(t, e.do("PROPFIND", "/remote.php/dav/files/eve/", "eve", eveSecret, "", map[string]string{"Depth": "0"}), 207)
	want(t, e.do("OPTIONS", "/remote.php/webdav/", "", "", "", nil), 200)
}

func TestMethods(t *testing.T) {
	e := newEnv(t)
	_, s := e.user("dan")
	d := func(method, path, body string, h map[string]string) resp {
		return e.do(method, "/remote.php/dav/files/dan"+path, "dan", s, body, h)
	}
	want(t, d("MKCOL", "/Docs", "", nil), 201)
	want(t, d("MKCOL", "/Docs", "", nil), 405)
	want(t, d("MKCOL", "/No/Such", "", nil), 409)
	want(t, d("MKCOL", "/Body", "<x/>", nil), 415)
	r := want(t, d("PUT", "/Docs/a.txt", "hello world", map[string]string{"X-OC-Mtime": "1700000000"}), 201)
	if r.header.Get("X-OC-MTime") != "accepted" || r.header.Get("OC-FileId") == "" || r.header.Get("ETag") == "" {
		t.Fatalf("put headers %v", r.header)
	}
	etag := r.header.Get("ETag")
	want(t, d("PUT", "/Docs/a.txt", "hello there", map[string]string{"If-Match": `"nope"`}), 412)
	want(t, d("PUT", "/Docs/a.txt", "hello there", map[string]string{"If-Match": etag, "X-OC-Mtime": "1700000000"}), 204)
	want(t, d("PUT", "/Missing/x.txt", "x", nil), 409)
	g := want(t, d("GET", "/Docs/a.txt", "", map[string]string{"Range": "bytes=6-"}), 206)
	if g.body != "there" || g.header.Get("Content-Range") != "bytes 6-10/11" {
		t.Fatalf("range: %q %v", g.body, g.header)
	}
	want(t, d("GET", "/Docs/a.txt", "", map[string]string{"If-None-Match": g.header.Get("ETag")}), 304)
	pf := want(t, d("PROPFIND", "/Docs", `<?xml version="1.0"?><d:propfind xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns" xmlns:nc="`+davns.NC+`"><d:prop><d:getetag/><d:getlastmodified/><oc:fileid/><oc:permissions/><oc:size/><d:quota-available-bytes/><nc:has-preview/><x:nothing xmlns:x="urn:x"/></d:prop></d:propfind>`, map[string]string{"Depth": "1"}), 207)
	for _, s := range []string{"/remote.php/dav/files/dan/Docs/", "/remote.php/dav/files/dan/Docs/a.txt", "<oc:permissions>RDNVCKG</oc:permissions>",
		"<oc:permissions>RDNVWG</oc:permissions>", "Tue, 14 Nov 2023 22:13:20 GMT", "<oc:size>11</oc:size>", "HTTP/1.1 404 Not Found", "<nothing xmlns=\"urn:x\"></nothing>"} {
		if !strings.Contains(pf.body, s) {
			t.Fatalf("propfind lacks %q: %s", s, pf.body)
		}
	}
	want(t, d("PROPFIND", "/", "", map[string]string{"Depth": "infinity"}), 403)
	want(t, d("PROPFIND", "/", "<not xml", map[string]string{"Depth": "0"}), 400)
	// As OpenCloud and ownCloud Infinite Scale ask for all of them.
	if all := want(t, d("PROPFIND", "/Docs/a.txt", `<d:propfind xmlns:d='DAV:'><allprop/></d:propfind>`, map[string]string{"Depth": "0"}), 207); !strings.Contains(all.body, "getetag") {
		t.Errorf("all properties: %s", all.body)
	}
	// Dead properties and the favourite flag.
	pp := want(t, d("PROPPATCH", "/Docs/a.txt", `<?xml version="1.0"?><d:propertyupdate xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns" xmlns:z="urn:z"><d:set><d:prop><z:colour>blue <z:shade>dark</z:shade></z:colour><oc:favorite>1</oc:favorite></d:prop></d:set></d:propertyupdate>`, nil), 207)
	if !strings.Contains(pp.body, "200 OK") {
		t.Fatal(pp.body)
	}
	got := want(t, d("PROPFIND", "/Docs/a.txt", `<d:propfind xmlns:d="DAV:" xmlns:z="urn:z" xmlns:oc="http://owncloud.org/ns"><d:prop><z:colour/><oc:favorite/></d:prop></d:propfind>`, map[string]string{"Depth": "0"}), 207)
	if !strings.Contains(got.body, "blue <z:shade>dark</z:shade>") || !strings.Contains(got.body, "<oc:favorite>1</oc:favorite>") {
		t.Fatalf("props back: %s", got.body)
	}
	// Protected properties refuse, and nothing else of that request applies.
	pp = want(t, d("PROPPATCH", "/Docs/a.txt", `<d:propertyupdate xmlns:d="DAV:" xmlns:z="urn:z"><d:set><d:prop><d:getetag>x</d:getetag><z:other>1</z:other></d:prop></d:set></d:propertyupdate>`, nil), 207)
	if !strings.Contains(pp.body, "403 Forbidden") || !strings.Contains(pp.body, "424 Failed Dependency") {
		t.Fatal(pp.body)
	}
	rep := want(t, d("REPORT", "/", `<oc:filter-files xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><d:prop><oc:fileid/></d:prop><oc:filter-rules><oc:favorite>1</oc:favorite></oc:filter-rules></oc:filter-files>`, nil), 207)
	if !strings.Contains(rep.body, "Docs/a.txt") {
		t.Fatalf("favourites report: %s", rep.body)
	}
	// Copy, move (the dead property travels), overwrite rules.
	dest := func(p string) map[string]string {
		return map[string]string{"Destination": e.base + "/remote.php/dav/files/dan" + p}
	}
	want(t, d("COPY", "/Docs/a.txt", "", dest("/b.txt")), 201)
	h := dest("/b.txt")
	h["Overwrite"] = "F"
	want(t, d("COPY", "/Docs/a.txt", "", h), 412)
	want(t, d("COPY", "/Docs/a.txt", "", dest("/b.txt")), 204)
	want(t, d("MOVE", "/Docs/a.txt", "", dest("/Docs/c.txt")), 201)
	got = want(t, d("PROPFIND", "/Docs/c.txt", `<d:propfind xmlns:d="DAV:" xmlns:z="urn:z"><d:prop><z:colour/></d:prop></d:propfind>`, map[string]string{"Depth": "0"}), 207)
	if !strings.Contains(got.body, "blue") {
		t.Fatalf("property did not move: %s", got.body)
	}
	want(t, d("MOVE", "/Docs", "", dest("/Docs/Inner")), 400)
	want(t, d("DELETE", "/b.txt", "", nil), 204)
	want(t, d("DELETE", "/b.txt", "", nil), 404)
	want(t, d("GET", "/b.txt", "", nil), 404)
	// The legacy address is the same tree.
	want(t, e.do("GET", "/remote.php/webdav/Docs/c.txt", "dan", s, "", nil), 200)
}

func TestChunkedUpload(t *testing.T) {
	e := newEnv(t)
	_, s := e.user("dan")
	dest := map[string]string{"Destination": e.base + "/remote.php/dav/files/dan/big.bin", "OC-Total-Length": "9"}
	want(t, e.do("MKCOL", "/remote.php/dav/uploads/dan/web-file-upload-1", "dan", s, "", dest), 201)
	for i, part := range []string{"abc", "def", "ghi"} {
		want(t, e.do("PUT", "/remote.php/dav/uploads/dan/web-file-upload-1/"+string(rune('1'+i)), "dan", s, part, dest), 201)
	}
	l := want(t, e.do("PROPFIND", "/remote.php/dav/uploads/dan/web-file-upload-1", "dan", s, "", map[string]string{"Depth": "1"}), 207)
	if strings.Count(l.body, "<d:getcontentlength>") != 3 {
		t.Fatalf("chunks listed: %s", l.body)
	}
	fin := map[string]string{"Destination": dest["Destination"], "OC-Total-Length": "9", "X-OC-Mtime": "1600000000"}
	r := want(t, e.do("MOVE", "/remote.php/dav/uploads/dan/web-file-upload-1/.file", "dan", s, "", fin), 201)
	if r.header.Get("OC-ETag") == "" || r.header.Get("X-OC-MTime") != "accepted" {
		t.Fatalf("finish headers %v", r.header)
	}
	if g := want(t, e.do("GET", "/remote.php/dav/files/dan/big.bin", "dan", s, "", nil), 200); g.body != "abcdefghi" {
		t.Fatalf("joined %q", g.body)
	}
	// Older clients name chunks by byte offset, without a destination first.
	want(t, e.do("MKCOL", "/remote.php/dav/uploads/dan/old-1", "dan", s, "", nil), 201)
	want(t, e.do("PUT", "/remote.php/dav/uploads/dan/old-1/0000000000000003", "dan", s, "45", nil), 201)
	want(t, e.do("PUT", "/remote.php/dav/uploads/dan/old-1/0000000000000000", "dan", s, "123", nil), 201)
	want(t, e.do("MOVE", "/remote.php/dav/uploads/dan/old-1/.file", "dan", s, "", map[string]string{"Destination": e.base + "/remote.php/dav/files/dan/old.bin"}), 201)
	if g := e.do("GET", "/remote.php/dav/files/dan/old.bin", "dan", s, "", nil); g.body != "12345" {
		t.Fatalf("offset chunks joined %q", g.body)
	}
	// An upload of someone else's is not there.
	_, es := e.user("eve")
	want(t, e.do("PROPFIND", "/remote.php/dav/uploads/dan/old-1", "eve", es, "", nil), 404)
}

func TestLocks(t *testing.T) {
	e := newEnv(t)
	_, s := e.user("dan")
	d := func(method, path, body string, h map[string]string) resp {
		return e.do(method, "/remote.php/dav/files/dan"+path, "dan", s, body, h)
	}
	want(t, d("PUT", "/f.txt", "1", nil), 201)
	lockBody := `<?xml version="1.0"?><D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype><D:owner><D:href>me</D:href></D:owner></D:lockinfo>`
	l := want(t, d("LOCK", "/f.txt", lockBody, map[string]string{"Timeout": "Second-600"}), 200)
	tok := strings.Trim(l.header.Get("Lock-Token"), "<>")
	if !strings.HasPrefix(tok, "opaquelocktoken:") || !strings.Contains(l.body, "<D:href>me</D:href>") {
		t.Fatalf("lock: %v %s", l.header, l.body)
	}
	want(t, d("LOCK", "/f.txt", lockBody, nil), 423)
	want(t, d("PUT", "/f.txt", "2", nil), 423)
	want(t, d("PUT", "/f.txt", "2", map[string]string{"If": "(<" + tok + ">)"}), 204)
	want(t, d("PUT", "/f.txt", "3", map[string]string{"If": "(<" + tok + "> [\"wrong\"])"}), 412)
	want(t, d("PUT", "/f.txt", "3", map[string]string{"If": "(<opaquelocktoken:fake>)"}), 412)
	want(t, d("DELETE", "/f.txt", "", nil), 423)
	disc := want(t, d("PROPFIND", "/f.txt", `<d:propfind xmlns:d="DAV:"><d:prop><d:lockdiscovery/></d:prop></d:propfind>`, map[string]string{"Depth": "0"}), 207)
	if !strings.Contains(disc.body, tok) {
		t.Fatalf("discovery: %s", disc.body)
	}
	want(t, d("LOCK", "/f.txt", "", map[string]string{"If": "(<" + tok + ">)", "Timeout": "Second-100"}), 200)
	want(t, d("UNLOCK", "/f.txt", "", map[string]string{"Lock-Token": "<opaquelocktoken:x>"}), 409)
	want(t, d("UNLOCK", "/f.txt", "", map[string]string{"Lock-Token": "<" + tok + ">"}), 204)
	want(t, d("DELETE", "/f.txt", "", nil), 204)
	// Locking nothing makes an empty file; a deep lock covers the folder.
	want(t, d("LOCK", "/new.txt", lockBody, nil), 201)
	want(t, d("MKCOL", "/Dir", "", nil), 201)
	l2 := want(t, d("LOCK", "/Dir", lockBody, map[string]string{"Depth": "infinity"}), 200)
	want(t, d("PUT", "/Dir/x.txt", "x", nil), 423)
	want(t, d("PUT", "/Dir/x.txt", "x", map[string]string{"If": "<" + e.base + "/remote.php/dav/files/dan/Dir> (<" + strings.Trim(l2.header.Get("Lock-Token"), "<>") + ">)"}), 201)
}

func TestSharePermissionsAndQuota(t *testing.T) {
	e := newEnv(t)
	dan, ds := e.user("dan")
	eve, es := e.user("eve")
	want(t, e.do("MKCOL", "/remote.php/dav/files/dan/Shared", "dan", ds, "", nil), 201)
	want(t, e.do("PUT", "/remote.php/dav/files/dan/Shared/a.txt", "dan", ds, "x", nil), 201)
	ctx := context.Background()
	n, err := e.app.Files.Stat(ctx, files.User{ID: dan.ID, Username: "dan"}, "/Shared")
	if err != nil {
		t.Fatal(err)
	}
	q := store.New(e.app.Pool)
	if _, err := q.CreateShareRow(ctx, store.CreateShareRowParams{AutoPlace: true, OwnerID: dan.ID, FileID: n.ID, ShareType: "user", WithUserID: &eve.ID, Permissions: int32(files.PermRead)}); err != nil {
		t.Fatal(err)
	}
	e.app.Files.Invalidate()
	pf := want(t, e.do("PROPFIND", "/remote.php/dav/files/eve/Shared", "eve", es, `<d:propfind xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns" xmlns:nc="`+davns.NC+`"><d:prop><oc:permissions/><nc:mount-type/></d:prop></d:propfind>`, map[string]string{"Depth": "1"}), 207)
	if !strings.Contains(pf.body, "<oc:permissions>SNVG</oc:permissions>") || !strings.Contains(pf.body, "<nc:mount-type>shared</nc:mount-type>") {
		t.Fatalf("share props: %s", pf.body)
	}
	want(t, e.do("PUT", "/remote.php/dav/files/eve/Shared/b.txt", "eve", es, "x", nil), 403)
	want(t, e.do("DELETE", "/remote.php/dav/files/eve/Shared/a.txt", "eve", es, "", nil), 403)
	limit := int64(5)
	if _, err := q.SetUserQuota(ctx, store.SetUserQuotaParams{ID: dan.ID, QuotaBytes: &limit}); err != nil {
		t.Fatal(err)
	}
	e.app.Files.Invalidate()
	want(t, e.do("PUT", "/remote.php/dav/files/dan/big.txt", "dan", ds, "123456789", nil), 507)
}

func TestSyncAppEndpoints(t *testing.T) {
	e := newEnv(t)
	_, s := e.user("dan")
	st := want(t, e.do("GET", "/status.php", "", "", "", nil), 200)
	if !strings.Contains(st.body, `"installed":true`) || !strings.Contains(st.body, `"productname":"Hearth"`) {
		t.Fatal(st.body)
	}
	c := want(t, e.do("GET", "/ocs/v1.php/cloud/capabilities?format=json", "", "", "", nil), 200)
	if !strings.Contains(c.body, `"chunking":"1.0"`) || !strings.Contains(c.body, `"statuscode":100`) {
		t.Fatal(c.body)
	}
	if x := want(t, e.do("GET", "/ocs/v2.php/cloud/capabilities", "", "", "", nil), 200); !strings.Contains(x.body, "<webdav-root>remote.php/webdav</webdav-root>") {
		t.Fatal(x.body)
	}
	want(t, e.do("GET", "/ocs/v2.php/cloud/user?format=json", "", "", "", nil), 401)
	u := want(t, e.do("GET", "/ocs/v2.php/cloud/user?format=json", "dan", s, "", map[string]string{"OCS-APIRequest": "true"}), 200)
	if !strings.Contains(u.body, `"id":"dan"`) || !strings.Contains(u.body, `"quota"`) {
		t.Fatal(u.body)
	}
	want(t, e.do("GET", "/ocs/v2.php/apps/notifications/api/v2/notifications?format=json", "dan", s, "", nil), 200)
	if a := want(t, e.do("GET", "/index.php/avatar/dan/64", "dan", s, "", nil), 200); !strings.HasPrefix(a.body, "\x89PNG") {
		t.Fatal("avatar is not a PNG")
	}
	// Theirs also when another person's shown name holds their user name.
	amy, _ := e.user("amy")
	if _, err := e.app.Pool.Exec(context.Background(), "UPDATE users SET display_name = 'Amy Jordan' WHERE id = $1", amy.ID); err != nil {
		t.Fatal(err)
	}
	want(t, e.do("GET", "/index.php/avatar/dan/64", "dan", s, "", nil), 200)
	// Discovery leads to the DAV root, which wants an account.
	want(t, e.do("GET", "/.well-known/caldav", "", "", "", nil), 401)
}

// Anyone may begin a login flow, so a network begins 60 in a minute at most
// and all of them 1000, by either address.
func TestLoginFlowStartsAreBounded(t *testing.T) {
	e := newEnv(t)
	for i := range 60 {
		want(t, e.do("POST", []string{"", "/index.php"}[i%2]+"/login/v2", "", "", "", nil), 200)
	}
	held := want(t, e.do("POST", "/login/v2", "", "", "", nil), 429)
	if held.header.Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	want(t, e.do("POST", "/index.php/login/v2", "", "", "", nil), 429)
}

func TestLoginFlowV2(t *testing.T) {
	e := newEnv(t)
	e.user("dan")
	start := want(t, e.do("POST", "/index.php/login/v2", "", "", "", map[string]string{"User-Agent": "Mozilla/5.0 (Linux) mirall/3.16.0"}), 200)
	var flow struct {
		Poll  struct{ Token, Endpoint string }
		Login string
	}
	if err := json.Unmarshal([]byte(start.body), &flow); err != nil || flow.Poll.Token == "" {
		t.Fatalf("flow: %s", start.body)
	}
	poll := func() resp {
		return e.do("POST", "/index.php/login/v2/poll", "", "", "token="+url.QueryEscape(flow.Poll.Token), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	}
	want(t, poll(), 404)
	// A browser: signed out, the page sends it to sign in.
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	page, _ := browser.Get(flow.Login)
	b, _ := io.ReadAll(page.Body)
	page.Body.Close()
	if !strings.Contains(string(b), "/?then=/index.php/login/v2/flow/") || !strings.Contains(string(b), "<title>Connect - Hearth Suite</title>") {
		t.Fatalf("signed-out page: %s", b)
	}
	// Signed in (through the API), the page offers to grant access.
	sr, _ := http.NewRequest("POST", e.base+"/api/v1/auth/signin", strings.NewReader(`{"login":"dan","password":"`+pw+`"}`))
	sr.Header.Set("Content-Type", "application/json")
	sr.Header.Set("Origin", e.base)
	res, err := browser.Do(sr)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("signin: %v %v", err, res)
	}
	var boot struct{ CSRF string }
	_ = json.NewDecoder(res.Body).Decode(&boot)
	res.Body.Close()
	page, _ = browser.Get(flow.Login)
	b, _ = io.ReadAll(page.Body)
	page.Body.Close()
	if !strings.Contains(string(b), "Grant access") || !strings.Contains(string(b), "Desktop client") {
		t.Fatalf("grant page: %s", b)
	}
	// A forged grant (no token) is refused.
	forged, _ := browser.PostForm(flow.Login, url.Values{})
	if forged.StatusCode != 403 {
		t.Fatalf("forged grant: %d", forged.StatusCode)
	}
	grant := func(form url.Values) string {
		t.Helper()
		gr, _ := http.NewRequest("POST", flow.Login, strings.NewReader(form.Encode()))
		gr.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		gr.Header.Set("Origin", e.base)
		done, err := browser.Do(gr)
		if err != nil || done.StatusCode != 200 {
			t.Fatalf("grant: %v %v", err, done)
		}
		defer done.Body.Close()
		db, _ := io.ReadAll(done.Body)
		return string(db)
	}
	// Never one click: the session signed in a moment ago (its password
	// confirmation is fresh), and the page still asks for the password.
	// Anyone can start a flow and send its link (the identity audit of
	// 2026-12-04, item 5).
	if !strings.Contains(string(b), `name="password"`) {
		t.Fatalf("the grant page asks for no password: %s", b)
	}
	if body := grant(url.Values{"csrf": {boot.CSRF}}); strings.Contains(body, "Connected") || !strings.Contains(body, "Wrong password") {
		t.Fatalf("granted without the password: %s", body)
	}
	want(t, poll(), 404)
	if body := grant(url.Values{"csrf": {boot.CSRF}, "password": {pw}}); !strings.Contains(body, "Connected") {
		t.Fatalf("after grant: %s", body)
	}
	// What waits for the poll holds no working secret: the record is read
	// here and compared with the app password the poll then answers.
	ctx := context.Background()
	keys, err := e.app.KV.Do(ctx, e.app.KV.B().Keys().Pattern("*lf:poll:*").Build()).AsStrSlice()
	if err != nil || len(keys) != 1 {
		t.Fatalf("the flow's record: %v %v", keys, err)
	}
	waiting, _ := e.app.KV.Do(ctx, e.app.KV.B().Get().Key(keys[0]).Build()).ToString()
	p := want(t, poll(), 200)
	var cred struct{ Server, LoginName, AppPassword string }
	_ = json.Unmarshal([]byte(p.body), &cred)
	if cred.LoginName != "dan" || cred.AppPassword == "" || cred.Server != e.base {
		t.Fatalf("poll: %s", p.body)
	}
	if !strings.Contains(waiting, `"granted":true`) || strings.Contains(waiting, cred.AppPassword) {
		t.Fatalf("the app password waited in Valkey in clear: %s", waiting)
	}
	want(t, poll(), 404) // once only
	want(t, e.do("PROPFIND", "/remote.php/dav/files/dan/", cred.LoginName, cred.AppPassword, "", map[string]string{"Depth": "0"}), 207)
}

// The phone app's session works as a Bearer token (no CSRF token needed:
// no browser sends it by itself); a browser's cookie value does not.
func TestAppBearer(t *testing.T) {
	e := newEnv(t)
	e.user("dan")
	signin := func(app bool) (string, http.Header) {
		req, _ := http.NewRequest("POST", e.base+"/api/v1/auth/signin", strings.NewReader(`{"login":"dan","password":"`+pw+`"}`))
		req.Header.Set("Content-Type", "application/json")
		if app {
			req.Header.Set("X-Hearth-Client", "app")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("signin: %v %v", err, res)
		}
		defer res.Body.Close()
		var b struct{ Token string }
		_ = json.NewDecoder(res.Body).Decode(&b)
		return b.Token, res.Header
	}
	token, _ := signin(true)
	bearer := map[string]string{"Authorization": "Bearer " + token}
	want(t, e.do("PUT", "/remote.php/dav/files/dan/phone.txt", "", "", "from the app", bearer), 201)
	r := want(t, e.do("GET", "/remote.php/dav/files/dan/phone.txt", "", "", "", bearer), 200)
	if r.body != "from the app" {
		t.Fatal(r.body)
	}
	_, h := signin(false)
	cookie := ""
	for _, c := range h.Values("Set-Cookie") {
		if v, ok := strings.CutPrefix(c, "hearth="); ok {
			cookie, _, _ = strings.Cut(v, ";")
		}
	}
	want(t, e.do("PROPFIND", "/remote.php/dav/files/dan/", "", "", "", map[string]string{"Authorization": "Bearer " + cookie, "Depth": "0"}), 401)
}

// TestNameAndSystemTags: DAV:displayname and nc:system-tags answer 200 as
// Nextcloud's do, so clients that ask for them (indexers, sync apps) get
// the name and the shared tags instead of a 404 they must special-case.
func TestNameAndSystemTags(t *testing.T) {
	e := newEnv(t)
	u, s := e.user("dan")
	d := func(method, path, body string, h map[string]string) resp {
		return e.do(method, "/remote.php/dav/files/dan"+path, "dan", s, body, h)
	}
	want(t, d("MKCOL", "/Docs", "", nil), 201)
	want(t, d("PUT", "/Docs/a & b.txt", "hello", nil), 201)
	want(t, d("PUT", "/Docs/plain.txt", "hi", nil), 201)
	tag, err := e.app.Files.SetTag(context.Background(), files.User{ID: u.ID, Username: "dan"}, "/Docs/a & b.txt", "R&D", true)
	if err != nil {
		t.Fatal(err)
	}
	body := `<d:propfind xmlns:d="DAV:" xmlns:nc="` + davns.NC + `"><d:prop><d:displayname/><nc:system-tags/></d:prop></d:propfind>`
	pf := want(t, d("PROPFIND", "/Docs", body, map[string]string{"Depth": "1"}), 207)
	for _, w := range []string{
		"<d:displayname>Docs</d:displayname>",
		"<d:displayname>a &amp; b.txt</d:displayname>",
		"<d:displayname>plain.txt</d:displayname>",
		`<nc:system-tag oc:id="` + strconv.FormatInt(tag.ID, 10) + `" oc:user-visible="true" oc:user-assignable="true">R&amp;D</nc:system-tag>`,
		"<nc:system-tags></nc:system-tags>",
	} {
		if !strings.Contains(pf.body, w) {
			t.Fatalf("propfind lacks %q: %s", w, pf.body)
		}
	}
	if strings.Contains(pf.body, "404") {
		t.Fatalf("a property answered 404: %s", pf.body)
	}
	root := want(t, d("PROPFIND", "/", body, map[string]string{"Depth": "0"}), 207)
	if !strings.Contains(root.body, "<d:displayname>dan</d:displayname>") {
		t.Fatalf("root name: %s", root.body)
	}
	// Both are live properties: a PROPPATCH cannot store a stale copy.
	pp := want(t, d("PROPPATCH", "/Docs/plain.txt", `<d:propertyupdate xmlns:d="DAV:"><d:set><d:prop><d:displayname>x</d:displayname></d:prop></d:set></d:propertyupdate>`, nil), 207)
	if !strings.Contains(pp.body, "403 Forbidden") {
		t.Fatal(pp.body)
	}
}
