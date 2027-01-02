package sched

// Appointments owns the visitor's confirmation, changes and cancellation.
// Calendar schedules only additional guests, from a public projection of
// the reservation. The original calendar text is private to the organiser.

import (
	"bytes"
	"context"
	"errors"
	netmail "net/mail"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/pim"
)

// bookingRef binds a queued invitation to the original object across a
// calendar MOVE. A zero ID marks an unrelated event with a matching UID.
// The visitor address is used only to exclude local aliases during send.
type bookingRef struct {
	ID      int64
	Object  int64
	visitor string
}

// A superseded hook must leave both delivery and alarm planning alone.
var errOldBookingChange = errors.New("superseded booking event")

// scheduleBooking returns true when ordinary scheduling must stay out.
// Check the committed object before an old hook can invite a removed
// guest or treat a resource moved elsewhere as an unrelated copy.
func (s *Service) scheduleBooking(ctx context.Context, c pim.Change) (bool, error) {
	obj := c.New
	if obj == nil {
		obj = c.Old
	}
	if obj == nil || !strings.HasPrefix(obj.UID, "appt-") {
		return false, nil
	}
	b, err := s.q.ApptBookingByUID(ctx, obj.UID)
	if db.NotFound(err) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	b = c.Booking(b)
	var latest *pim.Object
	if c.New != nil {
		now, err := s.pim.ObjectByID(ctx, obj.ID)
		if errors.Is(err, pim.ErrNotFound) {
			return true, errOldBookingChange
		}
		if err != nil {
			return true, err
		}
		if now.CollectionID != c.Collection.ID || now.URI != obj.URI || now.UID != obj.UID {
			return true, errOldBookingChange
		}
		if now.ETag != obj.ETag {
			if !pim.BookingAt(b, now) {
				return true, errOldBookingChange
			}
			latest = &now
		}
	}
	if !pim.BookingAt(b, *obj) || obj.CollectionID != c.Collection.ID {
		return false, nil
	}
	if c.New == nil {
		now, err := s.q.GetObject(ctx, store.GetObjectParams{CollectionID: c.Collection.ID, Uri: obj.URI})
		if err != nil && !db.NotFound(err) {
			return true, err
		}
		if err == nil && now.Uid == b.EventUid {
			return true, nil
		}
	}
	owner, err := s.pim.UserByID(ctx, b.OwnerID)
	if err != nil {
		return true, err
	}
	if owner.OrganizerAddress() == "" {
		return true, nil
	}
	oldCal, err := bookingVersion(c.Old, b, owner)
	if err != nil || c.Old != nil && oldCal == nil {
		return true, err
	}
	newCal, err := bookingVersion(c.New, b, owner)
	if err != nil || c.New != nil && newCal == nil {
		return true, err
	}
	if oldCal != nil && cancelled(oldCal) {
		return true, nil
	}
	// Only the first change knows who was removed. A later note or
	// reply cannot cancel their copy. Never cancel a reinstated guest
	// or replace the latest alarm plan with one from an earlier edit.
	var newer *ical.Calendar
	if latest != nil {
		newer, err = bookingVersion(latest, b, owner)
		if err != nil || newer == nil {
			return true, errOldBookingChange
		}
	}
	closed := newCal == nil || cancelled(newCal)
	if !closed && (b.Status != "booked" || b.PendingCalendarStart != nil) {
		return true, nil
	}
	if !closed && oldCal != nil && fingerprint(oldCal, false) == fingerprint(newCal, false) {
		return true, nil
	}
	before, after := everyAttendee(oldCal), everyAttendee(newCal)
	start, end := b.StartsAt, b.EndsAt
	if closed {
		after = nil
	} else {
		// Calendar can run before the booking hook updates its row.
		// Public moves have already committed the new slot.
		occ, ok := pim.FirstOccurrenceOf(newCal, c.Collection.Zone(time.UTC))
		if !ok || !occ.End.After(occ.Start) {
			return true, nil
		}
		start, end = occ.Start, occ.End
	}
	ref := &bookingRef{ID: b.ID, Object: obj.ID, visitor: b.Email}
	var failures []error
	// A cancellation goes only to earlier guests, even if the same
	// edit dropped them from the attendee list.
	deliver := func(to string, p *ical.Prop, method string, src *ical.Calendar) {
		if !serverSchedules(p) || isMe(owner, to) || addr(b.Email) == to {
			return
		}
		a, err := netmail.ParseAddress(to)
		if err != nil || a.Address != to || a.Name != "" {
			return
		}
		from, until := start, end
		if method == MethodCancel {
			from, until = b.StartsAt, b.EndsAt
		}
		msg := s.guestEvent(b, owner, to, p, method, from, until, sequence(items(src)[0]))
		if err := s.send(ctx, owner, to, method, msg, ref, ""); err != nil {
			failures = append(failures, err)
		}
	}
	if newer == nil || !closed && fingerprint(newCal, false) == fingerprint(newer, false) {
		for to, p := range after {
			deliver(to, p, MethodRequest, newCal)
		}
	}
	var retained map[string]*ical.Prop
	if newer != nil && !cancelled(newer) {
		retained = everyAttendee(newer)
	}
	for to, p := range before {
		if after[to] == nil && retained[to] == nil {
			deliver(to, p, MethodCancel, oldCal)
		}
	}
	if latest != nil {
		failures = append(failures, errOldBookingChange)
	}
	return true, errors.Join(failures...)
}

