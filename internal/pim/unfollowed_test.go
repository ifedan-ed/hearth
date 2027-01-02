package pim_test

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/pim"
)

// unfollowed is an event whose rule no calendar here can follow.
func unfollowed(uid string) []byte {
	return []byte(strings.Replace(string(event(uid, "20270104T040000Z", "20270104T050000Z", "Night watch")), "SUMMARY", "RRULE:FREQ=HOURLY;INTERVAL=24;BYHOUR=5\r\nSUMMARY", 1))
}

// An event with such a rule, from a calendar app, an import or stored long
// ago, takes place once at its own start: in the calendar, in free/busy
// and read alone. Its owner can change it, and it then is what it showed.
func TestUnfollowedRuleShownOnce(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada")
	c := e.cal(ada, pim.DefaultCalendar)
	if _, _, err := e.p.PutObject(e.ctx, ada, c, "dav.ics", unfollowed("dav"), pim.Put{Origin: "dav"}); err != nil {
		t.Fatal(err)
	}
	if got, err := e.p.ImportICS(e.ctx, ada, c, unfollowed("imported")); err != nil || got.Created != 1 || len(got.Errors) != 0 {
		t.Fatalf("import: %+v %v", got, err)
	}
	// As one stored before: with no end, as of a series without one.
	if _, err := e.pool.Exec(e.ctx, `UPDATE pim_objects SET last_end = NULL WHERE uri = 'dav.ics'`); err != nil {
		t.Fatal(err)
	}
	from, to := utc("2027-01-01T00:00:00Z"), utc("2027-03-01T00:00:00Z")
	views, err := e.p.Views(e.ctx, ada, []pim.Collection{c}, from, to)
	if err != nil || len(views) != 2 {
		t.Fatalf("%d shown, want each once: %v", len(views), err)
	}
	for _, v := range views {
		if v.Recurring || v.RecurrenceID != "" || !v.Start.Equal(utc("2027-01-04T04:00:00Z")) {
			t.Errorf("shown as %+v", v)
		}
	}
	busy, err := e.p.FreeBusy(e.ctx, ada, from, to)
	if err != nil || len(busy) != 1 || busy[0].End.Sub(busy[0].Start) != time.Hour {
		t.Errorf("busy %+v %v", busy, err)
	}
	ev, err := e.p.GetEvent(e.ctx, ada, c, "dav.ics", "")
	if err != nil || ev.RRule != "" {
		t.Fatalf("read as %+v %v", ev, err)
	}
	// What the app stored is as it was until then.
	if o, err := e.p.Object(e.ctx, ada, c, "dav.ics"); err != nil || !strings.Contains(o.Data, "BYHOUR=5") {
		t.Errorf("the stored text was rewritten: %v", err)
	}
	ev.Title, ev.Start, ev.End = "Day watch", "2027-01-04T05:00:00", "2027-01-04T06:00:00"
	if _, err = e.p.UpdateEvent(e.ctx, ada, c, "dav.ics", ev.ETag, pim.ScopeAll, "", ev); err != nil {
		t.Fatal(err)
	}
	// The editor itself does not take such a rule.
	bad := ev
	bad.ETag, bad.RRule = "", "FREQ=MONTHLY;BYDAY=53MO"
	if _, err := e.p.UpdateEvent(e.ctx, ada, c, "dav.ics", "", pim.ScopeAll, "", bad); err == nil {
		t.Error("the editor saved a rule that is not followed")
	}
	if _, err := e.p.CreateEvent(e.ctx, ada, c, bad); err == nil {
		t.Error("the editor made an event with a rule that is not followed")
	}
	// Five o'clock is an hour the old rule reaches: it does not come back.
	views, err = e.p.Views(e.ctx, ada, []pim.Collection{c}, utc("2027-01-04T05:00:00Z"), to)
	if err != nil || len(views) != 1 || views[0].Title != "Day watch" {
		t.Errorf("after the change: %+v %v", views, err)
	}
}

// A changed occurrence of such an event is changed as itself, and the
// event beside it stays.
func TestUnfollowedRuleKeepsChangedOccurrence(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada")
	c := e.cal(ada, pim.DefaultCalendar)
	data := strings.Replace(string(unfollowed("x")), "END:VCALENDAR", "BEGIN:VEVENT\r\nUID:x\r\nDTSTAMP:20260101T000000Z\r\nRECURRENCE-ID:20270105T050000Z\r\nDTSTART:20270105T090000Z\r\nDTEND:20270105T100000Z\r\nSUMMARY:Late\r\nEND:VEVENT\r\nEND:VCALENDAR", 1)
	if _, _, err := e.p.PutObject(e.ctx, ada, c, "x.ics", []byte(data), pim.Put{}); err != nil {
		t.Fatal(err)
	}
	const rid = "2027-01-05T05:00:00Z"
	late, err := e.p.GetEvent(e.ctx, ada, c, "x.ics", rid)
	if err != nil || late.Title != "Late" {
		t.Fatalf("%+v %v", late, err)
	}
	late.Title = "Later"
	if _, err := e.p.UpdateEvent(e.ctx, ada, c, "x.ics", late.ETag, pim.ScopeAll, rid, late); err != nil {
		t.Fatal(err)
	}
	views, err := e.p.Views(e.ctx, ada, []pim.Collection{c}, utc("2027-01-01T00:00:00Z"), utc("2027-02-01T00:00:00Z"))
	if err != nil || len(views) != 2 || views[0].Title != "Night watch" || views[1].Title != "Later" {
		t.Fatalf("%+v %v", views, err)
	}
}

// A task with such a rule does not repeat either: done is done.
func TestUnfollowedRuleTask(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada")
	c := e.cal(ada, pim.DefaultCalendar)
	if _, _, err := e.p.PutObject(e.ctx, ada, c, "t.ics", []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VTODO\r\nUID:t\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20270104T040000Z\r\n"+
		"RRULE:FREQ=HOURLY;INTERVAL=24;BYHOUR=5\r\nSUMMARY:Rounds\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"), pim.Put{}); err != nil {
		t.Fatal(err)
	}
	got, err := e.p.CompleteTask(e.ctx, ada, c, "t.ics", "", true, false)
	if err != nil || len(got) != 1 || got[0].Status != pim.TaskCompleted || got[0].RRule != "" {
		t.Fatalf("%+v %v", got, err)
	}
}
