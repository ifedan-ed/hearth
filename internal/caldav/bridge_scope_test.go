package caldav_test

// What the phone bridge is shown is shown to it alone. Everything in
// this branch of work that a DAV client could see (the home's order) is
// for sign-ins with a mail program's app password
// (auth.ScopeMail), which is what Hearth Mail's ActiveSync passes on.
// A calendar app with an ordinary app password gets, byte for byte,
// what it got before; the files in testdata are that answer, captured
// from the code before this work.

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"hearth/internal/db"
)

// syncNumberRe is the one thing that differs between two fresh accounts'
// answers: the number in a sync token (it counts every change the
// database has seen).
var syncNumberRe = regexp.MustCompile(`http://sabre\.io/ns/sync/\d+`)

func normalHome(body string) string {
	return strings.TrimSpace(syncNumberRe.ReplaceAllString(body, "http://sabre.io/ns/sync/N"))
}

// mainHomeStatements is how many statements the home's listing ran
// before this work (measured on the same code the testdata is from, the
// second listing of a fresh account).
const mainHomeStatements = 25

// An ordinary app password: the calendar home of a fresh account is
// main's answer exactly, for the properties the bridge names and for
// allprop. Differences allowed: none (sync numbers are normalised on
// both sides). And it costs the statements it cost.
func TestOrdinaryClientsSeeMainsHome(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	home := "/remote.php/dav/calendars/ada/"
	for _, c := range []struct{ file, body string }{
		{"testdata/home-main-named.xml", propfindCollections},
		{"testdata/home-main-allprop.xml", ""},
	} {
		want, err := os.ReadFile(c.file)
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"Depth", "1"}
		if c.body != "" {
			args = append(args, "Content-Type", "application/xml; charset=utf-8")
		}
		r := must(t, e.do(ada, "PROPFIND", home, c.body, args...), 207)
		if got := normalHome(r.body); got != normalHome(string(want)) {
			t.Errorf("%s: the home's answer for an ordinary app password is not main's.\n got: %s\nwant: %s", c.file, got, normalHome(string(want)))
		}
	}
	before := db.QueryCount()
	must(t, e.do(ada, "PROPFIND", home, propfindCollections, "Depth", "1", "Content-Type", "application/xml; charset=utf-8"), 207)
	if n := db.QueryCount() - before; n != mainHomeStatements {
		t.Errorf("the home's listing ran %d statements for an ordinary app password; before this work it ran %d", n, mainHomeStatements)
	}
}

// An ordinary app password on an account with a journal calendar of its
// own and a calendar shared with it: the home is main's answer exactly
// (the files are main's answer, captured on origin/main a46e8da17 with
// the same steps).
func TestOrdinaryClientsSeeMainsSharedHome(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	bob := e.user("bob", "Bob")
	home := "/remote.php/dav/calendars/ada/"
	mk := `<?xml version="1.0" encoding="utf-8"?><c:mkcalendar xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:set><d:prop><d:displayname>Journal</d:displayname><c:supported-calendar-component-set><c:comp name="VJOURNAL"/></c:supported-calendar-component-set></d:prop></d:set></c:mkcalendar>`
	must(t, e.do(ada, "MKCALENDAR", home+"journal/", mk, "Content-Type", "application/xml"), 201)
	e.do(bob, "PROPFIND", "/remote.php/dav/calendars/bob/", "", "Depth", "1")
	must(t, e.do(bob, "POST", "/remote.php/dav/calendars/bob/personal/", `<cs:share xmlns:d="DAV:" xmlns:cs="http://calendarserver.org/ns/"><cs:set><d:href>mailto:ada@example.org</d:href><cs:read-write/></cs:set></cs:share>`), 200)
	for _, c := range []struct{ file, body string }{
		{"testdata/home-main-shared-named.xml", propfindCollections},
		{"testdata/home-main-shared-allprop.xml", ""},
	} {
		want, err := os.ReadFile(c.file)
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"Depth", "1"}
		if c.body != "" {
			args = append(args, "Content-Type", "application/xml; charset=utf-8")
		}
		r := must(t, e.do(ada, "PROPFIND", home, c.body, args...), 207)
		if got := normalHome(r.body); got != normalHome(string(want)) {
			t.Errorf("%s: the home's answer for an ordinary app password is not main's.\n got: %s\nwant: %s", c.file, got, normalHome(string(want)))
		}
	}
}

// Phones keep their notes in Hearth's own apps, not in a CalDAV view:
// a mail program's sign-in is shown no Notes collection either, and the
// address that once held one is no collection (404).
func TestNoNotesViewForAnyone(t *testing.T) {
	e := newEnv(t)
	ada := e.phone("ada", "Ada")
	home := "/remote.php/dav/calendars/ada/"
	lacks(t, must(t, e.do(ada, "PROPFIND", home, propfindCollections, "Depth", "1", "Content-Type", "application/xml; charset=utf-8"), 207), "~notes", "VJOURNAL")
	if r := e.do(ada, "PROPFIND", home+"~notes/", "", "Depth", "0"); r.status != 404 {
		t.Fatalf("PROPFIND ~notes with a Mail app password: %d", r.status)
	}
}
