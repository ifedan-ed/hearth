package interviews

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// A season (docs/interviews-plan.md, "A season"): interview days that belong
// together, with one list of applicants. Somebody on the list has a row of
// their own (interview_applicants); on a day they are one of its people, as on
// a day by itself, whose applicant_id says who. The timetable, the calls and
// the scores know nothing of seasons.
//
// Whoever changes the list, or who is on a season's day, holds the season's
// row first and the day's after it (hold, holdDay): so two at once follow each
// other, also over several days.

// Bounds of a season.
const (
	maxListed     = 500
	maxSeasonDays = 100
)

// Refusals.
var (
	ErrNoSeason   = fault.New(404, "interview_season_not_found", "That season is not there")
	ErrSeasonFull = fault.Invalid("interview_season_full", "A season holds at most 500 applicants and 100 days")
	ErrOver       = fault.Conflict("interview_day_over", "That interview day is over")
	ErrInSeason   = fault.Conflict("interview_in_season", "That interview day is in another season")
	ErrChanged    = fault.Conflict("interview_changed", "This was changed just now. Try again")
)

// AuditSeasonDeleted is the audit log's action for a season deleted.
const AuditSeasonDeleted = "interviews.season_deleted"

// SeasonBrief is a season in the list.
type SeasonBrief struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	Applicants int    `json:"applicants"`
}

// Listed is an applicant on a season's list.
type Listed struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
	State string `json:"state" enum:"added,invited,waiting,chosen,interviewed,out" doc:"On the list; asked to choose a date; without one, on a waitlist; on a day to come; on a day that is over; does not come"`
	Day   *int64 `json:"day,omitempty" doc:"The interview day they are on"`
	Wait  *int64 `json:"wait,omitempty" doc:"The full day they wait for"`
	// Link is their own page to choose a date.
	Link        string     `json:"link"`
	InvitedAt   *time.Time `json:"invitedAt,omitempty"`
	Undelivered bool       `json:"undelivered" doc:"The last mail to them did not go out"`
}

// SeasonDay is one of a season's days.
type SeasonDay struct {
	Brief
	Places  int    `json:"places" doc:"How many applicants it takes when they choose; 0: it is not open"`
	Until   string `json:"until" doc:"YYYY-MM-DD: the last day on which it can be chosen, changed or cancelled"`
	Waiting int    `json:"waiting" doc:"How many wait for it"`
	Changes int    `json:"changes" doc:"Who came and left by their own choice since its timetable was worked out"`
}

// Season is a season with its days and its applicants, for its organiser.
type Season struct {
	ID         int64       `json:"id"`
	Title      string      `json:"title"`
	Notice     int         `json:"notice" doc:"A day can be chosen, changed or cancelled until so many days before it"`
	Days       []SeasonDay `json:"days" doc:"In order"`
	Applicants []Listed    `json:"applicants" doc:"By name"`
	ToInvite   int         `json:"toInvite" doc:"How many with an address have neither a date nor the mail to choose one"`
	Mail       bool        `json:"mail" doc:"Links can be mailed"`
}

// SeasonSettings are a season's name and, for one there already, until when a
// date can be changed (absent: as it is).
type SeasonSettings struct {
	Title  string `json:"title" minLength:"1" maxLength:"200"`
	Notice int    `json:"notice,omitempty" minimum:"1" maximum:"90" doc:"Days before the interview day"`
}

// held is a season whose row is held, as it was read then; list and put keep
// listed up to date.
type held struct {
	s      *Service
	row    store.InterviewSeason
	days   []store.InterviewSeasonDaysRow
	listed []store.InterviewListedRow
	// ended are the calls of interviews somebody no longer has.
	ended []string
	// before is the day each on the list had when the season was held, byThem
	// who of them is making this change, and mails what it says to whom
	// (dates.go).
	before map[int64]store.InterviewSeasonDaysRow
	byThem int64
	// timed are the days that had a timetable then.
	timed map[int64]bool
	// wasBlind: names were hidden in the scores then (ranking.go).
	wasBlind bool
	mails    []dateMail
}

