package pim

// An event's Talk meeting (internal/talk meetings.go; docs/decisions.md,
// "Talk meetings for events and bookings"). The event names its meeting
// by the link's token in PropTalkMeeting, kept by calendar apps as any
// X- property; the link itself is in its location, its address and a
// line of its description, so invitations carry it to people anywhere.
// The calendar knows nothing more of Talk: making, moving and ending the
// meeting is done by its callers (the web's event routes, Appointments)
// and by a hook on calendar changes (internal/app talkmeetings.go).

import (
	"context"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/db/store"
)

// PropTalkMeeting holds an event's meeting token.
const PropTalkMeeting = "X-HEARTH-TALK-MEETING"

// The addresses of a meeting's page. Hearth Talk's phone apps open every
// /meet/<token> themselves (internal/nativeapp association.go) and only
// join Talk's own meetings, so one held by another service has an address
// of its own, which opens in the browser. The page answers at both for
// every meeting: links made before 2026-12-23 are all /meet/.
const (
	MeetPagePrefix = "/meet/"
	JoinPagePrefix = "/join/"
)

// MeetingPath is a meeting's page; elsewhere: another service holds it.
func MeetingPath(token string, elsewhere bool) string {
	if elsewhere {
		return JoinPagePrefix + token
	}
	return MeetPagePrefix + token
}

// MeetingPageToken is the token in the address of a meeting's page.
func MeetingPageToken(path string) (string, bool) {
	if token, ok := strings.CutPrefix(path, JoinPagePrefix); ok {
		return token, true
	}
	return strings.CutPrefix(path, MeetPagePrefix)
}

// BookingMeetingPath is the page of a booking's meeting (b.Meeting set).
func BookingMeetingPath(b store.ApptBooking) string {
	return MeetingPath(*b.Meeting, b.PlugnmeetConnectionID != nil || b.BigbluebuttonConnectionID != nil ||
		b.JitsiConnectionID != nil || b.ConferenceProvider != nil)
}

// MeetingNew in Event.TalkMeeting asks the web's event routes to make a
// meeting for the event being saved.
const MeetingNew = "new"

// MeetingPlugNmeetNew asks for a plugNmeet meeting on the configured
// account. As with MeetingNew only the opaque token goes in the event.
const MeetingPlugNmeetNew = "new-plugnmeet"

// MeetingConferenceNew prefixes a web selection. Only a token is saved.
const MeetingConferenceNew = "new:"

// MeetingEdit describes the stored event that would own a meeting.
// Recurring includes calendars whose dates are listed without an RRULE.
type MeetingEdit struct {
	Token, ETag  string
	BookingTitle string
	Recurring    bool
	Detached     bool
	// Start and End are the stored times of what the edit changes (the
	// event, or the occurrence opened), when its caller asked for them.
	Start, End time.Time
}

// MeetingForEdit checks the version and calendar rights before a room is
// allocated. The returned ETag pins the subsequent edit to this decision.
func (s *Service) MeetingForEdit(ctx context.Context, u User, coll Collection, uri, etag string) (MeetingEdit, error) {
	if coll.Access < AccessWrite || coll.Kind == KindSubscription {
		return MeetingEdit{}, ErrForbidden
	}
	stored, obj, err := s.load(ctx, u, coll, uri, etag)
	if err != nil {
		return MeetingEdit{}, err
	}
	master := obj.master
	if master == nil {
		// An invitation containing only overrides has no series master
		// for the meeting lifecycle hook to follow. Read the same
		// component as GetEvent to preserve its existing properties.
		master = obj.overrides[0]
	}
	if !coll.Owned {
		switch strings.ToUpper(text(master, ical.PropClass)) {
		case "PRIVATE", "CONFIDENTIAL":
			return MeetingEdit{}, ErrForbidden
		}
	}
	title, err := s.bookingTitle(ctx, coll, stored)
	if err != nil {
		return MeetingEdit{}, err
	}
	return MeetingEdit{
		BookingTitle: title,
		Token:        text(master, PropTalkMeeting), ETag: stored.ETag, Detached: obj.master == nil,
		Recurring: len(obj.overrides) > 0 || master.Props.Get(ical.PropRecurrenceRule) != nil ||
			master.Props.Get(ical.PropRecurrenceDates) != nil,
	}, nil
}

