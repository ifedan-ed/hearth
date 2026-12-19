package pim_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/emersion/go-ical"

	"hearth/internal/pim"
)

// Both halves carry a changed occurrence moved across the split in the
// opposite direction. Date lists also straddle the split inside a single
// property. The selected occurrence is itself an exception.
func TestEventSeriesSplitKeepsExceptions(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	data := strings.ReplaceAll(`BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//test//EN
BEGIN:VEVENT
UID:workshop
DTSTAMP:20270101T000000Z
DTSTART:20270501T090000Z
DTEND:20270501T100000Z
SUMMARY:Workshop
RRULE:FREQ=DAILY;COUNT=8
EXDATE:20270502T090000Z,20270506T090000Z
RDATE:20270502T150000Z,20270508T150000Z
RDATE;VALUE=PERIOD:20270503T160000Z/PT1H,20270509T160000Z/PT1H
URL:https://meet.example.org/manual
X-OTHER-CLIENT:keep
END:VEVENT
BEGIN:VEVENT
UID:workshop
DTSTAMP:20270101T000000Z
RECURRENCE-ID:20270503T090000Z
DTSTART:20270507T180000Z
DTEND:20270507T190000Z
SUMMARY:Before
END:VEVENT
BEGIN:VEVENT
UID:workshop
DTSTAMP:20270101T000000Z
RECURRENCE-ID:20270504T090000Z
DTSTART:20270504T130000Z
DTEND:20270504T150000Z
SUMMARY:Selected
LOCATION:Off site
END:VEVENT
BEGIN:VEVENT
UID:workshop
DTSTAMP:20270101T000000Z
RECURRENCE-ID:20270507T090000Z
DTSTART:20270501T130000Z
DTEND:20270501T140000Z
SUMMARY:After
X-OTHER-CLIENT:after
END:VEVENT
END:VCALENDAR
`, "\n", "\r\n")
	o, _, err := e.p.PutObject(e.ctx, a, c, "workshop.ics", []byte(data), pim.Put{IfNoneMatch: true})
	if err != nil {
		t.Fatal(err)
	}
	const rid = "2027-05-04T09:00:00Z"
	edited, err := e.p.GetEvent(e.ctx, a, c, o.URI, rid)
	if err != nil {
		t.Fatal(err)
	}
	edited.Title = "Later workshop"
	next, err := e.p.UpdateEvent(e.ctx, a, c, o.URI, o.ETag, pim.ScopeFollowing, rid, edited)
	if err != nil || next.UID == o.UID || next.URI == o.URI || next.RRule != "FREQ=DAILY;COUNT=5" ||
		next.Start != "2027-05-04T09:00:00" || next.End != "2027-05-04T10:00:00" || next.Title != edited.Title ||
		next.URL != "https://meet.example.org/manual" || next.Location != "" {
		t.Fatalf("new master: %+v %v", next, err)
	}
	first, err := e.p.Object(e.ctx, a, c, o.URI)
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.p.Object(e.ctx, a, c, next.URI)
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		obj     pim.Object
		uid     string
		events  int
		in, out []string
	}{
		{first, o.UID, 2, []string{"UNTIL=20270504T085959Z", "EXDATE:20270502T090000Z", "RDATE:20270502T150000Z", "20270503T160000Z/PT1H", "SUMMARY:Before"},
			[]string{"20270506T090000Z", "20270508T150000Z", "20270509T160000Z", "SUMMARY:After"}},
		{second, next.UID, 3, []string{"EXDATE:20270506T090000Z", "RDATE:20270508T150000Z", "20270509T160000Z/PT1H", "X-OTHER-CLIENT:after"},
			[]string{"20270502T090000Z", "20270502T150000Z", "20270503T160000Z", "SUMMARY:Before"}},
	} {
		if strings.Count(check.obj.Data, "UID:"+check.uid+"\r\n") != check.events ||
			strings.Count(check.obj.Data, "BEGIN:VEVENT") != check.events || strings.Count(check.obj.Data, "RRULE:") != 1 {
			t.Fatalf("wrong UID, rule or overrides on %s: %s", check.obj.URI, check.obj.Data)
		}
		for _, want := range append(check.in, "X-OTHER-CLIENT:keep", "https://meet.example.org/manual") {
			if !strings.Contains(check.obj.Data, want) {
				t.Errorf("missing %s from %s", want, check.obj.URI)
			}
		}
		for _, unwanted := range check.out {
			if strings.Contains(check.obj.Data, unwanted) {
				t.Errorf("found %s on wrong half %s", unwanted, check.obj.URI)
			}
		}
	}
	v, err := e.p.Views(e.ctx, a, []pim.Collection{c}, utc("2027-05-01T00:00:00Z"), utc("2027-05-11T00:00:00Z"))
	if err != nil || len(v) != 10 {
		t.Fatalf("split changed occurrence count: %+v %v", v, err)
	}
	if v[1].Title != "After" || v[1].URI != next.URI || v[4].Title != edited.Title || v[4].RecurrenceID != rid ||
		v[4].Location != "Off site" || !v[4].Start.Equal(utc("2027-05-04T13:00:00Z")) ||
		v[6].Title != "Before" || v[6].URI != o.URI {
		t.Fatalf("misplaced exceptions: %+v", v)
	}
	// Delete from the slot on 7 May (displayed on 1 May). Later RDATEs
	// cannot bring events back after the new end of the series.
	if err := e.p.DeleteEvent(e.ctx, a, c, next.URI, next.ETag, pim.ScopeFollowing, "2027-05-07T09:00:00Z"); err != nil {
		t.Fatal(err)
	}
	v, err = e.p.Views(e.ctx, a, []pim.Collection{c}, utc("2027-05-01T00:00:00Z"), utc("2027-05-11T00:00:00Z"))
	if err != nil || len(v) != 6 || v[5].Title != "Before" || v[5].URI != o.URI {
		t.Fatalf("extra dates survived deletion or the older half changed: %+v %v", v, err)
	}
}

