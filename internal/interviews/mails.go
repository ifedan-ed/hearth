package interviews

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/mail"
	"hearth/internal/publink"
)

// The mail with a person's own link. It has the day and the link, never the
// times: those are on the page, which is always as the timetable is.

const kindMail = "interviews.mail"

// queued names the mail; it is written when it goes, from what is stored
// then.
type queued struct {
	Person int64  `json:"person"`
	LinkNo int32  `json:"linkNo"`
	Email  string `json:"email"`
}

// Register gives the scheduler this package's kinds.
func (s *Service) Register() {
	s.d.Jobs.Register(jobs.Kind{Name: kindMail, Handler: s.sendLink, MaxAttempts: 6, OnFail: s.notSent})
	s.d.Jobs.Register(jobs.Kind{Name: kindDates, Handler: s.sendDate, MaxAttempts: 6, OnFail: s.dateNotSent})
}

// Sent is what sending came to.
type Sent struct {
	Sent int `json:"sent"`
	// Limited are the people whose address has had its mails for today.
	Limited []string `json:"limited"`
	// NoAddress are the people without one: their link is given by hand.
	NoAddress []string `json:"noAddress"`
	Day       Day      `json:"day"`
}

// Send mails people their links: everybody who has not had theirs, or one
// person again.
func (s *Service) Send(ctx context.Context, owner, id, person int64) (Sent, error) {
	if !s.mailOn() {
		return Sent{}, errMailOff
	}
	out := Sent{Limited: []string{}, NoAddress: []string{}}
	var mailed []store.InterviewPerson
	day, err := s.change(ctx, owner, id, func(q *store.Queries, w whole) error {
		if len(w.clashes()) > 0 {
			return ErrClashes
		}
		if len(w.places) == 0 {
			return ErrNoPlaces
		}
		found := false
		for _, p := range w.people {
			if (person != 0 && p.ID != person) || p.Out || (person == 0 && p.SentAt != nil && !p.Undelivered) {
				continue
			}
			found = true
			if p.Email == "" {
				out.NoAddress = append(out.NoAddress, p.Name)
				continue
			}
			if !s.mayMail(ctx, p.Email) {
				out.Limited = append(out.Limited, p.Name)
				continue
			}
			now := s.d.Now()
			if err := q.InterviewPersonSent(ctx, store.InterviewPersonSentParams{ID: p.ID, SentAt: &now}); err != nil {
				return err
			}
			mailed = append(mailed, p)
		}
		if !found {
			return ErrNothingNew
		}
		return nil
	})
	if err != nil {
		return Sent{}, err
	}
	// They are marked as sent, so the mails are queued even when the page
	// was closed meanwhile; one that cannot be is noted as not delivered,
	// and sending to all sends it again.
	kept := context.WithoutCancel(ctx)
	for _, p := range mailed {
		m := queued{Person: p.ID, LinkNo: p.LinkNo, Email: p.Email}
		if _, qerr := s.d.Jobs.Enqueue(kept, kindMail, "", m, s.d.Now()); qerr != nil {
			s.d.Log.WarnContext(ctx, "interviews: a mail with a link was not queued", "err", qerr)
			s.undelivered(kept, m)
			err = qerr
			continue
		}
		out.Sent++
	}
	if err != nil {
		return Sent{}, err
	}
	out.Day = day
	return out, nil
}

// mayMail counts a mail to an address with those of booking pages. A
// counter that cannot answer lets it go.
func (s *Service) mayMail(ctx context.Context, address string) bool {
	if s.d.AddressLimit == nil {
		return true
	}
	ok, err := s.d.AddressLimit.Allow(ctx, publink.AddressKey(address))
	if err != nil {
		s.d.Log.WarnContext(ctx, "interviews: mail limit not checked", "err", err)
		return true
	}
	return ok
}

func (s *Service) sendLink(ctx context.Context, payload json.RawMessage) error {
	var m queued
	if err := json.Unmarshal(payload, &m); err != nil {
		return jobs.Permanent(err)
	}
	p, err := s.q.InterviewPerson(ctx, m.Person)
	if db.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if p.LinkNo != m.LinkNo || p.Email != m.Email || p.Out {
		return nil
	}
	r, err := s.byLink(ctx, s.token(p))
	if errors.Is(err, ErrClosed) || errors.Is(err, ErrLink) {
		return nil
	}
	if err != nil {
		return err
	}
	msg, err := s.letter(r).Message(p.Email)
	if err != nil {
		return jobs.Permanent(err)
	}
	if owner, err := s.q.GetUser(ctx, r.InterviewDay.OwnerID); err == nil && owner.Email != nil && !mail.Placeholder(*owner.Email) {
		msg.ReplyTo = *owner.Email
	}
	return s.d.Mailer.Send(ctx, msg)
}

func (s *Service) letter(r store.InterviewByLinkRow) mail.Letter {
	return mail.Letter{
		Subject: "Your interview day: " + r.InterviewDay.Title,
		Heading: r.InterviewDay.Title,
		Lead:    "Your timetable and your video interviews are on one page. The link is yours alone.",
		Button:  "Open your timetable", URL: s.link(r.InterviewPerson),
		Facts: []mail.Fact{{Label: "Day", Value: r.InterviewDay.HeldOn.Time.Format("Monday 2 January 2006")}, {Label: "Organised by", Value: r.Organiser}},
		Why:   r.Organiser + " put you on this interview day.",
		Site:  s.d.Origin,
	}
}

// notSent marks somebody whose mail went nowhere, so the organiser gives
// them their link another way.
func (s *Service) notSent(ctx context.Context, payload json.RawMessage, _ error) {
	var m queued
	if json.Unmarshal(payload, &m) == nil {
		s.undelivered(ctx, m)
	}
}

func (s *Service) undelivered(ctx context.Context, m queued) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.q.InterviewPersonUndelivered(ctx, store.InterviewPersonUndeliveredParams{ID: m.Person, LinkNo: m.LinkNo, Email: m.Email}); err != nil {
		s.d.Log.WarnContext(ctx, "interviews: undelivered mail not noted", "err", err)
	}
}
