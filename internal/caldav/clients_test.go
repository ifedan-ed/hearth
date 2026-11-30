package caldav_test

// Conformance with the clients the native apps set up: Apple's Contacts,
// Calendar and Reminders (the configuration profile's accounts) and the
// Android app's own sync adapters (DAVx5's way of syncing). The bodies
// are as those clients send them: their namespaces' prefixes, their
// property sets, their filters.

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"hearth/internal/pim"
)

// xmlText undoes the one character reference the server writes inside
// values (an ETag's quotes as &#34;), so a value compares with a header.
func xmlText(s string) string { return strings.ReplaceAll(s, "&#34;", `"`) }

// api calls Hearth's JSON API with the app password (the Tasks routes
// are open to any signed-in device).
func (e *env) api(w who, method, path string, body any) (int, map[string]any) {
	e.t.Helper()
	raw := ""
	if body != nil {
		b, _ := json.Marshal(body)
		raw = string(b)
	}
	r := e.do(w, method, "/api/v1"+path, raw, "Content-Type", "application/json")
	var out map[string]any
	_ = json.Unmarshal([]byte(r.body), &out)
	return r.status, out
}

// iOS's account setup: the well-known addresses, then the principal's
// homes, then the home's collections with what Calendar, Reminders and
// Contacts read of them.
func TestAppleAccountSetup(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada Lovelace")
	for _, wk := range []string{"/.well-known/caldav", "/.well-known/carddav"} {
		r := must(t, e.do(ada, "PROPFIND", wk, `<?xml version="1.0" encoding="UTF-8"?>
<A:propfind xmlns:A="DAV:"><A:prop><A:current-user-principal/><A:principal-URL/><A:resourcetype/></A:prop></A:propfind>`, "Depth", "0", "Content-Type", "text/xml"), 301)
		if r.header.Get("Location") != "/remote.php/dav/" {
			t.Fatalf("%s: %v", wk, r.header)
		}
	}
	// Signed out, the root asks for Basic (the profile's accounts answer it).
	r := must(t, e.do(who{}, "PROPFIND", "/remote.php/dav/", "", "Depth", "0"), 401)
	if !strings.HasPrefix(r.header.Get("WWW-Authenticate"), "Basic") {
		t.Fatalf("challenge: %v", r.header)
	}
	must(t, e.do(ada, "PROPFIND", "/remote.php/dav/", `<?xml version="1.0" encoding="UTF-8"?>
<A:propfind xmlns:A="DAV:"><A:prop><A:current-user-principal/><A:principal-URL/><A:resourcetype/></A:prop></A:propfind>`, "Depth", "0"),
		207, "<d:current-user-principal><d:href>/remote.php/dav/principals/users/ada/</d:href>")
	// The principal, as iOS's dataaccessd asks for it.
	must(t, e.do(ada, "PROPFIND", "/remote.php/dav/principals/users/ada/", `<?xml version="1.0" encoding="UTF-8"?>
<A:propfind xmlns:A="DAV:" xmlns:B="urn:ietf:params:xml:ns:caldav" xmlns:C="urn:ietf:params:xml:ns:carddav" xmlns:D="http://calendarserver.org/ns/">
<A:prop><B:calendar-home-set/><C:addressbook-home-set/><A:principal-URL/><A:current-user-principal/><A:displayname/>
<B:calendar-user-address-set/><B:schedule-inbox-URL/><B:schedule-outbox-URL/><D:email-address-set/><A:supported-report-set/></A:prop></A:propfind>`, "Depth", "0"),
		207, "<cal:calendar-home-set><d:href>/remote.php/dav/calendars/ada/</d:href>",
		"<card:addressbook-home-set><d:href>/remote.php/dav/addressbooks/users/ada/</d:href>",
		"<d:principal-URL><d:href>/remote.php/dav/principals/users/ada/</d:href>", "Ada Lovelace", "mailto:ada@example.org")

	// The home as first listed: the default Personal calendar is made
	// then, when the person has none.
	must(t, e.do(ada, "PROPFIND", "/remote.php/dav/calendars/ada/", `<A:propfind xmlns:A="DAV:"><A:prop><A:resourcetype/></A:prop></A:propfind>`, "Depth", "1"), 207, cal)
	// A tasks-only list, as the web Tasks app makes one (components
	// VTODO), beside the default Personal calendar (both).
	list, err := e.app.PIM.CreateCollection(context.Background(), pim.User{ID: ada.id, Username: "ada"},
		pim.NewCollection{Kind: pim.KindCalendar, Name: "Errands", URI: "errands", Color: "#3366cc", Components: []string{pim.CompTodo}})
	if err != nil {
		t.Fatal(err)
	}
	home := must(t, e.do(ada, "PROPFIND", "/remote.php/dav/calendars/ada/", `<?xml version="1.0" encoding="UTF-8"?>
<A:propfind xmlns:A="DAV:" xmlns:B="urn:ietf:params:xml:ns:caldav" xmlns:C="http://calendarserver.org/ns/" xmlns:D="http://apple.com/ns/ical/">
<A:prop><A:resourcetype/><A:displayname/><C:getctag/><A:sync-token/><D:calendar-color/><D:calendar-order/><B:supported-calendar-component-set/>
<A:current-user-privilege-set/><B:calendar-description/><B:schedule-calendar-transp/><A:owner/></A:prop></A:propfind>`, "Depth", "1"), 207)
	personal := responseOf(t, home.body, "/remote.php/dav/calendars/ada/personal/")
	errands := responseOf(t, home.body, "/remote.php/dav/calendars/ada/"+list.URI+"/")
	for what, want := range map[string][]string{
		personal: {`<cal:comp name="VEVENT"/>`, `<cal:comp name="VTODO"/>`, "<cs:getctag>", "<d:sync-token>", "<d:write-content/>"},
		errands:  {`<cal:comp name="VTODO"/>`, "Errands", "#3366cc", "<cs:getctag>", "<d:sync-token>"},
	} {
		for _, w := range want {
			if !strings.Contains(what, w) {
				t.Errorf("lacks %s:\n%s", w, what)
			}
		}
	}
	if strings.Contains(errands, `name="VEVENT"`) {
		t.Errorf("a tasks-only list says it holds events:\n%s", errands)
	}
	// Contacts: the home's address book with its ctag and sync token.
	books := must(t, e.do(ada, "PROPFIND", "/remote.php/dav/addressbooks/users/ada/", `<?xml version="1.0" encoding="UTF-8"?>
<A:propfind xmlns:A="DAV:" xmlns:C="http://calendarserver.org/ns/"><A:prop><A:resourcetype/><A:displayname/><C:getctag/><A:sync-token/>
<A:current-user-privilege-set/></A:prop></A:propfind>`, "Depth", "1"), 207)
	b := responseOf(t, books.body, book)
	for _, w := range []string{"<card:addressbook/>", "<cs:getctag>", "<d:sync-token>"} {
		if !strings.Contains(b, w) {
			t.Errorf("address book lacks %s:\n%s", w, b)
		}
	}
}

