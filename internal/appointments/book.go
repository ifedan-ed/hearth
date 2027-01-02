package appointments

// Booking, moving and cancelling, and the free times a page offers.
//
// Two people booking the last free time at once: each booking takes the
// owner's lock (a transaction-scoped advisory lock, ApptLockOwner), checks
// the time is still free against the owner's calendars and the bookings
// table, and writes its row before letting go. The second to take the
// lock sees the first's row and is refused (ErrSlotTaken), so exactly one
// wins (TestLastSlotRace). The event in the calendar is written after the
// row is committed, outside the lock: a slow calendar write never holds
// other bookers up, and if it fails the row is taken back.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emersion/go-ical"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/mail"
	"hearth/internal/pim"
	"hearth/internal/pim/sched"
	"hearth/internal/plaintext"
	"hearth/internal/quota"
)

// Booking is one booking, as its owner and its booker see it.
type Booking struct {
	ID int64 `json:"id"`
	// PageID is the page it was made on; 0 when that page was deleted.
	PageID  int64     `json:"pageId"`
	Title   string    `json:"title"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Name    string    `json:"name"`
	Email   string    `json:"email"`
	Zone    string    `json:"zone"`
	Answers []Answer  `json:"answers"`
	// Status: booked or cancelled.
	Status     string `json:"status" enum:"booked,cancelled"`
	CalendarID int64  `json:"calendarId"`
	EventURI   string `json:"eventUri"`
	// JoinURL is where the meeting is held, as the booker was sent it:
	// the booking's own meeting (Talk, plugNmeet or a connected service,
	// through Hearth's /meet page) or the page's own video link. Empty
	// for a place or a phone call. Filled for the owner's list only.
	JoinURL string `json:"joinUrl,omitempty"`
	// JoinState says whether JoinURL can be offered to join by: only
	// when open. preparing: the service is still making the meeting;
	// failed: it refused to; uncertain: it may have made it; unavailable:
	// its account or server is not connected; ended: over, or the booking
	// was cancelled. An address the owner typed is open until
	// talk.MeetingGrace after the end, as Hearth's own are. Empty without
	// a JoinURL. Filled for the owner's list only.
	JoinState string `json:"joinState,omitempty" enum:"open,preparing,failed,uncertain,unavailable,ended"`
	// Provider is the service the meeting is made with, empty for Talk
	// and for an address the owner typed. Filled for the owner's list
	// only.
	Provider string `json:"provider,omitempty"`
	// Meeting is the token of the booking's meeting page (/meet/<token>)
	// while there is one: it outlives the meeting by some weeks. Empty
	// for an address the owner typed. Filled for the owner's list only.
	Meeting string `json:"meeting,omitempty"`
	// Location is the place booked, kept with the booking when the page
	// changes later. Filled for the owner's list only.
	Location string `json:"location,omitempty"`
	// MailRefused: the mail server refused Email for good, so the booker
	// was not told. Filled for the owner's list only.
	MailRefused bool `json:"mailRefused,omitempty"`
}

// Answer is a question asked and what the booker wrote.
type Answer struct {
	// Callback: the answer is the number the owner calls; CallMe: the one
	// the booker calls, as the page gave it when they booked.
	Callback bool   `json:"callback,omitempty"`
	CallMe   bool   `json:"callMe,omitempty"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

func bookingOf(r store.ApptBooking) Booking {
	b := Booking{ID: r.ID, Title: r.Title, Start: r.StartsAt, End: r.EndsAt, Name: r.Name, Email: r.Email, Zone: r.Zone,
		Status: r.Status, EventURI: r.EventUri, Answers: []Answer{}}
	if r.PageID != nil {
		b.PageID = *r.PageID
	}
	if r.CalendarID != nil {
		b.CalendarID = *r.CalendarID
	}
	_ = json.Unmarshal(r.Answers, &b.Answers)
	return b
}

// offer is a page as the public side reads it: the row, its rules and
// its owner.
type offer struct {
	page  store.ApptPage
	rules Rules
	owner pim.User
	// away: the owner's account is disabled.
	away bool
}

// bookable says whether the page takes bookings now.
func (o offer) bookable() bool { return o.page.Active && o.page.CalendarID != nil && !o.away }

func (s *Service) offerOf(ctx context.Context, r store.ApptPage) (offer, error) {
	o := offer{page: r}
	if err := json.Unmarshal(r.Rules, &o.rules); err != nil {
		return o, err
	}
	u, err := s.pim.UserByID(ctx, r.OwnerID)
	if err != nil {
		return o, err
	}
	o.owner = u
	if o.page.CalendarID, err = s.pageCalendar(ctx, u, r); err != nil {
		return o, err
	}
	here, err := s.q.TalkMeetingHostEnabled(ctx, r.OwnerID)
	o.away = !here
	return o, err
}

// pageCalendar is the calendar a page books into, nil when that was deleted
// or is no longer shared with its owner for writing: the page then takes
// no bookings.
func (s *Service) pageCalendar(ctx context.Context, owner pim.User, r store.ApptPage) (*int64, error) {
	if r.CalendarID == nil {
		return nil, nil
	}
	c, err := s.pim.Collection(ctx, owner, *r.CalendarID)
	if errors.Is(err, pim.ErrNotFound) || err == nil && !c.Writable {
		return nil, nil
	}
	return r.CalendarID, err
}

// offerBySlug reads a page by its public address.
func (s *Service) offerBySlug(ctx context.Context, slug string) (offer, error) {
	r, err := s.q.ApptPageBySlug(ctx, slug)
	if err != nil {
		return offer{}, notFound(err)
	}
	return s.offerOf(ctx, r)
}

// dayBounds is the start of from's day and the end of to's, in zone.
func dayBounds(from, to time.Time, zone string) (time.Time, time.Time) {
	loc := zoneOf(zone)
	a, b := from.In(loc), to.In(loc)
	return time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, loc), time.Date(b.Year(), b.Month(), b.Day()+1, 0, 0, 0, 0, loc)
}

