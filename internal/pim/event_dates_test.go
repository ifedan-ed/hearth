package pim_test

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/pim"
)

// days are the days a series shows in a range, as the month view gets them.
func (e *env) days(u pim.User, c pim.Collection, from, to string) []string {
	e.t.Helper()
	views, err := e.p.Views(e.ctx, u, []pim.Collection{c}, utc(from), utc(to))
	if err != nil {
		e.t.Fatal(err)
	}
	out := []string{}
	for _, v := range views {
		if v.AllDay {
			out = append(out, v.Day)
		} else {
			out = append(out, v.Start.Format(time.RFC3339))
		}
	}
	return out
}

func (e *env) put(u pim.User, c pim.Collection, uid, lines string) {
	e.t.Helper()
	data := "BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//t//EN\nBEGIN:VEVENT\nUID:" + uid + "\nDTSTAMP:20260101T000000Z\n" + lines + "\nEND:VEVENT\nEND:VCALENDAR\n"
	if _, _, err := e.p.PutObject(e.ctx, u, c, uid+".ics", []byte(strings.ReplaceAll(data, "\n", "\r\n")), pim.Put{}); err != nil {
		e.t.Fatal(err)
	}
}

// inZone is the person's calendar in a time zone.
func (e *env) inZone(u pim.User, zone string) pim.Collection {
	e.t.Helper()
	c := e.cal(u, pim.DefaultCalendar)
	c.TimeZone = zone
	return c
}

func same(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("shown on %v, want %v", got, want)
	}
}

// UNTIL is the last day, whichever way it was written.
func TestLastDayOfASeries(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.inZone(a, "Asia/Tokyo")
	e.put(a, c, "allday", "DTSTART;VALUE=DATE:20261201\nDTEND;VALUE=DATE:20261202\nRRULE:FREQ=DAILY;UNTIL=20261203T235959Z\nSUMMARY:Leave")
	same(t, e.days(a, c, "2026-11-20T00:00:00Z", "2026-12-20T00:00:00Z"), "2026-12-01", "2026-12-02", "2026-12-03")
	e.put(a, c, "timed", "DTSTART;TZID=Europe/Berlin:20270101T090000\nDTEND;TZID=Europe/Berlin:20270101T100000\nRRULE:FREQ=DAILY;UNTIL=20270103\nSUMMARY:Round")
	same(t, e.days(a, c, "2026-12-28T00:00:00Z", "2027-01-20T00:00:00Z"), "2027-01-01T08:00:00Z", "2027-01-02T08:00:00Z", "2027-01-03T08:00:00Z")
}

// One day of a series made all-day is still found when it is opened,
// and can be deleted.
func TestOneOccurrenceMadeAllDay(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	s, err := e.p.CreateEvent(e.ctx, a, c, pim.Event{Title: "Course", Start: "2026-12-07T09:00:00", End: "2026-12-07T10:00:00", TimeZone: "Europe/Berlin", RRule: "FREQ=WEEKLY;COUNT=3"})
	if err != nil {
		t.Fatal(err)
	}
	const rid = "2026-12-14T08:00:00Z"
	one, err := e.p.GetEvent(e.ctx, a, c, s.URI, rid)
	if err != nil {
		t.Fatal(err)
	}
	one.Title, one.AllDay, one.Start, one.End, one.TimeZone = "Trip", true, "2026-12-14", "2026-12-15", ""
	if _, err := e.p.UpdateEvent(e.ctx, a, c, s.URI, "", pim.ScopeThis, rid, one); err != nil {
		t.Fatal(err)
	}
	views, err := e.p.Views(e.ctx, a, []pim.Collection{c}, utc("2026-12-13T00:00:00Z"), utc("2026-12-16T00:00:00Z"))
	if err != nil || len(views) != 1 || views[0].Title != "Trip" {
		t.Fatalf("%+v %v", views, err)
	}
	got, err := e.p.GetEvent(e.ctx, a, c, s.URI, views[0].RecurrenceID)
	if err != nil || got.Title != "Trip" || !got.AllDay {
		t.Fatalf("opened %q as %+v %v", views[0].RecurrenceID, got, err)
	}
	if err := e.p.DeleteEvent(e.ctx, a, c, s.URI, "", pim.ScopeThis, views[0].RecurrenceID); err != nil {
		t.Fatal(err)
	}
	same(t, e.days(a, c, "2026-12-01T00:00:00Z", "2027-01-01T00:00:00Z"), "2026-12-07T08:00:00Z", "2026-12-21T08:00:00Z")
}