// splitObserver stands in for a scheduling guard and hook. A duplicate
// UID induces a real unique-constraint error on the new resource.
type splitObserver struct {
	service      *pim.Service
	since        int64
	reject       bool
	duplicateUID string
	changes      []pim.Change
	visible      int
	err          error
}

func (g *splitObserver) BeforeStore(_ context.Context, _ pim.User, _ pim.Collection, old *pim.Object, data []byte, _ string) ([]byte, error) {
	if old != nil {
		return data, nil
	}
	if g.reject {
		return nil, pim.ErrForbidden
	}
	if g.duplicateUID != "" {
		cal, err := pim.ParseICS(data)
		if err != nil {
			return nil, err
		}
		for _, c := range cal.Children {
			if c.Name == ical.CompEvent {
				c.Props.Get(ical.PropUID).Value = g.duplicateUID
			}
		}
		return pim.EncodeICS(cal)
	}
	return data, nil
}

func (g *splitObserver) Changed(ctx context.Context, c pim.Change) {
	if len(g.changes) == 0 {
		changes, _, err := g.service.Changes(ctx, c.Actor, c.Collection, g.since)
		g.err, g.visible = err, len(changes)
	}
	g.changes = append(g.changes, c)
}

func TestEventSeriesSplitAtomic(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	old, err := e.p.CreateEvent(e.ctx, a, c, pim.Event{Title: "Office hours", AllDay: true,
		Start: "2027-06-02", End: "2027-06-03", RRule: "FREQ=WEEKLY;COUNT=4"})
	if err != nil {
		t.Fatal(err)
	}
	const rid = "2027-06-16"
	one, err := e.p.GetEvent(e.ctx, a, c, old.URI, rid)
	if err != nil {
		t.Fatal(err)
	}
	one.Title = "Labs"
	c = e.cal(a, pim.DefaultCalendar)
	observer := &splitObserver{service: e.p, since: c.SyncToken}
	e.p.AddGuard(observer)
	e.p.AddHook(observer)
	split := func() (pim.Event, error) {
		return e.p.UpdateEvent(e.ctx, a, c, old.URI, old.ETag, pim.ScopeFollowing, rid, one)
	}
	unchanged := func() {
		t.Helper()
		if len(observer.changes) != 0 {
			t.Fatal("a rejected split ran change hooks")
		}
		changes, token, err := e.p.Changes(e.ctx, a, c, c.SyncToken)
		if err != nil || len(changes) != 0 || token != c.SyncToken {
			t.Fatalf("rejected split advanced sync: %v %d %v", changes, token, err)
		}
		cur, err := e.p.GetEvent(e.ctx, a, c, old.URI, "")
		if err != nil || cur.ETag != old.ETag || cur.RRule != old.RRule {
			t.Fatalf("rejected split truncated the original: %+v %v", cur, err)
		}
	}
	observer.reject = true
	if _, err := split(); !errors.Is(err, pim.ErrForbidden) {
		t.Fatalf("ignored second guard: %v", err)
	}
	unchanged()
	observer.reject, observer.duplicateUID = false, old.UID
	if _, err := split(); !errors.Is(err, pim.ErrUIDConflict) {
		t.Fatalf("expected duplicate UID on the second write: %v", err)
	}
	unchanged()
	observer.duplicateUID = ""
	next, err := split()
	if err != nil || next.RRule != "FREQ=WEEKLY;COUNT=2" || next.Start != rid || next.Title != one.Title {
		t.Fatalf("retry after rollback: %+v %v", next, err)
	}
	if observer.err != nil || observer.visible != 2 || len(observer.changes) != 2 {
		t.Fatalf("first hook saw %d changes, total %d hooks: %v", observer.visible, len(observer.changes), observer.err)
	}
	first, second := observer.changes[0], observer.changes[1]
	if first.Old == nil || first.Old.ETag != old.ETag || first.New == nil || first.New.URI != old.URI ||
		second.Old != nil || second.New == nil || second.New.URI != next.URI || first.Origin != "web" || second.Origin != "web" {
		t.Fatal("wrong committed split notifications")
	}
	if _, err := split(); !errors.Is(err, pim.ErrPrecondition) || len(observer.changes) != 2 {
		t.Fatalf("a stale retry changed the calendar again: %v", err)
	}
}