// window gathers what Slots needs for start times in [from, to): the
// owner's busy time in the page's calendars and their bookings (with
// room for buffers and the meeting itself), and the page's bookings per
// day. except is a booking being moved, left out of both.
func (s *Service) window(ctx context.Context, q *store.Queries, o offer, length time.Duration, from, to time.Time, except *store.ApptBooking) (Window, error) {
	w := Window{Now: s.now(), Length: length, From: from, To: to, PerDay: map[string]int{}}
	since := from.Add(-time.Duration(o.rules.BufferBefore) * time.Minute)
	until := to.Add(length + time.Duration(o.rules.BufferAfter)*time.Minute)
	dayStart, dayEnd := dayBounds(from, to, o.rules.Zone)
	if dayStart.Before(since) {
		since = dayStart
	}
	if dayEnd.After(until) {
		until = dayEnd
	}
	exceptID, exceptUID := int64(0), ""
	if except != nil {
		exceptID, exceptUID = except.ID, except.EventUid
	}
	busy, err := s.pim.FreeBusyIn(ctx, q, o.owner, o.rules.BusyCalendars, since, until, exceptUID)
	if err != nil {
		return w, err
	}
	for _, b := range busy {
		w.Busy = append(w.Busy, Interval{b.Start, b.End})
	}
	booked, err := q.ApptBookedBetween(ctx, store.ApptBookedBetweenParams{OwnerID: o.owner.ID, ExceptID: exceptID, Since: since, Until: until})
	if err != nil {
		return w, err
	}
	for _, b := range booked {
		w.Busy = append(w.Busy, Interval{b.StartsAt, b.EndsAt})
		if b.PageID != nil && *b.PageID == o.page.ID {
			w.PerDay[localDate(b.StartsAt, o.rules.Zone)]++
		}
	}
	return w, nil
}

// slots are a page's free start times for a meeting of minutes, in
// [from, to): the calendar asks for a month at a time, never for the
// whole horizon.
func (s *Service) slots(ctx context.Context, o offer, minutes int, from, to time.Time, except *store.ApptBooking) ([]time.Time, error) {
	now := s.now()
	if from.Before(now) {
		from = now
	}
	if end := o.rules.horizonEnd(now, zoneOf(o.rules.Zone)); to.After(end) {
		to = end
	}
	if !from.Before(to) {
		return nil, nil
	}
	w, err := s.window(ctx, s.q, o, time.Duration(minutes)*time.Minute, from, to, except)
	if err != nil {
		return nil, err
	}
	return o.rules.Slots(w), nil
}

// startFree says whether one start time is offered. A time outside the
// page's horizon is refused before the owner's calendars are read, as
// slots does for the calendar.
func (s *Service) startFree(ctx context.Context, q *store.Queries, o offer, length time.Duration, start time.Time, except *store.ApptBooking) (bool, error) {
	now := s.now()
	if start.Before(now) || !start.Before(o.rules.horizonEnd(now, zoneOf(o.rules.Zone))) {
		return false, nil
	}
	w, err := s.window(ctx, q, o, length, start, start.Add(time.Second), except)
	return err == nil && o.rules.Free(w, start), err
}

// BookInput is what a booker sends.
type BookInput struct {
	Start   time.Time
	Minutes int
	Name    string
	Email   string
	// Zone is the booker's time zone, for their mail.
	Zone string
	// How is the way to meet they picked (Way.key), on a page with
	// several.
	How string
	// Phone is the number to call them on, and Country the ISO code of
	// the country picked beside it, for a number without its + and code.
	Phone, Country string
	Answers        []string
}

// clean checks a booker's input against the page.
func (in *BookInput) clean(o offer) error {
	in.Name = strings.Join(strings.Fields(plaintext.Typed(in.Name)), " ")
	in.Email = strings.TrimSpace(plaintext.Typed(in.Email))
	// Counted in characters, as the form and the table count them.
	if in.Name == "" || utf8.RuneCountInString(in.Name) > 200 {
		return fault.Invalid("name", "Give your name")
	}
	if len(in.Email) > 320 || mail.Placeholder(in.Email) {
		return ErrBadEmail
	}
	if o.rules.Callback {
		phone, err := parsePhone(in.Phone, in.Country)
		if err != nil {
			return err
		}
		in.Phone = phone
	}
	if !o.rules.offers(in.Minutes) {
		return fault.Invalid("minutes", "Choose one of the lengths offered")
	}
	if pim.LoadZone(in.Zone) == nil {
		in.Zone = o.rules.Zone
	}
	if len(in.Answers) > len(o.rules.Questions) {
		in.Answers = in.Answers[:len(o.rules.Questions)]
	}
	for len(in.Answers) < len(o.rules.Questions) {
		in.Answers = append(in.Answers, "")
	}
	for i, q := range o.rules.Questions {
		in.Answers[i] = strings.TrimSpace(plaintext.Typed(in.Answers[i]))
		if utf8.RuneCountInString(in.Answers[i]) > 5000 {
			return fault.Invalid("answers", "An answer is too long")
		}
		if q.Required && in.Answers[i] == "" {
			return fault.Invalid("answers", "Answer "+q.Label)
		}
	}
	return nil
}

