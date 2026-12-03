package caldav_test

// Tasks both ways between Hearth and Apple's Reminders, speaking CalDAV as
// iOS does (MKCALENDAR, PROPFIND, sync-collection, calendar-multiget, PUT
// with If-Match): a reminder written by iOS with its X-APPLE- properties,
// a subtask, an alarm and a repeat reads right in the Tasks API; Hearth's
// edits (a section, a new title, completing the repeat, a quick add)
// come back over CalDAV with every property Hearth does not know kept;
// iOS writing the task back without Hearth's section keeps the section.

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// appleReminder is a reminder as iOS 18 writes one: its zone block, a due
// in that zone (Reminders sets DTSTART to the due), an absolute alarm with
// Apple's alarm id, X-APPLE- properties on the task and the alarm.
func appleReminder(uid, extra string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Apple Inc.//iOS 18.1//EN\r\nCALSCALE:GREGORIAN\r\n" +
		"BEGIN:VTIMEZONE\r\nTZID:Europe/London\r\nBEGIN:STANDARD\r\nDTSTART:19701025T020000\r\nRRULE:FREQ=YEARLY;BYMONTH=10;BYDAY=-1SU\r\n" +
		"TZNAME:GMT\r\nTZOFFSETFROM:+0100\r\nTZOFFSETTO:+0000\r\nEND:STANDARD\r\nBEGIN:DAYLIGHT\r\nDTSTART:19700329T010000\r\n" +
		"RRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=-1SU\r\nTZNAME:BST\r\nTZOFFSETFROM:+0000\r\nTZOFFSETTO:+0100\r\nEND:DAYLIGHT\r\nEND:VTIMEZONE\r\n" +
		"BEGIN:VTODO\r\nUID:" + uid + "\r\nDTSTAMP:20261201T080000Z\r\nCREATED:20261201T080000Z\r\nLAST-MODIFIED:20261201T080000Z\r\n" +
		strings.ReplaceAll(strings.TrimSpace(extra), "\n", "\r\n") + "\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
}

const appleBins = `SUMMARY:Bins out
DTSTART;TZID=Europe/London:20301202T070000
DUE;TZID=Europe/London:20301202T070000
RRULE:FREQ=WEEKLY;BYDAY=MO
PRIORITY:5
STATUS:NEEDS-ACTION
X-APPLE-SORT-ORDER:612345678
X-APPLE-STRUCTURED-LOCATION;VALUE=URI;X-APPLE-RADIUS=70;X-TITLE=Home:geo:51.5,-0.12
X-APPLE-PROXIMITY:ARRIVE
BEGIN:VALARM
X-WR-ALARMUID:AL-BINS
UID:AL-BINS
TRIGGER;VALUE=DATE-TIME:20301202T070000Z
ACTION:DISPLAY
DESCRIPTION:Reminder
X-APPLE-DEFAULT-ALARM:FALSE
END:VALARM`

