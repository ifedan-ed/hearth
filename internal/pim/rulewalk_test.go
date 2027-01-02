package pim

import (
	"testing"
	"time"
)

// within runs f, failing when it is not done in 10 seconds.
func within(t *testing.T, f func()) {
	t.Helper()
	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		f()
	}()
	select {
	case p := <-done:
		if p != nil {
			t.Fatalf("panic: %v", p)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("not finished in 10 seconds")
	}
}

// Rules rrule-go steps through for ever, or looks up past the end of its
// tables for, are not followed: the event takes place once, at its start.
func TestUnwalkableRules(t *testing.T) {
	single := false // the event was read as one that does not repeat
	read := func(start, rule string) (n int, err error) {
		t.Helper()
		single = false
		c, perr := ParseICS([]byte(cal("BEGIN:VEVENT\nUID:r\nDTSTAMP:20260101T000000Z\nDTSTART:" + start + "\nDURATION:PT5M\nRRULE:" + rule + "\nEND:VEVENT")))
		if perr != nil {
			t.Fatal(perr)
		}
		within(t, func() {
			var o *object
			if o, err = readObject(c, time.UTC); err == nil {
				o.bounds()
				for _, x := range o.Occurrences(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 12, 31, 0, 0, 0, 0, time.UTC), 0) {
					if n++; !x.Recurring {
						single = true
					}
				}
			}
		})
		return n, err
	}
	for _, x := range [][2]string{
		{"20270104T040000Z", "FREQ=HOURLY;INTERVAL=24;BYHOUR=5"},
		{"20270104T040000Z", "FREQ=HOURLY;INTERVAL=24;BYHOUR=5;COUNT=2"},
		{"20270104T040000Z", "FREQ=HOURLY;INTERVAL=2;BYHOUR=1,3,5"},
		{"20270104T040000Z", "FREQ=MINUTELY;INTERVAL=60;BYMINUTE=5"},
		{"20270104T040000Z", "FREQ=MINUTELY;INTERVAL=1440;BYHOUR=5"},
		{"20270104T040000Z", "FREQ=SECONDLY;INTERVAL=60;BYSECOND=1"},
		{"20270104T040000Z", "FREQ=YEARLY;INTERVAL=9223372036854775807"},
		{"20270104T040000Z", "FREQ=MONTHLY;BYDAY=53MO"},
		{"20270104T040000Z", "FREQ=MONTHLY;BYDAY=-53MO;COUNT=2"},
		{"20270104T040000Z", "FREQ=YEARLY;BYMONTH=12;BYDAY=53MO"},
		{"20270104T040000Z", "FREQ=YEARLY;BYEASTER=1000"},
	} {
		if n, err := read(x[0], x[1]); err != nil || n != 1 || !single {
			t.Errorf("%s: %d times, %v", x[1], n, err)
		}
	}
	// Those that do come round stay.
	for _, rule := range []string{
		"FREQ=HOURLY;INTERVAL=24;BYHOUR=4", "FREQ=HOURLY;INTERVAL=5;BYHOUR=5", "FREQ=HOURLY;BYHOUR=9,10,11;BYMINUTE=0,30",
		"FREQ=MINUTELY;INTERVAL=15;BYHOUR=9,10", "FREQ=MINUTELY;INTERVAL=7;BYMINUTE=5;COUNT=3", "FREQ=SECONDLY;INTERVAL=3600;BYHOUR=5;COUNT=3",
		"FREQ=HOURLY;INTERVAL=8760", "FREQ=MONTHLY;BYDAY=5MO", "FREQ=MONTHLY;BYDAY=-1FR", "FREQ=YEARLY;BYDAY=53MO", "FREQ=YEARLY;BYDAY=-53MO",
		"FREQ=YEARLY;BYMONTH=11;BYDAY=4TH", "FREQ=YEARLY;BYEASTER=-2", "FREQ=YEARLY;BYEASTER=80", "FREQ=YEARLY;BYEASTER=-80",
	} {
		if _, err := read("20270104T040000Z", rule); err != nil || single {
			t.Errorf("%s is not followed: %v", rule, err)
		}
	}
}

// The same numbers in the clock changes of a zone of its own name.
func TestZoneRuleOutsideTheMonth(t *testing.T) {
	c, err := ParseICS([]byte(cal("BEGIN:VTIMEZONE\nTZID:Ours\nBEGIN:STANDARD\nDTSTART:19701025T030000\nTZOFFSETFROM:+0200\nTZOFFSETTO:+0100\nRRULE:FREQ=YEARLY;BYMONTH=12;BYDAY=53MO\nEND:STANDARD\nEND:VTIMEZONE\n" +
		"BEGIN:VEVENT\nUID:z\nDTSTAMP:20260101T000000Z\nDTSTART;TZID=Ours:20270104T090000\nDURATION:PT1H\nEND:VEVENT")))
	if err != nil {
		t.Fatal(err)
	}
	within(t, func() {
		if _, err := readObject(c, time.UTC); err != nil {
			t.Errorf("the event is refused for its zone: %v", err)
		}
	})
}