// lock checks the revision again after waiting for another booker.
// Keep this shared page lock until the reservation commits. Slot browsing
// uses neither lock.
func (o offer) lock(ctx context.Context, q *store.Queries) error {
	if err := q.ApptLockOwner(ctx, o.owner.ID); err != nil {
		return err
	}
	_, err := q.ApptReservePage(ctx, store.ApptReservePageParams{
		ID: o.page.ID, OwnerID: o.owner.ID, CalendarID: o.page.CalendarID, UpdatedAt: o.page.UpdatedAt,
	})
	if errors.Is(err, errNoRows) {
		return ErrUnavailable
	}
	return err
}

// Book makes a booking on the page at slug, or refuses it when the time
// is not free (any more). It returns the booking and the secret for the
// booker's links.
func (s *Service) Book(ctx context.Context, slug string, in BookInput) (Booking, string, error) {
	o, err := s.offerBySlug(ctx, slug)
	if err != nil {
		return Booking{}, "", err
	}
	return s.bookOffer(ctx, o, in)
}

// Keep the page that supplied the questions through validation and
// reservation. A second lookup by slug could pick another organiser.
func (s *Service) bookOffer(ctx context.Context, o offer, in BookInput) (Booking, string, error) {
	if !o.bookable() {
		return Booking{}, "", ErrUnavailable
	}
	o, err := o.chosen(in.How)
	if err != nil {
		return Booking{}, "", err
	}
	if err := in.clean(o); err != nil {
		return Booking{}, "", err
	}
	if o.rules.hasMeeting() {
		if err := quota.CheckMeeting(ctx, s.q, o.owner.ID, in.Start, in.Start.Add(time.Duration(in.Minutes)*time.Minute)); err != nil {
			return Booking{}, "", err
		}
	}
	coll, err := s.pim.Collection(ctx, o.owner, *o.page.CalendarID)
	if err != nil || !coll.Writable {
		return Booking{}, "", ErrUnavailable
	}
	answers := make([]Answer, len(o.rules.Questions))
	for i, q := range o.rules.Questions {
		answers[i] = Answer{Question: q.Label, Answer: in.Answers[i]}
	}
	if o.rules.Callback {
		answers = append(answers, Answer{Question: "Phone number", Answer: in.Phone, Callback: true})
	}
	if o.rules.callMe != "" {
		answers = append(answers, Answer{Question: "They call you on", Answer: o.rules.callMe, CallMe: true})
	}
	rawAnswers, _ := json.Marshal(answers)
	uid := "appt-" + randomHex(16)
	token := s.bookingToken(uid)
	hash := tokenHash(token)
	length := time.Duration(in.Minutes) * time.Minute
	var row store.ApptBooking
	err = s.tx(ctx, func(q *store.Queries) error {
		if err := o.lock(ctx, q); err != nil {
			return err
		}
		if free, err := s.startFree(ctx, q, o, length, in.Start, nil); err != nil {
			return err
		} else if !free {
			return ErrSlotTaken
		}
		params := store.ApptCreateBookingParams{PageID: &o.page.ID, OwnerID: o.owner.ID, Title: o.page.Title,
			StartsAt: in.Start, EndsAt: in.Start.Add(length), Name: in.Name, Email: in.Email, Zone: in.Zone, Answers: rawAnswers,
			TokenHash: hash, EventUid: uid, CalendarID: &coll.ID, EventUri: uid + ".ics",
			BookedLocation: &o.rules.Location, BookedLink: &o.rules.Link}
		if err := s.createBookingMeeting(ctx, q, o, &params); err != nil {
			return err
		}
		row, err = q.ApptCreateBooking(ctx, params)
		return err
	})
	if err != nil {
		return Booking{}, "", err
	}
	// The reservation committed. A visitor closing the tab must not
	// prevent the event and confirmation from being delivered.
	ctx, finish := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer finish()
	if _, _, err := s.pim.PutObjectWith(ctx, o.owner, coll, row.EventUri, s.ownerCopy(ctx, o, row, 0).encode(s.now()),
		pim.Put{IfNoneMatch: true, Origin: sched.OriginDelivered, IssuedMeeting: row.Meeting, BookingMove: true}, func(q *store.Queries, uid string) error {
			return currentBooking(ctx, q, row, uid)
		}); err != nil {
		s.undoUnwrittenBooking(ctx, row)
		return Booking{}, "", fmt.Errorf("writing the booking's event: %w", err)
	}
	// Calendar hooks run after the insert commits. The owner may have
	// cancelled in that interval, so do not confirm a stale reservation.
	if err := currentBooking(ctx, s.q, row, row.EventUid); err != nil {
		return Booking{}, "", err
	}
	b := bookingOf(row)
	s.mailBooker(ctx, o, row, token, mailBooked, 0)
	s.planReminder(ctx, o.rules, row)
	s.tellOwner(ctx, o, row, mailBooked)
	return b, token, nil
}