func (s *Service) hold(ctx context.Context, q *store.Queries, owner, id int64) (*held, error) {
	row, err := q.InterviewSeasonLock(ctx, store.InterviewSeasonLockParams{ID: id, OwnerID: owner})
	if db.NotFound(err) {
		return nil, ErrNoSeason
	}
	if err != nil {
		return nil, err
	}
	h := &held{s: s, row: row, before: map[int64]store.InterviewSeasonDaysRow{}, timed: map[int64]bool{}}
	if err := h.read(ctx, q); err != nil {
		return nil, err
	}
	for _, d := range h.days {
		h.timed[d.InterviewDay.ID] = d.Timed
	}
	h.wasBlind = h.blind()
	for i := range h.listed {
		l := &h.listed[i]
		h.before[l.InterviewApplicant.ID], _ = find(h.days, func(d store.InterviewSeasonDaysRow) bool { return l.DayID != 0 && d.InterviewDay.ID == l.DayID })
		// Somebody listed before applicants had a link.
		if l.InterviewApplicant.TokenHash == nil {
			if err := h.linked(ctx, q, l); err != nil {
				return nil, err
			}
		}
	}
	return h, nil
}

func (h *held) read(ctx context.Context, q *store.Queries) error {
	var err error
	if h.days, err = q.InterviewSeasonDays(ctx, &h.row.ID); err != nil {
		return err
	}
	h.listed, err = q.InterviewListed(ctx, h.row.ID)
	return err
}

// holdDay holds one of owner's days, and before it the season it belongs to
// (nil for none).
func (s *Service) holdDay(ctx context.Context, q *store.Queries, owner, id int64) (*held, store.InterviewDay, error) {
	d, err := q.InterviewDay(ctx, store.InterviewDayParams{ID: id, OwnerID: owner})
	if db.NotFound(err) {
		return nil, d, ErrNotFound
	}
	if err != nil {
		return nil, d, err
	}
	var h *held
	was := d.SeasonID
	if was != nil {
		if h, err = s.hold(ctx, q, owner, *was); err != nil {
			return nil, d, err
		}
	}
	d, err = q.InterviewDayLock(ctx, store.InterviewDayLockParams{ID: id, OwnerID: owner})
	if db.NotFound(err) {
		return nil, d, ErrNotFound
	}
	if err == nil && (was == nil) != (d.SeasonID == nil) || was != nil && d.SeasonID != nil && *was != *d.SeasonID {
		err = ErrChanged
	}
	return h, d, err
}

// settled is what follows a change once it is stored, also when the page that
// asked for it was closed meanwhile.
func (s *Service) settled(ctx context.Context, h *held) {
	if h == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	s.mailDates(ctx, h)
	for _, token := range h.ended {
		if err := s.d.Calls.EndMeetingOf(ctx, h.row.OwnerID, token); err != nil {
			s.d.Log.WarnContext(ctx, "interviews: a call was not ended", "err", err)
		}
	}
}

func (h *held) day(id int64) (store.InterviewDay, bool) {
	r, ok := find(h.days, func(d store.InterviewSeasonDaysRow) bool { return d.InterviewDay.ID == id })
	return r.InterviewDay, ok
}

// over says whether a day of the season is past: its date is, in its zone.
func (h *held) over(id int64) bool {
	d, ok := h.day(id)
	return ok && dayOver(d, h.s.d.Now())
}

func dayOver(d store.InterviewDay, now time.Time) bool {
	return !now.Before(whole{day: d}.at(24 * 60))
}

func (h *held) one(id int64) (*store.InterviewListedRow, error) {
	i := slices.IndexFunc(h.listed, func(l store.InterviewListedRow) bool { return l.InterviewApplicant.ID == id })
	if i < 0 {
		return nil, ErrNotFound
	}
	return &h.listed[i], nil
}

// elsewhere refuses somebody a second day to come.
func (h *held) elsewhere(l store.InterviewListedRow) error {
	d, _ := h.day(l.DayID)
	return fault.Conflict("interview_elsewhere", fmt.Sprintf("%s is on the interview day of %s", l.InterviewApplicant.Name, d.HeldOn.Time.Format("2 January 2006")))
}