// Only an event organised by the booking owner can issue invitations.
// A different ORGANIZER must not turn a booking into an attendee reply.
func bookingVersion(obj *pim.Object, b store.ApptBooking, owner pim.User) (*ical.Calendar, error) {
	if obj == nil {
		return nil, nil
	}
	cal, err := pim.ParseICS([]byte(obj.Data))
	if err != nil {
		return nil, err
	}
	org, p := organizerOf(cal)
	if uidOf(cal) != b.EventUid || !isMe(owner, org) || p == nil || !serverSchedules(p) {
		return nil, nil
	}
	return cal, nil
}

// bookingPlace uses only the place and guest URL saved at reservation.
// The calendar's URL, free text, callback details and provider properties
// never supply any part of the invitation.
func (s *Service) bookingPlace(b store.ApptBooking) (place, link string) {
	if b.BookedLocation != nil {
		place = *b.BookedLocation
	}
	if b.Meeting != nil && *b.Meeting != "" {
		link = s.origin + pim.BookingMeetingPath(b)
	} else if b.BookedLink != nil {
		link = *b.BookedLink
	}
	if place == "" {
		place = link
	}
	return place, link
}

// guestEvent builds one VEVENT from known fields. Do not copy arbitrary
// calendar components or attendee parameters, even for local delivery.
func (s *Service) guestEvent(b store.ApptBooking, owner pim.User, to string, att *ical.Prop, method string, start, end time.Time, seq int) *ical.Calendar {
	cal := newCalendar(nil, method)
	c := ical.NewComponent(ical.CompEvent)
	cal.Children = append(cal.Children, c)
	c.Props.SetText(ical.PropUID, b.EventUid)
	c.Props.SetText(ical.PropSummary, b.Title)
	c.Props.SetDateTime(ical.PropDateTimeStart, start.UTC())
	c.Props.SetDateTime(ical.PropDateTimeEnd, end.UTC())
	setStamp(c, s.now())
	org := ical.NewProp(ical.PropOrganizer)
	org.Value = "mailto:" + owner.OrganizerAddress()
	c.Props.Set(org)
	a := ical.NewProp(ical.PropAttendee)
	a.Value = "mailto:" + to
	c.Props.Add(a)
	if method == MethodCancel {
		c.Props.SetText(ical.PropStatus, "CANCELLED")
		setSequence(c, seq+1)
		return cal
	}
	setSequence(c, seq)
	part := strings.ToUpper(att.Params.Get(ical.ParamParticipationStatus))
	if !answered(part) {
		part = PartNeedsAction
	}
	a.Params.Set(ical.ParamParticipationStatus, part)
	a.Params.Set(ical.ParamRSVP, "TRUE")
	if kind := strings.ToUpper(att.Params.Get(ical.ParamCalendarUserType)); kind == "ROOM" || kind == "RESOURCE" {
		a.Params.Set(ical.ParamCalendarUserType, kind)
	}
	place, link := s.bookingPlace(b)
	if place != "" {
		c.Props.SetText(ical.PropLocation, place)
	}
	if link != "" {
		p := ical.NewProp(ical.PropURL)
		p.Value = link
		c.Props.Set(p)
		if place != link {
			c.Props.SetText(ical.PropDescription, link)
		}
	}
	return cal
}