// undoUnwrittenBooking releases a failed reservation. Give cleanup a
// separate deadline in case the calendar write timed out. The predicate
// also protects a committed event whose acknowledgement was lost.
func (s *Service) undoUnwrittenBooking(ctx context.Context, b store.ApptBooking) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var dropped int64
	err := s.tx(ctx, func(q *store.Queries) error {
		if err := q.ApptLockOwner(ctx, b.OwnerID); err != nil {
			return err
		}
		// A later move may still be preparing its own event. Absence of
		// the original event alone cannot release that reservation.
		if err := currentBooking(ctx, q, b, b.EventUid); err != nil {
			if errors.Is(err, ErrBookingChanged) {
				return nil
			}
			return err
		}
		var err error
		dropped, err = q.ApptDropUnwrittenBooking(ctx, store.ApptDropUnwrittenBookingParams{ID: b.ID, OwnerID: b.OwnerID})
		return err
	})
	if err != nil {
		s.log.ErrorContext(ctx, "booking without its event not removed", "booking", b.ID, "err", err)
		return
	}
	if dropped != 0 && b.Meeting != nil && s.meetings != nil {
		if err := s.meetings.EndMeetingOf(ctx, b.OwnerID, *b.Meeting); err != nil {
			s.log.WarnContext(ctx, "meeting of a failed booking left open", "booking", b.ID, "err", err)
		}
	}
}

// meetingDial is how to join a booking's meeting by phone (Talk's dial-in
// line: numbers and PIN), "" for no meeting or no dial-in.
func (s *Service) meetingDial(ctx context.Context, b store.ApptBooking) string {
	if b.Meeting == nil || b.PlugnmeetConnectionID != nil || b.ConferenceProvider != nil || b.BigbluebuttonConnectionID != nil || b.JitsiConnectionID != nil || s.meetings == nil {
		return ""
	}
	return s.meetings.MeetingDialIn(ctx, *b.Meeting)
}

func bookingMeetingLine(b store.ApptBooking, link string) string {
	if b.PlugnmeetConnectionID != nil {
		return pim.PlugNmeetLine(link)
	}
	if provider, _ := bookingConference(b); provider != "" {
		return pim.ConferenceLine(provider, link)
	}
	return pim.MeetingLine(link)
}

// meetingLink is a booking's meeting's link, "" for none.
func (s *Service) meetingLink(b store.ApptBooking) string {
	if b.Meeting == nil {
		return ""
	}
	return s.origin + pim.BookingMeetingPath(b)
}

// joinLink is the address a booker joins at: the booking's own meeting,
// else the page's video link.
func (s *Service) joinLink(o offer, b store.ApptBooking) string {
	if l := s.meetingLink(b); l != "" {
		return l
	}
	return o.rules.Link
}

// forBooking keeps the booking's place and contact method on a move,
// reminder or download, even after the page changes or disappears.
// Older rows have no snapshot. Never give a Talk booking a second link.
func (o offer) forBooking(b store.ApptBooking) offer {
	if b.BookedLocation != nil {
		o.rules.Location = *b.BookedLocation
	}
	if b.BookedLink != nil {
		o.rules.Link = *b.BookedLink
	}
	// Whether it may be recorded and whether the booker waits are the
	// meeting's own (asMeeting), not what the page says now.
	o.rules.PlugNmeet, o.rules.PlugNmeetRecording = b.PlugnmeetConnectionID != nil, false
	o.rules.VisitorsWait = false
	o.rules.ConferenceProvider, o.rules.ConferenceConnectionID = bookingConference(b)
	o.rules.TalkMeeting = b.Meeting != nil && !o.rules.PlugNmeet && o.rules.ConferenceProvider == ""
	if b.Meeting != nil {
		o.rules.Link = ""
	}
	// The page's list of ways is its offer now; the booking was made for
	// one of what it offered then.
	o.rules.Meet, o.rules.Callback, o.rules.callMe = nil, false, ""
	var answers []Answer
	_ = json.Unmarshal(b.Answers, &answers)
	for _, a := range answers {
		if a.Callback || a.CallMe {
			o.rules.Callback, o.rules.TalkMeeting, o.rules.PlugNmeet = a.Callback, false, false
			o.rules.ConferenceProvider, o.rules.ConferenceConnectionID = "", ""
			o.rules.Location, o.rules.Link = "Phone call — the organiser will call you", ""
			if a.CallMe {
				o.rules.callMe, o.rules.Location = a.Answer, "Phone call — call "+a.Answer
			}
			break
		}
	}
	return o
}