// list puts the applicants of a day who are not on the season's list there.
// One whose address it has is that applicant.
func (h *held) list(ctx context.Context, q *store.Queries, day int64) error {
	if h == nil {
		return nil
	}
	people, err := q.InterviewPeople(ctx, day)
	if err != nil {
		return err
	}
	here := map[int64]bool{}
	for _, p := range people {
		if p.ApplicantID != nil {
			here[*p.ApplicantID] = true
		}
	}
	for _, p := range people {
		if p.RoomID != nil || p.ApplicantID != nil {
			continue
		}
		i := slices.IndexFunc(h.listed, func(l store.InterviewListedRow) bool {
			return p.Email != "" && strings.EqualFold(l.InterviewApplicant.Email, p.Email) && !here[l.InterviewApplicant.ID]
		})
		if i < 0 {
			if i, err = h.add(ctx, q, Named{Name: p.Name, Email: p.Email}, p.Out); err != nil {
				return err
			}
		}
		l := &h.listed[i]
		// Two days to come are one too many; one that is over is history.
		if past := h.over(day); !p.Out && !(past && l.DayID != 0) {
			if l.DayID != 0 && !h.over(l.DayID) {
				return h.elsewhere(*l)
			}
			l.PersonID, l.DayID = p.ID, day
			if !past && l.InterviewApplicant.Declined {
				if err := h.save(ctx, q, l, false); err != nil {
					return err
				}
			}
		}
		here[l.InterviewApplicant.ID] = true
		if err := q.InterviewPersonList(ctx, store.InterviewPersonListParams{ID: p.ID, ApplicantID: &l.InterviewApplicant.ID}); err != nil {
			return err
		}
		if err := q.InterviewPeopleNamed(ctx, l.InterviewApplicant.ID); err != nil {
			return err
		}
	}
	return nil
}

// add puts somebody new on the list and says where in it.
func (h *held) add(ctx context.Context, q *store.Queries, n Named, declined bool) (int, error) {
	if len(h.listed) >= maxListed {
		return 0, ErrSeasonFull
	}
	a, err := q.InterviewListedAdd(ctx, store.InterviewListedAddParams{SeasonID: h.row.ID, Name: n.Name, Email: n.Email, Declined: declined})
	if err != nil {
		return 0, err
	}
	h.listed = append(h.listed, store.InterviewListedRow{InterviewApplicant: a})
	at := len(h.listed) - 1
	return at, h.linked(ctx, q, &h.listed[at])
}

// save stores somebody's name and address as l has them, on their days too.
func (h *held) save(ctx context.Context, q *store.Queries, l *store.InterviewListedRow, declined bool) error {
	l.InterviewApplicant.Declined = declined
	a := l.InterviewApplicant
	if err := q.InterviewListedSave(ctx, store.InterviewListedSaveParams{ID: a.ID, Name: a.Name, Email: a.Email, Declined: declined}); err != nil {
		return err
	}
	return q.InterviewPeopleNamed(ctx, a.ID)
}

// saved brings the list after an applicant who was changed on their day.
func (h *held) saved(ctx context.Context, q *store.Queries, p store.InterviewPerson, n Named, out bool) error {
	if h == nil || p.ApplicantID == nil {
		return nil
	}
	l, err := h.one(*p.ApplicantID)
	if err != nil {
		return err
	}
	declined := l.InterviewApplicant.Declined
	if out != p.Out {
		declined = out
		if out {
			l.PersonID, l.DayID = 0, 0
		} else if l.DayID != 0 && !h.over(l.DayID) {
			return h.elsewhere(*l)
		} else {
			l.PersonID, l.DayID = p.ID, p.DayID
		}
	}
	l.InterviewApplicant.Name, l.InterviewApplicant.Email = n.Name, n.Email
	return h.save(ctx, q, l, declined)
}

// leave takes somebody off a day, as Does not come there does: their places
// become free and the others' times stay.
func (h *held) leave(ctx context.Context, q *store.Queries, person int64) error {
	if err := h.free(ctx, q, person); err != nil {
		return err
	}
	return q.InterviewPersonOut(ctx, store.InterviewPersonOutParams{ID: person, Out: true})
}

func (h *held) free(ctx context.Context, q *store.Queries, person int64) error {
	calls, err := q.InterviewMeetingsOf(ctx, &person)
	if err != nil {
		return err
	}
	h.ended = append(h.ended, calls...)
	return q.InterviewPlacesOut(ctx, &person)
}

