package httpapi_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"hearth/internal/ocm"
	"hearth/internal/publink"
)

// A picker remembers a file's id. Its old name may belong to another
// file by the time the person confirms the share.
func TestShareSelectedFile(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	eve := e.user("eve", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, d.put("/Review.txt", "selected"), 200)
	selected := fileID(t, d, "/Review.txt")
	must(t, d.do("POST", "/api/v1/files/move", map[string]string{"from": "/Review.txt", "to": "/Original.txt"}), 200)
	must(t, d.put("/Review.txt", "private"), 200)
	replacement := fileID(t, d, "/Review.txt")
	if replacement == selected {
		t.Fatal("the replacement must have its own id")
	}

	body := map[string]any{"path": "/Review.txt", "type": "user", "withId": eve.ID, "permissions": 1, "expectedFileId": selected}
	if r := must(t, d.do("POST", "/api/v1/shares", body), 409); r.code() != "share_file_changed" {
		t.Fatalf("stale selection: %s", r.raw)
	}
	if r := must(t, d.do("GET", "/api/v1/shares/mine", nil), 200); len(r.body["shares"].([]any)) != 0 {
		t.Fatalf("a stale selection created a share: %s", r.raw)
	}

	body["path"] = "/Original.txt"
	sh := must(t, d.do("POST", "/api/v1/shares", body), 201)
	if num(t, sh.body, "fileId") != selected {
		t.Fatalf("shared a different file: %s", sh.raw)
	}
	url := "/api/v1/shares/" + itoa(num(t, sh.body, "id"))
	patch := map[string]any{"permissions": 3, "expectedFileId": replacement}
	if r := must(t, d.do("PATCH", url, patch), 409); r.code() != "share_file_changed" {
		t.Fatalf("changed another file's share: %s", r.raw)
	}
	rows := list(must(t, d.do("GET", "/api/v1/shares?path=/Original.txt", nil), 200), "shares")
	if len(rows) != 1 || num(t, obj(rows[0]), "permissions") != 1 {
		t.Fatalf("permissions changed despite refusal: %v", rows)
	}
	patch["expectedFileId"] = selected
	if r := must(t, d.do("PATCH", url, patch), 200); num(t, r.body, "permissions") != 3 {
		t.Fatalf("selected share did not change: %s", r.raw)
	}
}

