package interviews

import (
	"context"
	"slices"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/talk"
)

// What the organiser changes. Every change holds the day's row, is made in
// one transaction, and answers with the whole day, so the screen shows what
// is stored. Calls nobody has a place in any more end after it.

// change runs fn on one of owner's days.
func (s *Service) change(ctx context.Context, owner, id int64, fn func(q *store.Queries, w whole) error) (Day, error) {
	var after whole
	var before, still []store.InterviewMeetingsRow
	var people []store.InterviewPerson
	var h *held
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		held, d, err := s.holdDay(ctx, q, owner, id)
		if err != nil {
			return err
		}
		h = held
		w, err := readWhole(ctx, q, d)
		if err != nil {
			return err
		}
		people, w.season = w.people, h
		if before, err = q.InterviewMeetings(ctx, id); err != nil {
			return err
		}
		if err := fn(q, w); err != nil {
			return err
		}
		if d, err = q.InterviewDay(ctx, store.InterviewDayParams{ID: id, OwnerID: owner}); err != nil {
			return err
		}
		if d.SeasonID != nil {
			if err := h.list(ctx, q, id); err != nil {
				return err
			}
		}
		if h != nil {
			if err := h.settle(ctx, q); err != nil {
				return err
			}
		}
		if still, err = q.InterviewMeetings(ctx, id); err != nil {
			return err
		}
		if d.Blind {
			if err := q.InterviewNumbers(ctx, id); err != nil {
				return err
			}
		}
		after, err = readWhole(ctx, q, d)
		return err
	})
	if err != nil {
		return Day{}, err
	}
	s.follow(ctx, after, before, still)
	s.forgotten(ctx, owner, people, after.people)
	s.settled(ctx, h)
	return s.shown(after), nil
}

// follow brings the calls made so far after the timetable: those without a
// place and those finished end, the others are open until their new time. The
// change is stored, so this is done also when the page was closed.
func (s *Service) follow(ctx context.Context, w whole, before, still []store.InterviewMeetingsRow) {
	if s.d.Calls == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	for _, m := range before {
		if !slices.Contains(still, m) {
			if err := s.d.Calls.EndMeetingOf(ctx, w.day.OwnerID, m.Token); err != nil {
				s.d.Log.WarnContext(ctx, "interviews: a call was not ended", "err", err)
			}
		}
	}
	tokens := map[int64]string{}
	for _, m := range still {
		tokens[m.ID] = m.Token
	}
	for _, it := range w.items() {
		if it.meeting == nil || tokens[*it.meeting] == "" {
			continue
		}
		if it.finished {
			if err := s.d.Calls.EndMeetingOf(ctx, w.day.OwnerID, tokens[*it.meeting]); err != nil {
				s.d.Log.WarnContext(ctx, "interviews: a finished call was not ended", "err", err)
			}
			continue
		}
		if err := s.d.Calls.ScheduleMeeting(ctx, w.day.OwnerID, tokens[*it.meeting], it.title, it.start, &it.closes, nil); err != nil {
			s.d.Log.WarnContext(ctx, "interviews: a call did not follow its time", "err", err)
		}
	}
}

// NewDay is what a day is begun with.
type NewDay struct {
	Title string `json:"title" minLength:"1" maxLength:"200"`
	Day   string `json:"day" doc:"YYYY-MM-DD"`
	Zone  string `json:"zone" maxLength:"64"`
}

// Create begins a day: interviews of 20 minutes from 9:30, after a welcome.
// season: the one it belongs to, 0 for none.
func (s *Service) Create(ctx context.Context, owner int64, in NewDay, season int64) (Day, error) {
	title, err := cleanName(in.Title, 200)
	if err != nil {
		return Day{}, err
	}
	on, err := dateOf(in.Day)
	if err != nil {
		return Day{}, err
	}
	if err := cleanZone(in.Zone); err != nil {
		return Day{}, err
	}
	var w whole
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		d, err := q.InterviewDayAdd(ctx, store.InterviewDayAddParams{OwnerID: owner, Title: title, HeldOn: on, Zone: in.Zone, Starts: 9*60 + 30, Length: 20, Gap: 5})
		if err != nil {
			return err
		}
		if err := q.InterviewEventAdd(ctx, store.InterviewEventAddParams{DayID: d.ID, Title: "Welcome", Starts: 9 * 60, Length: 30, Who: "everyone", Video: true, Quiet: true}); err != nil {
			return err
		}
		if season != 0 {
			if h, err := s.hold(ctx, q, owner, season); err != nil {
				return err
			} else if len(h.days) >= maxSeasonDays {
				return ErrSeasonFull
			}
			if err := q.InterviewDaySeason(ctx, store.InterviewDaySeasonParams{ID: d.ID, SeasonID: &season}); err != nil {
				return err
			}
			d.SeasonID = &season
		}
		w, err = readWhole(ctx, q, d)
		return err
	})
	return s.shown(w), err
}

