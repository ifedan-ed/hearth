package app

import (
	"context"
	"errors"
	"log/slog"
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
//     start and last end (its link stops an hour after);
//   - cancelled as a whole, deleted, or its meeting taken out (the switch
//     turned off): the meeting ends at once;
//   - moved to another calendar: the deletion half is skipped, and the
//     addition half schedules it as before.
//
// It runs on the change's own path after the commit, as every pim hook;
// an event without a meeting costs one substring test.
type talkMeetings struct {
	t   *talk.Service
	log *slog.Logger
}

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
			if start, end, ok := meetingTimes(c); ok {
				m.report(ctx, m.t.ScheduleMeeting(ctx, owner, now, c.New.Title, start, end))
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
func meetingTimes(c pim.Change) (time.Time, *time.Time, bool) {
	occ, ok := pim.FirstOccurrence([]byte(c.New.Data), c.Collection.Zone(time.UTC))
	if !ok || occ.Start.IsZero() {
		return time.Time{}, nil, false
	}
	if !occ.Recurring {
		end := occ.End
		return occ.Start, &end, true
	}
	return occ.Start, c.New.End, true
}

// report logs a failure; someone else's meeting is no failure.
func (m talkMeetings) report(ctx context.Context, err error) {
	if err != nil && !errors.Is(err, talk.ErrNotOrganiser) {
		m.log.WarnContext(ctx, "talk: meeting not kept in step with its event", "err", err)
	}
}