func TestSharingAPI(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	eve := e.user("eve", false, "user")
	e.user("gus", false, "guest")
	d, ev, g := e.client(), e.client(), e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, ev.signin("eve", pw), 200)
	must(t, g.signin("gus", pw), 200)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Trip"}), 201)
	must(t, d.put("/Trip/plan.txt", "go north"), 200)

	// Autocomplete: eve by name; the guest only by exact username.
	r := must(t, d.do("GET", "/api/v1/shares/recipients?q=ev", nil), 200)
	if !strings.Contains(string(r.raw), `"sub":"eve"`) {
		t.Fatalf("recipients: %s", r.raw)
	}
	if r := must(t, d.do("GET", "/api/v1/shares/recipients?q=gu", nil), 200); strings.Contains(string(r.raw), "gus") {
		t.Fatalf("guest listed by prefix: %s", r.raw)
	}
	if r := must(t, d.do("GET", "/api/v1/shares/recipients?q=gus", nil), 200); !strings.Contains(string(r.raw), `"guest":true`) {
		t.Fatalf("guest not found by name: %s", r.raw)
	}
	if r := must(t, d.do("GET", "/api/v1/shares/recipients?q=ann@example.org", nil), 200); r.body["email"] != "ann@example.org" {
		t.Fatalf("email: %s", r.raw)
	}

	s := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/Trip", "type": "user", "withId": eve.ID, "permissions": 1}), 201)
	sid := int64(s.body["id"].(float64))
	if s.body["withName"] != "Eve" && s.body["with"] != "eve" {
		t.Fatalf("share: %s", s.raw)
	}
	// In her files at once: the web, WebDAV (an app
	// password, as a sync client) and Shared, With you all show it there.
	if r := must(t, ev.do("GET", "/api/v1/files/list?path=/", nil), 200); !strings.Contains(string(r.raw), `"name":"Trip"`) {
		t.Fatalf("eve's root: %s", r.raw)
	}
	ap := must(t, ev.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "sync"}), 200)
	dav := e.client()
	dav.origin, dav.basic = "", []string{"eve", ap.body["secret"].(string)}
	if res, b := dav.raw("PROPFIND", "/remote.php/dav/files/eve/", nil, map[string]string{"Depth": "1"}); res.StatusCode != 207 || !strings.Contains(string(b), "/remote.php/dav/files/eve/Trip/") {
		t.Fatalf("WebDAV: %d %s", res.StatusCode, b)
	}
	if r := must(t, ev.do("GET", "/api/v1/shares/with-me", nil), 200); !strings.Contains(string(r.raw), `"path":"/Trip"`) {
		t.Fatalf("eve's Shared: %s", r.raw)
	}
	must(t, d.do("POST", "/api/v1/shares/"+itoa(sid)+"/place", nil), 404) // not dan's to add
	if r := must(t, ev.do("POST", "/api/v1/shares/"+itoa(sid)+"/place", nil), 200); r.body["path"] != "/Trip" || r.body["mount"] != "share" {
		t.Fatalf("placed: %s", r.raw)
	}

	// Eve chooses to add shares by hand: the next one waits under Shared
	// until she adds it. Guests have no such setting.
	if r := must(t, ev.do("GET", "/api/v1/me/share-settings", nil), 200); r.body["addManually"] != false {
		t.Fatalf("settings: %s", r.raw)
	}
	if r := must(t, ev.do("PUT", "/api/v1/me/share-settings", map[string]any{"addManually": true}), 200); r.body["addManually"] != true {
		t.Fatalf("saved: %s", r.raw)
	}
	must(t, g.do("GET", "/api/v1/me/share-settings", nil), 403)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Later"}), 201)
	later := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/Later", "type": "user", "withId": eve.ID, "permissions": 1}), 201)
	if r := must(t, ev.do("GET", "/api/v1/files/list?path=/", nil), 200); strings.Contains(string(r.raw), `"name":"Later"`) {
		t.Fatalf("placed while eve adds by hand: %s", r.raw)
	}
	if res, b := dav.raw("PROPFIND", "/remote.php/dav/files/eve/", nil, map[string]string{"Depth": "1"}); res.StatusCode != 207 || strings.Contains(string(b), "/Later/") {
		t.Fatalf("WebDAV, waiting: %d %s", res.StatusCode, b)
	}
	if r := must(t, ev.do("POST", "/api/v1/shares/"+itoa(int64(later.body["id"].(float64)))+"/place", nil), 200); r.body["path"] != "/Later" {
		t.Fatalf("added: %s", r.raw)
	}
	must(t, d.do("DELETE", "/api/v1/shares/"+itoa(int64(later.body["id"].(float64))), nil), 204)
	// Eve sees no share list of dan's item, and cannot change his share.
	if r := must(t, ev.do("GET", "/api/v1/shares?path=/Trip", nil), 200); len(r.body["shares"].([]any)) != 0 {
		t.Fatalf("eve sees dan's shares: %s", r.raw)
	}
	must(t, ev.do("PATCH", "/api/v1/shares/"+itoa(sid), map[string]any{"permissions": 31}), 403)
	// A guest cannot share; only members reach the route.
	must(t, g.do("POST", "/api/v1/shares", map[string]any{"path": "/x", "type": "link"}), 403)
	must(t, d.do("PATCH", "/api/v1/shares/"+itoa(sid), map[string]any{"permissions": 3}), 200)
	if r := must(t, d.do("GET", "/api/v1/shares/mine", nil), 200); len(r.body["shares"].([]any)) != 1 {
		t.Fatalf("mine: %s", r.raw)
	}
	must(t, d.do("DELETE", "/api/v1/shares/"+itoa(sid), nil), 204)
	if r := must(t, ev.do("GET", "/api/v1/files/list?path=/", nil), 200); strings.Contains(string(r.raw), "Trip") {
		t.Fatal("eve still sees it")
	}
}

