package appointments

import (
	"testing"
	"time"
)

// weekdays are Monday to Friday with the same hours.
func weekdays(spans ...Span) [7][]Span {
	var w [7][]Span
	for d := time.Monday; d <= time.Friday; d++ {
		w[d] = spans
	}
	return w
}

func rules(zone string, w [7][]Span) Rules {
	return Rules{Durations: []int{30}, Zone: zone, Weekly: w, Horizon: 60, Step: 30}
}

func at(t *testing.T, zone, s string) time.Time {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// clock writes slots as wall times in a zone, for comparing.
func clock(ts []time.Time, zone string) []string {
	loc, _ := time.LoadLocation(zone)
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.In(loc).Format("01-02 15:04 MST")
	}
	return out
}

func same(t *testing.T, got []time.Time, zone string, want ...string) {
	t.Helper()
	g := clock(got, zone)
	if len(g) != len(want) {
		t.Fatalf("got %d slots %v, want %v", len(g), g, want)
	}
	for i := range want {
		if g[i] != want[i] {
			t.Fatalf("slot %d: got %s, want %s (all: %v)", i, g[i], want[i], g)
		}
	}
}

func TestSlotsInTheHours(t *testing.T) {
	r := rules("Africa/Lagos", weekdays(Span{"09:00", "11:00"}))
	// Sunday evening: Monday's hours are the first.
	now := at(t, "Africa/Lagos", "2026-11-29 18:00")
	day := at(t, "Africa/Lagos", "2026-11-30 00:00")
	got := r.Slots(Window{Now: now, Length: 30 * time.Minute, From: day, To: day.Add(24 * time.Hour)})
	same(t, got, "Africa/Lagos", "11-30 09:00 WAT", "11-30 09:30 WAT", "11-30 10:00 WAT", "11-30 10:30 WAT")
	// An hour's meeting needs the hour: the last start is 10:00.
	got = r.Slots(Window{Now: now, Length: time.Hour, From: day, To: day.Add(24 * time.Hour)})
	same(t, got, "Africa/Lagos", "11-30 09:00 WAT", "11-30 09:30 WAT", "11-30 10:00 WAT")
	// Two stretches in a day, and a step of 45 minutes.
	r.Weekly = weekdays(Span{"09:00", "10:30"}, Span{"14:00", "15:00"})
	r.Step = 45
	got = r.Slots(Window{Now: now, Length: 30 * time.Minute, From: day, To: day.Add(24 * time.Hour)})
	same(t, got, "Africa/Lagos", "11-30 09:00 WAT", "11-30 09:45 WAT", "11-30 14:00 WAT")
}

func TestBusyAndBuffers(t *testing.T) {
	r := rules("Europe/Berlin", weekdays(Span{"09:00", "12:00"}))
	now := at(t, "Europe/Berlin", "2026-11-29 18:00")
	day := at(t, "Europe/Berlin", "2026-11-30 00:00")
	busy := []Interval{{at(t, "Europe/Berlin", "2026-11-30 10:00"), at(t, "Europe/Berlin", "2026-11-30 10:30")}}
	w := Window{Now: now, Length: 30 * time.Minute, From: day, To: day.Add(24 * time.Hour), Busy: busy}
	same(t, r.Slots(w), "Europe/Berlin", "11-30 09:00 CET", "11-30 09:30 CET", "11-30 10:30 CET", "11-30 11:00 CET", "11-30 11:30 CET")
	// Fifteen minutes before and after: 09:30 ends at 10:00 plus 15, and
	// 10:30 starts 15 after the busy end is not enough.
	r.BufferBefore, r.BufferAfter = 15, 15
	same(t, r.Slots(w), "Europe/Berlin", "11-30 09:00 CET", "11-30 11:00 CET", "11-30 11:30 CET")
	// Touching busy time is not overlapping it.
	r.BufferBefore, r.BufferAfter = 0, 0
	w.Busy = append(w.Busy, Interval{at(t, "Europe/Berlin", "2026-11-30 08:00"), at(t, "Europe/Berlin", "2026-11-30 09:00")})
	same(t, r.Slots(w), "Europe/Berlin", "11-30 09:00 CET", "11-30 09:30 CET", "11-30 10:30 CET", "11-30 11:00 CET", "11-30 11:30 CET")
}