// asMeeting is a booking's offer that also says what its meeting says now,
// for the pages that tell the booker: whether it may be recorded
// (plugNmeet, BigBlueButton), and whether they wait until the owner lets them in.
func (s *Service) asMeeting(ctx context.Context, o offer, b store.ApptBooking) offer {
	if b.Meeting == nil || b.Status != "booked" {
		return o
	}
	m, err := s.q.TalkMeetingByToken(ctx, *b.Meeting)
	if err != nil && !errors.Is(err, errNoRows) {
		s.log.WarnContext(ctx, "booking's meeting not read", "booking", b.ID, "err", err)
	}
	open := err == nil && m.EndedAt == nil
	o.rules.PlugNmeetRecording = open && (o.rules.PlugNmeet && m.PlugnmeetRecording ||
		o.rules.ConferenceProvider == bigBlueButton && m.BigbluebuttonRecording)
	o.rules.VisitorsWait = open && !m.OpenDoor && slices.ContainsFunc(o.rules.Ways(), Way.holds)
	return o
}

// ownerCopy is the event in the owner's calendar.
func (s *Service) ownerCopy(ctx context.Context, o offer, b store.ApptBooking, seq int) eventParts {
	o = o.forBooking(b)
	var desc []string
	var answers []Answer
	_ = json.Unmarshal(b.Answers, &answers)
	for _, a := range answers {
		if a.Answer != "" {
			desc = append(desc, a.Question+"\n"+a.Answer)
		}
	}
	where, link := whereText(o.rules), s.joinLink(o, b)
	if o.rules.Callback || o.rules.callMe != "" {
		where = "Phone call"
	}
	meeting := ""
	if l := s.meetingLink(b); l != "" {
		// The booking's meeting: named by its token (the calendar's hook
		// follows it) and its link where invitations show it.
		meeting = *b.Meeting
		line := bookingMeetingLine(b, l)
		if d := s.meetingDial(ctx, b); d != "" {
			line += "\n" + d
		}
		desc = append(desc, line)
		if where == "" {
			where = l
		}
	}
	e := eventParts{UID: b.EventUid, Start: b.StartsAt, End: b.EndsAt, Zone: o.rules.Zone, Summary: b.Title + ": " + b.Name,
		Location: where, URL: link, Description: strings.Join(desc, "\n\n"), Meeting: meeting, Sequence: seq,
		AttendeeEmail: b.Email, AttendeeName: b.Name, PartStat: "ACCEPTED", Alarm: o.rules.Reminder}
	if o.owner.Email != "" && !mail.Placeholder(o.owner.Email) {
		e.OrganizerEmail, e.OrganizerName = o.owner.Email, ownerName(o.owner)
	}
	return e
}

// whereText is where a meeting is, in one line: the place and the link.
func whereText(r Rules) string {
	switch {
	case r.Location != "" && r.Link != "":
		return r.Location + " · " + r.Link
	case r.Link != "":
		return r.Link
	}
	return r.Location
}

// BookingByToken reads a booking by its booker's secret, with whether it
// may still be moved (its page is there and taking bookings).
func (s *Service) BookingByToken(ctx context.Context, token string) (Booking, bool, error) {
	r, err := s.q.ApptBookingByToken(ctx, tokenHash(token))
	if err != nil {
		return Booking{}, false, notFound(err)
	}
	movable := false
	if r.PageID != nil && r.Status == "booked" && r.EndsAt.After(s.now()) && s.canMoveMeeting(ctx, s.q, r) {
		if p, err := s.q.ApptPageByID(ctx, *r.PageID); err == nil && p.Active && p.CalendarID != nil {
			movable = true
		}
	}
	return bookingOf(r), movable, nil
}

// pageSlugOf is the address of a booking's page, for "choose another
// time"; "" when the page is gone.
func (s *Service) pageSlugOf(ctx context.Context, b Booking) string {
	if b.PageID == 0 {
		return ""
	}
	p, err := s.q.ApptPageByID(ctx, b.PageID)
	if err != nil {
		return ""
	}
	return p.Slug
}

// Reschedule moves a booking to another free time on its page, keeping
// its length. The event moves in the owner's calendar and the booker
// gets the change.
func (s *Service) Reschedule(ctx context.Context, token string, start time.Time) (Booking, error) {
	r, err := s.q.ApptBookingByToken(ctx, tokenHash(token))
	if err != nil {
		return Booking{}, notFound(err)
	}
	return s.rescheduleBooking(ctx, token, r, start)
}