// put puts somebody on a day (0: on none), and takes them off the day to come
// they were on. Their link, their application and whom they never meet go with
// them. Where somebody has begun a score sheet on them they stay as one who
// does not come, and so does the sheet; a day that is over stays as it was.
func (h *held) put(ctx context.Context, q *store.Queries, l *store.InterviewListedRow, day int64) error {
	rows, err := q.InterviewPeopleOf(ctx, &l.InterviewApplicant.ID)
	if err != nil {
		return err
	}
	to, ok := h.day(day)
	if day != 0 && !ok {
		return ErrNotFound
	}
	if day != 0 && h.over(day) || day == 0 && l.DayID != 0 && h.over(l.DayID) {
		return ErrOver
	}
	rows = slices.DeleteFunc(rows, func(r store.InterviewPeopleOfRow) bool { return h.over(r.InterviewPerson.DayID) })
	// The row they have on the new day from now on: one there already, or
	// else one that can go there.
	at := slices.IndexFunc(rows, func(r store.InterviewPeopleOfRow) bool { return r.InterviewPerson.DayID == day })
	if at < 0 && day != 0 {
		at = slices.IndexFunc(rows, func(r store.InterviewPeopleOfRow) bool { return !r.Sheets })
	}
	for i, r := range rows {
		if i != at && !r.InterviewPerson.Out {
			if err := h.leave(ctx, q, r.InterviewPerson.ID); err != nil {
				return err
			}
		}
	}
	l.PersonID, l.DayID = 0, day
	if day == 0 {
		return nil
	}
	if w := l.InterviewApplicant.WaitDay; w != nil && *w == day {
		if err := h.wait(ctx, q, l, nil); err != nil {
			return err
		}
	}
	if r, _ := find(h.days, func(r store.InterviewSeasonDaysRow) bool { return r.InterviewDay.ID == day }); r.Applicants >= maxPeople {
		return ErrTooMany
	}
	if at < 0 {
		if l.PersonID, err = h.s.add(ctx, q, day, nil, Named{Name: l.InterviewApplicant.Name, Email: l.InterviewApplicant.Email}); err != nil {
			return err
		}
		if err := q.InterviewPersonList(ctx, store.InterviewPersonListParams{ID: l.PersonID, ApplicantID: &l.InterviewApplicant.ID}); err != nil {
			return err
		}
	} else {
		p := rows[at].InterviewPerson
		l.PersonID = p.ID
		if p.DayID == day {
			if err := q.InterviewPersonOut(ctx, store.InterviewPersonOutParams{ID: p.ID, Out: false}); err != nil {
				return err
			}
		} else {
			if err := h.free(ctx, q, p.ID); err != nil {
				return err
			}
			if err := q.InterviewPersonMove(ctx, store.InterviewPersonMoveParams{ID: p.ID, DayID: day}); err != nil {
				return err
			}
			if err := q.InterviewApartMove(ctx, store.InterviewApartMoveParams{Person: p.ID, Day: day}); err != nil {
				return err
			}
		}
	}
	if to.Blind {
		return q.InterviewNumbers(ctx, day)
	}
	return nil
}

// inSeason runs fn on one of owner's seasons and answers with it as it is
// then.
func (s *Service) inSeason(ctx context.Context, owner, id int64, fn func(q *store.Queries, h *held) error) (Season, error) {
	var h *held
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		var err error
		if h, err = s.hold(ctx, q, owner, id); err != nil {
			return err
		}
		if err := fn(q, h); err != nil {
			return err
		}
		if h.row, err = q.InterviewSeason(ctx, store.InterviewSeasonParams{ID: id, OwnerID: owner}); err != nil {
			return err
		}
		if err := h.settle(ctx, q); err != nil {
			return err
		}
		return h.read(ctx, q)
	})
	if err != nil {
		return Season{}, err
	}
	s.settled(ctx, h)
	return h.shown(), nil
}

// shown is the season for its organiser.
func (h *held) shown() Season {
	out := Season{ID: h.row.ID, Title: h.row.Title, Notice: int(h.row.Notice), Days: []SeasonDay{}, Applicants: []Listed{}, Mail: h.s.mailOn()}
	waiting := map[int64]int{}
	for _, l := range h.listed {
		if w := l.InterviewApplicant.WaitDay; w != nil {
			waiting[*w]++
		}
	}
	for _, r := range h.days {
		d := r.InterviewDay
		one := SeasonDay{Brief: Brief{ID: d.ID, Title: d.Title, Day: d.HeldOn.Time.Format(time.DateOnly), Applicants: int(r.Applicants), Interviewers: int(r.Interviewers), Season: &h.row.ID},
			Until: h.until(d).Format(time.DateOnly), Waiting: waiting[d.ID], Changes: int(r.Changes)}
		if d.OpenPlaces != nil {
			one.Places = int(*d.OpenPlaces)
		}
		out.Days = append(out.Days, one)
	}
	for _, l := range h.listed {
		a := l.InterviewApplicant
		one := Listed{ID: a.ID, Name: a.Name, Email: a.Email, State: h.state(l), Wait: a.WaitDay, Link: h.s.datesLink(a), InvitedAt: a.InvitedAt, Undelivered: a.Undelivered}
		if a.Email != "" && h.toInvite(l) {
			out.ToInvite++
		}
		if l.DayID != 0 {
			one.Day = &l.DayID
		}
		out.Applicants = append(out.Applicants, one)
	}
	return out
}