func TestNoticeHorizonAndLimit(t *testing.T) {
	r := rules("UTC", weekdays(Span{"09:00", "11:00"}))
	now := at(t, "UTC", "2026-11-30 08:10") // a Monday
	r.MinNotice = 90                        // from 09:40 on
	r.Horizon = 2                           // Monday and Tuesday
	got := r.Slots(Window{Now: now, Length: 30 * time.Minute})
	same(t, got, "UTC", "11-30 10:00 UTC", "11-30 10:30 UTC",
		"12-01 09:00 UTC", "12-01 09:30 UTC", "12-01 10:00 UTC", "12-01 10:30 UTC")
	// Two bookings on Tuesday fill it when two a day are allowed.
	r.MaxPerDay = 2
	got = r.Slots(Window{Now: now, Length: 30 * time.Minute, PerDay: map[string]int{"2026-12-01": 2}})
	same(t, got, "UTC", "11-30 10:00 UTC", "11-30 10:30 UTC")
}

func TestOverrides(t *testing.T) {
	r := rules("UTC", weekdays(Span{"09:00", "10:00"}))
	r.Overrides = []Override{{Date: "2026-11-30", Hours: []Span{}}, {Date: "2026-12-05", Hours: []Span{{"13:00", "14:00"}}}}
	now := at(t, "UTC", "2026-11-29 00:00")
	r.Horizon = 8
	got := r.Slots(Window{Now: now, Length: 30 * time.Minute})
	same(t, got, "UTC",
		"12-01 09:00 UTC", "12-01 09:30 UTC", "12-02 09:00 UTC", "12-02 09:30 UTC",
		"12-03 09:00 UTC", "12-03 09:30 UTC", "12-04 09:00 UTC", "12-04 09:30 UTC",
		"12-05 13:00 UTC", "12-05 13:30 UTC") // a Saturday, opened by its override
}

// The clocks go forward: 02:00 does not exist in New York on 8 March
// 2026, and 09:00 is still 09:00 (13:00 UTC, not 14:00).
func TestSpringForward(t *testing.T) {
	ny := "America/New_York"
	var w [7][]Span
	w[time.Sunday] = []Span{{"00:00", "05:00"}, {"09:00", "10:00"}}
	r := Rules{Durations: []int{60}, Zone: ny, Weekly: w, Horizon: 30, Step: 60}
	now := at(t, ny, "2026-03-07 12:00")
	day := at(t, ny, "2026-03-08 00:00")
	got := r.Slots(Window{Now: now, Length: time.Hour, From: day, To: day.Add(23 * time.Hour)})
	same(t, got, ny, "03-08 00:00 EST", "03-08 01:00 EST", "03-08 03:00 EDT", "03-08 04:00 EDT", "03-08 09:00 EDT")
	if got[4].UTC().Hour() != 13 {
		t.Fatalf("09:00 EDT is %s", got[4].UTC())
	}
	// The meeting from 01:00 ends an hour later in real time, at 03:00 EDT.
	if e := got[1].Add(time.Hour).In(got[1].Location()); e.Format("15:04 MST") != "03:00 EDT" {
		t.Fatalf("01:00 ends %s", e)
	}
}

// The clocks go back: 01:00 happens twice in New York on 1 November
// 2026. It is offered once; four starts in four wall hours (five real).
func TestFallBack(t *testing.T) {
	ny := "America/New_York"
	var w [7][]Span
	w[time.Sunday] = []Span{{"00:00", "04:00"}}
	r := Rules{Durations: []int{60}, Zone: ny, Weekly: w, Horizon: 30, Step: 60}
	now := at(t, ny, "2026-10-31 12:00")
	got := r.Slots(Window{Now: now, Length: time.Hour})
	if len(got) < 4 {
		t.Fatalf("got %v", clock(got, ny))
	}
	got = got[:4]
	for i := 1; i < len(got); i++ {
		if !got[i].After(got[i-1]) {
			t.Fatalf("not in order: %v", clock(got, ny))
		}
	}
	walls := clock(got, ny)
	if walls[0] != "11-01 00:00 EDT" || walls[2] != "11-01 02:00 EST" || walls[3] != "11-01 03:00 EST" {
		t.Fatalf("got %v", walls)
	}
	// A busy hour given in UTC blocks the 02:00 EST start only.
	busy := []Interval{{got[2], got[2].Add(time.Hour)}}
	if r.Free(Window{Now: now, Length: time.Hour, Busy: busy}, got[2]) || !r.Free(Window{Now: now, Length: time.Hour, Busy: busy}, got[3]) {
		t.Fatal("busy time read wrongly across the change")
	}
}

