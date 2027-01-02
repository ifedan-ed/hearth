package pim

import (
	"fmt"
	"testing"
	"time"
)

// A recurrence rule the expander can walk for ever without finding an
// occurrence is never expanded: the event is kept and takes place once. With
// BYSETPOS on a rule of a day or less, each set holds one time, so a
// position past it never matches: the iterator steps second by second
// (or hour by hour) up to the year 9999 inside one call, and the
// request's goroutine spins a core long after the request is gone. One
// such PUT per core stopped the server (security review B, 2026-12-07).
func TestSpinningRuleNotFollowed(t *testing.T) {
	for _, rule := range []string{
		"FREQ=SECONDLY;BYSETPOS=2;COUNT=1",
		"FREQ=MINUTELY;BYSETPOS=-2;COUNT=1",
		"FREQ=HOURLY;BYSETPOS=3;UNTIL=99990101T000000Z",
		"FREQ=DAILY;BYSETPOS=2;COUNT=1",
		"FREQ=SECONDLY;BYSETPOS=2",
	} {
		t.Run(rule, func(t *testing.T) {
			c, err := ParseICS([]byte(cal("BEGIN:VEVENT\nUID:spin\nDTSTAMP:20261101T000000Z\nDTSTART:00010101T000000Z\nDURATION:PT1S\nRRULE:" + rule + "\nEND:VEVENT")))
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				o, err := readObject(c, time.UTC)
				if err == nil {
					o.bounds()
					if got := o.Occurrences(time.Time{}, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), 0); len(got) != 1 || got[0].Recurring {
						err = fmt.Errorf("takes place %d times", len(got))
					}
				}
				done <- err
			}()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("reading the event did not finish in 10 seconds")
			}
		})
	}
	// BYSETPOS where a set holds several times stays allowed.
	for _, rule := range []string{"FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1;COUNT=3", "FREQ=WEEKLY;BYDAY=MO,FR;BYSETPOS=1;COUNT=2"} {
		c, _ := ParseICS([]byte(cal("BEGIN:VEVENT\nUID:ok\nDTSTAMP:20261101T000000Z\nDTSTART:20261102T090000Z\nDURATION:PT1H\nRRULE:" + rule + "\nEND:VEVENT")))
		if _, err := readObject(c, time.UTC); err != nil {
			t.Errorf("%s refused: %v", rule, err)
		}
	}
}
