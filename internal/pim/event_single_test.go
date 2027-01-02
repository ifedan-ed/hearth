package pim_test

import (
	"testing"

	"hearth/internal/pim"
)

// Two occurrences stored without their series (an import of them alone):
// each is changed as itself, whatever scope the editor asks for.
func TestChangeSecondLoneOccurrence(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	part := func(day, title string) string {
		return "BEGIN:VEVENT\r\nUID:x\r\nDTSTAMP:20260101T000000Z\r\nRECURRENCE-ID:" + day + "T090000Z\r\nDTSTART:" + day + "T090000Z\r\nDTEND:" + day + "T100000Z\r\nSUMMARY:" + title + "\r\nEND:VEVENT\r\n"
	}
	o, _, err := e.p.PutObject(e.ctx, a, c, "x.ics", []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\n"+part("20270104", "First")+part("20270111", "Second")+"END:VCALENDAR\r\n"), pim.Put{})
	if err != nil {
		t.Fatal(err)
	}
	const second = "2027-01-11T09:00:00Z"
	ev, err := e.p.GetEvent(e.ctx, a, c, o.URI, second)
	if err != nil || ev.Title != "Second" {
		t.Fatalf("%+v %v", ev, err)
	}
	ev.Title = "Second, changed"
	if got, err := e.p.UpdateEvent(e.ctx, a, c, o.URI, ev.ETag, pim.ScopeAll, second, ev); err != nil || got.Title != ev.Title || got.Start != ev.Start {
		t.Fatalf("%+v %v", got, err)
	}
	if first, err := e.p.GetEvent(e.ctx, a, c, o.URI, "2027-01-04T09:00:00Z"); err != nil || first.Title != "First" || first.Start != "2027-01-04T09:00:00" {
		t.Errorf("the first is now %+v %v", first, err)
	}
}
