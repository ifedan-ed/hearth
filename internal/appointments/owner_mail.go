package appointments

// What the owner hears when someone books, moves or cancels: a
// notification, and a mail with everything about the booking and the
// meeting's link, unless its page says not to mail (Rules.OwnerMailOff).

import (
	"context"
	"encoding/json"
	"fmt"

	"hearth/internal/db/store"
	"hearth/internal/mail"
)

// bookingsPath is the owner's list; linkBooking opens it at one booking,
// a cancelled one among the past ones.
const bookingsPath = "/appointments/bookings"

func linkBooking(b store.ApptBooking) string {
	path := bookingsPath
	if b.Status == "cancelled" {
		path += "/past"
	}
	return fmt.Sprintf("%s?booking=%d", path, b.ID)
}

// tellOwner notifies and mails the owner of what a booker did.
func (s *Service) tellOwner(ctx context.Context, o offer, b store.ApptBooking, kind mailKind) {
	when := whenText(b.StartsAt, b.EndsAt, o.owner.Zone)
	did := map[mailKind]string{mailBooked: "%s booked %s, %s", mailMoved: "%s moved %s to %s", mailCancelled: "%s cancelled %s, %s"}[kind]
	s.notify(ctx, o.owner.ID, fmt.Sprintf(did, b.Name, b.Title, when), linkBooking(b))
	if o.rules.OwnerMailOff || o.owner.Email == "" || !s.mailOn() {
		return
	}
	msg, err := s.ownerLetter(o.forBooking(b), b, kind, when).Message(o.owner.Email)
	if err != nil {
		s.log.WarnContext(ctx, "booking mail to its owner not written", "err", err)
		return
	}
	msg.ReplyTo = b.Email
	s.queueMail(ctx, queuedMail{Message: msg})
}

// ownerLetter is the owner's mail: who, when, where, the meeting's link
// and the answers, and a button to the booking.
func (s *Service) ownerLetter(o offer, b store.ApptBooking, kind mailKind, when string) mail.Letter {
	l := mail.Letter{Facts: []mail.Fact{{Label: "When", Value: when}, {Label: "Who", Value: b.Name + ", " + b.Email}}, Site: s.origin,
		Button: "Open booking", URL: s.origin + linkBooking(b),
		Why: "Someone used your booking page on Hearth Suite. You can turn these mails off on the booking page, under Email me about bookings."}
	what := b.Title + ", " + b.Name
	switch kind {
	case mailMoved:
		l.Subject, l.Heading = "Booking moved: "+what, b.Name+" moved "+b.Title
	case mailCancelled:
		l.Subject, l.Heading = "Booking cancelled: "+what, b.Name+" cancelled "+b.Title
	default:
		l.Subject, l.Heading = "New booking: "+what, b.Name+" booked "+b.Title
	}
	if o.rules.Location != "" && !o.rules.Callback && o.rules.callMe == "" {
		l.Facts = append(l.Facts, mail.Fact{Label: "Where", Value: o.rules.Location})
	}
	// A cancelled booking's meeting is closed: no link to join.
	if link := s.joinLink(o, b); link != "" && kind != mailCancelled {
		l.Facts = append(l.Facts, mail.Fact{Label: "Meeting link", Value: link, URL: link})
	}
	var answers []Answer
	_ = json.Unmarshal(b.Answers, &answers)
	for _, a := range answers {
		if a.Answer != "" {
			l.Facts = append(l.Facts, mail.Fact{Label: a.Question, Value: a.Answer})
		}
	}
	return l
}