// A weekly event dragged to another day with "All events" is on that day.
func TestWeeklySeriesMovedToAnotherDay(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	for _, x := range []struct {
		name, rule, to, end, rid string
		want                     []string
	}{
		{"weekly", "FREQ=WEEKLY;BYDAY=MO;COUNT=3", "2026-12-15T09:00:00", "2026-12-15T10:00:00", "2026-12-14T09:00:00Z",
			[]string{"2026-12-08T09:00:00Z", "2026-12-15T09:00:00Z", "2026-12-22T09:00:00Z"}},
		{"back across the week", "FREQ=WEEKLY;BYDAY=MO;COUNT=2", "2026-12-06T09:00:00", "2026-12-06T10:00:00", "2026-12-07T09:00:00Z",
			[]string{"2026-12-06T09:00:00Z", "2026-12-13T09:00:00Z"}},
		{"later the same day", "FREQ=WEEKLY;BYDAY=MO;COUNT=2", "2026-12-07T11:00:00", "2026-12-07T12:00:00", "2026-12-07T09:00:00Z",
			[]string{"2026-12-07T11:00:00Z", "2026-12-14T11:00:00Z"}},
		{"day of the month", "FREQ=MONTHLY;BYMONTHDAY=7;COUNT=2", "2026-12-09T09:00:00", "2026-12-09T10:00:00", "2026-12-07T09:00:00Z",
			[]string{"2026-12-09T09:00:00Z", "2027-01-09T09:00:00Z"}},
		{"until a day", "FREQ=WEEKLY;BYDAY=MO;UNTIL=20261221T235959Z", "2026-12-15T09:00:00", "2026-12-15T10:00:00", "2026-12-14T09:00:00Z",
			[]string{"2026-12-08T09:00:00Z", "2026-12-15T09:00:00Z", "2026-12-22T09:00:00Z"}},
		{"every day until a day, earlier", "FREQ=DAILY;UNTIL=20261208T235959Z", "2026-12-06T09:00:00", "2026-12-06T10:00:00", "2026-12-07T09:00:00Z",
			[]string{"2026-12-06T09:00:00Z", "2026-12-07T09:00:00Z"}},
	} {
		t.Run(x.name, func(t *testing.T) {
			s, err := e.p.CreateEvent(e.ctx, a, c, pim.Event{Title: "Choir", Start: "2026-12-07T09:00:00", End: "2026-12-07T10:00:00", TimeZone: "UTC", RRule: x.rule})
			if err != nil {
				t.Fatal(err)
			}
			one, err := e.p.GetEvent(e.ctx, a, c, s.URI, x.rid)
			if err != nil {
				t.Fatal(err)
			}
			one.Start, one.End = x.to, x.end
			if _, err := e.p.UpdateEvent(e.ctx, a, c, s.URI, "", pim.ScopeAll, x.rid, one); err != nil {
				t.Fatal(err)
			}
			same(t, e.days(a, c, "2026-12-01T00:00:00Z", "2027-02-01T00:00:00Z"), x.want...)
			if err := e.p.DeleteEvent(e.ctx, a, c, s.URI, "", pim.ScopeAll, ""); err != nil {
				t.Fatal(err)
			}
		})
	}
}

const customZone = "BEGIN:VTIMEZONE\nTZID:Customized Time Zone\nBEGIN:STANDARD\nDTSTART:16010101T030000\nTZOFFSETFROM:+0200\nTZOFFSETTO:+0100\nRRULE:FREQ=YEARLY;INTERVAL=1;BYDAY=-1SU;BYMONTH=10\nEND:STANDARD\n" +
	"BEGIN:DAYLIGHT\nDTSTART:16010101T020000\nTZOFFSETFROM:+0100\nTZOFFSETTO:+0200\nRRULE:FREQ=YEARLY;INTERVAL=1;BYDAY=-1SU;BYMONTH=3\nEND:DAYLIGHT\nEND:VTIMEZONE\n"

// Outlook names a zone "Customized Time Zone" and sends its rules: they
// count, in summer too, and the event can be edited.
func TestZoneKnownByItsRules(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	data := "BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//t//EN\n" + customZone + "BEGIN:VEVENT\nUID:o1\nDTSTAMP:20260101T000000Z\nDTSTART;TZID=Customized Time Zone:20270706T090000\nDTEND;TZID=Customized Time Zone:20270706T100000\nSUMMARY:Review\nEND:VEVENT\nEND:VCALENDAR\n"
	if _, err := e.p.ImportICS(e.ctx, a, c, []byte(strings.ReplaceAll(data, "\n", "\r\n"))); err != nil {
		t.Fatal(err)
	}
	same(t, e.days(a, c, "2027-07-01T00:00:00Z", "2027-08-01T00:00:00Z"), "2027-07-06T07:00:00Z")
	views, _ := e.p.Views(e.ctx, a, []pim.Collection{c}, utc("2027-07-01T00:00:00Z"), utc("2027-08-01T00:00:00Z"))
	ev, err := e.p.GetEvent(e.ctx, a, c, views[0].URI, "")
	if err != nil {
		t.Fatal(err)
	}
	ev.Title = "Review, new room"
	if _, err := e.p.UpdateEvent(e.ctx, a, c, views[0].URI, "", pim.ScopeAll, "", ev); err != nil {
		t.Fatalf("not saved: %v", err)
	}
	same(t, e.days(a, c, "2027-07-01T00:00:00Z", "2027-08-01T00:00:00Z"), "2027-07-06T07:00:00Z")
}

