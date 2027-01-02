package appointments

// Following what the owner does to a booking's event in Calendar (or any
// calendar app): deleting or cancelling it cancels the booking, and so does
// deleting its whole calendar; moving it moves the booking and its reminder. The visitor hears from Appointments
// with their own copy. A calendar invitation from the owner's copy would
// include the answers they gave, the callback number and private edits.

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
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
	// PIM committed before calling the hooks. Closing the tab must not
	// prevent Appointments from following the Calendar change.
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer stop()
	r, err := s.q.ApptBookingByUID(ctx, obj.UID)
	if err != nil {
		if !errors.Is(err, errNoRows) {
			s.log.WarnContext(ctx, "booking of a changed event not read", "err", err)
		}
		return
	}
	r = c.Booking(r)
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
	if cancelled && !r.EndsAt.After(s.now()) {
		return // held already: clearing out old events cancels nothing
	}
	var start, end time.Time
	if !cancelled {
		occ, ok := pim.FirstOccurrence([]byte(obj.Data), c.Collection.Zone(time.UTC))
		if !ok || occ.Start.IsZero() || !occ.End.After(occ.Start) {
			return
		}
		start, end = occ.Start, occ.End
		if start.Equal(r.StartsAt) && end.Equal(r.EndsAt) &&
			(r.PendingCalendarObjectID == nil || *r.PendingCalendarObjectID != obj.ID) {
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

	version := obj.Data
	var moved store.ApptBooking
	err = s.tx(ctx, func(q *store.Queries) error {
		if err := q.ApptLockOwner(ctx, r.OwnerID); err != nil {
			return err
		}
		current, err := q.ApptBookingByID(ctx, r.ID)
		if err != nil {
			return err
		}
		if current = c.Booking(current); !matches(current) {
			return nil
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
			if stored.ID != obj.ID || stored.Uid != obj.UID {
				return nil
			}
			if stored.Etag != obj.ETag {
				// A later edit to notes or guests does not have a move
				// of its own to report. Follow ours only if the stored
				// slot still agrees and no public move is pending.
				if cancelled || current.PendingCalendarStart != nil || eventCancelled(stored.Data) {
					return nil
				}
				latest, ok := pim.FirstOccurrence([]byte(stored.Data), c.Collection.Zone(time.UTC))
				if !ok || !start.Equal(latest.Start) || !end.Equal(latest.End) {
					return nil
				}
				version = stored.Data
			}
		}
		if cancelled {
			moved, err = q.ApptCancelBooking(ctx, current.ID)
			return err
		}
		if start.Equal(current.StartsAt) && end.Equal(current.EndsAt) {
			// A calendar client completed a pending move itself. Only
			// the current event version above can retire its repair.
			if current.PendingCalendarObjectID != nil && *current.PendingCalendarObjectID == obj.ID {
				return finishCalendarMove(ctx, q, current, obj.UID)
			}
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
	if c.CollectionGone && moved.Meeting != nil && s.meetings != nil {
		// The event that names the meeting may have been missing.
		defer s.endCancelledMeeting(ctx, moved)
	}
	owner, err := s.pim.UserByID(ctx, moved.OwnerID)
	if err != nil {
		s.log.WarnContext(ctx, "booking owner not read after calendar change", "booking", moved.ID, "err", err)
		return
	}
	o := offer{owner: owner}
	if moved.PageID != nil {
		if p, err := s.q.ApptPageByID(ctx, *moved.PageID); err == nil {
			o.page = p
			_ = json.Unmarshal(p.Rules, &o.rules)
		}
	}
	if o.rules.Zone == "" {
		o.rules.Zone = moved.Zone
	}
	kind := mailMoved
	if cancelled {
		kind = mailCancelledByOwner
	} else {
		s.planReminder(ctx, o.rules, moved)
	}
	if !pim.Silent(c.Origin) {
		s.mailBooker(ctx, o, moved, "", kind, bookingSequence(version, moved.CalendarMoveRevision, c.New == nil))
	}
}

// A deletion names the last stored version. A move or a cancellation
// written to Calendar already has its new sequence. Some clients omit
// SEQUENCE, so do not go below the booking's own revision.
func bookingSequence(data string, revision int64, deleted bool) int {
	seq := int(revision)
	if cal, err := pim.ParseICS([]byte(data)); err == nil {
		for _, c := range cal.Children {
			if c.Name == ical.CompEvent && c.Props.Get(ical.PropRecurrenceID) == nil {
				if p := c.Props.Get(ical.PropSequence); p != nil {
					if n, err := strconv.Atoi(p.Value); err == nil && n > seq {
						seq = n
					}
				}
				break
			}
		}
	}
	if deleted {
		seq++
	}
	return seq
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