// responseOf is one <d:response> of a multistatus, by its href.
func responseOf(t *testing.T, body, href string) string {
	t.Helper()
	for _, part := range strings.Split(body, "<d:response>")[1:] {
		if strings.HasPrefix(part, "<d:href>"+href+"</d:href>") {
			return part
		}
	}
	t.Fatalf("no response for %s:\n%s", href, body)
	return ""
}

// vtodo is a task as Reminders writes one.
func vtodo(uid, extra string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Apple Inc.//iOS 18.0//EN\r\nCALSCALE:GREGORIAN\r\nBEGIN:VTODO\r\nUID:" + uid +
		"\r\nDTSTAMP:20261129T080000Z\r\nCREATED:20261129T080000Z\r\nLAST-MODIFIED:20261129T080000Z\r\n" +
		strings.ReplaceAll(strings.TrimSpace(extra), "\n", "\r\n") + "\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
}

// Reminders: a list made with MKCALENDAR for VTODO is a Hearth task list;
// its queries find tasks; a task written there is in the Tasks API, and
// an edit there comes back over CalDAV with a new ETag.
func TestReminders(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	const lst = "/remote.php/dav/calendars/ada/5B3F2C1A-7D0E-4F4C-9D1B-3E7A2C9F1D20/"
	must(t, e.do(ada, "MKCALENDAR", lst, `<?xml version="1.0" encoding="UTF-8"?>
<B:mkcalendar xmlns:B="urn:ietf:params:xml:ns:caldav"><A:set xmlns:A="DAV:"><A:prop>
<D:calendar-order xmlns:D="http://apple.com/ns/ical/">2</D:calendar-order>
<B:supported-calendar-component-set><B:comp name="VTODO"/></B:supported-calendar-component-set>
<D:calendar-color xmlns:D="http://apple.com/ns/ical/" symbolic-color="orange">#FF9500</D:calendar-color>
<A:displayname>Groceries</A:displayname>
<B:calendar-timezone><![CDATA[BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Apple Inc.//iOS 18.0//EN
BEGIN:VTIMEZONE
TZID:Europe/London
END:VTIMEZONE
END:VCALENDAR
]]></B:calendar-timezone></A:prop></A:set></B:mkcalendar>`, "Content-Type", "text/xml"), 201)
	must(t, e.do(ada, "PROPFIND", lst, `<A:propfind xmlns:A="DAV:" xmlns:B="urn:ietf:params:xml:ns:caldav"><A:prop><B:supported-calendar-component-set/></A:prop></A:propfind>`, "Depth", "0"),
		207, `<cal:comp name="VTODO"/>`)

	// The web Tasks app lists it.
	_, lists := e.api(ada, "GET", "/tasks/lists", nil)
	var listID int64
	for _, l := range lists["lists"].([]any) {
		l := l.(map[string]any)
		if l["name"] == "Groceries" {
			listID = int64(l["id"].(float64))
			if c := l["components"].([]any); len(c) != 1 || c[0] != "VTODO" {
				t.Fatalf("components: %v", c)
			}
		}
	}
	if listID == 0 {
		t.Fatalf("the list is not a task list: %v", lists)
	}

	// Reminders writes a task with a subtask.
	must(t, e.do(ada, "PUT", lst+"milk.ics", vtodo("milk", "SUMMARY:Milk\nDUE;VALUE=DATE:20261201\nPRIORITY:1\nSTATUS:NEEDS-ACTION\nX-APPLE-SORT-ORDER:5"),
		"Content-Type", "text/calendar", "If-None-Match", "*"), 201)
	must(t, e.do(ada, "PUT", lst+"oat.ics", vtodo("oat", "SUMMARY:Oat milk\nRELATED-TO;RELTYPE=PARENT:milk\nPRIORITY:5\nSTATUS:NEEDS-ACTION"),
		"Content-Type", "text/calendar", "If-None-Match", "*"), 201)
	must(t, e.do(ada, "PUT", lst+"eggs.ics", vtodo("eggs", "SUMMARY:Eggs\nDUE:20261120T170000Z\nCOMPLETED:20261121T091500Z\nSTATUS:COMPLETED\nPERCENT-COMPLETE:100"),
		"Content-Type", "text/calendar", "If-None-Match", "*"), 201)

	q := func(filter string) resp {
		return e.do(ada, "REPORT", lst, `<?xml version="1.0" encoding="UTF-8"?>
<B:calendar-query xmlns:B="urn:ietf:params:xml:ns:caldav"><A:prop xmlns:A="DAV:"><A:getetag/><A:getcontenttype/></A:prop>
<B:filter><B:comp-filter name="VCALENDAR">`+filter+`</B:comp-filter></B:filter></B:calendar-query>`, "Depth", "1", "Content-Type", "text/xml")
	}
	// Every task; the open ones (is-not-defined COMPLETED); the done ones
	// since a date (time-range on COMPLETED); a task time-range.
	must(t, q(`<B:comp-filter name="VTODO"/>`), 207, "milk.ics", "oat.ics", "eggs.ics")
	r := must(t, q(`<B:comp-filter name="VTODO"><B:prop-filter name="COMPLETED"><B:is-not-defined/></B:prop-filter></B:comp-filter>`), 207, "milk.ics", "oat.ics")
	lacks(t, r, "eggs.ics")
	r = must(t, q(`<B:comp-filter name="VTODO"><B:prop-filter name="COMPLETED"><B:time-range start="20261101T000000Z"/></B:prop-filter></B:comp-filter>`), 207, "eggs.ics")
	lacks(t, r, "milk.ics", "oat.ics")
	r = must(t, q(`<B:comp-filter name="VTODO"><B:time-range start="20261130T000000Z" end="20261202T000000Z"/></B:comp-filter>`), 207, "milk.ics")
	lacks(t, r, "eggs.ics")
	// STATUS as Reminders' "incomplete" query has it.
	r = must(t, q(`<B:comp-filter name="VTODO"><B:prop-filter name="STATUS"><B:text-match negate-condition="yes">COMPLETED</B:text-match></B:prop-filter></B:comp-filter>`), 207, "milk.ics")
	lacks(t, r, "eggs.ics")

	// In the Tasks API: due, priority, the parent, the completion.
	_, got := e.api(ada, "GET", "/tasks?lists="+strconv.FormatInt(listID, 10), nil)
	tasks := map[string]map[string]any{}
	for _, x := range got["tasks"].([]any) {
		x := x.(map[string]any)
		tasks[x["uid"].(string)] = x
	}
	if m := tasks["milk"]; m == nil || m["summary"] != "Milk" || m["due"] != "2026-12-01" || m["priority"] != float64(1) || m["status"] != "NEEDS-ACTION" || m["order"] != float64(5) {
		t.Fatalf("milk: %v", tasks["milk"])
	}
	if o := tasks["oat"]; o == nil || o["parent"] != "milk" {
		t.Fatalf("oat: %v", tasks["oat"])
	}
	if g := tasks["eggs"]; g == nil || g["status"] != "COMPLETED" || g["completed"] == nil {
		t.Fatalf("eggs: %v", tasks["eggs"])
	}

	// An edit in Hearth comes back over CalDAV with a new ETag.
	before := must(t, e.do(ada, "GET", lst+"milk.ics", ""), 200).header.Get("ETag")
	status, _ := e.api(ada, "PATCH", "/tasks/"+strconv.FormatInt(listID, 10)+"/milk.ics", map[string]any{"task": map[string]any{"summary": "Milk, 2 l", "status": "COMPLETED"}})
	if status != 200 {
		t.Fatalf("task-update: %d", status)
	}
	r = must(t, e.do(ada, "GET", lst+"milk.ics", ""), 200, "SUMMARY:Milk\\, 2 l", "STATUS:COMPLETED", "COMPLETED:")
	if after := r.header.Get("ETag"); after == "" || after == before {
		t.Fatalf("ETag %q after %q", after, before)
	}
	r = must(t, q(`<B:comp-filter name="VTODO"><B:prop-filter name="COMPLETED"><B:is-not-defined/></B:prop-filter></B:comp-filter>`), 207, "oat.ics")
	lacks(t, r, "milk.ics")
}

