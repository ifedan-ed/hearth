package caldav_test

import (
	"fmt"
	"strings"
	"testing"
)

// count fails unless s is in the answer n times.
func count(t *testing.T, r resp, s string, n int) {
	t.Helper()
	if got := strings.Count(r.body, s); got != n {
		t.Errorf("%q is in the answer %d times, want %d", s, got, n)
	}
}

// TestNamedManyTimes: what one request names many times (a resource, a
// property, an attendee) is answered once, and a request that names
// hundreds of properties, or very long ones, is refused: a small request
// never makes an answer without an end.
func TestNamedManyTimes(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	e.user("bob", "Bob Builder")
	must(t, e.do(ada, "PUT", cal+"a.ics", ics("a", "DTSTART:20261201T090000Z\nSUMMARY:Rounds")), 201)
	const ns = `xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"`
	const me = "/remote.php/dav/principals/users/ada/"
	outbox := "/remote.php/dav/calendars/ada/outbox/"

	// A resource.
	r := must(t, e.do(ada, "REPORT", cal, `<c:calendar-multiget `+ns+`><d:prop><c:calendar-data/></d:prop>`+
		strings.Repeat("<d:href>"+cal+"a.ics</d:href><d:href>"+cal+"gone.ics</d:href>", 500)+`</c:calendar-multiget>`), 207)
	count(t, r, "SUMMARY:Rounds", 1)
	count(t, r, "gone.ics", 1)

	// A property, in everything that takes a list of them.
	lists := map[string]func(props string) resp{
		"PROPFIND": func(props string) resp {
			return e.do(ada, "PROPFIND", cal+"a.ics", `<d:propfind `+ns+`><d:prop>`+props+`</d:prop></d:propfind>`, "Depth", "0")
		},
		"calendar-multiget": func(props string) resp {
			return e.do(ada, "REPORT", cal, `<c:calendar-multiget `+ns+`><d:prop>`+props+`</d:prop><d:href>`+cal+`a.ics</d:href></c:calendar-multiget>`)
		},
		"calendar-query": func(props string) resp {
			return e.do(ada, "REPORT", cal, `<c:calendar-query `+ns+`><d:prop>`+props+`</d:prop><c:filter><c:comp-filter name="VCALENDAR"/></c:filter></c:calendar-query>`, "Depth", "1")
		},
		"sync-collection": func(props string) resp {
			return e.do(ada, "REPORT", cal, `<d:sync-collection `+ns+`><d:sync-token/><d:sync-level>1</d:sync-level><d:prop>`+props+`</d:prop></d:sync-collection>`)
		},
	}
	var different strings.Builder
	for i := range 300 {
		fmt.Fprintf(&different, "<p%d/>", i)
	}
	long := "<" + strings.Repeat("n", 20<<10) + "/>"
	for what, ask := range lists {
		t.Run(what, func(t *testing.T) {
			r := must(t, ask(strings.Repeat("<c:calendar-data/><d:nothing/>", 1000)), 207)
			count(t, r, "SUMMARY:Rounds", 1)
			count(t, r, "<d:nothing/>", 1)
			must(t, ask(different.String()), 400)
			must(t, ask(long), 400)
		})
	}
	set := func(props string) resp {
		return e.do(ada, "PROPPATCH", cal, `<d:propertyupdate `+ns+`><d:set><d:prop>`+props+`</d:prop></d:set></d:propertyupdate>`)
	}
	must(t, set("<d:nothing>1</d:nothing>"), 207)
	must(t, set(different.String()), 400)
	must(t, set(long), 400)

	// expand-property, nested.
	expand := func(props string) resp {
		return e.do(ada, "REPORT", me, `<d:expand-property xmlns:d="DAV:">`+props+`</d:expand-property>`)
	}
	r = must(t, expand(strings.Repeat(`<d:property name="current-user-principal">`+strings.Repeat(`<d:property name="displayname"/>`, 10)+`</d:property>`, 10)), 207)
	count(t, r, "<d:displayname>", 1)
	must(t, expand(`<d:property name="current-user-principal">`+strings.Repeat(`<d:property name="displayname"/>`, 300)+`</d:property>`), 400)

	// An attendee, whatever the letters' case.
	r = must(t, e.do(ada, "POST", outbox, "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:x\r\nMETHOD:REQUEST\r\nBEGIN:VFREEBUSY\r\nUID:fb1\r\nDTSTAMP:20261101T000000Z\r\n"+
		"DTSTART:20261201T000000Z\r\nDTEND:20261202T000000Z\r\nORGANIZER:mailto:ada@example.org\r\n"+
		strings.Repeat("ATTENDEE:mailto:bob@example.org\r\nATTENDEE:MAILTO:Bob@example.org\r\n", 100)+"END:VFREEBUSY\r\nEND:VCALENDAR\r\n",
		"Content-Type", "text/calendar"), 200)
	count(t, r, "<cal:recipient>", 1)
}

// TestExpandIsBounded: a large event with thousands of instances comes
// back with its rule instead of its text thousands of times; an ordinary
// one is expanded as before (TestCalendarQuery).
func TestExpandIsBounded(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	must(t, e.do(ada, "PUT", cal+"big.ics", ics("big", "DTSTART:20200101T090000Z\nDTEND:20200101T100000Z\nRRULE:FREQ=DAILY\nDESCRIPTION:"+strings.Repeat("x", 20<<10))), 201)
	r := must(t, e.do(ada, "REPORT", cal, `<c:calendar-multiget xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop><c:calendar-data>
		<c:expand start="20200101T000000Z" end="20280101T000000Z"/></c:calendar-data></d:prop><d:href>`+cal+`big.ics</d:href></c:calendar-multiget>`), 207, "RRULE:FREQ=DAILY")
	lacks(t, r, "RECURRENCE-ID")
}
