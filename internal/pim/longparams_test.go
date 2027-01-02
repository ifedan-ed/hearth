package pim

import (
	"errors"
	"strings"
	"testing"
)

// A line with a very long parameter is refused before the decoder, which
// copies it once for every byte; a long value is read as before.
func TestLongParameters(t *testing.T) {
	event := func(line string) []byte {
		return []byte(cal("BEGIN:VEVENT\nUID:l\nDTSTAMP:20260101T000000Z\nDTSTART:20270104T090000Z\n" + line + "\nEND:VEVENT"))
	}
	long := strings.Repeat("a", 1<<20)
	folded := strings.Repeat("a", 70) + strings.Repeat("\n "+strings.Repeat("a", 70), 1<<14)
	for what, line := range map[string]string{
		"plain":             "ATTENDEE;CN=" + long + ":mailto:x@example.org",
		"quoted":            `ATTENDEE;CN="a:b;` + long + `":mailto:x@example.org`,
		"folded":            "ATTENDEE;CN=" + folded + ":mailto:x@example.org",
		"never ended":       `ATTENDEE;CN="` + long,
		"the second value":  "ATTENDEE;MEMBER=a," + long + ":mailto:x@example.org",
		"colon in the name": "ATTENDEE;:=" + long + ":mailto:x@example.org",
	} {
		within(t, func() {
			if _, err := ParseICS(event(line)); !errors.Is(err, errParams) {
				t.Errorf("%s: %v", what, err)
			}
			if _, err := ParseICSAll(event(line)); !errors.Is(err, errParams) {
				t.Errorf("%s, in a file: %v", what, err)
			}
		})
	}
	for what, line := range map[string]string{
		"a long value":        "DESCRIPTION:" + long,
		"with parameters":     `DESCRIPTION;ALTREP="cid:x;y":` + long,
		"with quotes in it":   `DESCRIPTION:"` + long + `;a="` + long,
		"some parameters":     "ATTENDEE;CN=" + strings.Repeat("a", 10<<10) + ":mailto:x@example.org",
		"folded, a long text": "DESCRIPTION:" + folded,
	} {
		if _, err := ParseICS(event(line)); err != nil {
			t.Errorf("%s is refused: %v", what, err)
		}
	}
}