// Settings are a day's name and times.
type Settings struct {
	NewDay
	Starts int     `json:"starts" minimum:"0" maximum:"1439" doc:"The first interview, minutes after midnight"`
	Length int     `json:"length" minimum:"5" maximum:"240"`
	Gap    int     `json:"gap" minimum:"0" maximum:"120"`
	Each   int     `json:"each" minimum:"0" maximum:"30" doc:"Interviews for each applicant; 0: one in every room"`
	Events []Event `json:"events" maxItems:"12"`
}

// Save sets a day's name and times. The timetable keeps its rounds, whose
// times follow.
func (s *Service) Save(ctx context.Context, owner, id int64, in Settings) (Day, error) {
	title, err := cleanName(in.Title, 200)
	if err != nil {
		return Day{}, err
	}
	on, err := dateOf(in.Day)
	if err != nil {
		return Day{}, err
	}
	if err := cleanZone(in.Zone); err != nil {
		return Day{}, err
	}
	if in.Starts < 0 || in.Starts > 1439 || in.Length < 5 || in.Length > 240 || in.Gap < 0 || in.Gap > 120 || in.Each < 0 || in.Each > maxRooms {
		return Day{}, ErrBadTimes
	}
	if len(in.Events) > maxEvents {
		return Day{}, ErrTooMany
	}
	return s.change(ctx, owner, id, func(q *store.Queries, w whole) error {
		if err := q.InterviewDaySave(ctx, store.InterviewDaySaveParams{ID: id, Title: title, HeldOn: on, Zone: in.Zone,
			Starts: int32(in.Starts), Length: int32(in.Length), Gap: int32(in.Gap), Each: int32(in.Each)}); err != nil {
			return err
		}
		keep := []int64{}
		for _, e := range in.Events {
			if e.ID != 0 {
				keep = append(keep, e.ID)
			}
		}
		if err := q.InterviewEventsKeep(ctx, store.InterviewEventsKeepParams{DayID: id, Keep: keep}); err != nil {
			return err
		}
		for _, e := range in.Events {
			name, err := cleanName(e.Title, 120)
			if err != nil {
				return err
			}
			if e.Starts < 0 || e.Starts > 1439 || e.Length < 5 || e.Length > 720 || !slices.Contains([]string{"everyone", "applicants", "interviewers"}, e.Who) {
				return ErrBadTimes
			}
			if e.ID == 0 {
				err = q.InterviewEventAdd(ctx, store.InterviewEventAddParams{DayID: id, Title: name, Starts: int32(e.Starts), Length: int32(e.Length), Who: e.Who, Video: e.Video, Quiet: e.Quiet})
			} else {
				_, err = q.InterviewEventSave(ctx, store.InterviewEventSaveParams{ID: e.ID, DayID: id, Title: name, Starts: int32(e.Starts), Length: int32(e.Length), Who: e.Who, Video: e.Video, Quiet: e.Quiet})
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// Delete deletes a day with everybody in it; its links say so.
func (s *Service) Delete(ctx context.Context, owner int64, name string, id int64) error {
	var made []store.InterviewMeetingsRow
	var people []store.InterviewPerson
	var h *held
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		held, d, err := s.holdDay(ctx, q, owner, id)
		if err != nil {
			return err
		}
		h = held
		w, err := readWhole(ctx, q, d)
		if err != nil {
			return err
		}
		people = w.people
		if made, err = q.InterviewMeetings(ctx, id); err != nil {
			return err
		}
		if err := q.InterviewDayDelete(ctx, id); err != nil {
			return err
		}
		if h != nil {
			if err := h.settle(ctx, q); err != nil {
				return err
			}
		}
		return audit.Record(ctx, q, audit.Actor{ID: owner, Name: name}, AuditDeleted, audit.Target{Type: "interview_day", ID: id},
			map[string]any{"applicants": len(w.people) - w.interviewers()})
	})
	if err != nil {
		return err
	}
	s.follow(ctx, whole{day: store.InterviewDay{OwnerID: owner}}, made, nil)
	s.forgotten(ctx, owner, people, nil)
	s.settled(ctx, h)
	return nil
}

func (w whole) interviewers() int {
	n := 0
	for _, p := range w.people {
		if p.RoomID != nil {
			n++
		}
	}
	return n
}

// Named is somebody as they are typed in.
type Named struct {
	ID    int64  `json:"id,omitempty" doc:"Absent for somebody new"`
	Name  string `json:"name" minLength:"1" maxLength:"100"`
	Email string `json:"email,omitempty" maxLength:"254"`
}

func (n Named) clean() (Named, error) {
	var err error
	if n.Name, err = cleanName(n.Name, 100); err != nil {
		return n, err
	}
	n.Email, err = cleanEmail(n.Email)
	return n, err
}

// add gives somebody new their row and their link.
func (s *Service) add(ctx context.Context, q *store.Queries, day int64, room *int64, n Named) (int64, error) {
	p, err := q.InterviewPersonAdd(ctx, store.InterviewPersonAddParams{DayID: day, RoomID: room, Name: n.Name, Email: n.Email})
	if err != nil {
		return 0, err
	}
	return p.ID, q.InterviewPersonLink(ctx, store.InterviewPersonLinkParams{ID: p.ID, LinkNo: p.LinkNo, TokenHash: tokenHash(s.token(p))})
}

// AddApplicants adds people to a day. One whose address is there already is
// left out, so the same list can be given twice.
func (s *Service) AddApplicants(ctx context.Context, owner, id int64, people []Named) (Day, error) {
	for i := range people {
		var err error
		if people[i], err = people[i].clean(); err != nil {
			return Day{}, err
		}
	}
	return s.change(ctx, owner, id, func(q *store.Queries, w whole) error {
		have, n := map[string]bool{}, 0
		for _, p := range w.people {
			if p.RoomID == nil {
				n++
				have[p.Email] = p.Email != ""
			}
		}
		for _, p := range people {
			if have[p.Email] {
				continue
			}
			if n++; n > maxPeople {
				return ErrTooMany
			}
			have[p.Email] = p.Email != ""
			if _, err := s.add(ctx, q, id, nil, p); err != nil {
				return err
			}
		}
		return nil
	})
}

// ApplicantChange is an applicant as the organiser saves them.
type ApplicantChange struct {
	Name  string  `json:"name" minLength:"1" maxLength:"100"`
	Email string  `json:"email" maxLength:"254"`
	Out   bool    `json:"out" doc:"Does not come: their places become free"`
	Apart []int64 `json:"apart" maxItems:"100" doc:"Interviewers they never meet"`
}

// SaveApplicant changes an applicant. The others' times stay.
func (s *Service) SaveApplicant(ctx context.Context, owner, id, person int64, in ApplicantChange) (Day, error) {
	n, err := Named{Name: in.Name, Email: in.Email}.clean()
	if err != nil {
		return Day{}, err
	}
	return s.change(ctx, owner, id, func(q *store.Queries, w whole) error {
		p, ok := find(w.people, func(p store.InterviewPerson) bool { return p.ID == person })
		if !ok || p.RoomID != nil {
			return ErrNotFound
		}
		if _, err := q.InterviewPersonSave(ctx, store.InterviewPersonSaveParams{ID: person, DayID: id, Name: n.Name, Email: n.Email, Out: in.Out}); err != nil {
			return err
		}
		if err := w.season.saved(ctx, q, p, n, in.Out); err != nil {
			return err
		}
		if in.Out {
			if err := q.InterviewPlacesOut(ctx, &person); err != nil {
				return err
			}
		}
		if err := q.InterviewApartClear(ctx, person); err != nil {
			return err
		}
		return q.InterviewApartAdd(ctx, store.InterviewApartAddParams{ApplicantID: person, Interviewers: in.Apart})
	})
}

// DeleteApplicant takes an applicant out of the day.
func (s *Service) DeleteApplicant(ctx context.Context, owner, id, person int64) (Day, error) {
	return s.change(ctx, owner, id, func(q *store.Queries, w whole) error {
		if p, ok := find(w.people, func(p store.InterviewPerson) bool { return p.ID == person }); !ok || p.RoomID != nil {
			return ErrNotFound
		}
		_, err := q.InterviewPersonDelete(ctx, store.InterviewPersonDeleteParams{ID: person, DayID: id})
		return err
	})
}

// NewLink gives somebody another link; the old one opens nothing.
func (s *Service) NewLink(ctx context.Context, owner, id, person int64) (Day, error) {
	return s.change(ctx, owner, id, func(q *store.Queries, w whole) error {
		p, ok := find(w.people, func(p store.InterviewPerson) bool { return p.ID == person })
		if !ok {
			return ErrNotFound
		}
		p.LinkNo++
		return q.InterviewPersonLink(ctx, store.InterviewPersonLinkParams{ID: p.ID, LinkNo: p.LinkNo, TokenHash: tokenHash(s.token(p))})
	})
}

// RoomChange is a room as the organiser saves it: its name and everybody
// who interviews in it.
type RoomChange struct {
	Name   string  `json:"name" minLength:"1" maxLength:"80"`
	People []Named `json:"people" maxItems:"8"`
}

// SaveRoom changes a room, or adds one (room 0). An interviewer left out is
// deleted, with their link.
func (s *Service) SaveRoom(ctx context.Context, owner, id, room int64, in RoomChange) (Day, error) {
	name, err := cleanName(in.Name, 80)
	if err != nil {
		return Day{}, err
	}
	if len(in.People) > maxPerRoom {
		return Day{}, ErrTooMany
	}
	for i := range in.People {
		if in.People[i], err = in.People[i].clean(); err != nil {
			return Day{}, err
		}
	}
	return s.change(ctx, owner, id, func(q *store.Queries, w whole) error {
		if room == 0 {
			if len(w.rooms) >= maxRooms {
				return ErrTooMany
			}
			r, err := q.InterviewRoomAdd(ctx, store.InterviewRoomAddParams{DayID: id, Name: name})
			if err != nil {
				return err
			}
			room = r.ID
		} else if n, err := q.InterviewRoomSave(ctx, store.InterviewRoomSaveParams{ID: room, DayID: id, Name: name}); err != nil || n == 0 {
			if err == nil {
				err = ErrNotFound
			}
			return err
		}
		kept := map[int64]bool{}
		for _, p := range in.People {
			was, ok := find(w.people, func(x store.InterviewPerson) bool { return x.ID == p.ID && x.RoomID != nil && *x.RoomID == room })
			if !ok {
				if _, err := s.add(ctx, q, id, &room, p); err != nil {
					return err
				}
				continue
			}
			kept[was.ID] = true
			if _, err := q.InterviewPersonSave(ctx, store.InterviewPersonSaveParams{ID: was.ID, DayID: id, Name: p.Name, Email: p.Email}); err != nil {
				return err
			}
		}
		for _, x := range w.people {
			if x.RoomID != nil && *x.RoomID == room && !kept[x.ID] {
				if _, err := q.InterviewPersonDelete(ctx, store.InterviewPersonDeleteParams{ID: x.ID, DayID: id}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// DeleteRoom deletes a room with its interviewers and its places.
func (s *Service) DeleteRoom(ctx context.Context, owner, id, room int64) (Day, error) {
	return s.change(ctx, owner, id, func(q *store.Queries, _ whole) error {
		n, err := q.InterviewRoomDelete(ctx, store.InterviewRoomDeleteParams{ID: room, DayID: id})
		if err == nil && n == 0 {
			return ErrNotFound
		}
		return err
	})
}

// WorkOut works the timetable out anew; places set by hand stay.
func (s *Service) WorkOut(ctx context.Context, owner, id int64) (Day, error) {
	return s.change(ctx, owner, id, func(q *store.Queries, w whole) error {
		if err := q.InterviewChangesClear(ctx, id); err != nil {
			return err
		}
		next := workOut(w.problem())
		for _, x := range w.places {
			if !slices.ContainsFunc(next, func(l place) bool { return l.room == x.RoomID && l.round == int(x.Round) }) {
				if err := q.InterviewPlaceDelete(ctx, store.InterviewPlaceDeleteParams{RoomID: x.RoomID, Round: x.Round}); err != nil {
					return err
				}
			}
		}
		for _, l := range next {
			if err := q.InterviewPlaceSet(ctx, l.row()); err != nil {
				return err
			}
		}
		return nil
	})
}

func (l place) row() store.InterviewPlaceSetParams {
	out := store.InterviewPlaceSetParams{RoomID: l.room, Round: int32(l.round), Fixed: l.fixed}
	if l.applicant != 0 {
		out.ApplicantID = &l.applicant
	}
	return out
}

// SetPlace puts an applicant (0: nobody) in a room for a round, by hand. An
// applicant who had that room in another round changes places with whoever is
// here, so both still have their interview there; whoever is elsewhere at
// that time is left without one instead of being put in two rooms. Not fixed: the place is only
// given back to be worked out.
func (s *Service) SetPlace(ctx context.Context, owner, id int64, to Place) (Day, error) {
	return s.change(ctx, owner, id, func(q *store.Queries, w whole) error {
		if _, ok := find(w.rooms, func(r store.InterviewRoom) bool { return r.ID == to.Room }); !ok || to.Round < 0 || to.Round >= len(w.rounds()) {
			return ErrBadPlace
		}
		if !to.Fixed {
			// Given back: the next working out may change it.
			return q.InterviewPlaceRelease(ctx, store.InterviewPlaceReleaseParams{RoomID: to.Room, Round: int32(to.Round)})
		}
		if to.Applicant != 0 {
			if p, ok := find(w.people, func(p store.InterviewPerson) bool { return p.ID == to.Applicant }); !ok || p.RoomID != nil || p.Out {
				return ErrBadPlace
			}
		}
		here, _ := find(w.places, func(x store.InterviewPlace) bool { return x.RoomID == to.Room && int(x.Round) == to.Round })
		if to.Applicant != 0 {
			other, had := find(w.places, func(x store.InterviewPlace) bool {
				return x.RoomID == to.Room && int(x.Round) != to.Round && x.ApplicantID != nil && *x.ApplicantID == to.Applicant
			})
			switch {
			case had && !w.free(here.ApplicantID, other.Round):
				if err := q.InterviewPlaceDelete(ctx, store.InterviewPlaceDeleteParams{RoomID: to.Room, Round: other.Round}); err != nil {
					return err
				}
			case had:
				if err := q.InterviewPlaceSet(ctx, store.InterviewPlaceSetParams{RoomID: to.Room, Round: other.Round, ApplicantID: here.ApplicantID, Fixed: true}); err != nil {
					return err
				}
			}
		}
		return q.InterviewPlaceSet(ctx, place{room: to.Room, round: to.Round, applicant: to.Applicant, fixed: true}.row())
	})
}

// free says whether there is somebody, and they are in no room that round.
func (w whole) free(applicant *int64, round int32) bool {
	return applicant != nil && !slices.ContainsFunc(w.places, func(x store.InterviewPlace) bool {
		return x.Round == round && x.ApplicantID != nil && *x.ApplicantID == *applicant
	})
}

// call is a call for the item, the one it has or a new one, and its token.
func (s *Service) call(ctx context.Context, day int64, id string, may func(w whole, it item) error) (whole, item, string, error) {
	var w whole
	var it item
	var token string
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		d, err := q.InterviewDayLockAny(ctx, day)
		if db.NotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if w, err = readWhole(ctx, q, d); err != nil {
			return err
		}
		var ok bool
		if it, ok = find(w.items(), func(i item) bool { return i.id == id }); !ok || !it.video {
			return ErrNotFound
		}
		if err := may(w, it); err != nil {
			return err
		}
		if it.meeting != nil {
			if token, err = q.InterviewMeetingOpen(ctx, *it.meeting); !db.NotFound(err) {
				return err
			}
		}
		// Open for as long as it may be needed, never less than from now.
		closes := it.closes
		if now := s.d.Now(); closes.Before(now) {
			closes = now.Add(time.Hour)
		}
		var m talk.Meeting
		if m, err = s.d.Calls.CreateMeetingIn(ctx, q, d.OwnerID, it.title, it.start, &closes); err != nil {
			return err
		}
		made, err := q.InterviewMeetingMark(ctx, m.Token)
		if err != nil {
			return err
		}
		token = m.Token
		if it.event != 0 {
			return q.InterviewEventMeeting(ctx, store.InterviewEventMeetingParams{ID: it.event, MeetingID: &made})
		}
		return q.InterviewPlaceMeeting(ctx, store.InterviewPlaceMeetingParams{RoomID: it.room, Round: int32(it.round), MeetingID: &made})
	})
	return w, it, token, err
}

// Join is the organiser's way into a call of the day: its link, which also
// lets in whoever they give it to (residents at a social hour).
func (s *Service) Join(ctx context.Context, owner, day int64, id string) (string, error) {
	if !s.callsOn() {
		return "", ErrNoCalls
	}
	_, _, token, err := s.call(ctx, day, id, func(w whole, _ item) error {
		if w.day.OwnerID != owner {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return s.d.Origin + "/meet/" + token, nil
}