var etagRe = regexp.MustCompile(`<d:getetag>([^<]+)</d:getetag>`)

// Android's sync adapters: writes answer ETags, stale ones are refused,
// sync-collection moves on from a token (changed with their ETags,
// removed as 404), multiget fetches, an unknown token is 403.
func TestAndroidSync(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	type space struct {
		coll, ext, ctype, getData string
		body                      func(uid, v string) string
	}
	spaces := []space{
		{cal, ".ics", "text/calendar; charset=utf-8", "<CAL:calendar-data/>", func(uid, v string) string {
			return ics(uid, "DTSTART:20261201T090000Z\nDTEND:20261201T100000Z\nSUMMARY:"+v)
		}},
		{book, ".vcf", "text/vcard; charset=utf-8", "<CARD:address-data/>", func(uid, v string) string { return vcf(uid, v, uid+"@example.org") }},
	}
	for _, s := range spaces {
		href := func(n string) string { return s.coll + n + s.ext }
		put := func(n, v string, hdr ...string) resp {
			return e.do(ada, "PUT", href(n), s.body(n, v), append([]string{"Content-Type", s.ctype}, hdr...)...)
		}
		syncReport := func(tok string) resp {
			return e.do(ada, "REPORT", s.coll, `<?xml version='1.0' encoding='UTF-8' ?><sync-collection xmlns="DAV:" xmlns:CAL="urn:ietf:params:xml:ns:caldav" xmlns:CARD="urn:ietf:params:xml:ns:carddav">`+
				`<sync-token>`+tok+`</sync-token><sync-level>1</sync-level><prop><getetag/></prop></sync-collection>`, "Depth", "0", "Content-Type", "application/xml; charset=utf-8")
		}
		// The first sync: an empty token lists everything.
		t0 := token(t, must(t, syncReport(""), 207))

		// Create with If-None-Match: * answers the ETag; so does an
		// update with If-Match; a stale If-Match is 412 for PUT and DELETE.
		r := must(t, put("one", "First", "If-None-Match", "*"), 201)
		e1 := r.header.Get("ETag")
		must(t, put("two", "Second", "If-None-Match", "*"), 201)
		must(t, put("gone", "Third", "If-None-Match", "*"), 201)
		if e1 == "" {
			t.Fatalf("%s: no ETag on create", s.coll)
		}
		must(t, put("one", "First", "If-None-Match", "*"), 412)
		r = must(t, put("one", "First edited", "If-Match", e1), 204)
		e2 := r.header.Get("ETag")
		if e2 == "" || e2 == e1 {
			t.Fatalf("%s: ETag on update %q (was %q)", s.coll, e2, e1)
		}
		must(t, put("one", "Lost update", "If-Match", e1), 412)
		must(t, e.do(ada, "DELETE", href("one"), "", "If-Match", e1), 412)
		must(t, e.do(ada, "DELETE", href("gone"), "", "If-Match", must(t, e.do(ada, "GET", href("gone"), ""), 200).header.Get("ETag")), 204)

		// From the first token: what changed with its ETag, what went as 404.
		r = must(t, syncReport(t0), 207)
		one, two := responseOf(t, r.body, href("one")), responseOf(t, r.body, href("two"))
		if !strings.Contains(xmlText(one), "<d:getetag>"+e2+"</d:getetag>") || !strings.Contains(two, "<d:getetag>") {
			t.Fatalf("%s: changes:\n%s", s.coll, r.body)
		}
		if g := responseOf(t, r.body, href("gone")); !strings.Contains(g, "HTTP/1.1 404") || strings.Contains(g, "getetag") {
			t.Fatalf("%s: removed:\n%s", s.coll, g)
		}
		t1 := token(t, r)
		// Nothing since: nothing listed.
		r = must(t, syncReport(t1), 207)
		lacks(t, r, s.ext)
		must(t, put("two", "Second edited"), 204)
		r = must(t, syncReport(t1), 207, href("two"))
		lacks(t, r, href("one"))

		// Multiget, as DAVx5 asks for the changed ones' data.
		kind := map[string]string{".ics": "CAL:calendar-multiget", ".vcf": "CARD:addressbook-multiget"}[s.ext]
		r = must(t, e.do(ada, "REPORT", s.coll, `<?xml version='1.0' encoding='UTF-8' ?><`+kind+` xmlns="DAV:" xmlns:CAL="urn:ietf:params:xml:ns:caldav" xmlns:CARD="urn:ietf:params:xml:ns:carddav">`+
			`<prop><getcontenttype/><getetag/>`+s.getData+`</prop><href>`+href("one")+`</href><href>`+href("two")+`</href><href>`+href("gone")+`</href></`+strings.SplitN(kind, " ", 2)[0]+`>`,
			"Depth", "0", "Content-Type", "application/xml; charset=utf-8"), 207, "First edited", "Second edited")
		if g := responseOf(t, r.body, href("gone")); !strings.Contains(g, "404") {
			t.Fatalf("%s: multiget of a removed one:\n%s", s.coll, g)
		}
		if len(etagRe.FindAllString(r.body, -1)) != 2 {
			t.Fatalf("%s: multiget ETags:\n%s", s.coll, r.body)
		}

		// A token the server never gave, or one of another form.
		must(t, syncReport("http://sabre.io/ns/sync/987654"), 403, "<d:valid-sync-token/>")
		must(t, syncReport("not-a-token"), 403, "<d:valid-sync-token/>")
	}
}

