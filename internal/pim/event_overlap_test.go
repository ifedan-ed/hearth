package pim

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"hearth/internal/fault"
)

func TestNewEventOverlap(t *testing.T) {
	for _, tt := range []struct {
		name, zone, endZone  string
		start, end, from, to string
	}{
		{"Berlin start", "Europe/Berlin", "", "2027-10-31T02:30", "2027-10-31T03:30",
			"2027-10-31T00:30:00", "2027-10-31T02:30:00"},
		{"Berlin end", "Europe/Berlin", "Europe/Berlin", "2027-10-31T01:15:00", "2027-10-31T02:00:00",
			"2027-10-30T23:15:00", "2027-10-31T00:00:00"},
		{"New York", "America/New_York", "", "2027-11-07T01:00:00", "2027-11-07T01:59:59",
			"2027-11-07T05:00:00", "2027-11-07T05:59:59"},
		{"Lord Howe half-hour", "Australia/Lord_Howe", "", "2027-04-04T01:45:00", "2027-04-04T02:00:00",
			"2027-04-03T14:45:00", "2027-04-03T15:30:00"},
		{"Auckland", "Pacific/Auckland", "", "2027-04-04T02:30:00", "2027-04-04T03:30:00",
			"2027-04-03T13:30:00", "2027-04-03T15:30:00"},
		{"Chatham", "Pacific/Chatham", "", "2027-04-04T03:15:00", "2027-04-04T04:15:00",
			"2027-04-03T13:30:00", "2027-04-03T15:30:00"},
		{"different zones", "Europe/Berlin", "America/New_York", "2027-10-31T02:30:00", "2027-10-30T21:15:00",
			"2027-10-31T00:30:00", "2027-10-31T01:15:00"},
		{"UTC start", "UTC", "Europe/Berlin", "2027-10-31T00:20:00", "2027-10-31T02:30:00",
			"2027-10-31T00:20:00", "2027-10-31T00:30:00"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := Event{TimeZone: tt.zone, EndTimeZone: tt.endZone, Start: tt.start, End: tt.end, Title: "Unchanged"}
			if err := e.ResolveNewEventTime(); err != nil {
				t.Fatal(err)
			}
			if e.TimeZone != "UTC" || e.EndTimeZone != "" || e.Start != tt.from || e.End != tt.to || e.Title != "Unchanged" {
				t.Fatalf("got %s (%s) to %s (%s), want %s to %s UTC", e.Start, e.TimeZone, e.End, e.EndTimeZone, tt.from, tt.to)
			}
		})
	}
}

func TestNewEventOverlapExclusions(t *testing.T) {
	for _, tt := range []struct {
		name string
		set  func(*Event)
	}{
		{"imported UID", func(e *Event) { e.UID = "other@example.test" }},
		{"existing URI", func(e *Event) { e.URI = "other.ics" }},
		{"existing version", func(e *Event) { e.ETag = "version" }},
		{"series", func(e *Event) { e.RRule = "FREQ=WEEKLY" }},
		{"override", func(e *Event) { e.RecurrenceID = "2027-10-31T00:15:00Z" }},
		{"exceptions", func(e *Event) { e.Exceptions = 2 }},
		{"all day", func(e *Event) { e.AllDay, e.Start, e.End = true, "2027-10-31", "2027-11-01" }},
		{"floating", func(e *Event) { e.TimeZone = "" }},
		{"invalid zone", func(e *Event) { e.EndTimeZone = "Invalid/Zone" }},
		{"invalid start", func(e *Event) { e.Start = "invalid" }},
		{"invalid end", func(e *Event) { e.End = "invalid" }},
		{"outside repeated hour", func(e *Event) { e.Start, e.End = "2027-10-31T01:59:59", "2027-10-31T03:00:00" }},
		{"spring forward", func(e *Event) { e.Start, e.End = "2027-03-28T01:30:00", "2027-03-28T03:30:00" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := Event{TimeZone: "Europe/Berlin", Start: "2027-10-31T02:15:00", End: "2027-10-31T02:45:00"}
			tt.set(&e)
			before := e
			if err := e.ResolveNewEventTime(); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(e, before) {
				t.Fatal("event was modified")
			}
		})
	}
}

func TestNewEventOverlapSkippedHour(t *testing.T) {
	for _, tt := range []struct{ zone, day, missing string }{
		{"Pacific/Auckland", "2027-09-26", "02:30"},
		{"Pacific/Chatham", "2027-09-26", "03:15"},
		{"Europe/Berlin", "2027-03-28", "02:00"},
		{"America/New_York", "2027-03-14", "02:59:59"},
		{"Australia/Lord_Howe", "2027-10-03", "02:15"},
	} {
		t.Run(tt.zone, func(t *testing.T) {
			valid := Event{TimeZone: tt.zone, Start: tt.day + "T01:59", End: tt.day + "T03:45"}
			if err := valid.ResolveNewEventTime(); err != nil || valid.TimeZone != tt.zone {
				t.Fatal("valid times either side of the change must stay local", err)
			}
			for _, field := range []string{"start", "end"} {
				e := valid
				if field == "start" {
					e.Start = tt.day + "T" + tt.missing
				} else {
					e.End = tt.day + "T" + tt.missing
				}
				before := e
				f, ok := fault.As(e.ResolveNewEventTime())
				if !ok || f.Status != 422 || f.Code != "calendar_time_gap" || !strings.Contains(f.Message, field+" time") || !reflect.DeepEqual(e, before) {
					t.Fatalf("missing %s time must be refused without changing the draft", field)
				}
				e.UID = "imported"
				if err := e.ResolveNewEventTime(); err != nil {
					t.Fatal("import refused", err)
				}
				e.UID, e.RRule = "", "FREQ=WEEKLY"
				if err := e.ResolveNewEventTime(); err != nil {
					t.Fatal("series refused", err)
				}
			}
		})
	}
}

func TestNewEventOverlapDuration(t *testing.T) {
	for _, start := range []string{"2027-10-31T00:30:00", "2027-10-31T00:30:00.001", "2027-10-31T00:45:00"} {
		e := Event{TimeZone: "UTC", EndTimeZone: "Europe/Berlin", Start: start, End: "2027-10-31T02:30:00"}
		if err := e.ResolveNewEventTime(); err != nil {
			t.Fatal(err)
		}
		from, to, err := e.moments(time.UTC)
		if start == "2027-10-31T00:30:00" {
			if err != nil || !to.t.Equal(from.t) {
				t.Fatal("a calendar event can have zero duration", err)
			}
		} else if err == nil {
			t.Fatalf("negative duration accepted for %s", start)
		}
	}
}
