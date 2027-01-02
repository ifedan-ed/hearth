package caldav

import (
	"strings"
	"testing"
)

// TestZoneChangeTimes: the two yearly changes start at the clock's own
// time just before them (RFC 5545 3.6.5).
func TestZoneChangeTimes(t *testing.T) {
	for zone, want := range map[string][2]string{
		"Europe/Berlin":    {"T020000\r\nTZOFFSETFROM:+0100\r\nTZOFFSETTO:+0200", "T030000\r\nTZOFFSETFROM:+0200\r\nTZOFFSETTO:+0100"},
		"America/New_York": {"T020000\r\nTZOFFSETFROM:-0500\r\nTZOFFSETTO:-0400", "T020000\r\nTZOFFSETFROM:-0400\r\nTZOFFSETTO:-0500"},
	} {
		text := vtimezone(zone)
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("%s lacks %q:\n%s", zone, w, text)
			}
		}
	}
}
