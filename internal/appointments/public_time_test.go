package appointments

import (
	"testing"
	"time"
)

func TestVisitorTimeLabels(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	parse := func(t *testing.T, s string) time.Time {
		t.Helper()
		at, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	v := visitor{loc: berlin}
	for _, tt := range []struct {
		name, start, end, want string
	}{
		{"ordinary", "2027-03-26T08:30:00Z", "2027-03-26T09:30:00Z",
			"Friday 26 March 2027, 09:30 – 10:30"},
		{"spring", "2027-03-28T00:30:00Z", "2027-03-28T01:30:00Z",
			"Sunday 28 March 2027, 01:30 UTC+01:00 – 03:30 UTC+02:00"},
		{"fall", "2027-10-31T00:30:00Z", "2027-10-31T01:30:00Z",
			"Sunday 31 October 2027, 02:30 UTC+02:00 – 02:30 UTC+01:00"},
		{"first repeated slot", "2027-10-31T00:00:00Z", "2027-10-31T00:15:00Z",
			"Sunday 31 October 2027, 02:00 UTC+02:00 – 02:15 UTC+02:00"},
		{"second repeated slot", "2027-10-31T01:00:00Z", "2027-10-31T01:15:00Z",
			"Sunday 31 October 2027, 02:00 UTC+01:00 – 02:15 UTC+01:00"},
		{"overnight", "2027-12-31T22:30:00Z", "2027-12-31T23:15:00Z",
			"Friday 31 December 2027, 23:30 – Saturday 1 January 2028, 00:15"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			start, end := parse(t, tt.start), parse(t, tt.end)
			if got := v.span(start, end); got != tt.want {
				t.Errorf("poll reports %q, want %q", got, tt.want)
			}
			if got := v.when(start, end); got != tt.want+" (Europe/Berlin)" {
				t.Errorf("booking reports %q", got)
			}
		})
	}
	v.twelve = true
	first := parse(t, "2027-10-31T00:30:00Z").In(berlin)
	second := first.Add(time.Hour)
	if got := v.slot(first); got != "2:30 am +02:00" {
		t.Errorf("first slot reports %q", got)
	}
	if got := v.slot(second); got != "2:30 am +01:00" {
		t.Errorf("second slot reports %q", got)
	}
}