// An Android event names its zone (TZID=Europe/London) with no VTIMEZONE:
// the stored object gains the zone's block, which Apple's clients read
// times through; a client's own block stays as it sent it.
func TestTimezoneFilledIn(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	android := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//hearth-android//EN\r\nBEGIN:VEVENT\r\nUID:tz1\r\nDTSTAMP:20261129T080000Z\r\n" +
		"DTSTART;TZID=Europe/London:20260710T090000\r\nDTEND;TZID=Europe/London:20260710T100000\r\nSUMMARY:Summer\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	r := must(t, e.do(ada, "PUT", cal+"tz1.ics", android, "Content-Type", "text/calendar", "If-None-Match", "*"), 201)
	// What is stored is not what was sent, so no ETag (RFC 4791 5.3.4):
	// the client reads the stored one back.
	if r.header.Get("ETag") != "" {
		t.Fatalf("ETag for a changed body: %v", r.header)
	}
	got := must(t, e.do(ada, "GET", cal+"tz1.ics", ""), 200, "BEGIN:VTIMEZONE", "TZID:Europe/London", "TZOFFSETTO:+0100", "TZOFFSETTO:+0000",
		"DTSTART;TZID=Europe/London:20260710T090000", "SUMMARY:Summer")
	if strings.Count(got.body, "BEGIN:VTIMEZONE") != 1 {
		t.Fatalf("blocks:\n%s", got.body)
	}
	// The ETag read back is the stored body's, and an update with it works.
	must(t, e.do(ada, "PUT", cal+"tz1.ics", strings.Replace(android, "Summer", "Summer 2", 1), "If-Match", got.header.Get("ETag")), 204)
	// The event is at 08:00 UTC (summer time), found by that range.
	must(t, e.do(ada, "REPORT", cal, `<c:calendar-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop><d:getetag/></d:prop>
		<c:filter><c:comp-filter name="VCALENDAR"><c:comp-filter name="VEVENT"><c:time-range start="20260710T080000Z" end="20260710T083000Z"/></c:comp-filter></c:comp-filter></c:filter></c:calendar-query>`, "Depth", "1"),
		207, "tz1.ics")

	// A client's own block stays as it is, byte for byte, with its ETag.
	own := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Apple Inc.//iOS 18.0//EN\r\nBEGIN:VTIMEZONE\r\nTZID:Europe/London\r\nBEGIN:STANDARD\r\n" +
		"DTSTART:19701025T020000\r\nRRULE:FREQ=YEARLY;BYMONTH=10;BYDAY=-1SU\r\nTZNAME:GMT\r\nTZOFFSETFROM:+0100\r\nTZOFFSETTO:+0000\r\nEND:STANDARD\r\n" +
		"BEGIN:DAYLIGHT\r\nDTSTART:19700329T010000\r\nRRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=-1SU\r\nTZNAME:BST\r\nTZOFFSETFROM:+0000\r\nTZOFFSETTO:+0100\r\nEND:DAYLIGHT\r\n" +
		"END:VTIMEZONE\r\nBEGIN:VEVENT\r\nUID:tz2\r\nDTSTAMP:20261129T080000Z\r\nDTSTART;TZID=Europe/London:20261210T090000\r\nDURATION:PT1H\r\nSUMMARY:Winter\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	r = must(t, e.do(ada, "PUT", cal+"tz2.ics", own, "Content-Type", "text/calendar"), 201)
	if r.header.Get("ETag") == "" {
		t.Fatalf("no ETag for an unchanged body")
	}
	if g := must(t, e.do(ada, "GET", cal+"tz2.ics", ""), 200); g.body != own {
		t.Fatalf("own block changed:\n%s", g.body)
	}
	// A UTC-only event is stored as sent.
	plain := ics("tz3", "DTSTART:20261201T090000Z\nDTEND:20261201T100000Z")
	if r := must(t, e.do(ada, "PUT", cal+"tz3.ics", plain), 201); r.header.Get("ETag") == "" {
		t.Fatal("no ETag for a UTC event")
	}
}