// Use the very row authenticated by the token and checked against the
// visitor's form. A fresh read here could silently adopt a later move.
func (s *Service) rescheduleBooking(ctx context.Context, token string, r store.ApptBooking, start time.Time) (Booking, error) {
	if r.Status != "booked" || r.PageID == nil {
		return Booking{}, ErrUnavailable
	}
	if !r.EndsAt.After(s.now()) {
		return Booking{}, ErrOver
	}
	p, err := s.q.ApptPageByID(ctx, *r.PageID)
	if err != nil {
		return Booking{}, notFound(err)
	}
	o, err := s.offerOf(ctx, p)
	if err != nil {
		return Booking{}, err
	}
	if !o.bookable() {
		return Booking{}, ErrUnavailable
	}
	length := r.EndsAt.Sub(r.StartsAt)
	var moved store.ApptBooking
	err = s.tx(ctx, func(q *store.Queries) error {
		if err := o.lock(ctx, q); err != nil {
			return err
		}
		// Calendar changes and a cancellation can win the lock while the
		// booker is choosing a time. Never move a stale reservation.
		current, err := q.ApptBookingByID(ctx, r.ID)
		if errors.Is(err, errNoRows) {
			return ErrUnavailable
		}
		if err != nil {
			return err
		}
		if current.Status != "booked" || current.PageID == nil || *current.PageID != *r.PageID || current.CalendarID == nil ||
			current.CalendarMoveRevision != r.CalendarMoveRevision || !current.StartsAt.Equal(r.StartsAt) || !current.EndsAt.Equal(r.EndsAt) {
			return ErrBookingChanged
		}
		if free, err := s.startFree(ctx, q, o, length, start, &current); err != nil {
			return err
		} else if !free {
			return ErrSlotTaken
		}
		moved, err = q.ApptReserveMove(ctx, store.ApptReserveMoveParams{ID: r.ID, StartsAt: start, EndsAt: start.Add(length)})
		if errors.Is(err, errNoRows) {
			return ErrUnavailable
		}
		if err != nil {
			return err
		}
		// Keep the reservation before its invitation in the lock order.
		// A rejected meeting update rolls back the entire move.
		return s.moveBookingMeeting(ctx, q, current, moved.StartsAt, moved.EndsAt)
	})
	if err != nil {
		return Booking{}, err
	}
	ctx, finish := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer finish()
	seq, writeErr := s.moveEvent(ctx, o, moved)
	if errors.Is(writeErr, ErrBookingChanged) {
		return Booking{}, ErrBookingChanged
	}
	if writeErr != nil {
		s.log.WarnContext(ctx, "moved booking's event not saved", "booking", moved.ID, "err", writeErr)
		s.queueMoveRepair(ctx, moved)
	}
	// A later move or cancellation may have committed while calendar
	// hooks ran. Only the current time gets a confirmation and reminder.
	if err := currentBooking(ctx, s.q, moved, moved.EventUid); err != nil {
		return Booking{}, err
	}
	s.mailBooker(ctx, o, moved, token, mailMoved, seq)
	s.planReminder(ctx, o.rules, moved)
	s.tellOwner(ctx, o, moved, mailMoved)
	return bookingOf(moved), nil
}

// currentBooking runs inside the PIM transaction after the calendar
// guards. Lock only the matching reservation until the object commits.
// The same indexed check after commit precedes outgoing notifications.
func currentBooking(ctx context.Context, q *store.Queries, b store.ApptBooking, uid string) error {
	if b.EventUid != uid || b.CalendarID == nil {
		return ErrBookingChanged
	}
	_, err := q.ApptCurrentMove(ctx, store.ApptCurrentMoveParams{
		ID: b.ID, OwnerID: b.OwnerID, StartsAt: b.StartsAt, EndsAt: b.EndsAt,
		EventUid: uid, EventUri: b.EventUri, CalendarID: b.CalendarID, CalendarMoveRevision: b.CalendarMoveRevision,
	})
	if errors.Is(err, errNoRows) {
		return ErrBookingChanged
	}
	return err
}

// moveEvent sets the event's new times in the owner's calendar, keeping
// whatever else the owner changed in it, and returns its new SEQUENCE.
// An event that is gone is written again only for a current reservation.
func (s *Service) moveEvent(ctx context.Context, o offer, b store.ApptBooking) (int, error) {
	coll, obj, cal, err := s.eventOf(ctx, o.owner, b)
	if err != nil {
		if coll.ID != 0 && errors.Is(err, pim.ErrNotFound) {
			claim := func(q *store.Queries, uid string) error { return finishCalendarMove(ctx, q, b, uid) }
			_, _, err = s.pim.PutObjectWith(ctx, o.owner, coll, b.EventUri, s.ownerCopy(ctx, o, b, 1).encode(s.now()),
				pim.Put{IfNoneMatch: true, Origin: sched.OriginDelivered, IssuedMeeting: b.Meeting, BookingMove: true}, claim)
		}
		return 1, err
	}
	return s.updateMovedEvent(ctx, o.owner, b, coll, obj, cal, s.ownerCopy(ctx, o, b, 0))
}

