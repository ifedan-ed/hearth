package mailapp

import (
	"testing"
	"time"

	"hearth/internal/pim"
)

// Titles count as the same event when half the shorter one's words are
// shared, ignoring "Re:", articles and punctuation.
func TestSimilarTitle(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"Dinner next month?", "Dinner with Test", true},
		{"Re: Dinner next month?", "dinner next month", true},
		{"Flight BA 117 LHR → JFK", "BA117 flight", true},
		{"Dentist", "Team stand-up", false},
		{"Budget review", "Hiring plan", false},
		// One word of two shared is enough: the start time is the main key.
		{"Budget review", "Review of the hiring plan", true},
		{"", "Anything", false},
		{"The", "The", false},
	} {
		if got := similarTitle(c.a, c.b); got != c.want {
			t.Errorf("similarTitle(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

// The meeting link finder is the invitations' one, for any text.
func TestMeetingLinkIn(t *testing.T) {
	for in, want := range map[string]string{
		"Join at https://us02web.zoom.us/j/123456?pwd=abc.":         "https://us02web.zoom.us/j/123456?pwd=abc",
		`<a href="https://meet.google.com/abc-defg-hij">Join</a>`:   "https://meet.google.com/abc-defg-hij",
		"(https://teams.microsoft.com/l/meetup-join/19%3a)":         "https://teams.microsoft.com/l/meetup-join/19%3a",
		"https://meet.jit.si/hearth-plan and more":                  "https://meet.jit.si/hearth-plan",
		"No link here, only https://example.org/zoom.us/not-really": "",
		"http://zoom.us/j/1 is not https":                           "",
	} {
		if got := MeetingLinkIn(in); got != want {
			t.Errorf("MeetingLinkIn(%q) = %q, want %q", in, got, want)
		}
	}
}

// A deadline's task: due within the window with a similar summary, or due
// that day when the task has a date only.
func TestTaskNear(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/London")
	start, err := parseHintStart("2027-03-01T17:00", false, loc)
	if err != nil {
		t.Fatal(err)
	}
	tasks := []pim.Task{
		{List: 1, URI: "a.ics", Summary: "Renew passport", Due: "2027-03-01T17:30:00Z"},
		{List: 1, URI: "b.ics", Summary: "Pay the invoice", Due: "2027-03-01T17:05:00Z"},
		{List: 2, URI: "c.ics", Summary: "Renew the passport", Due: "2027-03-01"},
	}
	if p := taskNear(tasks, "Invoice payment due: pay invoice", start, loc); p == nil || p.URI != "b.ics" {
		t.Fatalf("invoice: %+v", p)
	}
	if p := taskNear(tasks, "Passport renewal: renew passport", start, loc); p == nil || p.URI != "c.ics" {
		t.Fatalf("passport by day: %+v", p)
	}
	if p := taskNear(tasks, "Dentist", start, loc); p != nil {
		t.Fatalf("dentist: %+v", p)
	}
}

func TestParseHintStart(t *testing.T) {
	loc, _ := time.LoadLocation("America/New_York")
	got, err := parseHintStart("2027-07-04T09:30", false, loc)
	if err != nil || !got.Equal(time.Date(2027, 7, 4, 13, 30, 0, 0, time.UTC)) {
		t.Fatalf("%v %v", got, err)
	}
	if d, err := parseHintStart("2027-07-04T09:30", true, loc); err != nil || d.Format("2006-01-02 15:04") != "2027-07-04 00:00" {
		t.Fatalf("all-day %v %v", d, err)
	}
	if _, err := parseHintStart("tomorrow", false, loc); err == nil {
		t.Fatal("unreadable start accepted")
	}
}
