package pim_test

import (
	"strings"
	"testing"

	"hearth/internal/pim"
)

// Edit a single occurrence, move the calendar object, then change the
// series from the occurrence still open in the editor. Its date, room
// and duration differ from the master. The series crosses summer time.
func TestEventSeriesFromOverrideAfterMove(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	src := e.cal(a, pim.DefaultCalendar)
	dst, err := e.p.CreateCollection(e.ctx, a, pim.NewCollection{Kind: pim.KindCalendar, Name: "Work", Components: []string{pim.CompEvent}})
	if err != nil {
		t.Fatal(err)
	}
	booking := pim.WithMeetingLink(pim.Event{
		UID: "booking@example.org", Title: "Team review", Location: "Boardroom",
		Start: "2027-03-26T09:00:00", End: "2027-03-26T09:30:00", TimeZone: "Europe/Berlin",
		RRule: "FREQ=DAILY;COUNT=5", Alarms: []pim.Alarm{{Action: "DISPLAY", Trigger: "-PT10M"}},
	}, "meeting-123", "https://hearth.example.org/meet/meeting-123", "")
	series, err := e.p.CreateEvent(e.ctx, a, src, booking)
	if err != nil {
		t.Fatal(err)
	}
	const rid = "2027-03-28T07:00:00Z"
	one, err := e.p.GetEvent(e.ctx, a, src, series.URI, rid)
	if err != nil {
		t.Fatal(err)
	}
	one.Start, one.End = "2027-03-29T15:00:00", "2027-03-29T16:30:00"
	one.Location, one.TalkMeeting, one.Description, one.URL, one.Alarms = "Off site", "", "", "", nil
	one, err = e.p.UpdateEvent(e.ctx, a, src, series.URI, one.ETag, pim.ScopeThis, rid, one)
	if err != nil || one.RRule != series.RRule || one.RecurrenceID != rid {
		t.Fatalf("override returned without series rule: %+v %v", one, err)
	}
	one, err = e.p.GetEvent(e.ctx, a, src, series.URI, rid)
	if err != nil || one.RRule != series.RRule || one.Location != "Off site" {
		t.Fatalf("read occurrence %+v %v", one, err)
	}
	moved, err := e.p.MoveObject(e.ctx, a, src, series.URI, dst, "")
	if err != nil {
		t.Fatal(err)
	}
	one.Title, one.CalendarID = "Changed review", dst.ID
	up, err := e.p.UpdateEvent(e.ctx, a, dst, moved.URI, one.ETag, pim.ScopeAll, rid, one)
	if err != nil || up.Start != series.Start || up.End != series.End || up.TimeZone != series.TimeZone ||
		up.UID != booking.UID || up.RRule != series.RRule || up.Sequence != series.Sequence || up.Title != one.Title ||
		up.CalendarID != dst.ID || up.Location != booking.Location || len(up.Alarms) != 1 ||
		up.TalkMeeting != booking.TalkMeeting || up.Description != booking.Description || up.URL != booking.URL {
		t.Fatalf("series lost its schedule or meeting: %+v %v", up, err)
	}
	edited, err := e.p.GetEvent(e.ctx, a, dst, moved.URI, rid)
	if err != nil || edited.Start != one.Start || edited.End != one.End || edited.Location != one.Location ||
		edited.Title != one.Title || edited.TalkMeeting != "" || edited.RRule != series.RRule {
		t.Fatalf("edited occurrence %+v %v", edited, err)
	}
	o, err := e.p.Object(e.ctx, a, dst, moved.URI)
	if err != nil || strings.Count(o.Data, "RRULE:FREQ=DAILY") != 1 || strings.Count(o.Data, "RECURRENCE-ID") != 1 {
		t.Fatalf("series rule must be stored exactly once on the master: %v", err)
	}
	views, err := e.p.Views(e.ctx, a, []pim.Collection{src, dst}, utc("2027-03-25T00:00:00Z"), utc("2027-04-04T00:00:00Z"))
	if err != nil || len(views) != 5 || views[0].Start != utc("2027-03-26T08:00:00Z") || views[4].Start != utc("2027-03-30T07:00:00Z") {
		t.Fatalf("expected all five occurrences across summer time: %+v %v", views, err)
	}
	for _, v := range views {
		if !v.Recurring || v.CalendarID != dst.ID || v.URI != moved.URI || v.Title != one.Title {
			t.Fatalf("wrong occurrence after calendar move: %+v", v)
		}
	}
}