func TestPublicLinks(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Pics"}), 201)
	must(t, d.put("/Pics/a.txt", "hello"), 200)
	l := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/Pics", "type": "link", "password": "secret pw",
		"downloadLimit": 1, "expiresAt": "2999-01-01"}), 201)
	token := l.body["token"].(string)
	if !strings.HasSuffix(l.body["url"].(string), "/s/"+token) {
		t.Fatalf("link: %s", l.raw)
	}

	v := e.client() // a visitor, not signed in
	if r := must(t, v.do("GET", "/api/v1/public/"+token, nil), 401); r.code() != "password_required" {
		t.Fatal(r.code())
	}
	// The page itself carries the state for the first screen.
	res, body := v.raw("GET", "/s/"+token, nil, nil)
	if res.StatusCode != 200 || !strings.Contains(string(body), `"needsPassword":true`) {
		t.Fatalf("page: %d %s", res.StatusCode, body)
	}
	must(t, v.do("POST", "/api/v1/public/"+token+"/unlock", map[string]string{"password": "nope"}), 403)
	must(t, v.do("POST", "/api/v1/public/"+token+"/unlock", map[string]string{"password": "secret pw"}), 200)
	sh := must(t, v.do("GET", "/api/v1/public/"+token, nil), 200)
	if sh.body["name"] != "Pics" || len(sh.body["items"].([]any)) != 1 {
		t.Fatalf("share: %s", sh.raw)
	}
	_, body = v.raw("GET", "/s/"+token, nil, nil)
	if !strings.Contains(string(body), `"name":"a.txt"`) {
		t.Fatalf("unlocked page has no listing: %s", body)
	}
	// Viewing does not count; a download does, once.
	if res, b := v.raw("GET", "/api/v1/public/"+token+"/content?path=/a.txt", nil, nil); res.StatusCode != 200 || string(b) != "hello" {
		t.Fatalf("view: %d %s", res.StatusCode, b)
	}
	if res, _ := v.raw("GET", "/api/v1/public/"+token+"/content?path=/a.txt", nil, map[string]string{"Range": "bytes=1-2"}); res.StatusCode != 206 {
		t.Fatalf("range: %d", res.StatusCode)
	}
	if res, _ := v.raw("GET", "/api/v1/public/"+token+"/content?path=/a.txt&download=true", nil, nil); res.StatusCode != 200 {
		t.Fatalf("download: %d", res.StatusCode)
	}
	if r := must(t, v.do("GET", "/api/v1/public/"+token, nil), 410); r.code() != "link_used_up" {
		t.Fatal(r.code())
	}
	// A path out of the share is not reachable.
	other := e.client()
	if r := other.do("GET", "/api/v1/public/"+token+"/list?path=/../", nil); r.status == 200 {
		t.Fatal("left the share")
	}
	must(t, other.do("GET", "/api/v1/public/notatokenatall", nil), 404)
}

func TestDropFolderUpload(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Inbox"}), 201)
	must(t, d.put("/Inbox/private.txt", "mine"), 200)
	l := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/Inbox", "type": "link", "permissions": 4}), 201)
	token := l.body["token"].(string)

	v := e.client()
	v.csrf = ""
	sh := must(t, v.do("GET", "/api/v1/public/"+token, nil), 200)
	if sh.body["dropOnly"] != true || len(sh.body["items"].([]any)) != 0 {
		t.Fatalf("drop shows: %s", sh.raw)
	}
	must(t, v.do("GET", "/api/v1/public/"+token+"/list?path=/", nil), 403)
	if res, _ := v.raw("GET", "/api/v1/public/"+token+"/content?path=/private.txt", nil, nil); res.StatusCode != 403 {
		t.Fatalf("drop read: %d", res.StatusCode)
	}
	up := must(t, v.do("POST", "/api/v1/public/"+token+"/uploads", map[string]any{"name": "private.txt", "size": 6}), 201)
	id := up.body["id"].(string)
	if up.body["path"] != "/private.txt" {
		t.Fatalf("drop told the real name: %s", up.raw)
	}
	for i, part := range []string{"abc", "def"} {
		res, b := v.raw("PUT", "/api/v1/public/"+token+"/uploads/"+id+"/"+strconv.Itoa(i+1), strings.NewReader(part), nil)
		if res.StatusCode != 204 {
			t.Fatalf("chunk: %d %s", res.StatusCode, b)
		}
	}
	must(t, v.do("POST", "/api/v1/public/"+token+"/uploads/"+id+"/finish", map[string]any{"size": 6}), 204)
	// It landed beside the private file, never over it.
	ls := must(t, d.do("GET", "/api/v1/files/list?path=/Inbox", nil), 200)
	raw, _ := json.Marshal(ls.body)
	if !strings.Contains(string(raw), "private (2).txt") {
		t.Fatalf("upload: %s", raw)
	}
	if res, b := d.raw("GET", "/api/v1/files/content?path="+q("/Inbox/private.txt"), nil, nil); string(b) != "mine" {
		t.Fatalf("overwritten: %d %s", res.StatusCode, b)
	}
}

