package pim_test

import (
	"testing"

	"hearth/internal/pim"
)

// A series gets a new time and a new rule in one save: the occurrence
// deleted before stays deleted, and the one changed before stays in the
// place of its own.
func TestNewTimeAndRuleKeepExceptions(t *testing.T) {
	e := newEnv(t)
	a := e.user("ada")
	c := e.cal(a, pim.DefaultCalendar)
	s, err := e.p.CreateEvent(e.ctx, a, c, pim.Event{Title: "Class", Start: "2027-01-04T09:00:00", End: "2027-01-04T10:00:00", TimeZone: "Europe/Berlin", RRule: "FREQ=WEEKLY;COUNT=5"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.p.DeleteEvent(e.ctx, a, c, s.URI, s.ETag, pim.ScopeThis, "2027-01-11T08:00:00Z"); err != nil {
		t.Fatal(err)
	}
	const changed = "2027-01-18T08:00:00Z"
	one, err := e.p.GetEvent(e.ctx, a, c, s.URI, changed)
	if err != nil {
		t.Fatal(err)
	}
	one.Title, one.Start, one.End = "Class outside", "2027-01-18T14:00:00", "2027-01-18T15:00:00"
	if _, err = e.p.UpdateEvent(e.ctx, a, c, s.URI, one.ETag, pim.ScopeThis, changed, one); err != nil {
		t.Fatal(err)
	}
	all, err := e.p.GetEvent(e.ctx, a, c, s.URI, "")
	if err != nil {
		t.Fatal(err)
	}
	all.Start, all.End, all.RRule = "2027-01-04T10:00:00", "2027-01-04T11:00:00", "FREQ=WEEKLY;UNTIL=20270125T230000Z"
	if _, err = e.p.UpdateEvent(e.ctx, a, c, s.URI, all.ETag, pim.ScopeAll, "", all); err != nil {
		t.Fatal(err)
	}
	views, err := e.p.Views(e.ctx, a, []pim.Collection{c}, utc("2027-01-01T00:00:00Z"), utc("2027-02-28T00:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"2027-01-04T09:00:00Z Class", "2027-01-18T13:00:00Z Class outside", "2027-01-25T09:00:00Z Class"}
	var got []string
	for _, v := range views {
		got = append(got, v.Start.Format("2006-01-02T15:04:05Z")+" "+v.Title)
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("%q, want %q", got, want)
	}
}
