package webdav_test

import (
	"fmt"
	"strings"
	"testing"
)

const lockAll = `<?xml version="1.0"?><D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype></D:lockinfo>`

// A condition a client sends holds for every method that changes something,
// not PUT alone (RFC 9110 13.2.1): what changed since the client looked is
// not deleted, moved away or copied.
func TestConditionsOnEveryMethod(t *testing.T) {
	e := newEnv(t)
	_, s := e.user("dan")
	d := func(method, path, body string, h map[string]string) resp {
		return e.do(method, "/remote.php/dav/files/dan"+path, "dan", s, body, h)
	}
	dest := map[string]string{"MOVE": "/b.txt", "COPY": "/c.txt"}
	for _, m := range []string{"DELETE", "MOVE", "COPY"} {
		p := "/" + m + ".txt"
		old := want(t, d("PUT", p, "one", nil), 201).header.Get("ETag")
		now := want(t, d("PUT", p, "two, of another device", nil), 204).header.Get("ETag")
		to := e.base + "/remote.php/dav/files/dan" + dest[m]
		for name, h := range map[string]map[string]string{
			"If-Match":            {"If-Match": old, "Destination": to},
			"If-Unmodified-Since": {"If-Unmodified-Since": "Tue, 14 Nov 2023 22:13:20 GMT", "Destination": to},
		} {
			if r := d(m, p, "", h); r.status != 412 {
				t.Errorf("%s with %s of a file that changed since: %d, want 412", m, name, r.status)
			}
			if g := d("GET", p, "", nil); g.body != "two, of another device" {
				t.Errorf("after %s with %s: %d", m, name, g.status)
				now = d("PUT", p, "two, of another device", nil).header.Get("ETag")
			}
			if dest[m] != "" {
				d("DELETE", dest[m], "", nil)
			}
		}
		if r := d(m, p, "", map[string]string{"If-Match": now, "Destination": to}); r.status/100 != 2 {
			t.Errorf("%s with the file's own etag: %d", m, r.status)
		}
	}
	want(t, d("PUT", "/a.txt", "one", nil), 201)
	if r := d("PUT", "/a.txt", "two", map[string]string{"If-Unmodified-Since": "Tue, 14 Nov 2023 22:13:20 GMT"}); r.status != 412 {
		t.Errorf("PUT over a file changed since a date: %d, want 412", r.status)
	}
	want(t, d("DELETE", "/a.txt", "", map[string]string{"If-Match": "*"}), 204)
}

// The finish of an upload in parts holds to what its client asks about the
// file it replaces: Nextcloud's desktop client names the file and its etag
// in If (RFC 4918 10.4), any client may say Overwrite: F (10.6).
func TestUploadFinishConditions(t *testing.T) {
	e := newEnv(t)
	_, s := e.user("dan")
	file := e.base + "/remote.php/dav/files/dan/big.bin"
	upload := func(id string, h map[string]string) resp {
		t.Helper()
		up := "/remote.php/dav/uploads/dan/" + id
		want(t, e.do("MKCOL", up, "dan", s, "", map[string]string{"Destination": file}), 201)
		want(t, e.do("PUT", up+"/1", "dan", s, id, map[string]string{"Destination": file}), 201)
		h["Destination"] = file
		return e.do("MOVE", up+"/.file", "dan", s, "", h)
	}
	want(t, upload("first", map[string]string{}), 201)
	if r := upload("second", map[string]string{"Overwrite": "F"}); r.status != 412 {
		t.Errorf("Overwrite: F over a file: %d, want 412", r.status)
	}
	if r := upload("third", map[string]string{"If-None-Match": "*"}); r.status != 412 {
		t.Errorf("If-None-Match: * over a file: %d, want 412", r.status)
	}
	if g := e.do("GET", "/remote.php/dav/files/dan/big.bin", "dan", s, "", nil); g.body != "first" {
		t.Errorf("the file is %q now", g.body)
	}
	etag := want(t, e.do("PUT", "/remote.php/dav/files/dan/big.bin", "dan", s, "again", nil), 204).header.Get("ETag")
	for _, name := range []string{file, "/remote.php/dav/files/dan/big.bin"} {
		r := upload("fourth"+etag[1:5], map[string]string{"If": "<" + name + "> ([" + etag + "])"})
		if r.status != 204 {
			t.Errorf("If with the file's own etag (%s): %d, want 204", name, r.status)
			continue
		}
		etag = r.header.Get("ETag")
	}
	if r := upload("fifth", map[string]string{"If": `<` + file + `> (["old"])`}); r.status != 412 {
		t.Errorf("If with an old etag: %d, want 412", r.status)
	}
}

