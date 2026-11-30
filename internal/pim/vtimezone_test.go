package pim

import (
	"strings"
	"testing"
)

// completeTimezones adds a block for each IANA zone named without one,
// once, with the rules of the year it is used in; it leaves alone a text
// with no zones, a zone the text defines itself, and a name that is no
// IANA zone.
func TestCompleteTimezones(t *testing.T) {
	ev := func(props string) []byte {
		return []byte(cal("BEGIN:VEVENT\nUID:x\nDTSTAMP:20260101T000000Z\n" + props + "\nEND:VEVENT"))
	}
	got := string(completeTimezones(ev("DTSTART;TZID=Europe/London:20260710T090000\nDTEND;TZID=Europe/London:20260710T100000\nEXDATE;TZID=America/New_York:20260711T090000")))
	if strings.Count(got, "BEGIN:VTIMEZONE") != 2 || !strings.Contains(got, "TZID:Europe/London") || !strings.Contains(got, "TZID:America/New_York") {
		t.Fatalf("filled in:\n%s", got)
	}
	if _, err := ParseICS([]byte(got)); err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string][]byte{
		"utc only":  ev("DTSTART:20260710T090000Z"),
		"own block": []byte(cal("BEGIN:VTIMEZONE\nTZID:Europe/London\nBEGIN:STANDARD\nDTSTART:19701025T020000\nTZOFFSETFROM:+0100\nTZOFFSETTO:+0000\nEND:STANDARD\nEND:VTIMEZONE\nBEGIN:VEVENT\nUID:x\nDTSTAMP:20260101T000000Z\nDTSTART;TZID=Europe/London:20260710T090000\nEND:VEVENT")),
		"not iana":  ev("DTSTART;TZID=W. Europe Standard Time:20260710T090000"),
		"unparsed":  []byte("BEGIN:VCALENDAR\r\nDTSTART;TZID=Europe/London:x"),
	} {
		if out := completeTimezones(in); string(out) != string(in) {
			t.Errorf("%s changed:\n%s", name, out)
		}
	}
}
