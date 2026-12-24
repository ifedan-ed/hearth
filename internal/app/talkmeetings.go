package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"hearth/internal/pim"
	"hearth/internal/talk"
)

// talkMeetings keeps each Talk meeting in step with its event
// (internal/talk meetings.go; docs/decisions.md, "Talk meetings for
// events and bookings"), whoever changed the event and through whichever
// door: the web, a calendar app over CalDAV, Appointments moving or
// cancelling a booking. The event names its meeting by token
// (pim.PropTalkMeeting); only a change by the organiser, or in their own
// calendar, moves or ends it (an attendee's copy names the same token, and
// the service checks the owner), so deleting one's copy of an invitation
// ends nothing.
//
//   - moved, or its title changed: the meeting takes the event's first
//     start and last end (its link stops an hour after), and the Hearth
//     people among its attendees, who come in without waiting in the
//     meeting's lobby;
//   - cancelled as a whole, deleted, or its meeting taken out (the switch
//     turned off): the meeting ends at once;
//   - moved to another calendar: the deletion half is skipped, and the
//     addition half schedules it as before.
//
// It runs on the change's own path after the commit, as every pim hook;
// an event without a meeting costs one substring test.
type talkMeetings struct {
	t   *talk.Service
	pim *pim.Service
	log *slog.Logger
}

// maxInvitees bounds the attendees looked up for one event: past it the
// rest wait in the lobby like anyone with the link.
const maxInvitees = 200

// Changed implements pim.Hook.
func (m talkMeetings) Changed(ctx context.Context, c pim.Change) {
	if c.Collection.Kind != pim.KindCalendar || (c.Origin == "move" && c.New == nil) {
		return
	}
	var was, now string
	cancelled := false
	if c.Old != nil {
		was, _ = pim.MeetingOf(c.Old.Data)
	}
	if c.New != nil {
		now, cancelled = pim.MeetingOf(c.New.Data)
	}
	if was == "" && now == "" {
		return
	}
	// A reusable invitation token identifies the meeting. Only the
	// original calendar item may change it. Other copies still work as
	// invitations, including copies delivered to attendees on this server.
	ownerOf := func(token string, event *pim.Object) int64 {
		owner, err := m.t.CalendarOwner(ctx, token, event.ID, c.Collection.OwnerID, c.Actor.ID)
		if err != nil {
			m.report(ctx, err)
			return 0
		}
		return owner
	}
	version := func(token string, obj *pim.Object) talk.MeetingEvent {
		e := talk.MeetingEvent{Token: token, UID: obj.UID, ObjectID: obj.ID, CollectionID: c.Collection.ID, BookingMove: c.BookingMove}
		if c.New != nil && c.New.ID == obj.ID {
			e.ETag = c.New.ETag
		}
		return e
	}
	if was != "" && was != now {
		if owner := ownerOf(was, c.Old); owner != 0 {
			m.report(ctx, m.t.EndCalendarMeeting(ctx, owner, version(was, c.Old)))
		}
	}
	if now == "" {
		return
	}
	owner := ownerOf(now, c.New)
	if owner == 0 {
		return
	}
	event := version(now, c.New)
	if cancelled {
		m.report(ctx, m.t.EndCalendarMeeting(ctx, owner, event))
		return
	}
	first, end, ok := meetingTimes(c)
	if !ok {
		return
	}
	if first.Recurring || end == nil || !end.After(first.Start) {
		// Calendar clients can change a one-off into a series or a
		// zero-length event. Never reuse a room across those changes.
		external, err := m.t.MeetingUsesProvider(ctx, now)
		if err != nil {
			m.report(ctx, err)
			return
		}
		if external {
			m.report(ctx, m.t.EndCalendarMeeting(ctx, owner, event))
			return
		}
		// Appointments follows the first occurrence. A native Talk
		// invitation still lasts through the entire series.
		event.FirstEnd, event.Repeats = &first.End, first.Recurring
	}
	m.report(ctx, m.t.ScheduleCalendarMeeting(ctx, owner, event, c.New.Title, first.Start, end, m.invitees(ctx, c)))
}

// meetingTimes is the event's first start and its end: the first
// occurrence's end for a one-off, the series' last end for a repeating
// event (nil for one without an end). The stored object's own bounds are
// an index's, widened for floating times, so the first occurrence is read
// exactly; a series' last end may be late by those hours, which only keeps
// its link open a little longer.
func meetingTimes(c pim.Change) (pim.Occurrence, *time.Time, bool) {
	occ, ok := pim.FirstOccurrence([]byte(c.New.Data), c.Collection.Zone(time.UTC))
	if !ok || occ.Start.IsZero() {
		return pim.Occurrence{}, nil, false
	}
	if !occ.Recurring {
		return occ, &occ.End, true
	}
	return occ, c.New.End, true
}

// invitees are the accounts here among the event's attendees (by their
// address, as scheduling delivers invitations), read once per change. An
// address that is nobody here, or more than one account, invites nobody.
// Whoever booked the time is not among them: the owner invited nobody, so
// they come in as any visitor does, with an account here or without
// (the meeting's door says whether visitors wait).
func (m talkMeetings) invitees(ctx context.Context, c pim.Change) []int64 {
	e, err := pim.ReadEvent(*c.New, c.Collection, "")
	if err != nil {
		return nil
	}
	booker, err := m.t.MeetingBooker(ctx, c.New.UID)
	if err != nil {
		m.report(ctx, err)
		return nil
	}
	var out []int64
	for i, a := range e.Attendees {
		if i == maxInvitees {
			break
		}
		if booker != "" && strings.EqualFold(a.Email, booker) {
			continue
		}
		u, ok, err := m.pim.LocalUser(ctx, a.Email)
		if err != nil {
			m.report(ctx, err)
			return out
		}
		if ok && !slices.Contains(out, u.ID) {
			out = append(out, u.ID)
		}
	}
	// Cosmetic attendee order changes must not rotate a live room.
	slices.Sort(out)
	return out
}

// report logs a failure; someone else's meeting is no failure.
func (m talkMeetings) report(ctx context.Context, err error) {
	if err != nil && !errors.Is(err, talk.ErrNotOrganiser) {
		m.log.WarnContext(ctx, "talk: meeting not kept in step with its event", "err", err)
	}
}
