package webdav_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"hearth/internal/orgpolicy"
)

// TestRepeatedProperties: a property named many times in one PROPFIND or
// REPORT is answered once for each entry, and a request that names
// hundreds, or very long ones, is refused.
func TestRepeatedProperties(t *testing.T) {
	e := newEnv(t)
	_, secret := e.user("dan")
	const root = "/remote.php/dav/files/dan/"
	want(t, e.do("PUT", root+"a.txt", "dan", secret, "x", nil), 201)
	want(t, e.do("PROPPATCH", root+"a.txt", "dan", secret,
		`<d:propertyupdate xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><d:set><d:prop><oc:favorite>1</oc:favorite></d:prop></d:set></d:propertyupdate>`, nil), 207)
	var different strings.Builder
	for i := range 300 {
		fmt.Fprintf(&different, "<p%d/>", i)
	}
	for method, body := range map[string]string{
		"PROPFIND": `<d:propfind xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><d:prop>%s</d:prop></d:propfind>`,
		"REPORT":   `<oc:filter-files xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><d:prop>%s</d:prop><oc:filter-rules><oc:favorite>1</oc:favorite></oc:filter-rules></oc:filter-files>`,
	} {
		ask := func(props string) resp {
			return e.do(method, root, "dan", secret, fmt.Sprintf(body, props), map[string]string{"Depth": "1"})
		}
		r := want(t, ask(strings.Repeat("<d:getetag/><d:nothing/>", 1000)), 207)
		entries := strings.Count(r.body, "<d:response>")
		if n := strings.Count(r.body, "<d:getetag>"); entries == 0 || n != entries {
			t.Errorf("%s: %d getetag for %d entries", method, n, entries)
		}
		if n := strings.Count(r.body, "<d:nothing>"); n != entries {
			t.Errorf("%s: %d of a property that is not there for %d entries", method, n, entries)
		}
		want(t, ask(different.String()), 400)
		want(t, ask("<"+strings.Repeat("n", 20<<10)+"/>"), 400)
	}
	// A PROPPATCH keeps the declarations around each property: many small
	// ones under a long one are refused too.
	want(t, e.do("PROPPATCH", root+"a.txt", "dan", secret, `<d:propertyupdate xmlns:d="DAV:" xmlns:x="`+strings.Repeat("u", 100<<10)+
		`"><d:set><d:prop>`+strings.Repeat("<d:one>1</d:one>", 50)+`</d:prop></d:set></d:propertyupdate>`, nil), 400)
}

// TestStoredPropertiesHaveRoom: what clients store on one item has a limit
// in all; what fits is kept, and can be replaced and removed at the limit.
func TestStoredPropertiesHaveRoom(t *testing.T) {
	e := newEnv(t)
	_, secret := e.user("dan")
	const file = "/remote.php/dav/files/dan/a.txt"
	want(t, e.do("PUT", file, "dan", secret, "x", nil), 201)
	value := strings.Repeat("v", 60<<10)
	patch := func(op string, i int) resp {
		return e.do("PROPPATCH", file, "dan", secret, fmt.Sprintf(`<d:propertyupdate xmlns:d="DAV:"><d:%s><d:prop><p%d>%s</p%d></d:prop></d:%s></d:propertyupdate>`,
			op, i, value, i, op), nil)
	}
	for i := range 4 {
		want(t, patch("set", i), 207)
	}
	want(t, patch("set", 4), 507)
	want(t, patch("set", 0), 207)
	want(t, patch("remove", 0), 207)
	want(t, patch("set", 4), 207)
	r := want(t, e.do("PROPFIND", file, "dan", secret, `<d:propfind xmlns:d="DAV:"><d:prop><d:getetag/><p4/></d:prop></d:propfind>`,
		map[string]string{"Depth": "0"}), 207)
	if !strings.Contains(r.body, value) {
		t.Error("a stored property is not in the answer")
	}
}

// TestLockOwnerIsValidXML: the owner a LOCK names is given back to every
// client as it was sent, so one that is no valid XML is refused.
func TestLockOwnerIsValidXML(t *testing.T) {
	e := newEnv(t)
	_, secret := e.user("dan")
	const file = "/remote.php/dav/files/dan/a.txt"
	want(t, e.do("PUT", file, "dan", secret, "x", nil), 201)
	lock := func(owner string) resp {
		return e.do("LOCK", file, "dan", secret, `<d:lockinfo xmlns:d="DAV:"><d:lockscope><d:shared/></d:lockscope><d:locktype><d:write/></d:locktype>`+owner+`</d:lockinfo>`, nil)
	}
	want(t, lock(`<d:owner xmlns:x=""><x:a/></d:owner>`), 400)
	want(t, lock(`<d:owner><b><c xmlns:x=""/></b></d:owner>`), 400)
	want(t, lock(`<d:owner><d:href>mailto:dan@example.com</d:href></d:owner>`), 200)
}

// TestEtagBeforeDate: a file replaced by an older one is sent to a client
// that holds the newer, whatever date it asks with.
func TestEtagBeforeDate(t *testing.T) {
	e := newEnv(t)
	_, secret := e.user("dan")
	const file = "/remote.php/dav/files/dan/a.txt"
	first := want(t, e.do("PUT", file, "dan", secret, "first", map[string]string{"X-OC-Mtime": "1700000000"}), 201)
	held := map[string]string{"If-None-Match": first.header.Get("ETag"), "If-Modified-Since": "Tue, 14 Nov 2023 22:13:20 GMT"}
	want(t, e.do("GET", file, "dan", secret, "", held), 304)
	want(t, e.do("PUT", file, "dan", secret, "older", map[string]string{"X-OC-Mtime": "1600000000"}), 204)
	if r := want(t, e.do("GET", file, "dan", secret, "", held), 200); r.body != "older" {
		t.Errorf("%q", r.body)
	}
	want(t, e.do("GET", file, "dan", secret, "", map[string]string{"If-Modified-Since": held["If-Modified-Since"]}), 304)
}

// TestFolderCopiedAloneKeepsThePolicy: COPY of a folder without what is in
// it makes a new folder, which the encryption policy is asked about.
func TestFolderCopiedAloneKeepsThePolicy(t *testing.T) {
	e := newEnv(t)
	_, secret := e.user("dan")
	const root = "/remote.php/dav/files/dan/"
	want(t, e.do("MKCOL", root+"a", "dan", secret, "", nil), 201)
	e.app.Files.SetFolderRule(func(context.Context, int64) (string, error) { return orgpolicy.E2EERequired, nil })
	want(t, e.do("COPY", root+"a", "dan", secret, "", map[string]string{"Depth": "0", "Destination": e.base + root + "b"}), 403)
	want(t, e.do("PROPFIND", root+"b", "dan", secret, "", map[string]string{"Depth": "0"}), 404)
}
