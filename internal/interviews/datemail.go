package interviews

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
	"hearth/internal/mail"
	"hearth/internal/pim"
)

// The mails about an applicant's date (dates.go): the invitation to choose
// one, and what became of it, with an entry for their calendar. The entry is
// the whole day: its times are on the page of the day, once there is a
// timetable.

const kindDates = "interviews.dates"

// What such a mail says.
const (
	mailInvite    = "invite"
	mailChosen    = "chosen"
	mailChanged   = "changed"
	mailPlaced    = "placed"
	mailCancelled = "cancelled"
)

var errMailOff = fault.New(503, "mail_off", "This server sends no mail. Copy the links instead")

// dateMail names the mail; it is written when it goes. One about a date that
// was changed again since (rev) does not go: a later one does.
type dateMail struct {
	Applicant int64  `json:"applicant"`
	LinkNo    int32  `json:"linkNo"`
	Email     string `json:"email"`
	Kind      string `json:"kind"`
	Rev       int32  `json:"rev"`
	// On is the day it is about, Was the one they had before (YYYY-MM-DD).
	On  string `json:"on,omitempty"`
	Was string `json:"was,omitempty"`
}

func (s *Service) sendDate(ctx context.Context, payload json.RawMessage) error {
	var m dateMail
	if err := json.Unmarshal(payload, &m); err != nil {
		return jobs.Permanent(err)
	}
	r, err := s.byDatesLink(ctx, s.datesToken(store.InterviewApplicant{ID: m.Applicant, LinkNo: m.LinkNo}))
	if errors.Is(err, ErrLink) || errors.Is(err, ErrClosed) {
		return nil
	}
	if err != nil {
		return err
	}
	a := r.InterviewApplicant
	if a.Email != m.Email || m.Kind != mailInvite && a.Rev != m.Rev || m.Kind == mailInvite && a.Declined {
		return nil
	}
	msg, err := s.dateLetter(r, m).Message(a.Email)
	if err != nil {
		return jobs.Permanent(err)
	}
	if owner, err := s.q.GetUser(ctx, r.InterviewSeason.OwnerID); err == nil && owner.Email != nil && !mail.Placeholder(*owner.Email) {
		msg.ReplyTo = *owner.Email
	}
	if m.Kind != mailInvite {
		if msg.Calendar, msg.Method, err = s.dateEntry(r, m, msg.ReplyTo); err != nil {
			return jobs.Permanent(err)
		}
	}
	return s.d.Mailer.Send(ctx, msg)
}

func (s *Service) dateLetter(r store.InterviewListedByLinkRow, m dateMail) mail.Letter {
	title := r.InterviewSeason.Title
	l := mail.Letter{Heading: title, Button: "See or change your date", URL: s.datesLink(r.InterviewApplicant),
		Why: r.Organiser + " invited you to interviews.", Site: s.d.Origin}
	on := longDate(m.On)
	switch m.Kind {
	case mailInvite:
		l.Subject, l.Button = "Choose your interview date: "+title, "Choose your date"
		l.Lead = "Choose the day of your interviews on your own page. The link is yours alone."
	case mailChosen:
		l.Subject, l.Lead = "Your interview date: "+on, "Your interviews are on "+on+"."
	case mailChanged:
		l.Subject, l.Lead = "Your new interview date: "+on, "Your interviews are on another day now."
	case mailPlaced:
		l.Subject, l.Lead = "You have a place: "+on, "A place became free on the day you waited for, and it is yours."
	case mailCancelled:
		l.Subject, l.Lead = "Interview date cancelled: "+on, "You no longer have a place on this day."
	}
	if on != "" {
		l.Facts = append(l.Facts, mail.Fact{Label: "Day", Value: on})
	}
	if m.Was != "" {
		l.Facts = append(l.Facts, mail.Fact{Label: "Before", Value: longDate(m.Was)})
	}
	l.Facts = append(l.Facts, mail.Fact{Label: "Organised by", Value: r.Organiser})
	return l
}

func longDate(day string) string {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return ""
	}
	return t.Format("Monday 2 January 2006")
}

