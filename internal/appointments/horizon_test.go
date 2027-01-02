package appointments

import (
	"context"
	"testing"
	"time"

	"hearth/internal/db/store"
)

// A time the page could never offer is answered without reading anything:
// this Service has no calendars and no database to read, so a read panics.
func TestStartOutsideHorizonReadsNothing(t *testing.T) {
	r := rules("Europe/Berlin", weekdays(Span{"09:00", "17:00"}))
	s := &Service{now: func() time.Time { return testNow }}
	o := offer{rules: r}
	end := r.horizonEnd(testNow, zoneOf(r.Zone))
	for _, start := range []time.Time{
		time.Date(5000, 1, 6, 9, 0, 0, 0, time.UTC), end, testNow.Add(-time.Hour), time.Unix(1<<62, 0), time.Unix(-1<<62, 0),
	} {
		if s.stillFree(context.Background(), o, start, time.Hour, nil) {
			t.Errorf("%v is offered", start)
		}
		free, err := s.startFree(context.Background(), nil, o, time.Hour, start, &store.ApptBooking{})
		if free || err != nil {
			t.Errorf("moving to %v: %v %v", start, free, err)
		}
	}
}
