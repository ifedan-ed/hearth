package caldav_test

import (
	"strings"
	"testing"

	"hearth/internal/pim"
)

// TestSharedPrivateEvent: an event marked private or confidential in a
// shared calendar is its time and "Busy" to the person it is shared with,
// in every way a calendar app reads it and in the calendar's export, as on
// the web. Someone who may edit the calendar can neither write over what
// they were not shown nor take it into a calendar of their own. The owner
// and every other event are as they were.
func TestSharedPrivateEvent(t *testing.T) {
	e := newEnv(t)
	ada, bob := e.user("ada", "Ada"), e.user("bob", "Bob Builder")
	secret := ics("p", "DTSTART:20261201T090000Z\nDTEND:20261201T100000Z\nCLASS:PRIVATE\nSUMMARY:Oncology clinic\nLOCATION:Ward 9\nDESCRIPTION:Bring the scans\nX-ALT-DESC:Scans\nRRULE:FREQ=DAILY;COUNT=2")
	must(t, e.do(ada, "PUT", cal+"p.ics", secret), 201)
	must(t, e.do(ada, "PUT", cal+"c.ics", ics("c", "DTSTART:20261202T090000Z\nCLASS:CONFIDENTIAL\nSUMMARY:Oncology board")), 201)
	must(t, e.do(ada, "PUT", cal+"o.ics", ics("o", "DTSTART:20261203T090000Z\nSUMMARY:Open lunch")), 201)
	must(t, e.do(ada, "POST", cal, `<cs:share xmlns:d="DAV:" xmlns:cs="http://calendarserver.org/ns/"><cs:set><d:href>mailto:bob@example.org</d:href><cs:read-write/></cs:set></cs:share>`), 200)
	shared := "/remote.php/dav/calendars/bob/personal_shared_by_ada/"

	const props = `<d:prop><d:getetag/><cal:calendar-data/></d:prop>`
	const ns = ` xmlns:d="DAV:" xmlns:cal="urn:ietf:params:xml:ns:caldav"`
	hidden := func(what, body string) {
		t.Helper()
		for _, x := range []string{"Oncology", "Ward 9", "scans", "Scans"} {
			if strings.Contains(body, x) {
				t.Errorf("%s tells %q of a private event", what, x)
			}
		}
		if !strings.Contains(body, "SUMMARY:Busy") {
			t.Errorf("%s does not show the time as busy", what)
		}
	}
	got := must(t, e.do(bob, "GET", shared+"p.ics", ""), 200, "RRULE:FREQ=DAILY;COUNT=2", "UID:p")
	hidden("GET", got.body)
	for what, r := range map[string]resp{
		"the calendar's file": e.do(bob, "GET", shared, ""),
		"PROPFIND":            e.do(bob, "PROPFIND", shared, `<d:propfind`+ns+`>`+props+`</d:propfind>`, "Depth", "1"),
		"multiget":            e.do(bob, "REPORT", shared, `<cal:calendar-multiget`+ns+`>`+props+`<d:href>`+shared+`p.ics</d:href><d:href>`+shared+`o.ics</d:href></cal:calendar-multiget>`),
		"a query":             e.do(bob, "REPORT", shared, `<cal:calendar-query`+ns+`>`+props+`<cal:filter><cal:comp-filter name="VCALENDAR"/></cal:filter></cal:calendar-query>`),
		"sync":                e.do(bob, "REPORT", shared, `<d:sync-collection`+ns+`><d:sync-token/><d:sync-level>1</d:sync-level>`+props+`</d:sync-collection>`),
	} {
		hidden(what, r.body)
		if !strings.Contains(r.body, "Open lunch") {
			t.Errorf("%s lost an open event", what)
		}
	}
	// A search for its words does not find it either.
	r := e.do(bob, "REPORT", shared, `<cal:calendar-query`+ns+`><d:prop><d:getetag/></d:prop><cal:filter><cal:comp-filter name="VCALENDAR"><cal:comp-filter name="VEVENT"><cal:prop-filter name="SUMMARY"><cal:text-match>Oncology</cal:text-match></cal:prop-filter></cal:comp-filter></cal:comp-filter></cal:filter></cal:calendar-query>`)
	if r.status != 207 || strings.Contains(r.body, ".ics") {
		t.Errorf("a search found a private event by its words: %d", r.status)
	}
	// The export on the web.
	u := pim.User{ID: bob.id, Username: "bob"}
	cols, err := e.app.PIM.Collections(t.Context(), u, pim.KindCalendar)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cols {
		if !c.Owned {
			data, err := e.app.PIM.ExportICS(t.Context(), u, c)
			if err != nil {
				t.Fatal(err)
			}
			hidden("the export", string(data))
		}
	}
	// Not written over, nor moved to where it could be read.
	if r := e.do(bob, "PUT", shared+"p.ics", got.body); r.status != 403 {
		t.Errorf("a private event written over: %d", r.status)
	}
	if r := e.do(bob, "MOVE", shared+"p.ics", "", "Destination", "/remote.php/dav/calendars/bob/personal/p.ics"); r.status != 403 {
		t.Errorf("a private event moved out: %d", r.status)
	}
	// Nor deleted, nor replaced by something else moved onto it.
	if r := e.do(bob, "DELETE", shared+"p.ics", ""); r.status != 403 {
		t.Errorf("a private event deleted: %d", r.status)
	}
	must(t, e.do(bob, "PUT", "/remote.php/dav/calendars/bob/personal/mine.ics", ics("mine", "DTSTART:20261201T090000Z\nSUMMARY:Mine")), 201)
	if r := e.do(bob, "MOVE", "/remote.php/dav/calendars/bob/personal/mine.ics", "", "Destination", shared+"p.ics"); r.status != 403 {
		t.Errorf("a private event replaced: %d", r.status)
	}
	must(t, e.do(bob, "PUT", shared+"o.ics", ics("o", "DTSTART:20261203T100000Z\nSUMMARY:Open lunch")), 204)
	must(t, e.do(ada, "GET", cal+"p.ics", ""), 200, "Oncology clinic", "Ward 9")
}