// dateEntry is the calendar entry: one for each applicant, which every later
// mail moves or takes out. Without an address of the organiser it is only
// published, as an invitation needs somebody who invites.
func (s *Service) dateEntry(r store.InterviewListedByLinkRow, m dateMail, organiser string) ([]byte, string, error) {
	day, err := time.Parse(time.DateOnly, m.On)
	if err != nil {
		return nil, "", err
	}
	a := r.InterviewApplicant
	method, status := "REQUEST", "CONFIRMED"
	if m.Kind == mailCancelled {
		method, status = "CANCEL", "CANCELLED"
	}
	if organiser == "" {
		method = "PUBLISH"
	}
	ev := ical.NewComponent(ical.CompEvent)
	raw := func(c *ical.Component, name, v string) *ical.Prop {
		p := ical.NewProp(name)
		p.Value = v
		c.Props.Set(p)
		return p
	}
	host := s.d.Origin[strings.LastIndex(s.d.Origin, "/")+1:]
	raw(ev, ical.PropUID, fmt.Sprintf("interview-date-%d@%s", a.ID, host))
	raw(ev, ical.PropDateTimeStamp, s.d.Now().UTC().Format("20060102T150405Z"))
	raw(ev, ical.PropDateTimeStart, day.Format("20060102")).Params.Set(ical.ParamValue, "DATE")
	raw(ev, ical.PropDateTimeEnd, day.AddDate(0, 0, 1).Format("20060102")).Params.Set(ical.ParamValue, "DATE")
	// Their first date is revision 1; a calendar calls anything past 0 updated.
	raw(ev, ical.PropSequence, strconv.Itoa(max(0, int(m.Rev)-1)))
	raw(ev, ical.PropStatus, status)
	raw(ev, ical.PropURL, s.datesLink(a))
	ev.Props.SetText(ical.PropSummary, "Interviews: "+r.InterviewSeason.Title)
	if organiser != "" {
		raw(ev, ical.PropOrganizer, "mailto:"+organiser).Params.Set(ical.ParamCommonName, pim.CommonName(r.Organiser))
		to := raw(ev, ical.PropAttendee, "mailto:"+a.Email)
		to.Params.Set(ical.ParamCommonName, pim.CommonName(a.Name))
		to.Params.Set(ical.ParamParticipationStatus, "ACCEPTED")
	}
	cal := ical.NewCalendar()
	raw(cal.Component, ical.PropVersion, "2.0")
	raw(cal.Component, ical.PropProductID, "-//Hearth//Interviews//EN")
	raw(cal.Component, ical.PropMethod, method)
	cal.Children = append(cal.Children, ev)
	data, err := pim.EncodeICS(cal)
	return data, method, err
}

// mailDates queues the mails of a change once it is stored. An invitation was
// counted against its address already; another past what an address is mailed
// in a day is noted as not delivered.
func (s *Service) mailDates(ctx context.Context, h *held) {
	if !s.mailOn() {
		return
	}
	for _, m := range h.mails {
		if m.Kind != mailInvite && !s.mayMail(ctx, m.Email) {
			s.dateUndelivered(ctx, m)
		} else if _, err := s.d.Jobs.Enqueue(ctx, kindDates, "", m, s.d.Now()); err != nil {
			s.d.Log.WarnContext(ctx, "interviews: a mail about a date was not queued", "err", err)
			s.dateUndelivered(ctx, m)
		}
	}
}

// dateNotSent hears of a mail that went nowhere.
func (s *Service) dateNotSent(ctx context.Context, payload json.RawMessage, _ error) {
	var m dateMail
	if json.Unmarshal(payload, &m) == nil {
		s.dateUndelivered(ctx, m)
	}
}

func (s *Service) dateUndelivered(ctx context.Context, m dateMail) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.q.InterviewListedUndelivered(ctx, store.InterviewListedUndeliveredParams{ID: m.Applicant, LinkNo: m.LinkNo, Email: m.Email}); err != nil {
		s.d.Log.WarnContext(ctx, "interviews: undelivered mail not noted", "err", err)
	}
}
