package appointments

// The booker's mail: the confirmation (with the event attached as an
// invitation their calendar takes), a move, a cancellation and the
// reminder. Each carries the links to move or cancel, made again from
// the booking's identity (bookingToken), so a reminder sent weeks later
// still has them. Times are in the booker's zone.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/db/store"
	"hearth/internal/mail"
	"hearth/internal/pim"
)

type mailKind int

const (
	mailBooked mailKind = iota
	mailMoved
	mailCancelled
	mailCancelledByOwner
	mailReminder
)

// bookingToken is the secret in a booking's links: an HMAC of its event
// UID under the server's key, so it can be written into any later mail;
// the database keeps only its SHA-256 for finding the booking.
func (s *Service) bookingToken(uid string) string {
	m := hmac.New(sha256.New, s.linkKey)
	m.Write([]byte(uid))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:24])
}

// whenText says when, in words, in zone (nil: UTC): "Tuesday 1 December
// 2026, 09:00 to 09:30 (Africa/Lagos)".
func whenText(start, end time.Time, zone *time.Location) string {
	if zone == nil {
		zone = time.UTC
	}
	s, e := start.In(zone), end.In(zone)
	_, first := s.Zone()
	_, last := e.Zone()
	clock := "15:04"
	if first != last || repeatedClock(s) || repeatedClock(e) {
		clock += " UTC-07:00"
	}
	const date = "Monday 2 January 2006, "
	out := s.Format(date + clock)
	if e.YearDay() == s.YearDay() && e.Year() == s.Year() {
		out += " to " + e.Format(clock)
	} else {
		out += " to " + e.Format(date+clock)
	}
	name := zone.String()
	if name == "Local" {
		name = "UTC"
	}
	return out + " (" + name + ")"
}

// bookerMail is what a booker's mail says (letter).
type bookerMail struct {
	Title, Owner, When string
	Location, Link     string
	// Phone: how to join the booking's meeting by phone (Talk's dial-in
	// line), "" for none.
	Phone        string
	Manage, Move string
	// Calendars are links that add the booking to a web calendar
	// (webcal.go).
	Calendars                []mail.Link
	Booked, Moved, Cancelled bool
	// ByOwner: the owner cancelled. None of the kinds set: a reminder.
	ByOwner bool
}

// letter is the booker's mail: what happened as the heading, when,
// where and the meeting link as facts, and the button to change or
// cancel (or, once cancelled, a link to book another time).
func (m bookerMail) letter(site string) mail.Letter {
	l := mail.Letter{Facts: []mail.Fact{{Label: "When", Value: m.When}}, Site: site,
		Why: "You booked this time with " + m.Owner + " on Hearth Suite."}
	if m.Location != "" {
		l.Facts = append(l.Facts, mail.Fact{Label: "Where", Value: m.Location})
	}
	if m.Link != "" {
		l.Facts = append(l.Facts, mail.Fact{Label: "Join", Value: m.Link, URL: m.Link})
	}
	if m.Phone != "" {
		l.Facts = append(l.Facts, mail.Fact{Label: "By phone", Value: strings.TrimPrefix(m.Phone, "Join by phone: ")})
	}
	with := m.Title + " with " + m.Owner
	switch {
	case m.Booked:
		l.Subject, l.Heading = "Booked: "+with, "You booked "+with
	case m.Moved:
		l.Subject, l.Heading = "Moved: "+with, with+" has moved"
	case m.Cancelled && m.ByOwner:
		l.Subject, l.Heading = "Cancelled: "+with, m.Owner+" cancelled "+m.Title
	case m.Cancelled:
		l.Subject, l.Heading = "Cancelled: "+with, "You cancelled "+with
	default:
		l.Subject, l.Heading = "Reminder: "+with, with
		l.Lead = "A reminder of your booking."
	}
	if m.Manage != "" {
		l.Button, l.URL = "Change or cancel", m.Manage
	}
	if m.Move != "" {
		l.Button, l.URL = "Book another time", m.Move
	}
	l.Links = m.Calendars
	return l
}

