package appointments

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/pim"
)

func TestBookingFirstRepeatedSlot(t *testing.T) {
	for _, tt := range []struct {
		zone, first string
		overlap     time.Duration
	}{
		{"Europe/Berlin", "2027-10-31 00:30", time.Hour},
		{"America/New_York", "2027-11-07 05:30", time.Hour},
		{"Australia/Lord_Howe", "2027-04-03 14:45", 30 * time.Minute},
	} {
		t.Run(tt.zone, func(t *testing.T) {
			first := at(t, "UTC", tt.first)
			later := first.Add(tt.overlap)
			var weekly [7][]Span
			weekly[time.Sunday] = []Span{{From: "00:00", To: "05:00"}}
			r := Rules{Zone: tt.zone, Durations: []int{30}, Step: 15, Horizon: 3, Weekly: weekly}
			w := Window{Now: first.Add(-24 * time.Hour), Length: 30 * time.Minute}
			if !r.Free(w, first) || r.Free(w, later) {
				t.Fatal("the first occurrence must be the only bookable one")
			}
			w.Busy = []Interval{{Start: first, End: first.Add(w.Length)}}
			if r.Free(w, first) || r.Free(w, later) {
				t.Fatal("a busy slot must not be re-offered in the repeated hour")
			}
		})
	}
}

func TestBookingRepeatedHourMail(t *testing.T) {
	const zone = "Europe/Berlin"
	const when = "02:30 UTC+02:00 to 02:30 UTC+01:00 (Europe/Berlin)"
	e := newEnv(t)
	start := at(t, "UTC", "2027-10-31 00:30")
	e.now = start.Add(-48 * time.Hour)
	owner := e.user("ada", zone)
	page := e.page(owner, func(in *PageInput) {
		in.Rules.Zone = zone
		in.Rules.Weekly[time.Sunday] = []Span{{From: "01:00", To: "04:00"}}
	})
	b, token, err := e.s.Book(e.ctx, page.Slug, BookInput{Start: start, Minutes: 60, Name: "Sam",
		Email: "sam@hearth.test", Zone: zone, Answers: []string{"Planning"}})
	if err != nil {
		t.Fatal(err)
	}
	stored, ok := pim.FirstOccurrence([]byte(e.eventData(owner, b)), time.UTC)
	if !ok || !stored.Start.Equal(start) || !stored.End.Equal(start.Add(time.Hour)) {
		t.Fatal("the stored appointment must span one real hour")
	}
	check := func(method string) {
		t.Helper()
		e.jobs.run(t, kindMail)
		sent := e.mail.take()
		if len(sent) != 1 || sent[0].Method != method || !strings.Contains(sent[0].Text, when) {
			t.Fatalf("missing %s mail with both offsets", method)
		}
		occ, ok := pim.FirstOccurrence(sent[0].Calendar, time.UTC)
		if !ok || !occ.Start.Equal(stored.Start) || !occ.End.Equal(stored.End) ||
			occ.Component.Props.Get("UID").Value != stored.Component.Props.Get("UID").Value {
			t.Fatalf("%s attachment does not identify the original appointment", method)
		}
	}
	check("REQUEST")
	if _, err := e.s.CancelByToken(e.ctx, token); err != nil {
		t.Fatal(err)
	}
	check("CANCEL")
}

func TestBookingClockChangeInvitations(t *testing.T) {
	for _, tt := range []struct {
		name, zone, start string
		length            time.Duration
		times             string
		utc               bool
	}{
		{"New York repeated hour", "America/New_York", "2027-11-07 05:30", time.Hour, "01:30 UTC-04:00 to 01:30 UTC-05:00", true},
		{"Berlin repeated end", "Europe/Berlin", "2027-10-30 23:30", time.Hour, "01:30 UTC+02:00 to 02:30 UTC+02:00", true},
		{"Berlin second start", "Europe/Berlin", "2027-10-31 01:30", time.Hour, "02:30 UTC+01:00 to 03:30 UTC+01:00", true},
		{"half hour", "Australia/Lord_Howe", "2027-04-03 14:45", 30 * time.Minute, "01:45 UTC+11:00 to 01:45 UTC+10:30", true},
		{"Berlin spring", "Europe/Berlin", "2027-03-28 00:30", time.Hour, "01:30 UTC+01:00 to 03:30 UTC+02:00", false},
		{"ordinary", "Europe/Berlin", "2027-03-25 09:00", time.Hour, "10:00 to 11:00", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			start := at(t, "UTC", tt.start)
			end := start.Add(tt.length)
			loc := zoneOf(tt.zone)
			if got := whenText(start, end, loc); !strings.Contains(got, tt.times+" ("+tt.zone+")") {
				t.Fatalf("mail time %q, want %q", got, tt.times)
			}
			for _, method := range []string{"", "REQUEST", "CANCEL"} {
				e := eventParts{UID: "appt-test", Zone: tt.zone, Start: start, End: end, Summary: "Appointment",
					OrganizerEmail: "owner@hearth.test", AttendeeEmail: "visitor@hearth.test", PartStat: "ACCEPTED",
					Method: method, Cancelled: method == "CANCEL"}
				data := e.encode(start.Add(-24 * time.Hour))
				occ, ok := pim.FirstOccurrence(data, time.UTC)
				if !ok || !occ.Start.Equal(start) || !occ.End.Equal(end) {
					t.Fatalf("%q decoded as %v to %v, want %v to %v", method, occ.Start, occ.End, start, end)
				}
				for name, instant := range map[string]time.Time{"DTSTART": start, "DTEND": end} {
					want := name + ";TZID=" + tt.zone + ":" + instant.In(loc).Format("20060102T150405")
					if tt.utc {
						want = name + ":" + instant.UTC().Format("20060102T150405Z")
					}
					if !strings.Contains(string(data), want) {
						t.Fatalf("%q missing %s", method, want)
					}
				}
			}
		})
	}
}
