package webdav_test

import (
	"strings"
	"testing"
)

// PROPPATCH {DAV:}lastmodified sets a file's and a folder's time; a
// folder keeps its own until something is written in it. A
// bad value refuses the whole request; getlastmodified stays protected.
func TestSetTimes(t *testing.T) {
	e := newEnv(t)
	_, s := e.user("dan")
	d := func(method, path, body string, h map[string]string) resp {
		return e.do(method, "/remote.php/dav/files/dan"+path, "dan", s, body, h)
	}
	set := func(v string) string {
		return `<?xml version="1.0"?><d:propertyupdate xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><d:set><d:prop>` +
			`<d:lastmodified>` + v + `</d:lastmodified><oc:favorite>1</oc:favorite></d:prop></d:set></d:propertyupdate>`
	}
	lastmod := func(p string) string {
		t.Helper()
		r := want(t, d("PROPFIND", p, `<d:propfind xmlns:d="DAV:"><d:prop><d:getlastmodified/></d:prop></d:propfind>`, map[string]string{"Depth": "0"}), 207)
		_, after, _ := strings.Cut(r.body, "<d:getlastmodified>")
		v, _, _ := strings.Cut(after, "<")
		return v
	}
	want(t, d("MKCOL", "/Old", "", nil), 201)
	want(t, d("MKCOL", "/Old/Inner", "", nil), 201)
	want(t, d("PUT", "/Old/a.txt", "hello", nil), 201)

	// 2 Feb 2002 on the file, then 1 Jan 2001 00:00:00 UTC on the folders,
	// deepest first: setting a time inside is a change that moves the
	// folders above it on, as a client copying a tree knows.
	want(t, d("PROPPATCH", "/Old/a.txt", set("1012608000"), nil), 207)
	pp := want(t, d("PROPPATCH", "/Old/Inner", set("978307200"), nil), 207)
	if !strings.Contains(pp.body, "200 OK") || strings.Contains(pp.body, "424") {
		t.Fatal(pp.body)
	}
	want(t, d("PROPPATCH", "/Old", set("978307200"), nil), 207)
	for p, wantTime := range map[string]string{"/Old": "Mon, 01 Jan 2001 00:00:00 GMT", "/Old/Inner": "Mon, 01 Jan 2001 00:00:00 GMT",
		"/Old/a.txt": "Sat, 02 Feb 2002 00:00:00 GMT"} {
		if got := lastmod(p); got != wantTime {
			t.Errorf("%s: %q, want %q", p, got, wantTime)
		}
	}
	// The favourite in the same request applied too.
	got := want(t, d("PROPFIND", "/Old", `<d:propfind xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><d:prop><oc:favorite/></d:prop></d:propfind>`, map[string]string{"Depth": "0"}), 207)
	if !strings.Contains(got.body, "<oc:favorite>1</oc:favorite>") {
		t.Fatal(got.body)
	}
	// A write inside moves the folder's time on, as any change does.
	want(t, d("PUT", "/Old/b.txt", "new", nil), 201)
	if lastmod("/Old") == "Mon, 01 Jan 2001 00:00:00 GMT" {
		t.Error("a write inside left the folder's old time")
	}
	// Bad values and removal refuse everything in the request.
	for _, body := range []string{set("yesterday"), set("-5"),
		`<d:propertyupdate xmlns:d="DAV:"><d:remove><d:prop><d:lastmodified/></d:prop></d:remove></d:propertyupdate>`} {
		pp := want(t, d("PROPPATCH", "/Old/Inner", body, nil), 207)
		if !strings.Contains(pp.body, "409 Conflict") {
			t.Errorf("%s: %s", body, pp.body)
		}
	}
	if got := lastmod("/Old/Inner"); got != "Mon, 01 Jan 2001 00:00:00 GMT" {
		t.Errorf("a refused request changed the time: %s", got)
	}
	// Times from the year 10000 on (no HTTP date has them) are refused on
	// a file and a folder alike, never a server error or a folder dated
	// 1970 (seen live, 2026-12-08).
	for _, v := range []string{"253402300800", "1e300", "9223372036854775807"} {
		for _, p := range []string{"/Old/Inner", "/Old/a.txt"} {
			pp := want(t, d("PROPPATCH", p, set(v), nil), 207)
			if !strings.Contains(pp.body, "409 Conflict") {
				t.Errorf("%s on %s: %s", v, p, pp.body)
			}
		}
	}
	if got := lastmod("/Old/Inner"); got != "Mon, 01 Jan 2001 00:00:00 GMT" {
		t.Errorf("a time past 9999 changed the folder's: %s", got)
	}
	if got := lastmod("/Old/a.txt"); got != "Sat, 02 Feb 2002 00:00:00 GMT" {
		t.Errorf("a time past 9999 changed the file's: %s", got)
	}
	// X-OC-Mtime on a PUT is held to the same times: past the year 9999
	// the file is written with no time of its own (never a server error)
	// and the time is not said to be accepted.
	for _, v := range []string{"253402300800", "1e300"} {
		r := d("PUT", "/Old/far.txt", "far", map[string]string{"X-OC-Mtime": v})
		if r.status != 201 && r.status != 204 || r.header.Get("X-OC-MTime") == "accepted" {
			t.Errorf("X-OC-Mtime %s: %d %q", v, r.status, r.header.Get("X-OC-MTime"))
		}
		if got := lastmod("/Old/far.txt"); strings.Contains(got, "10000") || strings.Contains(got, "1970") {
			t.Errorf("X-OC-Mtime %s gave the file %s", v, got)
		}
	}
	// getlastmodified itself stays read-only.
	pp = want(t, d("PROPPATCH", "/Old", `<d:propertyupdate xmlns:d="DAV:"><d:set><d:prop><d:getlastmodified>x</d:getlastmodified></d:prop></d:set></d:propertyupdate>`, nil), 207)
	if !strings.Contains(pp.body, "403 Forbidden") {
		t.Fatal(pp.body)
	}
}