// render builds the visitor's message without reading Calendar or
// queueing a job. Only public invitation fields belong in its attachment.
func (m bookerMail) render(site string, b store.ApptBooking, event eventParts, closed bool, now time.Time) (mail.Message, error) {
	if closed {
		m.Link, m.Phone = "", ""
	}
	if m.Booked || m.Moved {
		// The two most people keep; the booking's page has the others.
		for _, c := range calendarLinks(b.Title+" with "+m.Owner, m.Location, m.Link, m.Phone, b.StartsAt, b.EndsAt)[:2] {
			m.Calendars = append(m.Calendars, mail.Link{Text: "Add to " + c.Label, URL: c.URL})
		}
	}
	letter := m.letter(site)
	if closed {
		letter.Lead = "The video invitation is closed. Contact the organiser about this booking."
		letter.Button = "View or cancel"
	}
	msg, err := letter.Message(b.Email)
	if err != nil {
		return mail.Message{}, err
	}
	msg.ReplyTo = event.OrganizerEmail
	if !m.Booked && !m.Moved && !m.Cancelled {
		return msg, nil // reminder
	}
	parts := eventParts{UID: b.EventUid, Start: b.StartsAt, End: b.EndsAt, Zone: event.Zone, Sequence: event.Sequence,
		Summary: b.Title + " with " + m.Owner, Location: m.Location, URL: m.Link, Method: "REQUEST",
		OrganizerEmail: event.OrganizerEmail, OrganizerName: m.Owner,
		AttendeeEmail: b.Email, AttendeeName: b.Name, PartStat: "ACCEPTED"}
	var lines []string
	switch {
	case closed:
		lines = append(lines, letter.Lead)
	case m.Cancelled:
		parts.Method, parts.Cancelled = "CANCEL", true
	case b.Meeting != nil && m.Link != "":
		if parts.Location == "" {
			parts.Location = m.Link
		}
		lines = append(lines, bookingMeetingLine(b, m.Link))
		if m.Phone != "" {
			lines[len(lines)-1] += "\n" + m.Phone
		}
	case m.Link != "":
		parts.Location = whereText(Rules{Location: m.Location, Link: m.Link})
	}
	if m.Manage != "" {
		lines = append(lines, letter.Button+": "+m.Manage)
	}
	parts.Description = strings.Join(lines, "\n\n")
	if parts.OrganizerEmail == "" {
		parts.Method = ""
		msg.Attachments = append(msg.Attachments, mail.Attachment{Name: "booking.ics", Type: "text/calendar", Data: parts.encode(now)})
	} else {
		msg.Calendar, msg.Method = parts.encode(now), parts.Method
	}
	return msg, nil
}

// Recover only the scheduling metadata from the queued visitor copy.
// Older jobs use this same calendar, including an organiser's higher
// SEQUENCE. Never copy a description, old dial-in, location or answer.
func queuedInvitation(msg mail.Message, uid string) (eventParts, error) {
	raw := msg.Calendar
	if len(raw) == 0 {
		for _, a := range msg.Attachments {
			if a.Name == "booking.ics" {
				raw = a.Data
				break
			}
		}
	}
	cal, err := pim.ParseICS(raw)
	if err != nil {
		return eventParts{}, err
	}
	for _, c := range cal.Children {
		if c.Name != ical.CompEvent {
			continue
		}
		id := c.Props.Get(ical.PropUID)
		if id == nil || id.Value != uid {
			continue
		}
		var e eventParts
		if p := c.Props.Get(ical.PropSequence); p != nil {
			e.Sequence, err = strconv.Atoi(p.Value)
			if err != nil {
				return eventParts{}, err
			}
		}
		if p := c.Props.Get(ical.PropDateTimeStart); p != nil {
			e.Zone = p.Params.Get(ical.ParamTimezoneID)
		}
		if p := c.Props.Get(ical.PropOrganizer); p != nil {
			e.OrganizerEmail = strings.TrimPrefix(p.Value, "mailto:")
			e.OrganizerName = p.Params.Get(ical.ParamCommonName)
		}
		return e, nil
	}
	return eventParts{}, errors.New("booking invitation does not match the queued reservation")
}