// Locks go with what they were on (RFC 4918 9.6, 9.9: a DELETE destroys
// the locks on what it deletes, a MOVE takes none along), and a folder is
// not deleted, moved or replaced from under someone's lock inside it
// (7.4, 9.6.1).
func TestLocksAndTheirResources(t *testing.T) {
	e := newEnv(t)
	_, s := e.user("dan")
	d := func(method, path, body string, h map[string]string) resp {
		return e.do(method, "/remote.php/dav/files/dan"+path, "dan", s, body, h)
	}
	lock := func(p string) string {
		t.Helper()
		return strings.Trim(want(t, d("LOCK", p, lockAll, nil), 200).header.Get("Lock-Token"), "<>")
	}
	dest := func(p string) string { return e.base + "/remote.php/dav/files/dan" + p }

	want(t, d("PUT", "/a.txt", "1", nil), 201)
	tok := lock("/a.txt")
	want(t, d("DELETE", "/a.txt", "", map[string]string{"If": "(<" + tok + ">)"}), 204)
	if r := d("PUT", "/a.txt", "new", nil); r.status != 201 {
		t.Errorf("a new file where a locked one was deleted: %d, want 201", r.status)
	}
	want(t, d("PUT", "/m.txt", "1", nil), 201)
	tok = lock("/m.txt")
	want(t, d("MOVE", "/m.txt", "", map[string]string{"If": "(<" + tok + ">)", "Destination": dest("/n.txt")}), 201)
	if r := d("PUT", "/m.txt", "new", nil); r.status != 201 {
		t.Errorf("a new file where a locked one was moved away: %d, want 201", r.status)
	}

	want(t, d("MKCOL", "/Other", "", nil), 201)
	for i, c := range []struct{ method, from, to string }{
		{"DELETE", "Dir", ""}, {"MOVE", "Dir", "/Elsewhere"}, {"MOVE", "/Other", "Dir"}, {"COPY", "/Other", "Dir"},
	} {
		dir := fmt.Sprint("/Case", i)
		want(t, d("MKCOL", dir, "", nil), 201)
		want(t, d("PUT", dir+"/open.txt", "1", nil), 201)
		lock(dir + "/open.txt")
		h := map[string]string{}
		if c.to != "" {
			h["Destination"] = dest(strings.Replace(c.to, "Dir", dir, 1))
		}
		if r := d(c.method, strings.Replace(c.from, "Dir", dir, 1), "", h); r.status != 423 {
			t.Errorf("%s of %s to %q with a locked file in Dir: %d, want 423", c.method, c.from, c.to, r.status)
			d("MKCOL", "/Other", "", nil)
		}
	}
	want(t, d("MKCOL", "/Dir", "", nil), 201)
	want(t, d("PUT", "/Dir/open.txt", "1", nil), 201)
	tok = lock("/Dir/open.txt")
	want(t, d("GET", "/Dir/open.txt", "", nil), 200)
	want(t, d("PUT", "/Dir/beside.txt", "1", nil), 201)
	want(t, d("DELETE", "/Dir", "", map[string]string{"If": "<" + dest("/Dir/open.txt") + "> (<" + tok + ">)"}), 204)
}

// TestFolderInLockedFolder: who holds a folder's lock can make a folder
// in it, and copy one there without its contents; others cannot.
func TestFolderInLockedFolder(t *testing.T) {
	e := newEnv(t)
	_, s := e.user("dan")
	d := func(method, path string, h map[string]string) resp {
		body := ""
		if method == "LOCK" {
			body = lockAll
		}
		return e.do(method, "/remote.php/dav/files/dan"+path, "dan", s, body, h)
	}
	url := e.base + "/remote.php/dav/files/dan"
	want(t, d("MKCOL", "/Dir", nil), 201)
	want(t, d("MKCOL", "/Other", nil), 201)
	tok := strings.Trim(want(t, d("LOCK", "/Dir", map[string]string{"Depth": "infinity"}), 200).header.Get("Lock-Token"), "<>")
	held := "<" + url + "/Dir> (<" + tok + ">)"
	want(t, d("MKCOL", "/Dir/a", nil), 423)
	want(t, d("MKCOL", "/Dir/a", map[string]string{"If": held}), 201)
	want(t, d("COPY", "/Other", map[string]string{"Depth": "0", "Destination": url + "/Dir/b"}), 423)
	want(t, d("COPY", "/Other", map[string]string{"Depth": "0", "Destination": url + "/Dir/b", "If": held}), 201)
}
