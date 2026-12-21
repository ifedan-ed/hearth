package appointments

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/pim"
)

// The reservation already moved. Do not copy contact details, invitation
// links or the calendar object into the job.
type moveRepair struct {
	ID       int64 `json:"id"`
	Revision int64 `json:"revision"`
}

func (s *Service) queueMoveRepair(ctx context.Context, moved store.ApptBooking) {
	// The calendar write may have consumed the entire request deadline.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	j := moveRepair{ID: moved.ID, Revision: moved.CalendarMoveRevision}
	if _, err := s.jobs.Enqueue(ctx, kindRepairMove, "", j, s.now().Add(10*time.Second)); err != nil {
		s.log.WarnContext(ctx, "booking calendar repair not queued", "booking", moved.ID, "err", err)
	}
}

// Written in the same transaction as the event and its sync token.
// Either both are committed, or the next retry still knows the source.
func finishCalendarMove(ctx context.Context, q *store.Queries, b store.ApptBooking, uid string) error {
	if b.PendingCalendarStart == nil {
		return currentBooking(ctx, q, b, uid)
	}
	if b.EventUid != uid || b.CalendarID == nil {
		return ErrBookingChanged
	}
	_, err := q.ApptFinishCalendarMove(ctx, store.ApptFinishCalendarMoveParams{
		ID: b.ID, OwnerID: b.OwnerID, StartsAt: b.StartsAt, EndsAt: b.EndsAt,
		EventUid: uid, EventUri: b.EventUri, CalendarID: b.CalendarID, CalendarMoveRevision: b.CalendarMoveRevision,
	})
	if errors.Is(err, errNoRows) {
		return ErrBookingChanged
	}
	return err
}

func (s *Service) repairMove(ctx context.Context, payload json.RawMessage) error {
	var j moveRepair
	if err := json.Unmarshal(payload, &j); err != nil {
		return jobs.Permanent(err)
	}
	if j.Revision <= 0 {
		return nil // an older job cannot prove which event it meant to move
	}
	b, err := s.q.ApptBookingByID(ctx, j.ID)
	if errors.Is(err, errNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if b.Status != "booked" || b.CalendarID == nil || b.CalendarMoveRevision != j.Revision ||
		b.PendingCalendarObjectID == nil || b.PendingCalendarStart == nil || b.PendingCalendarEnd == nil {
		return nil
	}
	owner, err := s.pim.UserByID(ctx, b.OwnerID)
	if errors.Is(err, pim.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	// Use only the current calendar, URI and UID. Never recreate a missing
	// event, search for another copy or take over a replacement at this URI.
	coll, obj, cal, err := s.eventOf(ctx, owner, b)
	if errors.Is(err, pim.ErrNotFound) || errors.Is(err, ErrUnavailable) || errors.Is(err, pim.ErrForbidden) {
		return nil
	}
	if err != nil {
		return err
	}
	if obj.ID != *b.PendingCalendarObjectID {
		return nil
	}
	occ, ok := pim.FirstOccurrenceOf(cal, coll.Zone(time.UTC))
	if !ok || occ.AllDay || occ.Recurring || occ.Component == nil || occ.Component.Name != ical.CompEvent ||
		!occ.Start.Equal(*b.PendingCalendarStart) || !occ.End.Equal(*b.PendingCalendarEnd) {
		// Neither an older failed move nor a newer calendar edit can
		// supply an arbitrary time as the starting point for repair.
		return nil
	}
	for _, c := range cal.Children {
		if c.Name == ical.CompEvent && c != occ.Component {
			return nil
		}
	}
	props := occ.Component.Props
	if status := props.Get(ical.PropStatus); status != nil && strings.EqualFold(status.Value, "CANCELLED") {
		return nil
	}
	token := props.Get(pim.PropTalkMeeting)
	if (token == nil) != (b.Meeting == nil) || token != nil && token.Value != *b.Meeting {
		return nil
	}
	start := props.Get(ical.PropDateTimeStart)
	if start == nil || props.Get(ical.PropRecurrenceID) != nil {
		return nil
	}
	// Keep the event's zone and all unrelated fields. The original move
	// already handled the invitation, meeting, reminder and notification.
	parts := eventParts{UID: b.EventUid, Start: b.StartsAt, End: b.EndsAt, Zone: start.Params.Get(ical.ParamTimezoneID)}
	if occ.Start.Equal(b.StartsAt) && occ.End.Equal(b.EndsAt) {
		// Two opposite moves left Calendar where it already was.
		err = finishCalendarMove(ctx, s.q, b, obj.UID)
	} else {
		_, err = s.updateMovedEvent(ctx, owner, b, coll, obj, cal, parts)
	}
	if errors.Is(err, ErrBookingChanged) {
		return nil
	}
	return err
}