// bookingMailCurrent runs before either SMTP or an own mailbox is used.
// Replaying a waiting REQUEST after a move, removal or cancellation would
// put the old appointment back on the recipient's calendar.
func (s *Service) bookingMailCurrent(ctx context.Context, q queuedMail) (bool, error) {
	m := q.Message
	if m.Method != MethodRequest && m.Method != MethodCancel {
		return true, nil
	}
	if q.Booking != nil && q.Booking.ID == 0 {
		return true, nil
	}
	if q.Booking == nil && !bytes.Contains(m.Calendar, []byte("appt-")) {
		return true, nil
	}
	msg, err := pim.ParseICS(m.Calendar)
	if err != nil {
		return false, nil
	}
	uid := uidOf(msg)
	if !strings.HasPrefix(uid, "appt-") {
		return q.Booking == nil, nil
	}
	b, err := s.q.ApptBookingByUID(ctx, uid)
	if db.NotFound(err) {
		return q.Booking == nil, nil
	}
	if err != nil {
		return false, err
	}
	owner, err := s.pim.UserByID(ctx, b.OwnerID)
	if err != nil {
		return false, err
	}
	org, _ := organizerOf(msg)
	if q.Booking == nil {
		// The previous release queued full organiser copies. They can
		// contain private notes even in the subject of a cancellation.
		// A different organiser using this UID is unaffected.
		return !isMe(owner, org) && q.UserID != owner.ID && !owner.Is(m.ReplyTo), nil
	}
	who := addr(m.To)
	if b.ID != q.Booking.ID || !isMe(owner, org) || who == addr(b.Email) {
		return false, nil
	}
	cancel := m.Method == MethodCancel
	if b.CalendarID == nil {
		return cancel, nil // its calendar was deleted, and the event with it
	}
	obj, err := s.q.GetObject(ctx, store.GetObjectParams{CollectionID: *b.CalendarID, Uri: b.EventUri})
	if db.NotFound(err) {
		return cancel, nil
	}
	if err != nil {
		return false, err
	}
	if obj.Uid != uid {
		return cancel, nil
	}
	if obj.ID != q.Booking.Object {
		return false, nil
	}
	cal, err := pim.ParseICS([]byte(obj.Data))
	if err != nil {
		return false, err
	}
	now, p := organizerOf(cal)
	if now == "" || !isMe(owner, now) || !serverSchedules(p) {
		return false, nil
	}
	att := everyAttendee(cal)[who]
	if b.Status != "booked" || cancelled(cal) || att == nil {
		return cancel, nil
	}
	if cancel || !serverSchedules(att) || b.PendingCalendarStart != nil ||
		sequence(items(cal)[0]) != sequence(items(msg)[0]) {
		return false, nil
	}
	coll, err := s.pim.Collection(ctx, owner, *b.CalendarID)
	if err != nil {
		return false, err
	}
	queued, ok := pim.FirstOccurrenceOf(msg, time.UTC)
	current, live := pim.FirstOccurrenceOf(cal, coll.Zone(time.UTC))
	if !ok || !live || !queued.End.After(s.now()) || !queued.Start.Equal(current.Start) || !queued.End.Equal(current.End) {
		return false, nil
	}
	if !queued.Start.Equal(b.StartsAt) || !queued.End.Equal(b.EndsAt) {
		// Calendar's hook can queue a move just before the Appointments
		// hook updates the booking. Retry only while the event still agrees.
		return false, errors.New("calendar booking update pending")
	}
	return true, nil
}
