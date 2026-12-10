package httpapi_test

import (
	"context"
	"strings"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/davns"
)

// The files, WebDAV and public links' security tests (the audit of
// 2026-12-04). Each was seen failing on the code before its fix; how is
// said at each.

// linkTo makes a public link without a password to one of d's paths and
// gives its token.
func linkTo(t *testing.T, d *client, path string, perms int) string {
	t.Helper()
	l := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": path, "type": "link", "permissions": perms}), 201)
	return l.body["token"].(string)
}

// TestDAVHandsFilesOutAsDownloads: a file fetched over WebDAV, through a
// link or with a session, is a download and, if a browser shows it all
// the same, a sandboxed page with nothing allowed; never a page of
// Hearth's own origin running an uploader's script. Seen failing before
// the fix: neither header was sent, so the app's own policy (script-src
// 'self') applied to an uploaded page and its script.
func TestDAVHandsFilesOutAsDownloads(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Dav"}), 201)
	token := linkTo(t, d, "/Dav", 15)

	// A visitor uploads a page and its script through the link.
	v := e.client()
	v.csrf, v.basic = "", []string{"anyone", ""}
	page := `<script src="x.js"></script>`
	for name, body := range map[string]string{"x.html": page, "x.js": "fetch('/api/v1/me')", "x.svg": `<svg xmlns="http://www.w3.org/2000/svg"><script>1</script></svg>`} {
		if res, b := v.raw("PUT", "/public.php/dav/files/"+token+"/"+name, strings.NewReader(body), nil); res.StatusCode != 201 {
			t.Fatalf("put %s: %d %s", name, res.StatusCode, b)
		}
	}
	ap := must(t, d.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "sync"}), 200)
	sync := e.client()
	sync.origin, sync.basic = "", []string{"dan", ap.body["secret"].(string)}
	for _, c := range []struct {
		who  *client
		path string
	}{
		{v, "/public.php/dav/files/" + token + "/x.html"},
		{v, "/public.php/dav/files/" + token + "/x.js"},
		{v, "/public.php/dav/files/" + token + "/x.svg"},
		{d, "/remote.php/webdav/Dav/x.html"},           // the owner's browser, sent there by a link
		{sync, "/remote.php/dav/files/dan/Dav/x.html"}, // a sync client
	} {
		res, b := c.who.raw("GET", c.path, nil, nil)
		if res.StatusCode != 200 {
			t.Fatalf("%s: %d %s", c.path, res.StatusCode, b)
		}
		if got := res.Header.Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
			t.Errorf("%s: Content-Security-Policy %q", c.path, got)
		}
		if got := res.Header.Get("Content-Disposition"); !strings.HasPrefix(got, "attachment;") {
			t.Errorf("%s: Content-Disposition %q", c.path, got)
		}
		if res.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: no nosniff", c.path)
		}
	}
	// A sync client still gets the bytes, the type and a range of them.
	res, b := sync.raw("GET", "/remote.php/dav/files/dan/Dav/x.html", nil, map[string]string{"Range": "bytes=1-6"})
	if res.StatusCode != 206 || string(b) != "script" || res.Header.Get("Content-Type") == "" || res.Header.Get("ETag") == "" {
		t.Fatalf("a range for a sync client: %d %q %v", res.StatusCode, b, res.Header)
	}
}