// state is where somebody on the list stands. It is worked out, never stored.
func (h *held) state(l store.InterviewListedRow) string {
	switch {
	case l.InterviewApplicant.Declined:
		return "out"
	case l.DayID != 0 && h.over(l.DayID):
		return "interviewed"
	case l.DayID != 0:
		return "chosen"
	case l.InterviewApplicant.WaitDay != nil:
		return "waiting"
	case l.InterviewApplicant.InvitedAt != nil:
		return "invited"
	}
	return "added"
}

// Seasons are the person's seasons, the latest first.
func (s *Service) Seasons(ctx context.Context, owner int64) ([]SeasonBrief, error) {
	rows, err := s.q.InterviewSeasonsOf(ctx, owner)
	out := make([]SeasonBrief, 0, len(rows))
	for _, r := range rows {
		out = append(out, SeasonBrief{ID: r.ID, Title: r.Title, Applicants: int(r.Applicants)})
	}
	return out, err
}

// NewSeason begins a season.
func (s *Service) NewSeason(ctx context.Context, owner int64, title string) (Season, error) {
	title, err := cleanName(title, 200)
	if err != nil {
		return Season{}, err
	}
	row, err := s.q.InterviewSeasonAdd(ctx, store.InterviewSeasonAddParams{OwnerID: owner, Title: title})
	return (&held{s: s, row: row}).shown(), err
}

// Season is one of the person's seasons.
func (s *Service) Season(ctx context.Context, owner, id int64) (Season, error) {
	row, err := s.q.InterviewSeason(ctx, store.InterviewSeasonParams{ID: id, OwnerID: owner})
	if db.NotFound(err) {
		return Season{}, ErrNoSeason
	}
	if err != nil {
		return Season{}, err
	}
	h := &held{s: s, row: row}
	if err := h.read(ctx, s.q); err != nil {
		return Season{}, err
	}
	if slices.ContainsFunc(h.listed, func(l store.InterviewListedRow) bool { return l.InterviewApplicant.TokenHash == nil }) {
		return s.inSeason(ctx, owner, id, func(*store.Queries, *held) error { return nil })
	}
	return h.shown(), nil
}

// SaveSeason sets a season's name, and until when a date can be changed.
func (s *Service) SaveSeason(ctx context.Context, owner, id int64, in SeasonSettings) (Season, error) {
	title, err := cleanName(in.Title, 200)
	if err != nil {
		return Season{}, err
	}
	if in.Notice < 0 || in.Notice > 90 {
		return Season{}, ErrNotice
	}
	return s.inSeason(ctx, owner, id, func(q *store.Queries, h *held) error {
		notice := h.row.Notice
		if in.Notice != 0 {
			notice = int32(in.Notice)
		}
		return q.InterviewSeasonSave(ctx, store.InterviewSeasonSaveParams{ID: id, Title: title, Notice: notice})
	})
}

// DeleteSeason deletes a season and its list. Its days stay, each by itself.
func (s *Service) DeleteSeason(ctx context.Context, owner int64, name string, id int64) error {
	return db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		h, err := s.hold(ctx, q, owner, id)
		if err != nil {
			return err
		}
		if err := q.InterviewSeasonDelete(ctx, id); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Actor{ID: owner, Name: name}, AuditSeasonDeleted, audit.Target{Type: "interview_season", ID: id},
			map[string]any{"applicants": len(h.listed)})
	})
}

