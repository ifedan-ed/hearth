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
	"strings"
	"time"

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
	Phone                    string
	Manage, Move             string
	Booked, Moved, Cancelled bool
	// ByOwner: the owner cancelled. None of the kinds set: a reminder.
	ByOwner bool
}

// letter is the booker's mail: what happened as the heading, when,
// where and the meeting link as facts, and the button to change or
// cancel (or, once cancelled, a link to book another time).
func (m bookerMail) letter(site string) mail.Letter {
	l := mail.Letter{Facts: []mail.Fact{{Label: "When", Value: m.When}}, Site: site,
		Why: "You booked this time with " + m.Owner + " on Hearth."}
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
	return l
}

// mailBooker writes and queues one mail to a booking's booker. seq is the
// event's SEQUENCE for the attached invitation or cancellation.
func (s *Service) mailBooker(ctx context.Context, o offer, b store.ApptBooking, token string, kind mailKind, seq int) {
	o = o.forBooking(b)
	if !s.mailOn() || mail.Placeholder(b.Email) {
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
	} else if b.PageID != nil && o.page.Active {
		m.Move = s.origin + "/p/book/" + o.page.Slug
	}
	msg, err := m.letter(s.origin).Message(b.Email)
	if err != nil {
		s.log.WarnContext(ctx, "booking mail not written", "err", err)
		return
	}
	if o.owner.Email != "" && !mail.Placeholder(o.owner.Email) {
		msg.ReplyTo = o.owner.Email
	}
	if kind != mailReminder {
		parts := s.ownerCopy(ctx, o, b, seq)
		// A plain attachment (no organiser) is also a visitor's copy.
		parts.Meeting = ""
		if o.rules.Callback {
			parts.Location = o.rules.Location
		}
		parts.Summary = b.Title + " with " + m.Owner
		var lines []string
		if l := s.meetingLink(b); l != "" && !m.Cancelled {
			lines = append(lines, bookingMeetingLine(b, l))
			if m.Phone != "" {
				lines[len(lines)-1] += "\n" + m.Phone
			}
		}
		if m.Manage != "" {
			lines = append(lines, "Change or cancel: "+m.Manage)
		}
		parts.Description = strings.Join(lines, "\n\n")
		parts.Method = "REQUEST"
		if m.Cancelled {
			parts.Method, parts.Cancelled = "CANCEL", true
			parts.URL, parts.Location = "", m.Location
		}
		if parts.OrganizerEmail == "" {
			// Without an organizer an invitation is not one: plain
			// iCalendar to save, no method.
			parts.Method = ""
			parts.Alarm = 0
		}
		msg.Calendar, msg.Method = parts.encode(s.now()), parts.Method
		if parts.Method == "" {
			msg.Calendar = nil
			msg.Attachments = append(msg.Attachments, mail.Attachment{Name: "booking.ics", Type: "text/calendar", Data: parts.encode(s.now())})
		}
	}
	q := queuedMail{Message: msg}
	if !m.Cancelled {
		q.Booking = &mailSlot{ID: b.ID, Start: b.StartsAt, End: b.EndsAt, Reminder: kind == mailReminder}
	}
	s.queueMail(ctx, q)
}