// TestLinkUploadsAreBounded: an upload through a link must say its
// length, and its chunks are held to it; a link that takes no uploads
// takes no chunks. Seen failing before the fix: a start with size -1 was
// accepted (201) and every chunk after it stored, whatever its length.
func TestLinkUploadsAreBounded(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Drop"}), 201)
	drop := linkTo(t, d, "/Drop", 4) // upload only
	look := linkTo(t, d, "/Drop", 1) // read only
	v := e.client()

	if r := v.do("POST", "/api/v1/public/"+drop+"/uploads", map[string]any{"name": "a.bin", "size": -1}); r.status != 422 {
		t.Fatalf("an upload of no announced length: %d %s", r.status, r.raw)
	}
	up := must(t, v.do("POST", "/api/v1/public/"+drop+"/uploads", map[string]any{"name": "a.bin", "size": 5}), 201)
	id := up.body["id"].(string)
	if res, b := v.raw("PUT", "/api/v1/public/"+drop+"/uploads/"+id+"/1", strings.NewReader("hello!"), nil); res.StatusCode != 413 {
		t.Fatalf("a chunk longer than the upload announced: %d %s", res.StatusCode, b)
	}
	// Through a link that takes no uploads: refused, whoever started it.
	if res, b := v.raw("PUT", "/api/v1/public/"+look+"/uploads/"+id+"/1", strings.NewReader("hello"), nil); res.StatusCode != 403 {
		t.Fatalf("a chunk through a read-only link: %d %s", res.StatusCode, b)
	}
	if res, b := v.raw("PUT", "/api/v1/public/"+drop+"/uploads/"+id+"/1", strings.NewReader("hello"), nil); res.StatusCode/100 != 2 {
		t.Fatalf("the chunk: %d %s", res.StatusCode, b)
	}
	if r := v.do("POST", "/api/v1/public/"+drop+"/uploads/"+id+"/finish", map[string]any{"size": 5}); r.status/100 != 2 {
		t.Fatalf("finish: %d %s", r.status, r.raw)
	}
	if res, b := d.raw("GET", "/api/v1/files/content?path="+q("/Drop/a.bin"), nil, nil); res.StatusCode != 200 || string(b) != "hello" {
		t.Fatalf("the upload: %d %q", res.StatusCode, b)
	}
	// The page's way: chunks that say where they go, in any order, held
	// to the announced length as the others are.
	up = must(t, v.do("POST", "/api/v1/public/"+drop+"/uploads?inPlace=true", map[string]any{"name": "b.bin", "size": 6}), 201)
	id = up.body["id"].(string)
	if res, b := v.raw("PUT", "/api/v1/public/"+drop+"/uploads/"+id+"/2?offset=3", strings.NewReader("def"), nil); res.StatusCode != 204 {
		t.Fatalf("a chunk with its offset: %d %s", res.StatusCode, b)
	}
	if res, b := v.raw("PUT", "/api/v1/public/"+drop+"/uploads/"+id+"/3?offset=6", strings.NewReader("g"), nil); res.StatusCode != 422 {
		t.Fatalf("a chunk past the announced length: %d %s", res.StatusCode, b)
	}
	v.raw("PUT", "/api/v1/public/"+drop+"/uploads/"+id+"/1?offset=0", strings.NewReader("abc"), nil)
	if r := v.do("POST", "/api/v1/public/"+drop+"/uploads/"+id+"/finish", map[string]any{"size": 6}); r.status/100 != 2 {
		t.Fatalf("finish: %d %s", r.status, r.raw)
	}
	if res, b := d.raw("GET", "/api/v1/files/content?path="+q("/Drop/b.bin"), nil, nil); res.StatusCode != 200 || string(b) != "abcdef" {
		t.Fatalf("the upload put together: %d %q", res.StatusCode, b)
	}
}

