package appointments

// The booker's mail: the confirmation (with the event attached as an
// invitation their calendar takes), a move, a cancellation and the
// reminder. Each carries the links to move or cancel, made again from
// the booking's identity (bookingToken), so a reminder sent weeks later
// still has them. Times are in the booker's zone.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	htmltemplate "html/template"
	"strings"
	texttemplate "text/template"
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
	out := s.Format("Monday 2 January 2006, 15:04")
	if e.YearDay() == s.YearDay() && e.Year() == s.Year() {
		out += " to " + e.Format("15:04")
	} else {
		out += " to " + e.Format("Monday 2 January 2006, 15:04")
	}
	name := zone.String()
	if name == "Local" {
		name = "UTC"
	}
	return out + " (" + name + ")"
}

// bookerMail is what the templates show.
type bookerMail struct {
	Kind                     mailKind
	Title, Owner, When       string
	Location, Link           string
	Manage, Move             string
	Booked, Moved, Cancelled bool
	ByOwner, Reminder        bool
}

var bookerText = texttemplate.Must(texttemplate.New("t").Parse(`{{if .Booked}}You booked "{{.Title}}" with {{.Owner}}.
{{else if .Moved}}"{{.Title}}" with {{.Owner}} has moved.
{{else if .Cancelled}}{{if .ByOwner}}{{.Owner}} cancelled "{{.Title}}".{{else}}You cancelled "{{.Title}}" with {{.Owner}}.{{end}}
{{else}}Reminder: "{{.Title}}" with {{.Owner}}.
{{end}}
When: {{.When}}
{{if .Location}}Where: {{.Location}}
{{end}}{{if .Link}}Join: {{.Link}}
{{end}}{{if .Manage}}
Change or cancel: {{.Manage}}
{{end}}{{if .Move}}
Book another time: {{.Move}}
{{end}}
--
Sent by Hearth
`))

var bookerHTML = htmltemplate.Must(htmltemplate.New("h").Parse(`<!doctype html>
<html><body style="font-family:system-ui,sans-serif;color:#1f1b16;line-height:1.5">
<p>{{if .Booked}}You booked <b>{{.Title}}</b> with {{.Owner}}.{{else if .Moved}}<b>{{.Title}}</b> with {{.Owner}} has moved.{{else if .Cancelled}}{{if .ByOwner}}{{.Owner}} cancelled <b>{{.Title}}</b>.{{else}}You cancelled <b>{{.Title}}</b> with {{.Owner}}.{{end}}{{else}}Reminder: <b>{{.Title}}</b> with {{.Owner}}.{{end}}</p>
<table style="border-collapse:collapse">
<tr><td style="color:#6d655b;padding:2px 12px 2px 0">When</td><td>{{.When}}</td></tr>
{{if .Location}}<tr><td style="color:#6d655b;padding:2px 12px 2px 0">Where</td><td>{{.Location}}</td></tr>{{end}}
{{if .Link}}<tr><td style="color:#6d655b;padding:2px 12px 2px 0">Join</td><td><a href="{{.Link}}">{{.Link}}</a></td></tr>{{end}}
</table>
{{if .Manage}}<p><a href="{{.Manage}}" style="display:inline-block;border:1px solid #0070ad;color:#0070ad;padding:8px 14px;border-radius:7px;text-decoration:none">Change or cancel</a></p>{{end}}
{{if .Move}}<p><a href="{{.Move}}">Book another time</a></p>{{end}}
<p style="color:#6d655b;font-size:13px">Sent by Hearth</p>
</body></html>
`))

// mailBooker writes and queues one mail to a booking's booker. seq is the
// event's SEQUENCE for the attached invitation or cancellation.
func (s *Service) mailBooker(ctx context.Context, o offer, b store.ApptBooking, token string, kind mailKind, seq int) {
	if !s.mailOn() || mail.Placeholder(b.Email) {
		return
	}
	if token == "" {
		token = s.bookingToken(b.EventUid)
	}
	m := bookerMail{Kind: kind, Title: b.Title, Owner: ownerName(o.owner), When: whenText(b.StartsAt, b.EndsAt, pim.LoadZone(b.Zone)),
		Location: o.rules.Location, Link: s.joinLink(o, b), Booked: kind == mailBooked, Moved: kind == mailMoved,
		Cancelled: kind == mailCancelled || kind == mailCancelledByOwner, ByOwner: kind == mailCancelledByOwner, Reminder: kind == mailReminder}
	if m.Cancelled {
		// The booking's meeting ended with it: no link to join.
		m.Link = o.rules.Link
	}
	if !m.Cancelled {
		m.Manage = s.origin + "/p/booking/" + token
	} else if b.PageID != nil && o.page.Active {
		m.Move = s.origin + "/p/book/" + o.page.Slug
	}
	var t, h bytes.Buffer
	if err := bookerText.Execute(&t, m); err != nil {
		s.log.WarnContext(ctx, "booking mail not written", "err", err)
		return
	}
	if err := bookerHTML.Execute(&h, m); err != nil {
		s.log.WarnContext(ctx, "booking mail not written", "err", err)
		return
	}
	subject := map[mailKind]string{mailBooked: "Booked: ", mailMoved: "Moved: ", mailCancelled: "Cancelled: ",
		mailCancelledByOwner: "Cancelled: ", mailReminder: "Reminder: "}[kind] + b.Title + " with " + m.Owner
	msg := mail.Message{To: b.Email, Subject: subject, Text: t.String(), HTML: h.String()}
	if o.owner.Email != "" && !mail.Placeholder(o.owner.Email) {
		msg.ReplyTo = o.owner.Email
	}
	if kind != mailReminder {
		parts := s.ownerCopy(o, b, seq)
		parts.Summary = b.Title + " with " + m.Owner
		var lines []string
		if l := s.meetingLink(b); l != "" && !m.Cancelled {
			lines = append(lines, pim.MeetingLine(l))
		}
		if m.Manage != "" {
			lines = append(lines, "Change or cancel: "+m.Manage)
		}
		parts.Description = strings.Join(lines, "\n\n")
		parts.Method = "REQUEST"
		if m.Cancelled {
			parts.Method, parts.Cancelled = "CANCEL", true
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
			msg.Attachments = []mail.Attachment{{Name: "booking.ics", Type: "text/calendar", Data: parts.encode(s.now())}}
		}
	}
	s.queueMail(ctx, msg)
}