func TestRemindersRoundTrip(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	const lst = "/remote.php/dav/calendars/ada/9C2E7A51-1F3B-4D8E-A6C0-5B7D2E9F4A13/"
	must(t, e.do(ada, "MKCALENDAR", lst, `<?xml version="1.0" encoding="UTF-8"?>
<B:mkcalendar xmlns:B="urn:ietf:params:xml:ns:caldav"><A:set xmlns:A="DAV:"><A:prop>
<B:supported-calendar-component-set><B:comp name="VTODO"/></B:supported-calendar-component-set>
<D:calendar-color xmlns:D="http://apple.com/ns/ical/" symbolic-color="green">#34C759</D:calendar-color>
<A:displayname>Home</A:displayname></A:prop></A:set></B:mkcalendar>`, "Content-Type", "text/xml"), 201)

	syncReport := func(tok string) resp {
		return must(t, e.do(ada, "REPORT", lst, `<?xml version="1.0" encoding="UTF-8"?><A:sync-collection xmlns:A="DAV:"><A:sync-token>`+tok+
			`</A:sync-token><A:sync-level>1</A:sync-level><A:prop><A:getetag/><A:getcontenttype/></A:prop></A:sync-collection>`, "Depth", "1", "Content-Type", "text/xml"), 207)
	}
	multiget := func(names ...string) resp {
		var hrefs string
		for _, n := range names {
			hrefs += "<A:href>" + lst + n + "</A:href>"
		}
		return must(t, e.do(ada, "REPORT", lst, `<?xml version="1.0" encoding="UTF-8"?><B:calendar-multiget xmlns:A="DAV:" xmlns:B="urn:ietf:params:xml:ns:caldav">`+
			`<A:prop><A:getetag/><B:calendar-data/></A:prop>`+hrefs+`</B:calendar-multiget>`, "Depth", "1", "Content-Type", "text/xml"), 207)
	}
	t0 := token(t, syncReport(""))

	// iOS writes a repeating reminder with an alarm, and a subtask of it.
	must(t, e.do(ada, "PUT", lst+"bins.ics", appleReminder("BINS", appleBins), "Content-Type", "text/calendar", "If-None-Match", "*"), 201)
	must(t, e.do(ada, "PUT", lst+"glass.ics", appleReminder("GLASS", "SUMMARY:Glass box\nRELATED-TO;RELTYPE=PARENT:BINS\nSTATUS:NEEDS-ACTION\nX-APPLE-SORT-ORDER:612345679"),
		"Content-Type", "text/calendar", "If-None-Match", "*"), 201)

	// The Tasks API reads each part in its field.
	_, lists := e.api(ada, "GET", "/tasks/lists", nil)
	var listID int64
	for _, l := range lists["lists"].([]any) {
		if l := l.(map[string]any); l["name"] == "Home" {
			listID = int64(l["id"].(float64))
		}
	}
	if listID == 0 {
		t.Fatalf("no list: %v", lists)
	}
	id := strconv.FormatInt(listID, 10)
	tasks := func() map[string]map[string]any {
		_, got := e.api(ada, "GET", "/tasks?lists="+id, nil)
		out := map[string]map[string]any{}
		for _, x := range got["tasks"].([]any) {
			x := x.(map[string]any)
			out[x["uid"].(string)] = x
		}
		return out
	}
	ts := tasks()
	bins := ts["BINS"]
	if bins["due"] != "2030-12-02T07:00:00Z" || bins["rrule"] != "FREQ=WEEKLY;BYDAY=MO" || bins["priority"] != float64(5) {
		t.Fatalf("bins: %v", bins)
	}
	if al := bins["alarms"].([]any); len(al) != 1 || al[0].(map[string]any)["trigger"] != "20301202T070000Z" {
		t.Fatalf("alarms: %v", bins["alarms"])
	}
	if ts["GLASS"]["parent"] != "BINS" {
		t.Fatalf("glass: %v", ts["GLASS"])
	}

	// Hearth: a section for the list, the task put in it and renamed.
	if st, out := e.api(ada, "PUT", "/tasks/lists/"+id+"/sections", map[string]any{"sections": []string{"Outside", "Phone"}}); st != 200 {
		t.Fatalf("sections: %d %v", st, out)
	}
	if st, out := e.api(ada, "PATCH", "/tasks/"+id+"/bins.ics", map[string]any{"task": map[string]any{"section": "Outside", "summary": "Bins and recycling out"}}); st != 200 {
		t.Fatalf("edit: %d %v", st, out)
	}
	// Completing the repeat moves it a week on, alarm with it.
	if st, out := e.api(ada, "POST", "/tasks/"+id+"/bins.ics/complete", map[string]any{"done": true}); st != 200 {
		t.Fatalf("complete: %d %v", st, out)
	}

	// iOS syncs: the change is listed, multiget reads it back with all of
	// Apple's lines as they were and Hearth's changes in place.
	r := syncReport(t0)
	if !strings.Contains(r.body, lst+"bins.ics") || !strings.Contains(r.body, lst+"glass.ics") {
		t.Fatalf("sync:\n%s", r.body)
	}
	t1 := token(t, r)
	got := multiget("bins.ics").body
	for _, want := range []string{"SUMMARY:Bins and recycling out", "X-HEARTH-SECTION:Outside", "X-APPLE-SORT-ORDER:612345678",
		"X-APPLE-STRUCTURED-LOCATION;VALUE=URI;X-APPLE-RADIUS=70;X-TITLE=Home:geo:51.5,-0.12", "X-APPLE-PROXIMITY:ARRIVE",
		"X-WR-ALARMUID:AL-BINS", "X-APPLE-DEFAULT-ALARM:FALSE", "PRIORITY:5", "RRULE:FREQ=WEEKLY;BYDAY=MO",
		"DUE;TZID=Europe/London:2030120", "STATUS:NEEDS-ACTION", "BEGIN:VTIMEZONE", "PRODID:-//Apple Inc.//iOS 18.1//EN"} {
		if !strings.Contains(got, want) {
			t.Errorf("bins lacks %q:\n%s", want, got)
		}
	}
	// A week on, still at 07:00 London time, and the alarm with it.
	bins = tasks()["BINS"]
	if bins["due"] != "2030-12-09T07:00:00Z" {
		t.Fatalf("next: %v", bins["due"])
	}
	if bins["section"] != "Outside" || bins["status"] != "NEEDS-ACTION" ||
		bins["alarms"].([]any)[0].(map[string]any)["trigger"] != "20301209T070000Z" {
		t.Fatalf("after completing: %v", bins)
	}

	// iOS writes the task back as it knows it: its own text with a new
	// title, without X-HEARTH-SECTION. The section stays (and so no ETag
	// is answered: the stored text is not what was sent).
	etag := must(t, e.do(ada, "GET", lst+"bins.ics", ""), 200).header.Get("ETag")
	back := appleReminder("BINS", strings.Replace(appleBins, "SUMMARY:Bins out", "SUMMARY:Bins out tonight", 1))
	r = must(t, e.do(ada, "PUT", lst+"bins.ics", back, "Content-Type", "text/calendar", "If-Match", etag), 204)
	if r.header.Get("ETag") != "" {
		t.Fatalf("ETag for a changed body: %v", r.header)
	}
	if b := tasks()["BINS"]; b["summary"] != "Bins out tonight" || b["section"] != "Outside" {
		t.Fatalf("after iOS: %v", b)
	}
	must(t, e.do(ada, "GET", lst+"bins.ics", ""), 200, "X-HEARTH-SECTION:Outside", "SUMMARY:Bins out tonight", "X-APPLE-PROXIMITY:ARRIVE")
	// A stale ETag is refused, as iOS expects.
	must(t, e.do(ada, "PUT", lst+"bins.ics", back, "Content-Type", "text/calendar", "If-Match", etag), 412)

	// Quick add in Hearth: a reminder at a time in the person's zone,
	// in a section, a label, top priority, a subtask of the bins.
	st, made := e.api(ada, "POST", "/tasks/quick", map[string]any{"list": listID, "zone": "Europe/London",
		"text": "Call the council tomorrow 9am /phone @money p1", "task": map[string]any{"parent": "BINS",
			"alarms": []map[string]any{{"action": "DISPLAY", "trigger": "-PT15M", "relatedEnd": true}}}})
	if st != 201 || made["summary"] != "Call the council" || made["section"] != "Phone" || made["priority"] != float64(1) || made["parent"] != "BINS" {
		t.Fatalf("quick: %d %v", st, made)
	}
	uri := made["uri"].(string)
	r = syncReport(t1)
	if !strings.Contains(r.body, lst+uri) {
		t.Fatalf("sync after quick add:\n%s", r.body)
	}
	london, _ := time.LoadLocation("Europe/London")
	tomorrow := time.Now().In(london).AddDate(0, 0, 1).Format("20060102")
	got = multiget(uri).body
	for _, want := range []string{"SUMMARY:Call the council", "DUE;TZID=Europe/London:" + tomorrow + "T090000", "TZID:Europe/London",
		"PRIORITY:1", "CATEGORIES:money", "X-HEARTH-SECTION:Phone", "RELATED-TO;RELTYPE=PARENT:BINS", "TRIGGER;RELATED=END:-PT15M"} {
		if !strings.Contains(got, want) {
			t.Errorf("quick add lacks %q:\n%s", want, got)
		}
	}

	// A section renamed in Hearth renames it on the task, over CalDAV too.
	if st, out := e.api(ada, "PUT", "/tasks/lists/"+id+"/sections", map[string]any{"sections": []string{"Garden", "Phone"},
		"renamed": []map[string]any{{"from": "Outside", "to": "Garden"}}}); st != 200 || out["sections"].([]any)[0] != "Garden" {
		t.Fatalf("rename: %d %v", st, out)
	}
	must(t, e.do(ada, "GET", lst+"bins.ics", ""), 200, "X-HEARTH-SECTION:Garden", "X-APPLE-PROXIMITY:ARRIVE")
	// Removing it lets the task go from it; the task stays.
	e.api(ada, "PUT", "/tasks/lists/"+id+"/sections", map[string]any{"sections": []string{"Phone"}})
	r = must(t, e.do(ada, "GET", lst+"bins.ics", ""), 200, "SUMMARY:Bins out tonight")
	lacks(t, r, "X-HEARTH-SECTION")

	// The highlights of a line: its parts and where they are.
	_, read := e.api(ada, "POST", "/tasks/parse", map[string]any{"list": listID, "zone": "Europe/London", "text": "Gym every mon and fri at 7am #Home p2"})
	if read["title"] != "Gym" || read["rrule"] != "FREQ=WEEKLY;BYDAY=MO,FR" || read["priority"] != float64(5) || len(read["spans"].([]any)) != 4 {
		t.Fatalf("parse: %v", read)
	}
	if st, _ := e.api(ada, "POST", "/tasks/parse", map[string]any{"list": listID, "zone": "Nowhere/Else", "text": "x"}); st != 422 && st != 400 {
		t.Fatalf("an unknown zone: %d", st)
	}
}

