package sched_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/pim"
)

// Everybody invites the same room for the same hour at once: it takes one.
func TestRoomTakenOnce(t *testing.T) {
	e := newEnv(t)
	e.user("room4")
	const n = 8
	people := make([]pim.User, n)
	cals := make([]pim.Collection, n)
	for i := range people {
		people[i] = e.user(fmt.Sprintf("user%d", i))
		cals[i] = e.personal(people[i])
	}
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i, u := range people {
		wg.Go(func() {
			data := strings.Replace(event("20991201T090000Z", "Meeting", "room4@example.org"), "UID:meet-1", fmt.Sprintf("UID:m%d", i), 1)
			data = strings.Replace(data, "ATTENDEE;CN=room4@example.org;", "ATTENDEE;CN=Room 4;CUTYPE=ROOM;", 1)
			errs[i] = e.put(u, cals[i], "m.ics", strings.ReplaceAll(data, "mailto:ada@example.org", "mailto:"+u.Email))
		})
	}
	wg.Wait()
	got := map[string]int{}
	for i, u := range people {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		got[attendee(e.get(u, cals[i], "m.ics"), "room4@example.org").Params.Get("PARTSTAT")]++
	}
	if got["ACCEPTED"] != 1 || got["DECLINED"] != n-1 {
		t.Fatalf("the room answered %v", got)
	}
}

// A mailed answer for one occurrence finds it by its moment, however the
// guest's program writes it: the organizer's own change to it stands. A
// date the series does not have adds nothing.
func TestMailedReplyForOneOccurrence(t *testing.T) {
	e := newEnv(t)
	e.s.UseOwnMail(&fakeOwn{})
	ada := e.mailbox(e.user("ada"), "ada@mail.test")
	cal := e.personal(ada)
	ev, err := e.p.CreateEvent(e.ctx, ada, cal, pim.Event{Title: "Review", Start: "2027-01-05T09:00:00", End: "2027-01-05T10:00:00", TimeZone: "Europe/Berlin",
		RRule: "FREQ=WEEKLY;COUNT=4", Attendees: []pim.Attendee{{Email: "carol@example.net"}}})
	if err != nil {
		t.Fatal(err)
	}
	const moved = "2027-01-12T08:00:00Z"
	one, err := e.p.GetEvent(e.ctx, ada, cal, ev.URI, moved)
	if err != nil {
		t.Fatal(err)
	}
	one.Start, one.End = "2027-01-12T11:00:00", "2027-01-12T12:00:00"
	if _, err := e.p.UpdateEvent(e.ctx, ada, cal, ev.URI, one.ETag, pim.ScopeThis, moved, one); err != nil {
		t.Fatal(err)
	}
	e.jobs.run(t, "pim.imip")
	answer := func(rid string) bool {
		t.Helper()
		msg, err := pim.ParseICS([]byte(strings.ReplaceAll("BEGIN:VCALENDAR\nPRODID:-//x//EN\nMETHOD:REPLY\nVERSION:2.0\nBEGIN:VEVENT\n"+
			"ATTENDEE;PARTSTAT=ACCEPTED:mailto:carol@example.net\nORGANIZER:mailto:ada@mail.test\nUID:"+ev.UID+"\nRECURRENCE-ID"+rid+
			"\nSEQUENCE:9\nDTSTAMP:20261201T120000Z\nEND:VEVENT\nEND:VCALENDAR\n", "\n", "\r\n")))
		if err != nil {
			t.Fatal(err)
		}
		changed, err := e.s.TakeMailedReply(e.ctx, ada, msg, "carol@example.net")
		if err != nil {
			t.Fatal(err)
		}
		return changed
	}
	if !answer(":20270112T080000Z") {
		t.Fatal("the answer for the moved occurrence was not taken")
	}
	if answer(":20270113T080000Z") || answer(":20270112T100000Z") {
		t.Error("an answer for a day the series does not have was taken")
	}
	// One the organizer did not touch, written in the guest's own zone.
	if !answer(";TZID=America/New_York:20270119T030000") {
		t.Fatal("the answer for another occurrence was not taken")
	}
	views, err := e.p.Views(e.ctx, ada, []pim.Collection{cal}, when("2027-01-01T00:00:00Z"), when("2027-03-01T00:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, v := range views {
		got = append(got, v.Start.Format("02T15")+"-"+v.End.Format("15"))
	}
	if s := strings.Join(got, " "); s != "05T08-09 12T10-11 19T08-09 26T08-09" {
		t.Errorf("the series is now %s", s)
	}
	answered, written := 0, 0
	for _, c := range e.get(ada, cal, ev.URI).Children {
		if c.Props.Get(ical.PropRecurrenceID) == nil {
			continue
		}
		if strings.HasPrefix(c.Props.Get(ical.PropRecurrenceID).Params.Get(ical.PropTimezoneID), "Europe/Berlin") {
			written++
		}
		for _, a := range c.Props[ical.PropAttendee] {
			if a.Params.Get(ical.ParamParticipationStatus) == "ACCEPTED" && strings.Contains(a.Value, "carol") {
				answered++
			}
		}
	}
	if answered != 2 || written != 2 {
		t.Errorf("%d occurrences answered and %d in the series' zone, want 2", answered, written)
	}
}

func when(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}