// PlugNmeetLine identifies the selected meeting service without exposing a provider URL.
func PlugNmeetLine(link string) string { return "Join via plugNmeet " + link }

// ConferenceLine uses a fixed service label. Only the Hearth invitation
// belongs in the event and booking confirmation.
func ConferenceLine(provider, link string) string {
	switch provider {
	case "google_meet":
		return "Join via Google Meet " + link
	case "zoom":
		return "Join via Zoom " + link
	case "teams":
		return "Join via Microsoft Teams " + link
	case "webex":
		return "Join via Webex " + link
	case "bigbluebutton":
		return "Join via BigBlueButton " + link
	case "jitsi":
		return "Join via Jitsi Meet " + link
	}
	return "Join the meeting " + link
}

// MeetingLine is the description's line with a meeting's link.
func MeetingLine(link string) string { return "Join the Talk meeting: " + link }

// MeetingOf reads a stored event's meeting token (its series' or one
// event's, not an override's) and whether the event is cancelled as a
// whole. One substring test for every event without a meeting.
func MeetingOf(data string) (token string, cancelled bool) {
	if !strings.Contains(data, PropTalkMeeting) {
		return "", false
	}
	cal, err := ParseICS([]byte(data))
	if err != nil {
		return "", false
	}
	for _, c := range cal.Children {
		if c.Name != ical.CompEvent || c.Props.Get(ical.PropRecurrenceID) != nil {
			continue
		}
		return text(c, PropTalkMeeting), strings.EqualFold(text(c, ical.PropStatus), "CANCELLED")
	}
	return "", false
}

// EventZone is the time zone a stored event starts in (its series' or one
// event's, not an override's); nil when it names none.
func EventZone(data string) *time.Location {
	cal, err := ParseICS([]byte(data))
	if err != nil {
		return nil
	}
	for _, c := range cal.Children {
		if c.Name != ical.CompEvent || c.Props.Get(ical.PropRecurrenceID) != nil {
			continue
		}
		if p := c.Props.Get(ical.PropDateTimeStart); p != nil {
			return LoadZone(p.Params.Get(ical.PropTimezoneID))
		}
	}
	return nil
}

// WithMeetingLink is the event naming its new meeting: the token, and the
// link where invitations show it (the location and address when they are
// empty, and a line of the description), and after the link's line the
// meeting's other ways in (dial, its dial-in line; "" for none).
func WithMeetingLink(e Event, token, link, dial string) Event {
	selection := e.TalkMeeting
	e.TalkMeeting = token
	e.issuedMeeting = &token
	if e.URL == "" {
		e.URL = link
	}
	if strings.TrimSpace(e.Location) == "" {
		e.Location = link
	}
	if !strings.Contains(e.Description, link) {
		line := MeetingLine(link)
		if selection == MeetingPlugNmeetNew {
			line = PlugNmeetLine(link)
		} else if choice, ok := strings.CutPrefix(selection, MeetingConferenceNew); ok {
			provider, _, _ := strings.Cut(choice, ":")
			line = ConferenceLine(provider, link)
		}
		if dial != "" {
			line += "\n" + dial
		}
		if d := strings.TrimRight(e.Description, "\n "); d != "" {
			e.Description = d + "\n\n" + line
		} else {
			e.Description = line
		}
	}
	return e
}

// WithoutMeetingLink takes a meeting's link out of the event again (the
// switch turned off): the token, the description's line, and the
// location and address where they are the link itself, and the dial-in
// line (dial, "" for none). What the person wrote around them stays.
func WithoutMeetingLink(e Event, link, dial string) Event {
	e.TalkMeeting = ""
	e.issuedMeeting = nil
	if e.URL == link {
		e.URL = ""
	}
	if strings.TrimSpace(e.Location) == link {
		e.Location = ""
	}
	for _, line := range []string{MeetingLine(link), PlugNmeetLine(link), dial,
		ConferenceLine("google_meet", link), ConferenceLine("zoom", link),
		ConferenceLine("teams", link), ConferenceLine("webex", link), ConferenceLine("bigbluebutton", link),
		ConferenceLine("jitsi", link)} {
		if line != "" && strings.Contains(e.Description, line) {
			d := strings.Replace(e.Description, line, "", 1)
			e.Description = strings.TrimSpace(strings.ReplaceAll(d, "\n\n\n", "\n\n"))
		}
	}
	return e
}
