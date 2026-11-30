package appointments

// Following what the owner does to a booking's event in Calendar (or any
// calendar app): deleting or cancelling it cancels the booking, moving it
// moves the booking and its reminder. Calendar's own scheduling tells the
// booker (the event names them as attendee), so nothing is mailed here.

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/db/store"
	"hearth/internal/pim"
)

// Changed is the pim Hook. Only events whose UID Appointments made are
// looked at, so other changes cost one prefix test.
func (s *Service) Changed(ctx context.Context, c pim.Change) {
	if c.Collection.Kind != pim.KindCalendar {
		return
	}
	var uid string
	switch {
	case c.New != nil:
		uid = c.New.UID
	case c.Old != nil:
		uid = c.Old.UID
	}
	if !strings.HasPrefix(uid, "appt-") {
		return
	}
	r, err := s.q.ApptBookingByUID(ctx, uid)
	if err != nil {
		if !errors.Is(err, errNoRows) {
			s.log.WarnContext(ctx, "booking of a changed event not read", "err", err)
		}
		return
	}
	if r.Status != "booked" {
		return
	}
	if c.New == nil || eventCancelled(c.New.Data) {
		if _, err := s.q.ApptCancelBooking(ctx, r.ID); err != nil && !errors.Is(err, errNoRows) {
			s.log.WarnContext(ctx, "booking of a deleted event not cancelled", "booking", r.ID, "err", err)
		}
		return
	}
	occ, ok := pim.FirstOccurrence([]byte(c.New.Data), c.Collection.Zone(time.UTC))
	if !ok || occ.Start.IsZero() || !occ.End.After(occ.Start) {
		return
	}
	if occ.Start.Equal(r.StartsAt) && occ.End.Equal(r.EndsAt) {
		return
	}
	moved, err := s.q.ApptMoveBooking(ctx, store.ApptMoveBookingParams{ID: r.ID, StartsAt: occ.Start, EndsAt: occ.End})
	if err != nil {
		s.log.WarnContext(ctx, "booking of a moved event not moved", "booking", r.ID, "err", err)
		return
	}
	rules := Rules{}
	if r.PageID != nil {
		if p, err := s.q.ApptPageByID(ctx, *r.PageID); err == nil {
			if o, err := s.offerOf(ctx, p); err == nil {
				rules = o.rules
			}
		}
	}
	s.planReminder(ctx, rules, moved)
}

// eventCancelled says whether a stored event is cancelled as a whole.
func eventCancelled(data string) bool {
	cal, err := pim.ParseICS([]byte(data))
	if err != nil {
		return false
	}
	for _, c := range cal.Children {
		if c.Name == ical.CompEvent && c.Props.Get(ical.PropRecurrenceID) == nil {
			if p := c.Props.Get(ical.PropStatus); p != nil && strings.EqualFold(p.Value, "CANCELLED") {
				return true
			}
		}
	}
	return false
}