// TestSharedOnEndsWithItsSource: what someone shared on from a share (a
// link, a share with another person) gives no more than that person
// still holds, and ends when their own access does. Seen failing before
// the fix: after the owner narrowed and then removed the share, the
// recipient's link went on opening, with its old right to write, and the
// person they had shared with kept the folder.
func TestSharedOnEndsWithItsSource(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	bob := e.user("bob", false, "user")
	cy := e.user("cy", false, "user")
	d, b, c := e.client(), e.client(), e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, b.signin("bob", pw), 200)
	must(t, c.signin("cy", pw), 200)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Proj"}), 201)
	must(t, d.put("/Proj/a.txt", "a"), 200)
	// Dan shares with Bob, who may share on; Bob makes an editable link
	// and shares with Cy, who may edit.
	s := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/Proj", "type": "user", "withId": bob.ID, "permissions": 31}), 201)
	sid := itoa(int64(s.body["id"].(float64)))
	token := linkTo(t, b, "/Proj", 15)
	must(t, b.do("POST", "/api/v1/shares", map[string]any{"path": "/Proj", "type": "user", "withId": cy.ID, "permissions": 15}), 201)
	v := e.client()
	v.csrf, v.basic = "", []string{"anyone", ""}
	dav := "/public.php/dav/files/" + token
	if res, body := v.raw("PUT", dav+"/v1.txt", strings.NewReader("v"), nil); res.StatusCode != 201 {
		t.Fatalf("the link while Bob may edit: %d %s", res.StatusCode, body)
	}
	must(t, c.put("/Proj/c1.txt", "c"), 200)

	// Dan narrows Bob's share to reading (still to share on).
	must(t, d.do("PATCH", "/api/v1/shares/"+sid, map[string]any{"permissions": 17}), 200)
	if res, body := v.raw("PUT", dav+"/v2.txt", strings.NewReader("v"), nil); res.StatusCode != 403 {
		t.Fatalf("a write through Bob's link once Bob may only read: %d %s", res.StatusCode, body)
	}
	if res, body := v.raw("GET", dav+"/a.txt", nil, nil); res.StatusCode != 200 || string(body) != "a" {
		t.Fatalf("a read through Bob's link: %d %s", res.StatusCode, body)
	}
	if r := c.put("/Proj/c2.txt", "c"); r.status != 403 {
		t.Fatalf("Cy's write once Bob may only read: %d %s", r.status, r.raw)
	}
	if r := must(t, c.do("GET", "/api/v1/files/list?path=/Proj", nil), 200); !strings.Contains(string(r.raw), `"name":"a.txt"`) {
		t.Fatalf("Cy still reads: %s", r.raw)
	}

	// Dan removes Bob's share: the link and Cy's share end with it.
	must(t, d.do("DELETE", "/api/v1/shares/"+sid, nil), 204)
	if r := v.do("GET", "/api/v1/public/"+token, nil); r.status != 404 {
		t.Fatalf("Bob's link after Bob lost the folder: %d %s", r.status, r.raw)
	}
	if res, _ := v.raw("GET", dav+"/a.txt", nil, nil); res.StatusCode != 404 {
		t.Fatalf("Bob's link over WebDAV after Bob lost the folder: %d", res.StatusCode)
	}
	if r := must(t, c.do("GET", "/api/v1/files/list?path=/", nil), 200); strings.Contains(string(r.raw), "Proj") {
		t.Fatalf("Cy still has the folder: %s", r.raw)
	}
	if r := must(t, d.do("GET", "/api/v1/shares?path=/Proj", nil), 200); len(r.body["shares"].([]any)) != 0 {
		t.Fatalf("shares left on the folder: %s", r.raw)
	}

	// A link the owner made is untouched by all this.
	own := linkTo(t, d, "/Proj", 1)
	must(t, v.do("GET", "/api/v1/public/"+own, nil), 200)
}