// Two visitors send a file of one name at once: both arrive, whoever is
// done first.
func TestDropSameNameAtOnce(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Inbox"}), 201)
	// Upload only, and a link that may also replace files.
	for _, perm := range []int{4, 7} {
		l := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/Inbox", "type": "link", "permissions": perm}), 201)
		base := "/api/v1/public/" + l.body["token"].(string) + "/uploads"
		v := e.client()
		v.csrf = ""
		name := "pic" + strconv.Itoa(perm)
		start := func() string {
			return must(t, v.do("POST", base, map[string]any{"name": name + ".jpg", "size": 3}), 201).body["id"].(string)
		}
		first, second := start(), start()
		for id, body := range map[string]string{first: "one", second: "two"} {
			if res, b := v.raw("PUT", base+"/"+id+"/1", strings.NewReader(body), nil); res.StatusCode != 204 {
				t.Fatalf("chunk: %d %s", res.StatusCode, b)
			}
		}
		must(t, v.do("POST", base+"/"+second+"/finish", map[string]any{"size": 3}), 204)
		must(t, v.do("POST", base+"/"+first+"/finish", map[string]any{"size": 3}), 204)
		for file, want := range map[string]string{name + ".jpg": "two", name + " (2).jpg": "one"} {
			if res, b := d.raw("GET", "/api/v1/files/content?path="+q("/Inbox/"+file), nil, nil); res.StatusCode != 200 || string(b) != want {
				t.Fatalf("permissions %d, %s: %d %s", perm, file, res.StatusCode, b)
			}
		}
	}
}

// A zip of a folder that is gone is not found and uses up no download.
func TestPublicZipOfNothing(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Pics"}), 201)
	must(t, d.put("/Pics/a.txt", "hello"), 200)
	l := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/Pics", "type": "link", "downloadLimit": 1}), 201)
	zip := "/api/v1/public/" + l.body["token"].(string) + "/zip"
	v := e.client()
	if res, _ := v.raw("GET", zip+"?path=/gone", nil, nil); res.StatusCode != 404 {
		t.Fatalf("gone: %d", res.StatusCode)
	}
	if res, _ := v.raw("GET", zip, nil, nil); res.StatusCode != 200 {
		t.Fatalf("the whole folder after it: %d", res.StatusCode)
	}
}

func TestOCMEndpoints(t *testing.T) {
	e := newEnv(t, federated)
	e.user("dan", false, "user")
	older := olderServer(t)
	v := e.client()
	disc := must(t, v.do("GET", "/ocm-provider/", nil), 200)
	if disc.body["enabled"] != true || disc.body["endPoint"] != e.base+"/ocm" || disc.body["version"] == nil {
		t.Fatalf("discovery: %s", disc.raw)
	}
	// The specification's document at its address, with the keys it names.
	disc = must(t, v.do("GET", "/.well-known/ocm", nil), 200)
	if disc.body["apiVersion"] != ocm.APIVersion || disc.body["jwksUri"] != e.base+"/ocm/jwks" {
		t.Fatalf("discovery: %s", disc.raw)
	}
	if keys := must(t, v.do("GET", "/ocm/jwks", nil), 200); len(keys.body["keys"].([]any)) != 1 {
		t.Fatalf("keys: %s", keys.raw)
	}
	host := strings.TrimPrefix(e.base, "http://")
	body := map[string]any{"shareWith": "dan@" + host, "name": "Notes.md", "providerId": "9", "owner": "ann@" + older,
		"ownerDisplayName": "Ann", "sharedBy": "ann@" + older, "shareType": "user", "resourceType": "file",
		"protocol": map[string]any{"name": "webdav", "options": map[string]any{"sharedSecret": "tok123"}}}
	v.origin = ""
	r := must(t, v.do("POST", "/ocm/shares", body), 201)
	if r.body["recipientDisplayName"] != "dan" {
		t.Fatalf("receive: %s", r.raw)
	}
	// An offer for nobody is answered like a kept one (the name as
	// sent), so the route does not say which accounts exist.
	body["shareWith"] = "nobody@" + host
	if r := must(t, v.do("POST", "/ocm/shares", body), 201); r.body["recipientDisplayName"] != "nobody" {
		t.Fatalf("an offer for nobody: %s", r.raw)
	}
	// The one control: past the limit, offers for a name are refused.
	body["shareWith"] = "flood@" + host
	for i := 0; i < publink.Limit; i++ {
		must(t, v.do("POST", "/ocm/shares", body), 201)
	}
	must(t, v.do("POST", "/ocm/shares", body), 429)
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	list := must(t, d.do("GET", "/api/v1/shares/remote", nil), 200)
	if len(list.body["shares"].([]any)) != 1 {
		t.Fatalf("pending: %s", list.raw)
	}
	n := map[string]any{"notificationType": "SHARE_UNSHARED", "resourceType": "file", "providerId": "9", "notification": map[string]any{"sharedSecret": "wrong"}}
	must(t, v.do("POST", "/ocm/notifications", n), 403)
	n["notification"] = map[string]any{"sharedSecret": "tok123"}
	must(t, v.do("POST", "/ocm/notifications", n), 201)
}

