package pim

import "testing"

// A cited event opens in Calendar on its day with the event itself open:
// Calendar reads ?event=<calendar>/<uri>/<recurrence id>, escaped so a
// uri's own characters survive.
func TestEventLink(t *testing.T) {
	for _, c := range []struct {
		day      string
		cal      int64
		uri, rid string
		want     string
	}{
		{"2026-11-28", 4, "a b.ics", "", "/calendar/day/2026-11-28?event=4%2Fa+b.ics%2F"},
		{"2026-12-01", 12, "x.ics", "20261201T090000Z", "/calendar/day/2026-12-01?event=12%2Fx.ics%2F20261201T090000Z"},
	} {
		if got := eventLink(c.day, c.cal, c.uri, c.rid); got != c.want {
			t.Errorf("eventLink = %q, want %q", got, c.want)
		}
	}
}