// updateMovedEvent changes only the dates and sequence on the existing
// copy. Both the reservation and the event version must still match.
func (s *Service) updateMovedEvent(ctx context.Context, owner pim.User, b store.ApptBooking, coll pim.Collection, obj pim.Object, cal *ical.Calendar, parts eventParts) (int, error) {
	fresh := parts.calendar(s.now())
	seq := 1
	for _, c := range cal.Children {
		if c.Name != ical.CompEvent {
			continue
		}
		if p := c.Props.Get(ical.PropSequence); p != nil {
			fmt.Sscan(p.Value, &seq)
			seq++
		}
		for _, ch := range fresh.Children {
			if ch.Name == ical.CompEvent {
				c.Props.Set(ch.Props.Get(ical.PropDateTimeStart))
				c.Props.Set(ch.Props.Get(ical.PropDateTimeEnd))
				c.Props.Set(ch.Props.Get(ical.PropDateTimeStamp))
			}
		}
		raw(c, ical.PropSequence, fmt.Sprint(seq))
		c.Props.Del(ical.PropDuration)
	}
	// The zone's block, when the owner's client wrote the times otherwise.
	hasZone := false
	for _, c := range cal.Children {
		if c.Name == ical.CompTimezone {
			if p := c.Props.Get(ical.PropTimezoneID); p != nil && p.Value == parts.Zone {
				hasZone = true
			}
		}
	}
	if !hasZone {
		for _, c := range fresh.Children {
			if c.Name == ical.CompTimezone {
				cal.Children = append([]*ical.Component{c}, cal.Children...)
			}
		}
	}
	data, err := pim.EncodeICS(cal)
	if err == nil {
		claim := func(q *store.Queries, uid string) error { return finishCalendarMove(ctx, q, b, uid) }
		_, _, err = s.pim.PutObjectWith(ctx, owner, coll, obj.URI, data, pim.Put{IfMatch: obj.ETag, Origin: sched.OriginDelivered, BookingMove: true}, claim)
	}
	return seq, err
}

// eventOf finds a booking's event: its calendar (when it is still
// there), the object and its parsed text.
func (s *Service) eventOf(ctx context.Context, owner pim.User, b store.ApptBooking) (pim.Collection, pim.Object, *ical.Calendar, error) {
	if b.CalendarID == nil {
		return pim.Collection{}, pim.Object{}, nil, ErrNotFound
	}
	coll, err := s.pim.Collection(ctx, owner, *b.CalendarID)
	if err != nil {
		return pim.Collection{}, pim.Object{}, nil, err
	}
	obj, err := s.pim.Object(ctx, owner, coll, b.EventUri)
	if err != nil {
		return coll, pim.Object{}, nil, err
	}
	if obj.UID != b.EventUid {
		return pim.Collection{}, pim.Object{}, nil, ErrUnavailable
	}
	cal, err := pim.ParseICS([]byte(obj.Data))
	return coll, obj, cal, err
}

// CancelByToken is the booker cancelling from their link.
func (s *Service) CancelByToken(ctx context.Context, token string) (Booking, error) {
	return s.cancelByToken(ctx, token, nil)
}

func (s *Service) cancelByToken(ctx context.Context, token string, revision *string) (Booking, error) {
	r, err := s.q.ApptBookingByToken(ctx, tokenHash(token))
	if err != nil {
		return Booking{}, notFound(err)
	}
	if revision != nil && *revision != moveRevision(r) {
		return Booking{}, ErrBookingChanged
	}
	if r.Status == "booked" && !r.EndsAt.After(s.now()) {
		return Booking{}, ErrOver
	}
	return s.cancel(ctx, r, false)
}

// CancelOwn is the owner cancelling a booking from Appointments.
func (s *Service) CancelOwn(ctx context.Context, u pim.User, id int64) (Booking, error) {
	r, err := s.q.ApptOwnBooking(ctx, store.ApptOwnBookingParams{ID: id, OwnerID: u.ID})
	if err != nil {
		return Booking{}, notFound(err)
	}
	return s.cancel(ctx, r, true)
}

// cancel marks a booking cancelled, takes its event out of the owner's
// calendar and tells the booker (and the owner, when the booker did it).
// Cancelling twice changes nothing.
func (s *Service) cancel(ctx context.Context, r store.ApptBooking, byOwner bool) (Booking, error) {
	var done store.ApptBooking
	var changed bool
	err := s.tx(ctx, func(q *store.Queries) error {
		if err := q.ApptLockOwner(ctx, r.OwnerID); err != nil {
			return err
		}
		var err error
		done, err = q.ApptCancelBooking(ctx, r.ID)
		// The confirmation may have lost the owner lock to a move.
		// RETURNING includes the revision as of this write. Roll back
		// before touching Calendar, the invitation or the mail queue.
		if err == nil && !byOwner && done.CalendarMoveRevision != r.CalendarMoveRevision {
			return ErrBookingChanged
		}
		if errors.Is(err, errNoRows) {
			done, err = q.ApptBookingByID(ctx, r.ID)
			return notFound(err)
		}
		changed = err == nil
		return err
	})
	if err != nil {
		return Booking{}, err
	}
	if done.Status == "cancelled" && done.Meeting != nil && s.meetings != nil {
		// A repeated cancellation can retry a failed close without
		// deleting an event again or sending a second notification.
		defer s.endCancelledMeeting(ctx, done)
	}
	if !changed {
		return bookingOf(done), nil
	}
	r = done
	ctx, finish := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer finish()
	owner, err := s.pim.UserByID(ctx, r.OwnerID)
	if err != nil {
		return Booking{}, err
	}
	o := offer{owner: owner}
	if r.PageID != nil {
		if p, err := s.q.ApptPageByID(ctx, *r.PageID); err == nil {
			o, _ = s.offerOf(ctx, p)
		}
	}
	if o.rules.Zone == "" {
		o.rules.Zone = r.Zone
	}
	over := s.over(ctx, done) // before the event goes, which ends the meeting
	seq := s.removeCancelledEvent(ctx, owner, r)
	if byOwner && over {
		return bookingOf(done), nil // held already: "cancelled" would only puzzle the booker
	}
	kind := mailCancelled
	if byOwner {
		kind = mailCancelledByOwner
	} else {
		s.tellOwner(ctx, o, done, mailCancelled)
	}
	s.mailBooker(ctx, o, done, "", kind, seq)
	return bookingOf(done), nil
}