// PutInSeason puts a day into a season (0: takes it out of the one it is in).
// Its applicants come onto the list; taken out, they stay on the list too,
// without a day.
func (s *Service) PutInSeason(ctx context.Context, owner, id, season int64) (Day, error) {
	if season == 0 {
		return s.change(ctx, owner, id, func(q *store.Queries, w whole) error {
			if w.season != nil {
				// They stay on the day: nobody's date has changed.
				maps.DeleteFunc(w.season.before, func(_ int64, d store.InterviewSeasonDaysRow) bool { return d.InterviewDay.ID == id })
			}
			if err := q.InterviewDayUnlist(ctx, id); err != nil {
				return err
			}
			if err := q.InterviewWaitsEnd(ctx, &id); err != nil {
				return err
			}
			return q.InterviewDaySeason(ctx, store.InterviewDaySeasonParams{ID: id})
		})
	}
	_, err := s.inSeason(ctx, owner, season, func(q *store.Queries, h *held) error {
		d, err := q.InterviewDayLock(ctx, store.InterviewDayLockParams{ID: id, OwnerID: owner})
		switch {
		case db.NotFound(err):
			return ErrNotFound
		case err != nil:
			return err
		case d.SeasonID != nil:
			return ErrInSeason
		case len(h.days) >= maxSeasonDays:
			return ErrSeasonFull
		}
		if err := q.InterviewDaySeason(ctx, store.InterviewDaySeasonParams{ID: id, SeasonID: &season}); err != nil {
			return err
		}
		if err := h.read(ctx, q); err != nil {
			return err
		}
		return h.list(ctx, q, id)
	})
	if err != nil {
		return Day{}, err
	}
	return s.Get(ctx, owner, id)
}

// AddListed adds people to a season's list. One whose address is there
// already is left out, so the same list can be given twice.
func (s *Service) AddListed(ctx context.Context, owner, id int64, people []Named) (Season, error) {
	for i := range people {
		var err error
		if people[i], err = people[i].clean(); err != nil {
			return Season{}, err
		}
	}
	return s.inSeason(ctx, owner, id, func(q *store.Queries, h *held) error {
		have := map[string]bool{}
		for _, l := range h.listed {
			have[strings.ToLower(l.InterviewApplicant.Email)] = true
		}
		for _, p := range people {
			key := strings.ToLower(p.Email)
			if key != "" && have[key] {
				continue
			}
			have[key] = true
			if _, err := h.add(ctx, q, p, false); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListedChange is what the organiser changes of an applicant on the list;
// what is absent stays, so a form left open undoes nothing of theirs.
type ListedChange struct {
	Name  string `json:"name" minLength:"1" maxLength:"100"`
	Email string `json:"email" maxLength:"254"`
	Out   *bool  `json:"out,omitempty" doc:"Does not come: they are taken off a day to come"`
	Day   *int64 `json:"day,omitempty" doc:"Put them on this interview day; 0: on none"`
}

// SaveListed changes an applicant on the list.
func (s *Service) SaveListed(ctx context.Context, owner, id, applicant int64, in ListedChange) (Season, error) {
	n, err := Named{Name: in.Name, Email: in.Email}.clean()
	if err != nil {
		return Season{}, err
	}
	return s.inSeason(ctx, owner, id, func(q *store.Queries, h *held) error {
		l, err := h.one(applicant)
		if err != nil {
			return err
		}
		l.InterviewApplicant.Name, l.InterviewApplicant.Email = n.Name, n.Email
		out := or(in.Out, l.InterviewApplicant.Declined)
		day := or(in.Day, l.DayID)
		if day != l.DayID && day != 0 {
			out = false
		}
		if err := h.save(ctx, q, l, out); err != nil {
			return err
		}
		if out && l.DayID != 0 && !h.over(l.DayID) {
			day = 0
		}
		if day == l.DayID {
			return nil
		}
		return h.put(ctx, q, l, day)
	})
}

// DeleteListed deletes an applicant from the list and from every day of the
// season, with the scores on them.
func (s *Service) DeleteListed(ctx context.Context, owner, id, applicant int64) (Season, error) {
	var gone []store.InterviewPerson
	out, err := s.inSeason(ctx, owner, id, func(q *store.Queries, h *held) error {
		if _, err := h.one(applicant); err != nil {
			return err
		}
		rows, err := q.InterviewPeopleOf(ctx, &applicant)
		if err != nil {
			return err
		}
		for _, r := range rows {
			p := r.InterviewPerson
			gone = append(gone, p)
			if err := h.free(ctx, q, p.ID); err != nil {
				return err
			}
			if _, err := q.InterviewPersonDelete(ctx, store.InterviewPersonDeleteParams{ID: p.ID, DayID: p.DayID}); err != nil {
				return err
			}
		}
		return q.InterviewListedDelete(ctx, applicant)
	})
	if err == nil {
		s.forgotten(ctx, owner, gone, nil)
	}
	return out, err
}
