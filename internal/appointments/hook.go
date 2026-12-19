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
	// A booking move already updated its own row. A delayed hook could
	// otherwise overwrite a second reservation waiting to update PIM.
	if c.Collection.Kind != pim.KindCalendar || c.BookingMove || (c.Origin == "move" && c.New == nil) {
		return
	}
	obj := c.New
	if obj == nil {
		obj = c.Old
	}
	if obj == nil || !strings.HasPrefix(obj.UID, "appt-") {
		return
	}
	r, err := s.q.ApptBookingByUID(ctx, obj.UID)
	if err != nil {
		if !errors.Is(err, errNoRows) {
			s.log.WarnContext(ctx, "booking of a changed event not read", "err", err)
		}
		return
	}
	// The attendee's copy (including an imported .ics) shares the UID.
	// Only the specific resource the booking points at is authoritative.
	matches := func(b store.ApptBooking) bool {
		return b.Status == "booked" && b.CalendarID != nil &&
			*b.CalendarID == c.Collection.ID && b.EventUri == obj.URI
	}
	if !matches(r) {
		return
	}
	cancelled := c.New == nil || eventCancelled(obj.Data)
	var start, end time.Time
	if !cancelled {
		occ, ok := pim.FirstOccurrence([]byte(obj.Data), c.Collection.Zone(time.UTC))
		if !ok || occ.Start.IsZero() || !occ.End.After(occ.Start) {
			return
		}
		start, end = occ.Start, occ.End
		if start.Equal(r.StartsAt) && end.Equal(r.EndsAt) {
			return
		}
		// Editing a title or a guest list does not choose a slot. The
		// booker may have moved it since this calendar write committed.
		if c.Old != nil && c.Old.ID == obj.ID {
			prior, ok := pim.FirstOccurrence([]byte(c.Old.Data), c.Collection.Zone(time.UTC))
			if ok && start.Equal(prior.Start) && end.Equal(prior.End) {
				return
			}
		}
	}

	var moved store.ApptBooking
	err = s.tx(ctx, func(q *store.Queries) error {
		if err := q.ApptLockOwner(ctx, r.OwnerID); err != nil {
			return err
		}
		current, err := q.ApptBookingByID(ctx, r.ID)
		if err != nil || !matches(current) {
			return err
		}
		// A later edit may have committed while this hook waited.
		stored, err := q.GetObject(ctx, store.GetObjectParams{CollectionID: c.Collection.ID, Uri: obj.URI})
		if c.New == nil {
			// A committed DAV overwrite can already have an unrelated
			// event at this URI. Only the original UID is this booking.
			if err == nil && stored.Uid == obj.UID {
				return nil
			}
			if err != nil && !errors.Is(err, errNoRows) {
				return err
			}
		} else {
			if err != nil {
				return err
			}
			if stored.ID != obj.ID || stored.Etag != obj.ETag {
				return nil
			}
		}
		if cancelled {
			_, err = q.ApptCancelBooking(ctx, current.ID)
			return err
		}
		if start.Equal(current.StartsAt) && end.Equal(current.EndsAt) {
			return nil
		}
		moved, err = q.ApptMoveBooking(ctx, store.ApptMoveBookingParams{ID: current.ID, StartsAt: start, EndsAt: end})
		return err
	})
	if err != nil {
		if !errors.Is(err, errNoRows) {
			s.log.WarnContext(ctx, "booking not updated after calendar change", "booking", r.ID, "err", err)
		}
		return
	}
	if moved.ID == 0 {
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
