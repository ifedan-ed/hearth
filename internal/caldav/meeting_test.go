package caldav_test

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/pim"
	"hearth/internal/talk"
)

// A phone rebuilding an event may drop all X-properties and retain only
// the description. Check the room as well as the text on the server.
func TestDAVMeetingEditAndMove(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Talk.Enabled = true })
	ada := e.user("ada", "Ada")
	// The first DAV request also creates the personal calendar.
	const work = "/remote.php/dav/calendars/ada/work/"
	must(t, e.do(ada, "MKCALENDAR", work, ""), 201)
	ctx, u := t.Context(), e.pimUser(ada)
	c, _ := e.collAt(ada, cal)
	start := time.Now().UTC().Truncate(time.Hour).Add(36 * time.Hour)
	end := start.Add(time.Hour)
	m, err := e.app.Talk.CreateMeeting(ctx, u.ID, "Planning", start, &end)
	if err != nil {
		t.Fatal(err)
	}
	const wall = "2006-01-02T15:04:05"
	ev, err := e.app.PIM.CreateEvent(ctx, u, c, pim.WithMeetingLink(pim.Event{
		Title: "Planning", Start: start.Format(wall), End: end.Format(wall), TimeZone: "UTC",
		URL: "https://agenda.example.org/", Location: "Room 3", Description: "Notes",
	}, m.Token, m.Link, ""))
	if err != nil {
		t.Fatal(err)
	}
	check := func(title string, at time.Time, ended bool) {
		t.Helper()
		view, err := e.app.Talk.MeetingFor(ctx, m.Token, talk.Visitor{})
		if err != nil || view.Ended != ended || view.Title != title || !view.StartsAt.Equal(at) {
			t.Fatalf("room after edit: title %q, start %v, ended %t, error %v", view.Title, view.StartsAt, view.Ended, err)
		}
	}
	src := cal + ev.URI
	original := must(t, e.do(ada, "GET", src, ""), 200, pim.PropTalkMeeting)
	tag := original.header.Get("ETag")
	dst := work + "copy.ics"
	// A copy even in another one of Ada's own calendars is an invitation,
	// not a second way to move or cancel the original meeting.
	copyBody := strings.Replace(original.body, "SUMMARY:Planning", "SUMMARY:Copy", 1)
	must(t, e.do(ada, "PUT", dst, copyBody), 201)
	copyEvent := must(t, e.do(ada, "GET", dst, ""), 200, "SUMMARY:Copy")
	if got, _ := pim.MeetingOf(copyEvent.body); got != m.Token || !strings.Contains(strings.ReplaceAll(copyEvent.body, "\r\n ", ""), m.Link) {
		t.Fatal("copy lost its Join link")
	}
	check("Planning", start, false)
	must(t, e.do(ada, "MOVE", src, "", "Destination", e.base+dst, "If-Match", tag), 204)
	must(t, e.do(ada, "GET", src, ""), 404)
	must(t, e.do(ada, "GET", dst, ""), 200, "SUMMARY:Planning", pim.PropTalkMeeting)
	check("Planning", start, false)

	// In the other direction the copy takes over only when the MOVE
	// atomically replaces the matching original. A deletion beforehand
	// cannot cancel the room either.
	must(t, e.do(ada, "PUT", src, copyBody), 201)
	check("Planning", start, false)
	must(t, e.do(ada, "DELETE", src, ""), 204)
	check("Planning", start, false)
	must(t, e.do(ada, "PUT", src, copyBody), 201)
	check("Planning", start, false)
	tag = must(t, e.do(ada, "GET", src, ""), 200).header.Get("ETag")
	must(t, e.do(ada, "MOVE", src, "", "Destination", e.base+dst, "If-Match", tag), 204)
	must(t, e.do(ada, "GET", dst, ""), 200, "SUMMARY:Copy", pim.PropTalkMeeting)
	check("Copy", start, false)

	const stamp = "20060102T150405Z"
	at := start.Add(3 * time.Hour)
	times := "DTSTART:" + at.Format(stamp) + "\nDTEND:" + at.Add(time.Hour).Format(stamp)
	phone := ics(ev.UID, times+"\nSUMMARY:Revised\nLOCATION:Room 4\nDESCRIPTION:Notes\\n"+pim.MeetingLine(m.Link))
	must(t, e.do(ada, "PUT", dst, strings.Replace(phone, ev.UID, "other-uid", 1), "If-Match", tag), 403, "valid-calendar-object-resource")
	swap := ics(ev.UID, times+"\n"+pim.PropTalkMeeting+":"+strings.Repeat("x", 22))
	must(t, e.do(ada, "PUT", dst, swap, "If-Match", tag), 403)
	check("Copy", start, false)
	saved := must(t, e.do(ada, "PUT", dst, phone, "If-Match", tag), 204)
	if saved.header.Get("ETag") != "" {
		t.Fatal("DAV returned an ETag for a rewritten event")
	}
	next := must(t, e.do(ada, "GET", dst, ""), 200, "LOCATION:Room 4", "SUMMARY:Revised")
	if got, _ := pim.MeetingOf(next.body); got != m.Token {
		t.Fatal("dropping a private field ended the original invitation")
	}
	check("Revised", at, false)
	remove := ics(ev.UID, times+"\nSUMMARY:Revised\nLOCATION:Room 4")
	must(t, e.do(ada, "PUT", dst, remove, "If-Match", tag), 412)
	check("Revised", at, false)
	must(t, e.do(ada, "PUT", dst, remove, "If-Match", next.header.Get("ETag")), 204)
	lacks(t, must(t, e.do(ada, "GET", dst, ""), 200), pim.PropTalkMeeting, m.Link)
	check("Revised", at, true)
}