// Rebuild once at delivery, including on retries after a mail outage.
func (s *Service) closedMeetingMessage(ctx context.Context, b store.ApptBooking, original mail.Message, reminder bool) (mail.Message, error) {
	m := bookerMail{Title: b.Title, When: whenText(b.StartsAt, b.EndsAt, pim.LoadZone(b.Zone)),
		Manage: s.origin + "/p/booking/" + s.bookingToken(b.EventUid)}
	if b.BookedLocation != nil {
		m.Location = *b.BookedLocation
	}
	var event eventParts
	if !reminder {
		var err error
		event, err = queuedInvitation(original, b.EventUid)
		if err != nil {
			return mail.Message{}, err
		}
		m.Owner = event.OrganizerName
		m.Moved = b.CalendarMoveRevision > 0 || event.Sequence > 0
		m.Booked = !m.Moved
	}
	if m.Owner == "" {
		owner, err := s.pim.UserByID(ctx, b.OwnerID)
		if err != nil {
			return mail.Message{}, err
		}
		m.Owner = ownerName(owner)
	}
	msg, err := m.render(s.origin, b, event, true, s.now())
	msg.ReplyTo = original.ReplyTo
	return msg, err
}

// mailBooker writes and queues one mail to a booking's booker. seq is the
// event's SEQUENCE for the attached invitation or cancellation.
func (s *Service) mailBooker(ctx context.Context, o offer, b store.ApptBooking, token string, kind mailKind, seq int) {
	o = o.forBooking(b)
	if !s.mailOn() || mail.Placeholder(b.Email) {
		return
	}
	// Cancelling always works; past the address's limit only its mail is
	// left out, as the page the visitor pressed the button on says it.
	if kind == mailCancelled && !s.addressAllowed(ctx, b.Email) {
		return
	}
	if token == "" {
		token = s.bookingToken(b.EventUid)
	}
	m := bookerMail{Title: b.Title, Owner: ownerName(o.owner), When: whenText(b.StartsAt, b.EndsAt, pim.LoadZone(b.Zone)),
		Location: o.rules.Location, Link: s.joinLink(o, b), Booked: kind == mailBooked, Moved: kind == mailMoved,
		Cancelled: kind == mailCancelled || kind == mailCancelledByOwner, ByOwner: kind == mailCancelledByOwner}
	if !m.Cancelled {
		m.Phone = s.meetingDial(ctx, b)
	}
	if m.Cancelled {
		// The booking's meeting ended with it: no link to join.
		m.Link = ""
	}
	if !m.Cancelled {
		m.Manage = s.origin + "/p/booking/" + token
	} else if b.PageID != nil && o.page.Active && o.page.CalendarID != nil {
		m.Move = s.origin + "/p/book/" + o.page.Slug
	}
	event := eventParts{Zone: o.rules.Zone, Sequence: seq}
	if o.owner.Email != "" && !mail.Placeholder(o.owner.Email) {
		event.OrganizerEmail = o.owner.Email
	}
	msg, err := m.render(s.origin, b, event, false, s.now())
	if err != nil {
		s.log.WarnContext(ctx, "booking mail not written", "err", err)
		return
	}
	q := queuedMail{Message: msg, BookingID: b.ID}
	if !m.Cancelled {
		q.Booking = &mailSlot{ID: b.ID, Start: b.StartsAt, End: b.EndsAt, Reminder: kind == mailReminder, Revision: &b.CalendarMoveRevision}
	}
	s.queueMail(ctx, q)
}
