package pim

import (
	"testing"
	"time"
)

// Ticking a task that repeats every hour, long overdue, is quick.
func TestOverdueHourlyTaskAdvancesQuickly(t *testing.T) {
	cal, err := ParseICS([]byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:x\r\nBEGIN:VTODO\r\nUID:a\r\nDTSTAMP:20200101T000000Z\r\nDUE:20200101T080000Z\r\nRRULE:FREQ=HOURLY\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC)
	began := time.Now()
	c := todoOf(cal)
	if ok, err := advance(c, newZones(cal, time.UTC), now); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if got := c.Props.Get("DUE").Value; got != "20261201T110000Z" {
		t.Fatalf("due %s", got)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("took %s", took)
	}
}