// Every account's Inbox is an ordinary VTODO list to iOS: its first
// PROPFIND of the home lists it; a task added in Hearth with no list is
// in it, over CalDAV too.
func TestInboxOverCalDAV(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Ada")
	home := must(t, e.do(ada, "PROPFIND", "/remote.php/dav/calendars/ada/", `<?xml version="1.0" encoding="UTF-8"?>
<A:propfind xmlns:A="DAV:" xmlns:B="urn:ietf:params:xml:ns:caldav"><A:prop><A:resourcetype/><A:displayname/><B:supported-calendar-component-set/><A:current-user-privilege-set/></A:prop></A:propfind>`, "Depth", "1"), 207)
	inbox := responseOf(t, home.body, "/remote.php/dav/calendars/ada/tasks-inbox/")
	for _, w := range []string{"<d:displayname>Inbox</d:displayname>", `<cal:comp name="VTODO"/>`, "<d:write-content/>"} {
		if !strings.Contains(inbox, w) {
			t.Fatalf("inbox lacks %s:\n%s", w, inbox)
		}
	}
	if strings.Contains(inbox, `name="VEVENT"`) {
		t.Fatalf("the Inbox says it holds events:\n%s", inbox)
	}
	st, made := e.api(ada, "POST", "/tasks", map[string]any{"task": map[string]any{"summary": "Renew the passport"}})
	if st != 201 {
		t.Fatalf("create: %d %v", st, made)
	}
	must(t, e.do(ada, "GET", "/remote.php/dav/calendars/ada/tasks-inbox/"+made["uri"].(string), ""), 200, "SUMMARY:Renew the passport")
	// Quick add with no list goes there too.
	st, q := e.api(ada, "POST", "/tasks/quick", map[string]any{"zone": "Europe/London", "text": "Book the dentist p2"})
	if st != 201 || q["list"] != made["list"] {
		t.Fatalf("quick: %d %v", st, q)
	}
	_, set := e.api(ada, "GET", "/tasks/settings", nil)
	if set["inbox"] != made["list"] || set["defaultList"] != made["list"] {
		t.Fatalf("settings: %v", set)
	}
}
