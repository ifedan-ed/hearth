package sched

// Free/busy for a scheduling assistant, and meeting rooms.
//
// FreeBusy answers for many people at once (the assistant's grid, the
// CalDAV outbox's VFREEBUSY request): busy periods only, never what the
// events are. Someone without an account here is "unknown".
//
// A meeting room (or any resource: a projector, a car) is an account with
// its own calendar, invited as an attendee with CUTYPE=ROOM or RESOURCE.
// Hearth answers for it: accepted when it is free for every occurrence in
// the next year, declined when anything else holds it, so a room is never
// double-booked by two organizers.

import (
	"context"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/pim"
)

// Availability is one address's busy time.
type Availability struct {
	Address string     `json:"address"`
	Known   bool       `json:"known"`
	Busy    []pim.Busy `json:"busy"`
}

// maxFreeBusy bounds one question: people and time.
const (
	maxFreeBusyPeople = 100
	maxFreeBusySpan   = 400 * 24 * time.Hour
)

// FreeBusy says when each address is busy in [from, to). Busy time is
// shown to anyone signed in, as in Nextcloud and Exchange: what is busy,
// never why.
func (s *Service) FreeBusy(ctx context.Context, addresses []string, from, to time.Time) ([]Availability, error) {
	if len(addresses) > maxFreeBusyPeople {
		addresses = addresses[:maxFreeBusyPeople]
	}
	if to.Sub(from) > maxFreeBusySpan {
		to = from.Add(maxFreeBusySpan)
	}
	out := make([]Availability, 0, len(addresses))
	for _, a := range addresses {
		av := Availability{Address: a, Busy: []pim.Busy{}}
		u, ok, err := s.pim.LocalUser(ctx, addr(a))
		if err != nil {
			return nil, err
		}
		if ok {
			if av.Busy, err = s.pim.FreeBusy(ctx, u, from, to); err != nil {
				return nil, err
			}
			av.Known = true
		}
		out = append(out, av)
	}
	return out, nil
}

// resourceAttendee says whether the invitation names this account as a
// room or resource, and its address.
func resourceAttendee(cal *ical.Calendar, u pim.User) (string, bool) {
	for a, p := range everyAttendee(cal) {
		if !isMe(u, a) {
			continue
		}
		switch strings.ToUpper(p.Params.Get(ical.ParamCalendarUserType)) {
		case "ROOM", "RESOURCE":
			return a, true
		}
	}
	return "", false
}

// bookResource files an invitation in a room's calendar with the room's
// answer, and sends that answer to the organizer.
func (s *Service) bookResource(ctx context.Context, room pim.User, who string, collectionID int64, uri string, cal *ical.Calendar) error {
	answer := PartAccepted
	if s.resourceTaken(ctx, room, cal) {
		answer = PartDeclined
	}
	answers := map[string]string{}
	for _, c := range items(cal) {
		if setAnswer(c, who, answer) {
			answers[ridKey(c)] = answer
		}
		if answer == PartDeclined {
			// A declined booking does not hold the room.
			c.Props.SetText(ical.PropTransparency, "TRANSPARENT")
		}
	}
	if err := s.writeCopy(ctx, collectionID, uri, cal, "", "", 0); err != nil {
		return err
	}
	return s.sendReply(ctx, room, who, cal, answers)
}

// resourceTaken says whether another event holds the room at any of this
// one's occurrences in its coming year.
func (s *Service) resourceTaken(ctx context.Context, room pim.User, cal *ical.Calendar) bool {
	uid := uidOf(cal)
	// The coming year of it: from now, or from its start if later.
	from := s.now()
	if first, ok := pim.FirstOccurrenceOf(clone(cal), room.Zone); ok && first.Start.After(from) {
		from = first.Start
	}
	occs, err := pim.OccurrencesIn(clone(cal), room.Zone, from, from.Add(366*24*time.Hour), 500)
	if err != nil {
		return false
	}
	own, err := s.pim.Collections(ctx, room, pim.KindCalendar)
	if err != nil {
		return false
	}
	for _, o := range occs {
		if o.Start.IsZero() || !o.End.After(o.Start) {
			continue
		}
		for _, c := range own {
			if !c.Owned {
				continue
			}
			found, err := s.pim.InRange(ctx, room, c, pim.CompEvent, o.Start, o.End)
			if err != nil {
				continue
			}
			for _, f := range found {
				if f.Object.UID == uid {
					continue
				}
				for _, x := range f.Occurrences {
					if busyFor(x.Component) && x.Start.Before(o.End) && x.End.After(o.Start) {
						return true
					}
				}
			}
		}
	}
	return false
}

// busyFor: an event that holds time (not transparent, not cancelled).
func busyFor(c *ical.Component) bool {
	return !strings.EqualFold(text(c, ical.PropTransparency), "TRANSPARENT") && !strings.EqualFold(text(c, ical.PropStatus), "CANCELLED")
}