// Some zones change their clocks at midnight: the day is still that day.
func TestAllDayWhereMidnightIsSkipped(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	for _, x := range []struct{ zone, day, next string }{
		{"Africa/Cairo", "2027-04-30", "2027-05-01"}, {"America/Santiago", "2027-09-05", "2027-09-06"}, {"Asia/Beirut", "2027-03-28", "2027-03-29"},
	} {
		t.Run(x.zone, func(t *testing.T) {
			c := e.inZone(a, x.zone)
			d, n := strings.ReplaceAll(x.day, "-", ""), strings.ReplaceAll(x.next, "-", "")
			e.put(a, c, "day"+d, "DTSTART;VALUE=DATE:"+d+"\nDTEND;VALUE=DATE:"+n+"\nSUMMARY:Holiday")
			from, _ := time.Parse(time.DateOnly, x.day)
			views, err := e.p.Views(e.ctx, a, []pim.Collection{c}, from.Add(-72*time.Hour), from.Add(96*time.Hour))
			if err != nil || len(views) != 1 || views[0].Day != x.day || views[0].EndDay != x.next {
				t.Fatalf("%+v %v", views, err)
			}
			made, err := e.p.CreateEvent(e.ctx, a, c, pim.Event{Title: "Fair", AllDay: true, Start: x.day, End: x.next})
			if err != nil || made.Start != x.day || made.End != x.next {
				t.Fatalf("made: %+v %v", made, err)
			}
			for _, uri := range []string{made.URI, views[0].URI} {
				if err := e.p.DeleteEvent(e.ctx, a, c, uri, "", pim.ScopeAll, ""); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// A daily series that began long ago is shown to its end.
func TestLongDailySeriesShownToItsEnd(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	e.put(a, c, "pill", "DTSTART:20100101T080000Z\nDTEND:20100101T081000Z\nRRULE:FREQ=DAILY;UNTIL=20301231T235959Z\nSUMMARY:Pill")
	same(t, e.days(a, c, "2026-12-01T00:00:00Z", "2026-12-03T00:00:00Z"), "2026-12-01T08:00:00Z", "2026-12-02T08:00:00Z")
}

// A calendar file may begin with a byte order mark (Windows programs).
func TestImportWithByteOrderMark(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	res, err := e.p.ImportICS(e.ctx, a, c, append([]byte("\xef\xbb\xbf"), event("bom", "20261201T080000Z", "20261201T090000Z", "Fair")...))
	if err != nil || res.Created != 1 {
		t.Fatalf("%+v %v", res, err)
	}
}

// An event they declined is not busy time, whichever of their addresses
// was invited.
func TestDeclinedAtTheMailboxAddressIsFree(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO mail_accounts (user_id, kind, auth, server, username, secret, native)
		VALUES ($1, 'jmap', 'password', 'https://mail.test', 'ada@mail.test', '\x00', true)`, a.ID); err != nil {
		t.Fatal(err)
	}
	e.put(a, c, "inv", "DTSTART:20261201T080000Z\nDTEND:20261201T090000Z\nSUMMARY:Pitch\nORGANIZER:mailto:x@else.test\nATTENDEE;PARTSTAT=DECLINED:mailto:ada@mail.test")
	busy, err := e.p.FreeBusy(e.ctx, a, utc("2026-12-01T00:00:00Z"), utc("2026-12-02T00:00:00Z"))
	if err != nil || len(busy) != 0 {
		t.Fatalf("busy %+v %v", busy, err)
	}
}

// An all-day occurrence moved into the days shown from others opens too.
func TestAllDayOccurrenceMovedInFromElsewhere(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.inZone(a, "Europe/Berlin")
	e.put(a, c, "bins", "DTSTART;VALUE=DATE:20261207\nDTEND;VALUE=DATE:20261208\nRRULE:FREQ=WEEKLY;COUNT=2\nSUMMARY:Bins\nEND:VEVENT\n"+
		"BEGIN:VEVENT\nUID:bins\nDTSTAMP:20260101T000000Z\nRECURRENCE-ID;VALUE=DATE:20261214\nDTSTART;VALUE=DATE:20261230\nDTEND;VALUE=DATE:20261231\nSUMMARY:Bins late")
	views, err := e.p.Views(e.ctx, a, []pim.Collection{c}, utc("2026-12-29T00:00:00Z"), utc("2027-01-01T00:00:00Z"))
	if err != nil || len(views) != 1 || views[0].RecurrenceID != "2026-12-14" {
		t.Fatalf("%+v %v", views, err)
	}
	got, err := e.p.GetEvent(e.ctx, a, c, "bins.ics", views[0].RecurrenceID)
	if err != nil || got.Title != "Bins late" {
		t.Fatalf("%+v %v", got, err)
	}
}