func TestPublicWebDAV(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Dav"}), 201)
	must(t, d.put("/Dav/x.txt", "dav body"), 200)
	l := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/Dav", "type": "link", "password": "pw!", "permissions": 15}), 201)
	token := l.body["token"].(string)
	v := e.client()
	v.csrf = ""
	// No password, wrong password, right password.
	v.basic = []string{token, ""}
	if res, _ := v.raw("PROPFIND", "/public.php/webdav/", nil, map[string]string{"Depth": "1"}); res.StatusCode != 403 {
		t.Fatalf("without password: %d", res.StatusCode)
	}
	v.basic = []string{token, "pw!"}
	res, b := v.raw("PROPFIND", "/public.php/webdav/", nil, map[string]string{"Depth": "1"})
	if res.StatusCode != 207 || !strings.Contains(string(b), "x.txt") {
		t.Fatalf("propfind: %d %s", res.StatusCode, b)
	}
	if res, b := v.raw("GET", "/public.php/webdav/x.txt", nil, nil); string(b) != "dav body" {
		t.Fatalf("get: %d %s", res.StatusCode, b)
	}
	if res, _ := v.raw("PUT", "/public.php/webdav/new.txt", strings.NewReader("n"), nil); res.StatusCode != 201 {
		t.Fatalf("put: %d", res.StatusCode)
	}
	// The top is named after what is shared, not after who shares it.
	if _, b := v.raw("PROPFIND", "/public.php/webdav/", strings.NewReader(`<d:propfind xmlns:d="DAV:"><d:prop><d:displayname/></d:prop></d:propfind>`),
		map[string]string{"Depth": "0"}); !strings.Contains(string(b), "<d:displayname>Dav</d:displayname>") {
		t.Fatalf("the top's name: %s", b)
	}
	// A link for adding files only locks nothing, not the folder and not a
	// new name, and leaves no empty file where it was refused.
	const lockAll = `<d:lockinfo xmlns:d="DAV:"><d:lockscope><d:exclusive/></d:lockscope><d:locktype><d:write/></d:locktype></d:lockinfo>`
	drop := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/Dav", "type": "link", "permissions": 4}), 201).body["token"].(string)
	v.basic = []string{drop, ""}
	for _, p := range []string{"", "locked.txt"} {
		if res, _ := v.raw("LOCK", "/public.php/webdav/"+p, strings.NewReader(lockAll), nil); res.StatusCode != 403 {
			t.Errorf("LOCK %q through a link for adding files: %d", p, res.StatusCode)
		}
	}
	if r := must(t, d.do("GET", "/api/v1/files/list?path=/Dav", nil), 200); strings.Contains(string(r.raw), "locked.txt") {
		t.Error("a refused lock left an empty file")
	}
	must(t, d.put("/Dav/after.txt", "not locked"), 200)
	// As a server of today's Open Cloud Mesh reads a share: the token as
	// a bearer token (this link's password is then missing).
	v.basic = nil
	if res, _ := v.raw("PROPFIND", "/public.php/webdav/", nil, map[string]string{"Depth": "0", "Authorization": "Bearer " + token}); res.StatusCode != 403 {
		t.Fatalf("bearer, without the password: %d", res.StatusCode)
	}
	v.basic = []string{"anyone", "pw!"}
	if res, b := v.raw("GET", "/public.php/dav/files/"+token+"/new.txt", nil, nil); string(b) != "n" {
		t.Fatalf("dav/files: %d %s", res.StatusCode, b)
	}
	v.basic = []string{"wrongtoken123", "pw!"}
	if res, _ := v.raw("PROPFIND", "/public.php/webdav/", nil, nil); res.StatusCode != 404 {
		t.Fatalf("unknown token: %d", res.StatusCode)
	}
	// One file, at the root and by its name; nothing beside it.
	one := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/Dav/x.txt", "type": "link", "permissions": 3}), 201).body["token"].(string)
	v.basic = []string{one, ""}
	for _, path := range []string{"", "x.txt"} {
		if res, _ := v.raw("PUT", "/public.php/webdav/"+path, strings.NewReader("by name"), nil); res.StatusCode != 204 {
			t.Errorf("one file, written at %q: %d", path, res.StatusCode)
		}
	}
	for path, want := range map[string]string{"": "by name", "x.txt": "by name", "new.txt": ""} {
		if res, b := v.raw("GET", "/public.php/webdav/"+path, nil, nil); want != "" && string(b) != want || want == "" && res.StatusCode == 200 {
			t.Errorf("one file, %q: %d %s", path, res.StatusCode, b)
		}
	}
}
