package ncimport

import (
	"strings"
	"testing"
)

func TestParsing(t *testing.T) {
	for in, want := range map[string]string{"#E9322DFF": "#e9322d", "#0082c9": "#0082c9", "blue": "", "#12345": ""} {
		if got := color(in); got != want {
			t.Errorf("color(%q) = %q", in, got)
		}
	}
	for in, want := range map[string]int32{"PT4H": 4 * 3600, "P1D": 86400, "P1W": 7 * 86400, "PT30M": 1800, "": 0, "soon": 0} {
		if got := refreshSeconds(in); got != want {
			t.Errorf("refreshSeconds(%q) = %d", in, got)
		}
	}
	if z := zoneOf("BEGIN:VCALENDAR\r\nBEGIN:VTIMEZONE\r\nTZID:Europe/Berlin\r\nEND:VTIMEZONE\r\nEND:VCALENDAR\r\n"); z != "Europe/Berlin" {
		t.Errorf("zone %q", z)
	}
	ics := "BEGIN:VCALENDAR\r\nBEGIN:VTIMEZONE\r\nTZID:X\r\nEND:VTIMEZONE\r\nBEGIN:VEVENT\r\nBEGIN:VALARM\r\nUID:alarm-1\r\n" +
		"END:VALARM\r\nUID:event-\r\n 1\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	if u := uidOf([]byte(ics)); u != "event-1" {
		t.Errorf("uid %q (an alarm's UID or a folded line misread)", u)
	}
	if u := uidOf([]byte("BEGIN:VCARD\nVERSION:3.0\nUID;VALUE=TEXT:card-1\nEND:VCARD\n")); u != "card-1" {
		t.Errorf("vcard uid %q", u)
	}
	if p := parentsOf("/a/b/c.txt"); strings.Join(p, ",") != "/a,/a/b" {
		t.Errorf("parents %v", p)
	}
	ms := `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns" xmlns:nc="http://nextcloud.org/ns">
<d:response><d:href>/remote.php/dav/files/nora/A%20b/%23x.txt</d:href>
<d:propstat><d:prop><d:getetag>&quot;e1&quot;</d:getetag><d:getcontentlength>12</d:getcontentlength><oc:favorite>1</oc:favorite>
<nc:system-tags><nc:system-tag nc:id="3">Project X</nc:system-tag></nc:system-tags><oc:owner-id>nora</oc:owner-id>
<d:getlastmodified>Tue, 24 Nov 2026 11:21:02 GMT</d:getlastmodified></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat>
<d:propstat><d:prop><nc:is-encrypted/></d:prop><d:status>HTTP/1.1 404 Not Found</d:status></d:propstat></d:response>
<d:response><d:href>/remote.php/dav/files/nora/Shared/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype>
<nc:mount-type>shared</nc:mount-type></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`
	rs, err := parseMultistatus(strings.NewReader(ms))
	if err != nil {
		t.Fatal(err)
	}
	n := &nextcloud{user: "nora"}
	e := n.entry(rs[0])
	if e.Path != "/A b/#x.txt" || e.ETag != "e1" || e.Size != 12 || !e.Favorite || len(e.Tags) != 1 || e.Tags[0] != "Project X" ||
		e.MTime.Unix() != 1795519262 || e.Left != "" {
		t.Errorf("entry %+v", e)
	}
	if s := n.entry(rs[1]); !s.IsDir || s.Left != "shared with the account" {
		t.Errorf("shared folder %+v", s)
	}
}
