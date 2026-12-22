package pim

import (
	"strings"
	"testing"
)

// TestEventZone reads the zone an event starts in, not an override's.
func TestEventZone(t *testing.T) {
	event := func(start string) string {
		return strings.ReplaceAll("BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:x\nBEGIN:VEVENT\nUID:a\nDTSTAMP:20270105T000000Z\nRECURRENCE-ID:20270105T100000Z\nDTSTART;TZID=Asia/Tokyo:20270105T100000\nEND:VEVENT\n"+
			"BEGIN:VEVENT\nUID:a\nDTSTAMP:20270105T000000Z\nDTSTART"+start+"\nEND:VEVENT\nEND:VCALENDAR\n", "\n", "\r\n")
	}
	if l := EventZone(event(";TZID=America/New_York:20270105T100000")); l == nil || l.String() != "America/New_York" {
		t.Error("zone not read", l)
	}
	for _, data := range []string{event(":20270105T100000Z"), event(";VALUE=DATE:20270105"), "not a calendar"} {
		if l := EventZone(data); l != nil {
			t.Error("a zone from an event that names none", l)
		}
	}
}