// TestLinkLimitsHoldOverWebDAV: public WebDAV counts downloads against a
// link's limit and gives no stored bytes for a link that hides downloads
// or whose maker's policy watermarks what links show. Seen failing before
// the fix: every GET at /public.php answered 200 with the file as stored,
// uncounted, for all three links.
func TestLinkLimitsHoldOverWebDAV(t *testing.T) {
	e := newEnv(t)
	e.user("boss", true, "")
	dan := e.user("dan", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Lim"}), 201)
	must(t, d.put("/Lim/a.txt", "abcd"), 200)
	v := e.client()
	v.csrf, v.basic = "", []string{"anyone", ""}
	get := func(token string, hdr map[string]string) (int, string) {
		res, b := v.raw("GET", "/public.php/dav/files/"+token+"/a.txt", nil, hdr)
		return res.StatusCode, string(b)
	}

	// Two downloads allowed: a piece from the middle is no download, the
	// file from its start is, whole or as a first piece.
	l := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/Lim", "type": "link", "permissions": 1, "downloadLimit": 2}), 201)
	limited := l.body["token"].(string)
	if st, b := get(limited, map[string]string{"Range": "bytes=1-2"}); st != 206 || b != "bc" {
		t.Fatalf("a piece: %d %q", st, b)
	}
	if st, b := get(limited, nil); st != 200 || b != "abcd" {
		t.Fatalf("the first download: %d %q", st, b)
	}
	if st, b := get(limited, map[string]string{"Range": "bytes=0-1"}); st != 206 || b != "ab" {
		t.Fatalf("the second download, by its first piece: %d %q", st, b)
	}
	if st, b := get(limited, nil); st != 410 {
		t.Fatalf("a third download of two allowed: %d %q", st, b)
	}
	if r := must(t, d.do("GET", "/api/v1/shares?path=/Lim", nil), 200); !strings.Contains(string(r.raw), `"downloadCount":2`) {
		t.Fatalf("the count: %s", r.raw)
	}

	// Downloads hidden: listed and described, never handed out.
	l = must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/Lim", "type": "link", "permissions": 1, "hideDownload": true}), 201)
	hidden := l.body["token"].(string)
	if st, b := get(hidden, nil); st != 403 || strings.Contains(b, "abcd") {
		t.Fatalf("a link that hides downloads: %d %q", st, b)
	}
	if res, _ := v.raw("PROPFIND", "/public.php/dav/files/"+hidden+"/", nil, map[string]string{"Depth": "1"}); res.StatusCode != 207 {
		t.Fatalf("its listing: %d", res.StatusCode)
	}
	if res, _ := v.raw("HEAD", "/public.php/dav/files/"+hidden+"/a.txt", nil, nil); res.StatusCode != 200 {
		t.Fatalf("its HEAD: %d", res.StatusCode)
	}

	// A plain link is as before, and then its maker comes under a policy
	// that watermarks what links show.
	plain := linkTo(t, d, "/Lim", 1)
	if st, b := get(plain, nil); st != 200 || b != "abcd" {
		t.Fatalf("a plain link: %d %q", st, b)
	}
	ward := groupID(t, e, "Ward 4")
	if err := e.app.Users.SetGroups(context.Background(), audit.Actor{Name: "test"}, dan.ID, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "watermarkLinks": true})
	if st, b := get(plain, nil); st != 403 || strings.Contains(b, "abcd") {
		t.Fatalf("a link under a policy that watermarks links: %d %q", st, b)
	}
}