func TestEventSeriesSplitManagedMeeting(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	base := pim.Event{Title: "Office hours", Start: "2027-06-02", End: "2027-06-03", AllDay: true, RRule: "FREQ=WEEKLY;COUNT=4"}
	const rid = "2027-06-16"
	const link = "https://hearth.example.org/meet/sample-room"
	for _, kind := range []string{pim.MeetingNew, pim.MeetingPlugNmeetNew} {
		// The same stored property identifies either kind, including
		// an event made recurring by another calendar client.
		managed := base
		managed.TalkMeeting = kind
		managed = pim.WithMeetingLink(managed, "sample-room", link, "")
		old, err := e.p.CreateEvent(e.ctx, a, c, managed)
		if err != nil {
			t.Fatal(err)
		}
		one, err := e.p.GetEvent(e.ctx, a, c, old.URI, rid)
		if err != nil {
			t.Fatal(err)
		}
		one.Title = "Labs"
		if _, err := e.p.UpdateEvent(e.ctx, a, c, old.URI, old.ETag, pim.ScopeFollowing, rid, one); !errors.Is(err, pim.ErrMeetingSplit) {
			t.Fatalf("shared managed room was not refused: %v", err)
		}
		cur, err := e.p.GetEvent(e.ctx, a, c, old.URI, "")
		if err != nil || cur.ETag != old.ETag || cur.RRule != old.RRule || cur.TalkMeeting != managed.TalkMeeting {
			t.Fatalf("refusal changed the old booking: %+v %v", cur, err)
		}
		// Turning off the room on the new half is a safe split.
		one = pim.WithoutMeetingLink(one, link, "")
		next, err := e.p.UpdateEvent(e.ctx, a, c, old.URI, old.ETag, pim.ScopeFollowing, rid, one)
		if err != nil || next.TalkMeeting != "" || next.URL != "" || strings.Contains(next.Description, link) {
			t.Fatalf("removing the managed room from the new half: %+v %v", next, err)
		}
		cur, err = e.p.GetEvent(e.ctx, a, c, old.URI, "")
		if err != nil || cur.TalkMeeting != managed.TalkMeeting || cur.URL != link {
			t.Fatalf("older half lost its managed room: %+v %v", cur, err)
		}
	}
	// A fresh meeting issued by the HTTP handler belongs only to the
	// newly edited series, and should not be rejected as a shared room.
	old, err := e.p.CreateEvent(e.ctx, a, c, base)
	if err != nil {
		t.Fatal(err)
	}
	one, err := e.p.GetEvent(e.ctx, a, c, old.URI, rid)
	if err != nil {
		t.Fatal(err)
	}
	one = pim.WithMeetingLink(one, "fresh-room", "https://hearth.example.org/meet/fresh-room", "")
	next, err := e.p.UpdateEvent(e.ctx, a, c, old.URI, old.ETag, pim.ScopeFollowing, rid, one)
	if err != nil || next.TalkMeeting != "fresh-room" {
		t.Fatalf("fresh room not kept on the new series: %+v %v", next, err)
	}
	cur, err := e.p.GetEvent(e.ctx, a, c, old.URI, "")
	if err != nil || cur.TalkMeeting != "" {
		t.Fatalf("fresh room leaked to the original: %+v %v", cur, err)
	}
}
