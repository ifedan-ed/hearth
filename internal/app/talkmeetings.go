package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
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
	// The organiser is the calendar's owner, or whoever made the change
	// in a calendar shared with them; the service changes a meeting only
	// for its own organiser.
	owners := []int64{c.Collection.OwnerID}
	if c.Actor.ID != 0 && c.Actor.ID != c.Collection.OwnerID {
		owners = append(owners, c.Actor.ID)
	}
	for _, owner := range owners {
		if was != "" && (was != now || cancelled) {
			m.report(ctx, m.t.EndMeetingOf(ctx, owner, was))
		}
		switch {
		case now != "" && cancelled && now != was:
			m.report(ctx, m.t.EndMeetingOf(ctx, owner, now))
		case now != "" && !cancelled:
			if start, end, recurring, ok := meetingTimes(c); ok {
				if recurring {
					// A CalDAV client can change a single event to a series
					// outside the web editor. Never reuse one external room
					// across occurrences with different guest lists.
					external, err := m.t.MeetingUsesPlugNmeet(ctx, now)
					if err != nil {
						m.report(ctx, err)
						continue
					}
					if external {
						m.report(ctx, m.t.EndMeetingOf(ctx, owner, now))
						continue
					}
				}
				m.report(ctx, m.t.ScheduleMeeting(ctx, owner, now, c.New.Title, start, end, m.invitees(ctx, c)))
			}
		}
	}
}

// meetingTimes is the event's first start and its end: the first
// occurrence's end for a one-off, the series' last end for a repeating
// event (nil for one without an end). The stored object's own bounds are
// an index's, widened for floating times, so the first occurrence is read
// exactly; a series' last end may be late by those hours, which only keeps
// its link open a little longer.
func meetingTimes(c pim.Change) (time.Time, *time.Time, bool, bool) {
	occ, ok := pim.FirstOccurrence([]byte(c.New.Data), c.Collection.Zone(time.UTC))
	if !ok || occ.Start.IsZero() {
		return time.Time{}, nil, false, false
	}
	if !occ.Recurring {
		end := occ.End
		return occ.Start, &end, false, true
	}
	return occ.Start, c.New.End, true, true
}

// invitees are the accounts here among the event's attendees (by their
// address, as scheduling delivers invitations), read once per change. An
// address that is nobody here, or more than one account, invites nobody.
func (m talkMeetings) invitees(ctx context.Context, c pim.Change) []int64 {
	e, err := pim.ReadEvent(*c.New, c.Collection, "")
	if err != nil {
		return nil
	}
	var out []int64
	for i, a := range e.Attendees {
		if i == maxInvitees {
			break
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
