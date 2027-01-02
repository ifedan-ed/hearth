package interviews

import (
	"context"
	"slices"
	"strconv"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Applicants choose their own date (docs/interviews-plan.md, "A season"). The
// organiser says how many places each day has, and until when it can be
// chosen; an applicant picks one of them on a page of their own
// (/interview/dates/<token>), changes it, waits for a full one, or says that
// they do not come.
//
// Everything that changes who is on a day, whoever does it, ends in settle: it
// gives the places that are free to those who wait, and finds from the list as
// it was and as it is who has another date now, who is therefore mailed, and
// what the organiser is to be shown.
//
// What the page answers is built in one place, datesOf, from the applicant's
// own row and from what is open. That a day is full is all it says of others:
// no name, no number, not whether anybody waits.

// DatesPrefix is what the token of such a page begins with, behind PagePrefix.
const DatesPrefix = "dates/"

// Refusals.
var (
	ErrDateClosed = fault.Conflict("interview_date_closed", "This date can no longer be changed")
	ErrDateFull   = fault.Conflict("interview_date_full", "That day is full now")
	ErrNoOpenDays = fault.Conflict("interview_no_open_days", "Open a day first: give it a number of places")
	ErrPlaces     = fault.Invalid("interview_places", "A day has at most 100 places")
	ErrNotice     = fault.Invalid("interview_notice", "Between 1 and 90 days")
	ErrOften      = fault.New(429, "interview_often", "Too many changes. Try again in a few minutes")
)

func (s *Service) datesToken(a store.InterviewApplicant) string {
	return s.secret("dates", strconv.FormatInt(a.ID, 10), strconv.Itoa(int(a.LinkNo)))
}

func (s *Service) datesLink(a store.InterviewApplicant) string {
	return s.d.Origin + PagePrefix + DatesPrefix + s.datesToken(a)
}

// begun says whether a day's date has come, in its zone.
func begun(d store.InterviewDay, now time.Time) bool { return !now.Before(whole{day: d}.at(0)) }

func heldOn(d store.InterviewDay) string {
	if d.ID == 0 {
		return ""
	}
	return d.HeldOn.Time.Format(time.DateOnly)
}

// until is the last day on which a day can be chosen, changed or cancelled.
func (h *held) until(d store.InterviewDay) time.Time {
	return d.HeldOn.Time.AddDate(0, 0, -int(h.row.Notice))
}

// closed says whether that day is past, in the interview day's zone.
func (h *held) closed(d store.InterviewDay) bool {
	return !h.s.d.Now().Before(whole{day: d}.at(24 * 60 * (1 - int(h.row.Notice))))
}

// open are the days applicants can choose now.
func (h *held) open(d store.InterviewDay) bool { return d.OpenPlaces != nil && !h.closed(d) }

// room is how many places a day has left.
func (h *held) room(d store.InterviewDay) int {
	if d.OpenPlaces == nil {
		return 0
	}
	r, _ := find(h.days, func(r store.InterviewSeasonDaysRow) bool { return r.InterviewDay.ID == d.ID })
	return int(*d.OpenPlaces) - int(r.Applicants)
}

// settle ends every change of a season.
func (h *held) settle(ctx context.Context, q *store.Queries) error {
	if err := h.read(ctx, q); err != nil {
		return err
	}
	if err := h.numbers(ctx, q); err != nil {
		return err
	}
	placed, err := h.fill(ctx, q)
	if err != nil {
		return err
	}
	now := h.s.d.Now()
	for _, l := range h.listed {
		a := l.InterviewApplicant
		was := h.before[a.ID]
		var is store.InterviewSeasonDaysRow
		if l.DayID != 0 {
			is, _ = find(h.days, func(d store.InterviewSeasonDaysRow) bool { return d.InterviewDay.ID == l.DayID })
		}
		from, to := was.InterviewDay, is.InterviewDay
		if from.ID == to.ID && from.HeldOn == to.HeldOn {
			continue
		}
		if from.ID != to.ID && (h.byThem == a.ID || placed[a.ID]) {
			for day, came := range map[int64]bool{from.ID: false, to.ID: true} {
				// A day being deleted has no timetable to say it of.
				if _, there := h.day(day); !there || !h.timed[day] {
					continue
				}
				if err := q.InterviewChangeAdd(ctx, store.InterviewChangeAddParams{DayID: day, Name: a.Name, Came: came, At: now}); err != nil {
					return err
				}
			}
		}
		rev, err := q.InterviewListedRev(ctx, a.ID)
		if err != nil {
			return err
		}
		// Nobody is mailed about a day that has come: whoever does not turn up
		// is no longer told that they are off it.
		had, has := from.ID != 0 && !begun(from, now), to.ID != 0 && !begun(to, now)
		m := dateMail{Applicant: a.ID, LinkNo: a.LinkNo, Email: a.Email, Rev: rev, On: heldOn(to)}
		switch {
		case has && placed[a.ID]:
			m.Kind = mailPlaced
		case has && had:
			m.Kind = mailChanged
		case has:
			m.Kind = mailChosen
		case had && to.ID == 0:
			m.Kind, m.On = mailCancelled, heldOn(from)
		default:
			continue
		}
		if had && has {
			m.Was = heldOn(from)
		}
		// Somebody the organiser only has on the list is not mailed: they know
		// nothing of choosing.
		if a.Email != "" && (a.InvitedAt != nil || h.byThem == a.ID || placed[a.ID]) {
			h.mails = append(h.mails, m)
		}
	}
	return nil
}

// fill gives each free place to whoever has waited for that day the longest.
// Somebody who has another date gives that one back, so its place is given on
// too; one whose date can no longer be changed keeps it. It says who got one.
func (h *held) fill(ctx context.Context, q *store.Queries) (map[int64]bool, error) {
	placed := map[int64]bool{}
	for {
		next, day := h.next()
		if next == nil {
			return placed, nil
		}
		if err := h.put(ctx, q, next, day); err != nil {
			return nil, err
		}
		placed[next.InterviewApplicant.ID] = true
		if err := h.read(ctx, q); err != nil {
			return nil, err
		}
	}
}

// next is who gets a place now, and on which day; nil for nobody.
func (h *held) next() (*store.InterviewListedRow, int64) {
	for _, d := range h.days {
		if !h.open(d.InterviewDay) || h.room(d.InterviewDay) <= 0 {
			continue
		}
		var first *store.InterviewListedRow
		for i := range h.listed {
			l := &h.listed[i]
			a := l.InterviewApplicant
			if a.WaitDay == nil || *a.WaitDay != d.InterviewDay.ID || !h.mayChange(*l) {
				continue
			}
			if first == nil || a.WaitSince.Before(*first.InterviewApplicant.WaitSince) ||
				a.WaitSince.Equal(*first.InterviewApplicant.WaitSince) && a.ID < first.InterviewApplicant.ID {
				first = l
			}
		}
		if first != nil {
			return first, d.InterviewDay.ID
		}
	}
	return nil, 0
}

// mayChange says whether the date somebody has can still be given up.
func (h *held) mayChange(l store.InterviewListedRow) bool {
	d, ok := h.day(l.DayID)
	return !ok || !h.closed(d)
}

// wait puts somebody on a day's waitlist, or (nil) on none.
func (h *held) wait(ctx context.Context, q *store.Queries, l *store.InterviewListedRow, day *int64) error {
	a := &l.InterviewApplicant
	now := h.s.d.Now()
	a.WaitDay, a.WaitSince = day, &now
	return q.InterviewListedWait(ctx, store.InterviewListedWaitParams{ID: a.ID, WaitDay: day, WaitSince: &now})
}

// Dates is the page of an applicant who chooses their date.
type Dates struct {
	Title     string `json:"title"`
	Organiser string `json:"organiser"`
	Name      string `json:"name"`
	// Day is the one they have, Wait the full one they wait for.
	Day  *int64 `json:"day,omitempty"`
	Wait *int64 `json:"wait,omitempty"`
	Out  bool   `json:"out" doc:"They do not come"`
	// Days are those they can choose, and their own.
	Days []DateOption `json:"days"`
}

// DateOption is an interview day as an applicant may know it.
type DateOption struct {
	ID    int64     `json:"id"`
	Start time.Time `json:"start"`
	Zone  string    `json:"zone" doc:"The day's own time zone"`
	Until string    `json:"until" doc:"YYYY-MM-DD: the last day on which it can be chosen, changed or cancelled"`
	Open  bool      `json:"open" doc:"That day is not past"`
	Full  bool      `json:"full" doc:"It can only be waited for"`
}

// datesOf is all that an applicant's link tells them.
func (h *held) datesOf(l store.InterviewListedRow, organiser string) Dates {
	a := l.InterviewApplicant
	out := Dates{Title: h.row.Title, Organiser: organiser, Name: a.Name, Wait: a.WaitDay, Out: a.Declined, Days: []DateOption{}}
	if l.DayID != 0 {
		out.Day = &l.DayID
	}
	may := h.mayChange(l)
	for _, r := range h.days {
		d := r.InterviewDay
		own := d.ID == l.DayID
		waits := a.WaitDay != nil && d.ID == *a.WaitDay
		if !own && !(may && (waits || h.open(d))) {
			continue
		}
		out.Days = append(out.Days, DateOption{ID: d.ID, Start: whole{day: d}.at(int(r.First)), Zone: d.Zone, Until: h.until(d).Format(time.DateOnly),
			Open: !h.closed(d), Full: !own && h.room(d) <= 0})
	}
	return out
}

// byDatesLink is whose link it is.
func (s *Service) byDatesLink(ctx context.Context, token string) (store.InterviewListedByLinkRow, error) {
	r, err := s.q.InterviewListedByLink(ctx, tokenHash(token))
	if db.NotFound(err) {
		return r, ErrLink
	}
	if err == nil && r.Closed {
		err = ErrClosed
	}
	return r, err
}

// Dates is the page of whoever holds this link.
func (s *Service) Dates(ctx context.Context, token string) (Dates, error) {
	r, err := s.byDatesLink(ctx, token)
	if err != nil {
		return Dates{}, err
	}
	h := &held{s: s, row: r.InterviewSeason}
	if err := h.read(ctx, s.q); err != nil {
		return Dates{}, err
	}
	l, err := h.one(r.InterviewApplicant.ID)
	if err != nil {
		return Dates{}, ErrLink
	}
	return h.datesOf(*l, r.Organiser), nil
}

// asApplicant changes the date of whoever holds this link, with the season
// held: of two who want the last place, one comes after the other.
func (s *Service) asApplicant(ctx context.Context, token string, fn func(q *store.Queries, h *held, l *store.InterviewListedRow) error) (Dates, error) {
	r, err := s.byDatesLink(ctx, token)
	if err != nil {
		return Dates{}, err
	}
	if s.d.AskLimit != nil {
		if ok, err := s.d.AskLimit.Allow(ctx, "dates:"+strconv.FormatInt(r.InterviewApplicant.ID, 10)); err == nil && !ok {
			return Dates{}, ErrOften
		}
	}
	_, err = s.inSeason(ctx, r.InterviewSeason.OwnerID, r.InterviewSeason.ID, func(q *store.Queries, h *held) error {
		l, err := h.one(r.InterviewApplicant.ID)
		if err != nil || l.InterviewApplicant.LinkNo != r.InterviewApplicant.LinkNo {
			return ErrLink
		}
		if !h.mayChange(*l) {
			return ErrDateClosed
		}
		h.byThem = l.InterviewApplicant.ID
		return fn(q, h, l)
	})
	if err != nil {
		return Dates{}, err
	}
	return s.Dates(ctx, token)
}

// Choose gives the holder of a link a place on a day. wait: if it is full,
// they wait for it, and keep the date they have meanwhile.
func (s *Service) Choose(ctx context.Context, token string, day int64, wait bool) (Dates, error) {
	return s.asApplicant(ctx, token, func(q *store.Queries, h *held, l *store.InterviewListedRow) error {
		d, ok := h.day(day)
		if !ok || !h.open(d) {
			return ErrDateClosed
		}
		if l.DayID == day {
			return nil
		}
		full := h.room(d) <= 0
		if full && !wait {
			return ErrDateFull
		}
		if l.InterviewApplicant.Declined {
			if err := h.save(ctx, q, l, false); err != nil {
				return err
			}
		}
		if !full {
			return h.put(ctx, q, l, day)
		}
		if a := l.InterviewApplicant; a.WaitDay != nil && *a.WaitDay == day {
			return nil
		}
		return h.wait(ctx, q, l, &day)
	})
}

// StopWaiting takes the holder of a link off the waitlist.
func (s *Service) StopWaiting(ctx context.Context, token string) (Dates, error) {
	return s.asApplicant(ctx, token, func(q *store.Queries, h *held, l *store.InterviewListedRow) error {
		return h.wait(ctx, q, l, nil)
	})
}

// Decline is the holder of a link saying that they do not come. They can
// still choose a day afterwards.
func (s *Service) Decline(ctx context.Context, token string) (Dates, error) {
	return s.asApplicant(ctx, token, func(q *store.Queries, h *held, l *store.InterviewListedRow) error {
		if err := h.save(ctx, q, l, true); err != nil || l.DayID == 0 {
			return err
		}
		return h.put(ctx, q, l, 0)
	})
}

// Invite mails applicants their link to choose a date: everybody who has
// neither a date nor the mail, or one applicant again. Nobody who does not
// come is asked.
func (s *Service) Invite(ctx context.Context, owner, id, applicant int64) (InviteSent, error) {
	out := InviteSent{Limited: []string{}, NoAddress: []string{}}
	if !s.mailOn() {
		return out, errMailOff
	}
	var err error
	out.Season, err = s.inSeason(ctx, owner, id, func(q *store.Queries, h *held) error {
		if !slices.ContainsFunc(h.days, func(d store.InterviewSeasonDaysRow) bool { return h.open(d.InterviewDay) }) {
			return ErrNoOpenDays
		}
		found := false
		for i := range h.listed {
			l := &h.listed[i]
			a := l.InterviewApplicant
			if applicant != 0 && (a.ID != applicant || a.Declined) || applicant == 0 && !h.toInvite(*l) {
				continue
			}
			found = true
			switch now := s.d.Now(); {
			case a.Email == "":
				out.NoAddress = append(out.NoAddress, a.Name)
			case !s.mayMail(ctx, a.Email):
				out.Limited = append(out.Limited, a.Name)
			default:
				if err := q.InterviewListedInvited(ctx, store.InterviewListedInvitedParams{ID: a.ID, InvitedAt: &now}); err != nil {
					return err
				}
				h.mails = append(h.mails, dateMail{Applicant: a.ID, LinkNo: a.LinkNo, Email: a.Email, Kind: mailInvite})
				out.Sent++
			}
		}
		if !found {
			return ErrNothingNew
		}
		return nil
	})
	return out, err
}

// InviteSent is what inviting came to.
type InviteSent struct {
	Sent      int      `json:"sent"`
	Limited   []string `json:"limited" doc:"Whose address has had its mails for today"`
	NoAddress []string `json:"noAddress" doc:"Who has none: their link is given by hand"`
	Season    Season   `json:"season"`
}

// toInvite says whether somebody has still to be asked for a date.
func (h *held) toInvite(l store.InterviewListedRow) bool {
	a := l.InterviewApplicant
	return h.state(l) == "added" || h.state(l) == "invited" && a.Undelivered
}

// NewDatesLink gives an applicant another link to choose by; the old one opens
// nothing.
func (s *Service) NewDatesLink(ctx context.Context, owner, id, applicant int64) (Season, error) {
	return s.inSeason(ctx, owner, id, func(q *store.Queries, h *held) error {
		l, err := h.one(applicant)
		if err != nil {
			return err
		}
		l.InterviewApplicant.LinkNo++
		return h.linked(ctx, q, l)
	})
}

// linked stores the hash of somebody's link.
func (h *held) linked(ctx context.Context, q *store.Queries, l *store.InterviewListedRow) error {
	a := &l.InterviewApplicant
	a.TokenHash = tokenHash(h.s.datesToken(*a))
	return q.InterviewListedLink(ctx, store.InterviewListedLinkParams{ID: a.ID, LinkNo: a.LinkNo, TokenHash: a.TokenHash})
}

// SetPlaces says how many applicants a day takes when they choose (0: it is
// not open). Whoever is on it already stays.
func (s *Service) SetPlaces(ctx context.Context, owner, id, day int64, places int) (Season, error) {
	if places < 0 || places > maxPeople {
		return Season{}, ErrPlaces
	}
	return s.inSeason(ctx, owner, id, func(q *store.Queries, h *held) error {
		if _, ok := h.day(day); !ok {
			return ErrNotFound
		}
		in := store.InterviewDayPlacesParams{ID: day}
		if n := int32(places); n > 0 {
			in.OpenPlaces = &n
		}
		return q.InterviewDayPlaces(ctx, in)
	})
}

// SeenChanges takes away what a day says about who came and left.
func (s *Service) SeenChanges(ctx context.Context, owner, id int64) (Day, error) {
	return s.change(ctx, owner, id, func(q *store.Queries, _ whole) error { return q.InterviewChangesClear(ctx, id) })
}
