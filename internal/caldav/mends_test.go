package caldav_test

import (
	"context"
	"strings"
	"testing"
)

// TestLimitRecurrenceSet: a client that asks for a series with only the
// changes of one week gets those changes: the occurrence moved within it,
// the one cancelled in it and the one moved away from it, not the others.
func TestLimitRecurrenceSet(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	change := func(id, rest string) string {
		return "END:VEVENT\nBEGIN:VEVENT\nUID:w\nDTSTAMP:20260101T000000Z\nRECURRENCE-ID:" + id + "\n" + rest + "\n"
	}
	must(t, e.do(ada, "PUT", cal+"w.ics", ics("w", "DTSTART:20261103T090000Z\nDTEND:20261103T100000Z\nRRULE:FREQ=DAILY;COUNT=40\nSUMMARY:Rounds\n"+
		change("20261110T090000Z", "DTSTART:20261111T140000Z\nDTEND:20261111T150000Z\nSUMMARY:Moved within")+
		change("20261112T090000Z", "DTSTART:20261112T090000Z\nDTEND:20261112T100000Z\nSTATUS:CANCELLED\nSUMMARY:Cancelled")+
		change("20261113T090000Z", "DTSTART:20261201T140000Z\nDTEND:20261201T150000Z\nSUMMARY:Moved away")+
		change("20261202T090000Z", "DTSTART:20261202T140000Z\nDTEND:20261202T150000Z\nSUMMARY:Another week"))), 201)
	r := must(t, e.do(ada, "REPORT", cal, `<c:calendar-multiget xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop><c:calendar-data>
		<c:limit-recurrence-set start="20261109T000000Z" end="20261116T000000Z"/></c:calendar-data></d:prop><d:href>`+cal+`w.ics</d:href></c:calendar-multiget>`),
		207, "SUMMARY:Rounds", "RRULE", "SUMMARY:Moved within", "SUMMARY:Cancelled", "SUMMARY:Moved away")
	lacks(t, r, "Another week")
}

// TestGuestsGetNoAddresses: a guest finds people by name, as in the
// people picker, without their addresses; their own they do get, and a
// member gets everybody's.
func TestGuestsGetNoAddresses(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada Lovelace")
	bob := e.user("bob", "Bob")
	// A member made a guest keeps the app password they had.
	gus := e.user("gus", "Gus")
	if _, err := e.app.Pool.Exec(context.Background(), `UPDATE users SET kind = 'guest' WHERE id = $1`, gus.id); err != nil {
		t.Fatal(err)
	}
	const props = `<d:prop><d:displayname/><c:calendar-user-address-set/><d:alternate-URI-set/><s:email-address-set/></d:prop>`
	const ns = ` xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:s="http://calendarserver.org/ns/"`
	principal := func(w who, of string) resp {
		return must(t, e.do(w, "PROPFIND", "/remote.php/dav/principals/users/"+of+"/", `<d:propfind`+ns+`>`+props+`</d:propfind>`, "Depth", "0"), 207)
	}
	search := func(w who) resp {
		return must(t, e.do(w, "REPORT", "/remote.php/dav/principals/", `<d:principal-property-search`+ns+`><d:property-search><d:prop><d:displayname/></d:prop>
			<d:match>lovelace</d:match></d:property-search>`+props+`</d:principal-property-search>`), 207, "Ada Lovelace")
	}
	for _, r := range []resp{principal(gus, "ada"), search(gus)} {
		lacks(t, r, ada.name+"@example.org")
	}
	for _, r := range []resp{principal(bob, "ada"), search(bob)} {
		if !strings.Contains(r.body, "mailto:ada@example.org") {
			t.Errorf("a member lacks the address: %s", r.body)
		}
	}
	if r := principal(gus, "gus"); !strings.Contains(r.body, "mailto:gus@example.org") {
		t.Errorf("a guest lacks their own address: %s", r.body)
	}
}

// TestPercentInNames: a name holding "%" is kept as the client wrote it.
func TestPercentInNames(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	for path, uid := range map[string]string{"50%25.ics": "half", "a%2541.ics": "twice"} {
		must(t, e.do(ada, "PUT", cal+path, ics(uid, "DTSTART:20261201T090000Z\nSUMMARY:"+uid)), 201)
		must(t, e.do(ada, "GET", cal+path, ""), 200, "SUMMARY:"+uid)
		must(t, e.do(ada, "PROPFIND", cal, "", "Depth", "1"), 207, "<d:href>"+cal+path+"</d:href>")
		must(t, e.do(ada, "REPORT", cal, `<c:calendar-multiget xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop><c:calendar-data/></d:prop><d:href>`+cal+path+`</d:href></c:calendar-multiget>`),
			207, "SUMMARY:"+uid)
	}
}

// TestSetWithoutProp: an empty DAV:set sets nothing.
func TestSetWithoutProp(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	must(t, e.do(ada, "MKCALENDAR", "/remote.php/dav/calendars/ada/plain/", `<c:mkcalendar xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:set/></c:mkcalendar>`), 201)
}

// TestSearchesAreBounded: a search with more conditions or words than any
// client sends is refused before it is tried on anything; an ordinary one
// is answered.
func TestSearchesAreBounded(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	must(t, e.do(ada, "PUT", book+"a.vcf", vcf("one", "Alice", "a@example.org")), 201)
	must(t, e.do(ada, "PUT", cal+"a.ics", ics("a", "DTSTART:20261201T090000Z\nSUMMARY:Rounds")), 201)
	const ns = ` xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:a="urn:ietf:params:xml:ns:carddav" xmlns:s="http://calendarserver.org/ns/"`
	const tag = `<d:prop><d:getetag/></d:prop>`
	for what, q := range map[string]struct{ path, head, one, tail string }{
		"cards": {book, `<a:addressbook-query` + ns + `>` + tag + `<a:filter><a:prop-filter name="FN">`,
			`<a:text-match>alice</a:text-match>`, `</a:prop-filter></a:filter></a:addressbook-query>`},
		"events": {cal, `<c:calendar-query` + ns + `>` + tag + `<c:filter><c:comp-filter name="VCALENDAR">`,
			`<c:comp-filter name="VEVENT"><c:time-range start="20261201T000000Z" end="20261202T000000Z"/></c:comp-filter>`, `</c:comp-filter></c:filter></c:calendar-query>`},
		"people": {"/remote.php/dav/principals/", `<d:principal-property-search` + ns + `>`,
			`<d:property-search><d:prop><d:displayname/></d:prop><d:match>ada</d:match></d:property-search>`, tag + `</d:principal-property-search>`},
		"people by word": {"/remote.php/dav/principals/", `<s:calendarserver-principal-search` + ns + `>`,
			`<s:search-token>ada</s:search-token>`, tag + `</s:calendarserver-principal-search>`},
	} {
		for n, status := range map[int]int{20: 207, 201: 400} {
			if r := e.do(ada, "REPORT", q.path, q.head+strings.Repeat(q.one, n)+q.tail); r.status != status {
				t.Errorf("%s, %d times: %d %.200s", what, n, r.status, r.body)
			} else if status == 207 && !strings.Contains(r.body, "<d:href>") {
				t.Errorf("%s, %d times: nothing found", what, n)
			}
		}
	}
}