func TestEventSeriesFollowingFromFirstOverride(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	series, err := e.p.CreateEvent(e.ctx, a, c, pim.Event{
		Title: "Festival", Start: "2027-06-02", End: "2027-06-03", AllDay: true, RRule: "FREQ=WEEKLY;COUNT=4",
	})
	if err != nil {
		t.Fatal(err)
	}
	rid := series.Start
	one := series
	one.Start, one.End = "2027-06-03", "2027-06-05"
	one, err = e.p.UpdateEvent(e.ctx, a, c, series.URI, series.ETag, pim.ScopeThis, rid, one)
	if err != nil {
		t.Fatal(err)
	}
	one.Title = "Renamed festival"
	up, err := e.p.UpdateEvent(e.ctx, a, c, series.URI, one.ETag, pim.ScopeFollowing, rid, one)
	if err != nil || up.UID != series.UID || up.URI != series.URI || up.RRule != series.RRule ||
		up.Start != series.Start || up.End != series.End || up.Title != one.Title || !up.AllDay {
		t.Fatalf("first occurrence was treated as the series start: %+v %v", up, err)
	}
	views, err := e.p.Views(e.ctx, a, []pim.Collection{c}, utc("2027-06-01T00:00:00Z"), utc("2027-07-01T00:00:00Z"))
	if err != nil || len(views) != 4 || views[0].Day != one.Start || views[0].EndDay != one.End ||
		views[1].Day != "2027-06-09" || views[1].EndDay != "2027-06-10" {
		t.Fatalf("wrong festival dates: %+v %v", views, err)
	}
	// Clearing the visible rule explicitly leaves a single master. No
	// exception or cancelled day may turn into another standalone event.
	if err := e.p.DeleteEvent(e.ctx, a, c, series.URI, up.ETag, pim.ScopeThis, "2027-06-16"); err != nil {
		t.Fatal(err)
	}
	one, err = e.p.GetEvent(e.ctx, a, c, series.URI, rid)
	if err != nil || one.RRule != series.RRule || one.Exceptions != 1 {
		t.Fatalf("missing series details: %+v %v", one, err)
	}
	one.RRule = ""
	single, err := e.p.UpdateEvent(e.ctx, a, c, series.URI, one.ETag, pim.ScopeAll, rid, one)
	if err != nil || single.RRule != "" || single.Exceptions != 0 || single.Start != series.Start || single.End != series.End {
		t.Fatalf("could not turn off repetition: %+v %v", single, err)
	}
	views, err = e.p.Views(e.ctx, a, []pim.Collection{c}, utc("2027-06-01T00:00:00Z"), utc("2027-07-01T00:00:00Z"))
	if err != nil || len(views) != 1 || views[0].Recurring || views[0].Day != series.Start {
		t.Fatalf("detached occurrence left by stopping repeat: %+v %v", views, err)
	}
}

// A two-day move over a clock change preserves local times. The edited
// occurrence and the skipped day each follow their own slot in the rule.
func TestEventSeriesShiftFromOverride(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	series, err := e.p.CreateEvent(e.ctx, a, c, pim.Event{
		Title: "Workshop", Start: "2027-03-25T09:00:00", End: "2027-03-25T10:00:00",
		TimeZone: "Europe/Berlin", RRule: "FREQ=DAILY;COUNT=6",
	})
	if err != nil {
		t.Fatal(err)
	}
	const rid = "2027-03-26T08:00:00Z"
	one := series
	one.Start, one.End = "2027-03-26T15:00:00", "2027-03-26T17:00:00"
	one, err = e.p.UpdateEvent(e.ctx, a, c, series.URI, series.ETag, pim.ScopeThis, rid, one)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.p.DeleteEvent(e.ctx, a, c, series.URI, one.ETag, pim.ScopeThis, "2027-03-29T07:00:00Z"); err != nil {
		t.Fatal(err)
	}
	one, err = e.p.GetEvent(e.ctx, a, c, series.URI, rid)
	if err != nil {
		t.Fatal(err)
	}
	one.Start, one.End = "2027-03-28T15:30:00", "2027-03-28T17:30:00"
	up, err := e.p.UpdateEvent(e.ctx, a, c, series.URI, one.ETag, pim.ScopeAll, rid, one)
	if err != nil || up.Start != "2027-03-27T09:30:00" || up.End != "2027-03-27T10:30:00" ||
		up.RRule != series.RRule || up.Sequence != series.Sequence+1 || up.Exceptions != 1 {
		t.Fatalf("wrong master after series shift: %+v %v", up, err)
	}
	views, err := e.p.Views(e.ctx, a, []pim.Collection{c}, utc("2027-03-24T00:00:00Z"), utc("2027-04-04T00:00:00Z"))
	if err != nil || len(views) != 5 {
		t.Fatalf("wrong count after shift: %+v %v", views, err)
	}
	for i, start := range []string{
		"2027-03-27T08:30:00Z", "2027-03-28T13:30:00Z", "2027-03-29T07:30:00Z", "2027-03-30T07:30:00Z", "2027-04-01T07:30:00Z",
	} {
		if !views[i].Start.Equal(utc(start)) {
			t.Errorf("occurrence %d at %v, want %s", i, views[i].Start, start)
		}
	}
	if views[1].RecurrenceID != "2027-03-28T07:30:00Z" || !views[1].End.Equal(utc("2027-03-28T15:30:00Z")) {
		t.Fatalf("wrong shifted occurrence: %+v", views[1])
	}
}
