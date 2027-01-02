package pimsrc

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/pim"
)

// The text the index holds for an event, a task and a contact: every
// field a person would search by is there, labelled, and the people are
// lower-case addresses, each once.

func TestEventText(t *testing.T) {
	start := time.Date(2026, 12, 3, 14, 0, 0, 0, time.UTC)
	d := event(pim.Object{Start: &start, Modified: start.Add(-time.Hour)}, pim.Event{
		Title: "Budget review", Location: "Room 4", Description: "Agree the figures.",
		Start: "2026-12-03T14:00:00", End: "2026-12-03T15:30:00", TimeZone: "Europe/London", RRule: "FREQ=WEEKLY;BYDAY=TH",
		Organizer: &pim.Attendee{Email: "Ada@Example.org", Name: "Ada Marsh"},
		Attendees: []pim.Attendee{{Email: "ben@example.org", Name: "Ben"}, {Email: "ada@example.org"}},
	})
	want := "Budget review\nWhen: 2026-12-03 14:00 to 15:30 (Europe/London)\nRepeats: weekly (FREQ=WEEKLY;BYDAY=TH)\nWhere: Room 4\n" +
		"Organiser: Ada Marsh <Ada@Example.org>\nAttendees: Ben <ben@example.org>, ada@example.org\n\nAgree the figures.\n"
	if d.text != want {
		t.Fatalf("text:\n%s\nwant:\n%s", d.text, want)
	}
	if strings.Join(d.people, ",") != "ada@example.org,ben@example.org" {
		t.Fatalf("people %v", d.people)
	}
	if !d.date.Equal(start) || d.title != "Budget review" {
		t.Fatalf("date %v title %q", d.date, d.title)
	}
}

func TestEventTimes(t *testing.T) {
	for _, c := range []struct {
		e    pim.Event
		want string
	}{
		{pim.Event{AllDay: true, Start: "2026-12-24", End: "2026-12-25"}, "2026-12-24 (all day)"},
		{pim.Event{AllDay: true, Start: "2026-12-24", End: "2026-12-27"}, "2026-12-24 to 2026-12-26 (all day)"},
		{pim.Event{Start: "2026-12-31T23:00:00", End: "2027-01-01T01:00:00"}, "2026-12-31 23:00 to 2027-01-01 01:00"},
		{pim.Event{Start: "2026-12-03T09:00:00", End: "2026-12-03T09:00:00", TimeZone: "UTC"}, "2026-12-03 09:00 (UTC)"},
	} {
		if got := when(c.e); got != c.want {
			t.Errorf("when(%+v) = %q, want %q", c.e, got, c.want)
		}
	}
	if got := repeats("FREQ=FORTNIGHTLY"); got != "FREQ=FORTNIGHTLY" {
		t.Errorf("an unknown rule: %q", got)
	}
}

func TestTaskText(t *testing.T) {
	mod := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	d := task(pim.Object{Modified: mod}, pim.Task{Summary: "Order samples", Description: "Ask for the quote.", Due: "2026-12-10",
		Status: pim.TaskInProcess, Categories: []string{"lab"}})
	if d.text != "Order samples\nDue: 2026-12-10\nStatus: in progress\nCategories: lab\n\nAsk for the quote.\n" {
		t.Fatalf("text:\n%s", d.text)
	}
	if d.date.Format("2006-01-02") != "2026-12-10" {
		t.Fatalf("date %v", d.date)
	}
	d = task(pim.Object{Modified: mod}, pim.Task{Summary: "Call", Due: "2027-01-05T22:00:00Z"})
	if !strings.Contains(d.text, "Due: 2027-01-05 22:00 UTC\n") {
		t.Fatalf("a due time without its zone:\n%s", d.text)
	}
	// No due date: when it last changed. No title: the stand-in.
	d = task(pim.Object{Modified: mod}, pim.Task{})
	if !d.date.Equal(mod) || d.title != untitled {
		t.Fatalf("date %v title %q", d.date, d.title)
	}
}

func TestContactText(t *testing.T) {
	d := contact(pim.Object{}, pim.Contact{FN: "Ottoline Varga", Org: "Gneissworks Ltd", Department: "Sales", Title: "Buyer", Note: "Met at the fair.",
		Emails:    []pim.Typed{{Type: "work", Value: "Ottoline@Gneissworks.example"}, {Type: "other", Value: "ov@example.org"}},
		Phones:    []pim.Typed{{Type: "mobile", Value: "+44 7700 900123"}},
		Addresses: []pim.ContactAddress{{Street: "1 Quarry Lane", Locality: "Leeds", Country: "UK"}}, Groups: []string{"Suppliers"}})
	want := "Ottoline Varga\nOrganisation: Gneissworks Ltd, Sales\nTitle: Buyer\nEmail: Ottoline@Gneissworks.example (work)\nEmail: ov@example.org\n" +
		"Phone: +44 7700 900123 (mobile)\nAddress: 1 Quarry Lane, Leeds, UK\nGroups: Suppliers\n\nMet at the fair.\n"
	if d.text != want {
		t.Fatalf("text:\n%s\nwant:\n%s", d.text, want)
	}
	if strings.Join(d.people, ",") != "ottoline@gneissworks.example,ov@example.org" {
		t.Fatalf("people %v", d.people)
	}
}

// An event whose rule is not followed is found as the calendar shows it:
// once, at its own start.
func TestUnfollowedRuleText(t *testing.T) {
	d, err := describe(pim.Object{Component: pim.CompEvent, Data: "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VEVENT\r\nUID:a\r\nDTSTAMP:20260101T000000Z\r\n" +
		"DTSTART:20270104T040000Z\r\nDTEND:20270104T050000Z\r\nRRULE:FREQ=MONTHLY;BYDAY=53MO\r\nSUMMARY:Night watch\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"}, pim.Collection{})
	if err != nil || d.title != "Night watch" || !strings.Contains(d.text, "2027-01-04 04:00") || strings.Contains(d.text, "Repeats") {
		t.Fatalf("%+v %v", d, err)
	}
}