// TestLinkVisitorIsNotTheOwner: a link's visitor acts with the owner's
// id on the files, and with nothing else of the owner's: no stars set or
// shown, no tags or share marks shown, the shared folder itself neither
// deleted nor moved, and through an upload-only link nothing described
// at all. Seen failing before the fix: PROPPATCH through a read-only link
// starred the owner's file (207, 200 OK) and PROPFIND showed the owner's
// star and share kinds; HEAD on a guessed name through a drop link
// answered 200 with the size; DELETE of the link's root sent the shared
// folder to the owner's trash (204).
func TestLinkVisitorIsNotTheOwner(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Open"}), 201)
	must(t, d.put("/Open/a.txt", "secret size"), 200)
	must(t, d.put("/Open/b.txt", "b"), 200)
	if r := d.do("PUT", "/api/v1/files/favourite", map[string]any{"path": "/Open/a.txt", "on": true}); r.status/100 != 2 {
		t.Fatalf("the owner's star: %d %s", r.status, r.raw)
	}
	linkTo(t, d, "/Open/a.txt", 1) // a share mark on a.txt, for the listings below
	look := linkTo(t, d, "/Open", 1)
	edit := linkTo(t, d, "/Open", 15)
	drop := linkTo(t, d, "/Open", 4)
	v := e.client()
	v.csrf, v.basic = "", []string{"anyone", ""}
	at := func(token, p string) string { return "/public.php/dav/files/" + token + p }
	star := func(on string) string {
		return `<?xml version="1.0"?><d:propertyupdate xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><d:set><d:prop><oc:favorite>` + on + `</oc:favorite></d:prop></d:set></d:propertyupdate>`
	}
	favs := func() string {
		return string(must(t, d.do("GET", "/api/v1/files/favourites", nil), 200).raw)
	}

	// Stars: not set, not removed, not shown.
	res, b := v.raw("PROPPATCH", at(look, "/b.txt"), strings.NewReader(star("1")), nil)
	if res.StatusCode != 207 || !strings.Contains(string(b), "403") {
		t.Fatalf("a visitor's star: %d %s", res.StatusCode, b)
	}
	res, b = v.raw("PROPPATCH", at(edit, "/a.txt"), strings.NewReader(star("0")), nil)
	if res.StatusCode != 207 || !strings.Contains(string(b), "403") {
		t.Fatalf("a visitor's unstar: %d %s", res.StatusCode, b)
	}
	if f := favs(); strings.Contains(f, "b.txt") || !strings.Contains(f, "a.txt") {
		t.Fatalf("the owner's favourites after a visitor: %s", f)
	}
	find := `<?xml version="1.0"?><d:propfind xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns" xmlns:nc="` + davns.NC + `"><d:prop><oc:favorite/><oc:share-types/><oc:size/><d:getcontentlength/></d:prop></d:propfind>`
	res, b = v.raw("PROPFIND", at(look, "/"), strings.NewReader(find), map[string]string{"Depth": "1"})
	if res.StatusCode != 207 || !strings.Contains(string(b), "a.txt") {
		t.Fatalf("a visitor's listing: %d %s", res.StatusCode, b)
	}
	if strings.Contains(string(b), "<oc:favorite>1</oc:favorite>") || strings.Contains(string(b), "<oc:share-type>") {
		t.Fatalf("a visitor sees the owner's marks: %s", b)
	}
	// The owner's own listing still has them.
	ap := must(t, d.do("POST", "/api/v1/me/app-passwords", map[string]string{"name": "sync"}), 200)
	own := e.client()
	own.origin, own.basic = "", []string{"dan", ap.body["secret"].(string)}
	if res, b := own.raw("PROPFIND", "/remote.php/dav/files/dan/Open/", strings.NewReader(find), map[string]string{"Depth": "1"}); res.StatusCode != 207 ||
		!strings.Contains(string(b), "<oc:favorite>1</oc:favorite>") || !strings.Contains(string(b), "<oc:share-type>") {
		t.Fatalf("the owner's listing: %d %s", res.StatusCode, b)
	}
	report := `<oc:filter-files xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><oc:filter-rules><oc:favorite>1</oc:favorite></oc:filter-rules></oc:filter-files>`
	if res, b := v.raw("REPORT", at(look, "/"), strings.NewReader(report), nil); res.StatusCode != 207 || strings.Contains(string(b), "a.txt") {
		t.Fatalf("a visitor's report of favourites: %d %s", res.StatusCode, b)
	}

	// An upload-only link: nothing below its top is described, whether it
	// is there or not; uploads still arrive.
	for _, name := range []string{"/a.txt", "/nothing-here.txt"} {
		if res, _ := v.raw("HEAD", at(drop, name), nil, nil); res.StatusCode != 403 {
			t.Fatalf("HEAD %s through a drop link: %d (length %s)", name, res.StatusCode, res.Header.Get("Content-Length"))
		}
		if res, _ := v.raw("PROPFIND", at(drop, name), nil, map[string]string{"Depth": "0"}); res.StatusCode != 403 {
			t.Fatalf("PROPFIND %s through a drop link: %d", name, res.StatusCode)
		}
	}
	if res, b := v.raw("PUT", at(drop, "/dropped.txt"), strings.NewReader("x"), nil); res.StatusCode != 201 {
		t.Fatalf("an upload through a drop link: %d %s", res.StatusCode, b)
	}

	// The shared folder itself is not the visitor's to delete or move.
	if res, _ := v.raw("DELETE", at(edit, "/"), nil, nil); res.StatusCode != 403 {
		t.Fatalf("DELETE of a link's root: %d", res.StatusCode)
	}
	if res, _ := v.raw("MOVE", at(edit, "/"), nil, map[string]string{"Destination": e.base + at(edit, "/inside")}); res.StatusCode/100 == 2 {
		t.Fatalf("MOVE of a link's root: %d", res.StatusCode)
	}
	if r := must(t, d.do("GET", "/api/v1/files/list?path=/Open", nil), 200); !strings.Contains(string(r.raw), `"name":"a.txt"`) || !strings.Contains(string(r.raw), `"name":"dropped.txt"`) {
		t.Fatalf("the shared folder afterwards: %s", r.raw)
	}
	// What is in it still is, for a link that may delete.
	if res, _ := v.raw("DELETE", at(edit, "/b.txt"), nil, nil); res.StatusCode != 204 {
		t.Fatalf("DELETE of a file through an editable link: %d", res.StatusCode)
	}
}