// over: a booking's time has passed, or its meeting was ended.
func (s *Service) over(ctx context.Context, b store.ApptBooking) bool {
	if !b.EndsAt.After(s.now()) {
		return true
	}
	if b.Meeting == nil {
		return false
	}
	m, err := s.q.TalkMeetingByToken(ctx, *b.Meeting)
	return err == nil && m.EndedAt != nil
}

// eventDeleteTries bounds removeCancelledEvent's reads: each retry
// follows an edit that landed between its read and its delete.
const eventDeleteTries = 3

// removeCancelledEvent deletes a cancelled booking's calendar event and
// returns the SEQUENCE the cancellation mail carries. The delete is
// conditional on the version just read, so an edit by the owner (or a
// phone's sync) landing in between makes it fail; the event is then read
// again and deleted at its new version, as the booking is cancelled
// whatever was edited. No booking lock is held: the booking row is
// already cancelled, and the calendar store takes its own locks.
func (s *Service) removeCancelledEvent(ctx context.Context, owner pim.User, r store.ApptBooking) int {
	seq := 1
	for try := 1; ; try++ {
		coll, obj, cal, err := s.eventOf(ctx, owner, r)
		if err != nil {
			return seq // already gone, or never written
		}
		seq = 1
		for _, c := range cal.Children {
			if p := c.Props.Get(ical.PropSequence); c.Name == ical.CompEvent && p != nil {
				fmt.Sscan(p.Value, &seq)
				seq++
			}
		}
		if s.beforeEventDelete != nil {
			s.beforeEventDelete()
		}
		err = s.pim.DeleteObject(ctx, owner, coll, obj.URI, pim.Put{IfMatch: obj.ETag, Origin: sched.OriginDelivered})
		if errors.Is(err, pim.ErrPrecondition) && try < eventDeleteTries {
			continue
		}
		if err != nil {
			s.log.WarnContext(ctx, "cancelled booking's event not removed", "booking", r.ID, "tries", try, "err", err)
		}
		return seq
	}
}

// Deleting the calendar event normally ends its Talk meeting synchronously.
// The event or its token may be missing, and a hook failure isn't returned
// by DeleteObject. Check the booking's own token before asking Talk to
// close it, with a fresh deadline in case the calendar write timed out.
func (s *Service) endCancelledMeeting(ctx context.Context, b store.ApptBooking) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	m, err := s.q.TalkMeetingByToken(ctx, *b.Meeting)
	if errors.Is(err, errNoRows) || (err == nil && m.EndedAt != nil) {
		return
	}
	if err := s.meetings.EndMeetingOf(ctx, b.OwnerID, *b.Meeting); err != nil {
		s.log.WarnContext(ctx, "meeting of a cancelled booking left open", "booking", b.ID, "err", err)
	}
}

// reminderJob is a booker's reminder waiting in the scheduler: the
// booking and the start it was planned for (a moved booking plans a new
// one; the old one finds the start changed and sends nothing). Lead is how
// long before the start it goes, in minutes: once the booking's page is
// deleted nothing else says so, and the old one then plans the new one.
type reminderJob struct {
	ID    int64 `json:"id"`
	Start int64 `json:"start"`
	Lead  int   `json:"lead,omitempty"`
}

func (s *Service) planReminder(ctx context.Context, r Rules, b store.ApptBooking) {
	if r.Reminder <= 0 {
		return
	}
	at := b.StartsAt.Add(-time.Duration(r.Reminder) * time.Minute)
	if !at.After(s.now()) {
		return // booked inside the reminder's window: the confirmation is enough
	}
	if _, err := s.jobs.Enqueue(ctx, kindReminder, fmt.Sprintf("booking:%d", b.ID), reminderJob{ID: b.ID, Start: b.StartsAt.Unix(), Lead: r.Reminder}, at); err != nil {
		s.log.WarnContext(ctx, "booking reminder not planned", "booking", b.ID, "err", err)
	}
}

func (s *Service) remind(ctx context.Context, payload json.RawMessage) error {
	var j reminderJob
	if err := json.Unmarshal(payload, &j); err != nil {
		return nil
	}
	r, err := s.q.ApptBookingByID(ctx, j.ID)
	if errors.Is(err, errNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if r.Status != "booked" || !r.StartsAt.After(s.now()) {
		return nil
	}
	if r.StartsAt.Unix() != j.Start {
		s.planReminder(ctx, Rules{Reminder: j.Lead}, r)
		return nil
	}
	owner, err := s.pim.UserByID(ctx, r.OwnerID)
	if err != nil {
		return err
	}
	o := offer{owner: owner, rules: Rules{Zone: r.Zone}}
	if r.PageID != nil {
		if p, err := s.q.ApptPageByID(ctx, *r.PageID); err == nil {
			o, _ = s.offerOf(ctx, p)
		}
	}
	s.mailBooker(ctx, o, r, "", mailReminder, 0)
	return nil
}
