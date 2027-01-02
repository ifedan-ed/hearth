package pim

// What deleting a calendar calls off: the bookings to come in it, and the
// meetings to come that its owner organizes. DeleteCollection hands each to
// the hooks as if its event had been deleted; the question before it counts
// them.

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/db/store"
)

// meetingsAtOnce is how many events are read at a time: an old calendar
// holds thousands, and most are left alone.
const meetingsAtOnce = 200

// Upcoming is how many bookings and meetings deleting a calendar cancels.
type Upcoming struct {
	Bookings int `json:"bookings"`
	// Meetings are those someone is invited to.
	Meetings int `json:"meetings"`
}

// Upcoming counts what deleting a collection would cancel: nothing for
// someone it is shared with, who only leaves it.
func (s *Service) Upcoming(ctx context.Context, u User, id int64) (Upcoming, error) {
	c, err := s.Collection(ctx, u, id)
	if err != nil || c.Access != AccessOwner || c.Kind != KindCalendar {
		return Upcoming{}, err
	}
	owner, err := s.UserByID(ctx, c.OwnerID)
	if err != nil {
		return Upcoming{}, err
	}
	bookings, err := s.q.ApptCalendarBookings(ctx, store.ApptCalendarBookingsParams{CalendarID: id, Since: s.now()})
	if err != nil {
		return Upcoming{}, err
	}
	out := Upcoming{Bookings: len(bookings)}
	err = s.meetingsOf(ctx, s.q, owner, c, func(_ Object, guests bool) {
		if guests {
			out.Meetings++
		}
	})
	return out, err
}

// bookingsOf are the events of the bookings to come in a calendar.
func (s *Service) bookingsOf(ctx context.Context, q *store.Queries, c Collection) ([]Object, error) {
	bookings, err := q.ApptCalendarBookings(ctx, store.ApptCalendarBookingsParams{CalendarID: c.ID, Since: s.now()})
	if err != nil {
		return nil, err
	}
	uris := make([]string, len(bookings))
	for i, b := range bookings {
		uris[i] = b.EventUri
	}
	rows, err := q.ObjectsByURI(ctx, store.ObjectsByURIParams{CollectionID: c.ID, Uris: uris})
	if err != nil {
		return nil, err
	}
	events := make(map[string]Object, len(rows))
	for _, r := range rows {
		events[r.Uid] = objectOf(r)
	}
	out := make([]Object, len(bookings))
	for i, b := range bookings {
		o, ok := events[b.EventUid]
		if !ok {
			o = Object{CollectionID: c.ID, URI: b.EventUri, UID: b.EventUid, Component: CompEvent}
		}
		out[i] = o
	}
	return out, nil
}

// meetingsOf finds the events of a calendar that have someone to tell
// (guests) or a meeting to end, and are not over. An event its owner is
// only invited to is not one: it goes without a word.
func (s *Service) meetingsOf(ctx context.Context, q *store.Queries, owner User, c Collection, found func(o Object, guests bool)) error {
	now := s.now()
	for after := int64(0); ; {
		rows, err := q.MeetingsToCome(ctx, store.MeetingsToComeParams{CollectionID: c.ID, OwnerID: c.OwnerID, Since: &now,
			MeetingProp: PropTalkMeeting, After: after, N: meetingsAtOnce})
		if err != nil {
			return err
		}
		for _, r := range rows {
			if guests, ok := calledOff(r.Data, owner, c.Zone(owner.Zone), now); ok {
				found(objectOf(r), guests)
			}
		}
		if len(rows) < meetingsAtOnce {
			return nil
		}
		after = rows[len(rows)-1].ID
	}
}

// calledOff says whether deleting an event calls off a meeting of owner's
// that is still to come, and whether anyone is told by Hearth.
func calledOff(data string, owner User, zone *time.Location, now time.Time) (guests, ok bool) {
	cal, err := ParseICS([]byte(data))
	if err != nil {
		return false, false
	}
	o, err := readObject(cal, zone)
	if err != nil {
		return false, false
	}
	parts := o.overrides
	if o.master != nil {
		parts = append([]*ical.Component{o.master}, o.overrides...)
		if strings.EqualFold(text(o.master, ical.PropStatus), "CANCELLED") {
			return false, false // they know
		}
	}
	var organizer *ical.Prop
	for _, p := range parts {
		if organizer = p.Props.Get(ical.PropOrganizer); organizer != nil {
			break
		}
	}
	if organizer != nil {
		if !owner.Organizes(organizer.Value) {
			return false, false
		}
		guests = ServerSchedules(organizer) && owner.OrganizerAddress() != "" && slices.ContainsFunc(parts, func(p *ical.Component) bool {
			return slices.ContainsFunc(p.Props[ical.PropAttendee], func(a ical.Prop) bool {
				return ServerSchedules(&a) && !owner.Organizes(a.Value)
			})
		})
	}
	if token, _ := MeetingOf(data); token == "" && !guests {
		return false, false
	}
	return guests, o.infinite() || slices.ContainsFunc(o.Occurrences(now, now.AddDate(1000, 0, 0), 0), func(x Occurrence) bool {
		return !strings.EqualFold(text(x.Component, ical.PropStatus), "CANCELLED")
	})
}