// The same rules give the same instants wherever the clock reading them
// is: a booker in India and one in Lagos see one set of times.
func TestZonesAgree(t *testing.T) {
	r := rules("Europe/London", weekdays(Span{"09:00", "12:00"}))
	base := at(t, "Europe/London", "2026-11-29 20:00")
	a := r.Slots(Window{Now: base.In(time.FixedZone("IST", 5*3600+1800)), Length: 30 * time.Minute})
	b := r.Slots(Window{Now: base.In(time.FixedZone("WAT", 3600)), Length: 30 * time.Minute})
	if len(a) == 0 || len(a) != len(b) {
		t.Fatalf("%d and %d slots", len(a), len(b))
	}
	for i := range a {
		if !a[i].Equal(b[i]) {
			t.Fatalf("slot %d differs", i)
		}
	}
	// 09:00 in London is 14:30 in India.
	if s := a[0].In(time.FixedZone("IST", 5*3600+1800)).Format("15:04"); s != "14:30" {
		t.Fatalf("first slot in India at %s", s)
	}
}

func TestFreeIsOnTheStep(t *testing.T) {
	r := rules("UTC", weekdays(Span{"09:00", "11:00"}))
	now := at(t, "UTC", "2026-11-29 00:00")
	w := Window{Now: now, Length: 30 * time.Minute}
	if !r.Free(w, at(t, "UTC", "2026-11-30 09:30")) {
		t.Fatal("09:30 should be free")
	}
	for _, s := range []string{"2026-11-30 09:10", "2026-11-30 11:00", "2026-11-28 09:00", "2027-03-01 09:00"} {
		if r.Free(w, at(t, "UTC", s)) {
			t.Fatalf("%s should not be offered", s)
		}
	}
}

func TestBookingMeetingLabels(t *testing.T) {
	for service, r := range map[string]Rules{
		"Hearth Talk":     {TalkMeeting: true},
		"plugNmeet":       {PlugNmeet: true},
		"Google Meet":     {ConferenceProvider: "google_meet"},
		"Zoom":            {ConferenceProvider: "zoom"},
		"Microsoft Teams": {ConferenceProvider: "teams"},
		"BigBlueButton":   {ConferenceProvider: "bigbluebutton"},
	} {
		got := facts(offer{rules: r}, 0)
		if len(got) != 1 || got[0] != "Video meeting with "+service {
			t.Errorf("missing booking service %s", service)
		}
	}
	for _, r := range []Rules{{}, {Callback: true}, {Location: "Room 1"}} {
		for _, line := range facts(offer{rules: r}, 0) {
			if line != "Room 1" && line != "Phone call — the organiser will call you" {
				t.Fatal("unrelated video option")
			}
		}
	}
}

func TestRulesCheck(t *testing.T) {
	good := rules("Africa/Lagos", weekdays(Span{"09:00", "17:00"}))
	if err := good.Check(); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]func(r *Rules){
		"zone":              func(r *Rules) { r.Zone = "Mars/Base" },
		"backward":          func(r *Rules) { r.Weekly[1] = []Span{{"10:00", "09:00"}} },
		"overlap":           func(r *Rules) { r.Weekly[1] = []Span{{"09:00", "11:00"}, {"10:00", "12:00"}} },
		"duration":          func(r *Rules) { r.Durations = []int{0} },
		"twice":             func(r *Rules) { r.Durations = []int{30, 30} },
		"date":              func(r *Rules) { r.Overrides = []Override{{Date: "tomorrow"}} },
		"link":              func(r *Rules) { r.Link = "javascript:alert(1)" },
		"empty host":        func(r *Rules) { r.Link = "https:///no-host" },
		"credentials":       func(r *Rules) { r.Link = "https://person@example.test/meeting" },
		"two links":         func(r *Rules) { r.Link, r.TalkMeeting = "https://example.test/meeting", true },
		"two services":      func(r *Rules) { r.TalkMeeting, r.PlugNmeet = true, true },
		"service and link":  func(r *Rules) { r.PlugNmeet, r.Link = true, "https://example.test/meeting" },
		"service and phone": func(r *Rules) { r.PlugNmeet, r.Callback = true, true },
		"step":              func(r *Rules) { r.Step = 0 },
	} {
		r := rules("Africa/Lagos", weekdays(Span{"09:00", "17:00"}))
		bad(&r)
		if r.Check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// The end of the day is a valid end.
	r := rules("UTC", weekdays(Span{"20:00", "24:00"}))
	if err := r.Check(); err != nil {
		t.Fatal(err)
	}
	got := r.Slots(Window{Now: at(t, "UTC", "2026-11-29 00:00"), Length: time.Hour, From: at(t, "UTC", "2026-11-30 00:00"), To: at(t, "UTC", "2026-12-01 00:00")})
	same(t, got, "UTC", "11-30 20:00 UTC", "11-30 20:30 UTC", "11-30 21:00 UTC", "11-30 21:30 UTC", "11-30 22:00 UTC", "11-30 22:30 UTC", "11-30 23:00 UTC")
}