// TestLinkUploadGoesIntoItsFolder: an upload through an editable link
// lands in the folder the visitor named, under a free name there. Seen
// failing before the fix: the folder was dropped and the file stored at
// the link's top ("/a.txt" for an upload into /Reports).
func TestLinkUploadGoesIntoItsFolder(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Team"}), 201)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Team/Reports"}), 201)
	must(t, d.put("/Team/Reports/a.txt", "old"), 200)
	must(t, d.put("/Team/file.txt", "a file"), 200)
	edit := linkTo(t, d, "/Team", 15)
	drop := linkTo(t, d, "/Team", 4)
	v := e.client()
	upload := func(token string, start map[string]any, body string) (string, int) {
		t.Helper()
		start["size"] = len(body)
		up := v.do("POST", "/api/v1/public/"+token+"/uploads", start)
		if up.status != 201 {
			return "", up.status
		}
		id := up.body["id"].(string)
		if res, b := v.raw("PUT", "/api/v1/public/"+token+"/uploads/"+id+"/1", strings.NewReader(body), nil); res.StatusCode/100 != 2 {
			t.Fatalf("chunk: %d %s", res.StatusCode, b)
		}
		if r := v.do("POST", "/api/v1/public/"+token+"/uploads/"+id+"/finish", map[string]any{"size": len(body)}); r.status/100 != 2 {
			t.Fatalf("finish: %d %s", r.status, r.raw)
		}
		return up.body["path"].(string), 201
	}
	read := func(p string) string {
		_, b := d.raw("GET", "/api/v1/files/content?path="+q(p), nil, nil)
		return string(b)
	}

	// Into the folder, beside what is there: never over it.
	if p, _ := upload(edit, map[string]any{"name": "a.txt", "dir": "/Reports"}, "new"); p != "/Reports/a (2).txt" {
		t.Fatalf("an upload into /Reports beside a.txt went to %q", p)
	}
	if p, _ := upload(edit, map[string]any{"name": "b.txt", "dir": "/Reports/"}, "b"); p != "/Reports/b.txt" {
		t.Fatalf("an upload into /Reports went to %q", p)
	}
	if read("/Team/Reports/a.txt") != "old" || read("/Team/Reports/a (2).txt") != "new" || read("/Team/Reports/b.txt") != "b" {
		t.Fatal("the uploads are not where they were sent")
	}
	if r := must(t, d.do("GET", "/api/v1/files/list?path=/Team", nil), 200); strings.Contains(string(r.raw), `"name":"a.txt"`) || strings.Contains(string(r.raw), `"name":"b.txt"`) {
		t.Fatalf("an upload landed at the link's top: %s", r.raw)
	}
	// A name never chooses the folder, a folder that is not there or is a
	// file takes nothing, and nothing leaves the shared folder.
	if p, _ := upload(edit, map[string]any{"name": "Reports/../../c.txt"}, "c"); p != "/c.txt" {
		t.Fatalf("a name with folders in it went to %q", p)
	}
	if _, st := upload(edit, map[string]any{"name": "x.txt", "dir": "/Nowhere"}, "x"); st != 404 {
		t.Fatalf("an upload into a folder that is not there: %d", st)
	}
	if _, st := upload(edit, map[string]any{"name": "x.txt", "dir": "/file.txt"}, "x"); st/100 == 2 {
		t.Fatalf("an upload into a file: %d", st)
	}
	if _, st := upload(edit, map[string]any{"name": "x.txt", "dir": "/../"}, "x"); st/100 == 2 {
		t.Fatalf("an upload above the shared folder: %d", st)
	}
	// A drop's uploads go to its top whatever folder is named, and the
	// visitor is told their own name back.
	if p, _ := upload(drop, map[string]any{"name": "c.txt", "dir": "/Reports"}, "dropped"); p != "/c.txt" {
		t.Fatalf("a drop's answer: %q", p)
	}
	if read("/Team/c (2).txt") != "dropped" {
		t.Fatal("a drop's upload is not at the top under a free name")
	}
}
