package interviews

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/lookback"
	"hearth/internal/talk"
)

// A person's own page (/interview/<token>): their part of the day, and the
// way into its calls. Applicants and interviewers have the same page with
// their own part in it. Their link is all they need.

// early is how long before its time interviewers find a call open, and
// everybody a welcome.
const early = 10 * time.Minute

// item is one thing on the day: an interview or what everybody does.
type item struct {
	// id is "e<event>" or "r<room>-<round>".
	id         string
	title      string
	event      int64
	room       int64
	round      int
	applicant  int64
	who        string
	start, end time.Time
	// closes is when nobody comes in any more: the time between included.
	closes  time.Time
	video   bool
	quiet   bool
	meeting *int64
	// finished: an interviewer ended it. extra: minutes added to it, out of
	// the time between; spare is how many can still be.
	finished     bool
	extra, spare int
}

// items are the whole day's, in order.
func (w whole) items() []item {
	var out []item
	for _, e := range w.events {
		end := w.at(int(e.Starts + e.Length))
		out = append(out, item{id: "e" + strconv.FormatInt(e.ID, 10), title: e.Title, event: e.ID, who: e.Who,
			start: w.at(int(e.Starts)), end: end, closes: end.Add(early), video: e.Video, quiet: e.Quiet, meeting: e.MeetingID})
	}
	starts := w.rounds()
	for _, x := range w.places {
		l := placeOf(x)
		if l.applicant == 0 {
			continue
		}
		r, _ := find(w.rooms, func(r store.InterviewRoom) bool { return r.ID == l.room })
		from := starts[l.round]
		it := item{id: "r" + strconv.FormatInt(l.room, 10) + "-" + strconv.Itoa(l.round), title: r.Name, room: l.room, round: l.round,
			applicant: l.applicant, start: w.at(from), end: w.at(from + int(w.day.Length)), closes: w.at(from + int(w.day.Length+w.day.Gap)), video: true, meeting: x.MeetingID,
			extra: int(x.Extra), spare: int(w.day.Gap - x.Extra)}
		it.end = it.end.Add(time.Duration(x.Extra) * time.Minute)
		// One finished before the day was moved to a later time is not.
		if x.FinishedAt != nil && !x.FinishedAt.Before(it.start) {
			it.finished = true
			if x.FinishedAt.Before(it.closes) {
				it.closes = *x.FinishedAt
			}
		}
		out = append(out, it)
	}
	slices.SortStableFunc(out, func(a, b item) int { return cmp.Or(a.start.Compare(b.start), cmp.Compare(a.room, b.room)) })
	return out
}

// has says whether the item is part of this person's day.
func (it item) has(p store.InterviewPerson) bool {
	switch {
	case p.Out:
		return false
	case it.event != 0:
		return it.who == "everyone" || (it.who == "applicants") == (p.RoomID == nil)
	case p.RoomID == nil:
		return it.applicant == p.ID
	}
	return it.room == *p.RoomID
}

// opens is when this person may come in: an applicant not before their
// interview, so nobody meets them early; anybody else a little before, but
// not while what they have before it is still on.
func (it item) opens(p store.InterviewPerson, day []item) time.Time {
	if it.event == 0 && p.RoomID == nil {
		return it.start
	}
	at := it.start.Add(-early)
	for _, b := range day {
		if !b.start.Before(it.start) || !b.has(p) {
			continue
		}
		over := b.closes
		if b.event != 0 {
			over = b.end
		}
		if over.After(at) {
			at = over
		}
	}
	if at.After(it.start) {
		at = it.start
	}
	return at
}

// PageItem is a line of a person's own day.
type PageItem struct {
	ID    string    `json:"id"`
	Title string    `json:"title"`
	Room  string    `json:"room,omitempty"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	// With: who is there, as this person may know it: an applicant's
	// interviewers, an interviewer's applicant.
	With []string `json:"with"`
	// Opens and Closes are when this person can join; absent without video.
	Opens  *time.Time `json:"opens,omitempty"`
	Closes *time.Time `json:"closes,omitempty"`
	// Quiet: they come in with camera and microphone off.
	Quiet bool `json:"quiet,omitempty"`
	// Finished: the interviewer ended it before its time.
	Finished bool `json:"finished"`
	// More: an interviewer can add so many minutes to it.
	More int `json:"more,omitempty"`
	// Applicant is whom an interviewer's sheet is about.
	Applicant int64 `json:"applicant,omitempty"`
	// Sent: the interviewer's sheet on them is sent.
	Sent bool `json:"sent,omitempty"`
}

// Page is a person's own day.
type Page struct {
	Title       string `json:"title"`
	Organiser   string `json:"organiser"`
	Name        string `json:"name"`
	Interviewer bool   `json:"interviewer"`
	// Out: they were taken off the day.
	Out bool `json:"out"`
	// Here: they said today that they have arrived.
	Here  bool       `json:"here"`
	Zone  string     `json:"zone" doc:"The day's own time zone"`
	Now   time.Time  `json:"now" doc:"The server's clock"`
	Items []PageItem `json:"items"`
	// Words are what the organiser wrote to them today, the latest last.
	Words []PageWord `json:"words"`
	// Sheets are an interviewer's on applicants who were moved away.
	Sheets []PageSheet `json:"sheets,omitempty"`
}

// PageSheet is a score sheet without an interview in the person's timetable.
type PageSheet struct {
	Applicant int64  `json:"applicant"`
	Name      string `json:"name"`
	Sent      bool   `json:"sent"`
}

// PageWord is a message of the organiser's.
type PageWord struct {
	ID   int64     `json:"id"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

// byLink is whose link it is.
func (s *Service) byLink(ctx context.Context, token string) (store.InterviewByLinkRow, error) {
	r, err := s.q.InterviewByLink(ctx, tokenHash(token))
	if db.NotFound(err) {
		return r, ErrLink
	}
	if err == nil && r.Closed {
		err = ErrClosed
	}
	return r, err
}

// Page is the day of whoever holds this link.
func (s *Service) Page(ctx context.Context, token string) (Page, error) {
	r, err := s.byLink(ctx, token)
	if err != nil {
		return Page{}, err
	}
	w, err := readWhole(ctx, s.q, r.InterviewDay)
	if err != nil {
		return Page{}, err
	}
	out := pageOf(w, r.InterviewPerson, s.callsOn())
	if r.InterviewPerson.RoomID != nil {
		if err := s.markSent(ctx, &out, w, r.InterviewPerson); err != nil {
			return Page{}, err
		}
	}
	out.Organiser, out.Now = r.Organiser, s.d.Now()
	if at := r.InterviewPerson.HereAt; at != nil {
		out.Here = !at.Before(w.at(0))
	}
	words, err := s.q.InterviewMessagesTo(ctx, store.InterviewMessagesToParams{PersonID: r.InterviewPerson.ID, At: w.at(0)})
	if err != nil {
		return Page{}, err
	}
	for _, m := range words {
		out.Words = append(out.Words, PageWord{ID: m.ID, Text: m.Text, At: m.At})
	}
	slices.Reverse(out.Words)
	// Whether it is noted that the page is open changes nothing here.
	if err := s.q.InterviewPersonSeen(ctx, store.InterviewPersonSeenParams{ID: r.InterviewPerson.ID, Now: out.Now}); err != nil && !lookback.Refused(err) {
		s.d.Log.WarnContext(ctx, "interviews: an open page was not noted", "err", err)
	}
	return out, nil
}

// pageOf is all that a person's link tells them.
func pageOf(w whole, me store.InterviewPerson, calls bool) Page {
	out := Page{Title: w.day.Title, Name: me.Name, Interviewer: me.RoomID != nil, Out: me.Out, Zone: w.day.Zone, Items: []PageItem{}, Words: []PageWord{}}
	day := w.items()
	for _, it := range day {
		if !it.has(me) {
			continue
		}
		line := PageItem{ID: it.id, Title: it.title, Start: it.start, End: it.end, With: []string{}}
		line.Finished, line.Quiet = it.finished, it.quiet
		if it.event == 0 {
			if me.RoomID != nil && !it.finished {
				line.More = min(moreMinutes, it.spare)
			}
			if me.RoomID != nil {
				line.Applicant = it.applicant
			}
			line.Title, line.Room = "Interview", it.title
			for _, p := range w.people {
				if (me.RoomID == nil && p.RoomID != nil && *p.RoomID == it.room) || (me.RoomID != nil && p.ID == it.applicant) {
					line.With = append(line.With, p.Name)
				}
			}
		}
		if it.video && calls {
			opens, closes := it.opens(me, day), it.closes
			line.Opens, line.Closes = &opens, &closes
		}
		out.Items = append(out.Items, line)
	}
	return out
}

// Call lets the holder of a link into one of their calls at its time.
func (s *Service) Call(ctx context.Context, token, id, attempt string, video bool) (talk.Joining, error) {
	if !s.callsOn() {
		return talk.Joining{}, ErrNoCalls
	}
	r, err := s.byLink(ctx, token)
	if err != nil {
		return talk.Joining{}, err
	}
	me := r.InterviewPerson
	_, _, meeting, err := s.call(ctx, me.DayID, id, func(w whole, it item) error {
		// As they are now, with the day held: just taken off it, or given
		// another time, they do not come in.
		now, ok := find(w.people, func(p store.InterviewPerson) bool { return p.ID == me.ID && p.LinkNo == me.LinkNo })
		if !ok || !it.has(now) {
			return ErrNotFound
		}
		if at := s.d.Now(); at.Before(it.opens(now, w.items())) || !at.Before(it.closes) {
			return ErrNotNow
		}
		return nil
	})
	if err != nil {
		return talk.Joining{}, err
	}
	v, err := s.d.Calls.NamedGuest(ctx, meeting, s.guest(me, id, meeting), me.Name)
	if err != nil {
		return talk.Joining{}, err
	}
	v.Attempt = attempt
	return s.d.Calls.MeetingCall(ctx, meeting, v, video)
}

// guest is the secret a person is known by in one call: the same each time
// they come back to it, so they are one person there.
func (s *Service) guest(p store.InterviewPerson, id, meeting string) string {
	return s.secret("guest", strconv.FormatInt(p.ID, 10), id, meeting)
}

// Leave is the holder of a link hanging up. It works after the time too, and
// says nothing of a call that is gone.
func (s *Service) Leave(ctx context.Context, token, id, attempt string, call int64, cancel bool) error {
	if s.d.Calls == nil {
		return nil
	}
	r, err := s.byLink(ctx, token)
	if err != nil {
		return err
	}
	w, err := readWhole(ctx, s.q, r.InterviewDay)
	if err != nil {
		return err
	}
	it, ok := find(w.items(), func(i item) bool { return i.id == id })
	if !ok || it.meeting == nil || !it.has(r.InterviewPerson) {
		return nil
	}
	meeting, err := s.q.InterviewMeetingOpen(ctx, *it.meeting)
	if db.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	v, err := s.d.Calls.NamedGuest(ctx, meeting, s.guest(r.InterviewPerson, id, meeting), r.InterviewPerson.Name)
	if err != nil {
		return err
	}
	v.Attempt, v.CancelJoin = attempt, cancel
	_, err = s.d.Calls.MeetingLeave(ctx, meeting, v, call)
	return err
}

// moreMinutes is what "2 more minutes" adds.
const moreMinutes = 2

// Here is the holder of a link saying that they have arrived.
func (s *Service) Here(ctx context.Context, token string) (Page, error) {
	r, err := s.byLink(ctx, token)
	if err != nil {
		return Page{}, err
	}
	now := s.d.Now()
	if err := s.q.InterviewPersonHere(ctx, store.InterviewPersonHereParams{ID: r.InterviewPerson.ID, HereAt: &now}); err != nil {
		return Page{}, err
	}
	return s.Page(ctx, token)
}

// Finish is an interviewer ending the interview going on: its call closes,
// which sends the applicant back to their page.
func (s *Service) Finish(ctx context.Context, token, id string) (Page, error) {
	return s.lead(ctx, token, id, func(q *store.Queries, it item) error {
		now := s.d.Now()
		return q.InterviewPlaceFinish(ctx, store.InterviewPlaceFinishParams{RoomID: it.room, Round: int32(it.round), FinishedAt: &now})
	})
}

// More is an interviewer adding two minutes to the interview going on, as
// long as the time between holds them: the next one's start never moves.
func (s *Service) More(ctx context.Context, token, id string) (Page, error) {
	return s.lead(ctx, token, id, func(q *store.Queries, it item) error {
		add := min(moreMinutes, it.spare)
		if add <= 0 {
			return ErrNoSpare
		}
		return q.InterviewPlaceExtra(ctx, store.InterviewPlaceExtraParams{RoomID: it.room, Round: int32(it.round), Extra: int32(it.extra + add)})
	})
}

// lead changes an interview while it is on, for one of its interviewers.
func (s *Service) lead(ctx context.Context, token, id string, fn func(q *store.Queries, it item) error) (Page, error) {
	r, err := s.byLink(ctx, token)
	if err != nil {
		return Page{}, err
	}
	me := r.InterviewPerson
	if me.RoomID == nil {
		return Page{}, ErrNotFound
	}
	_, err = s.change(ctx, r.InterviewDay.OwnerID, me.DayID, func(q *store.Queries, w whole) error {
		it, ok := find(w.items(), func(i item) bool { return i.id == id })
		if !ok || it.event != 0 || !it.has(me) {
			return ErrNotFound
		}
		if now := s.d.Now(); now.Before(it.start) || !now.Before(it.closes) {
			return ErrNotNow
		}
		return fn(q, it)
	})
	if err != nil {
		return Page{}, err
	}
	return s.Page(ctx, token)
}

// inCall is the holder of a link in the call of a common session, as Talk
// knows them there. Interviews have no rooms to split into.
func (s *Service) inCall(ctx context.Context, token, id string, call int64) (talk.CallSide, error) {
	if !s.callsOn() {
		return talk.CallSide{}, ErrNoCalls
	}
	r, err := s.byLink(ctx, token)
	if err != nil {
		return talk.CallSide{}, err
	}
	w, err := readWhole(ctx, s.q, r.InterviewDay)
	if err != nil {
		return talk.CallSide{}, err
	}
	it, ok := find(w.items(), func(i item) bool { return i.id == id })
	if !ok || it.event == 0 || it.meeting == nil || !it.has(r.InterviewPerson) {
		return talk.CallSide{}, ErrNotFound
	}
	meeting, err := s.q.InterviewMeetingOpen(ctx, *it.meeting)
	if db.NotFound(err) {
		return talk.CallSide{}, ErrNotNow
	}
	if err != nil {
		return talk.CallSide{}, err
	}
	v, err := s.d.Calls.NamedGuest(ctx, meeting, s.guest(r.InterviewPerson, id, meeting), r.InterviewPerson.Name)
	if err != nil {
		return talk.CallSide{}, err
	}
	return s.d.Calls.MeetingCallSide(ctx, meeting, v, call)
}

// Rooms are a common session's breakout rooms for the holder of a link: which
// one is theirs and until when. The organiser makes them, in Talk; who else
// is in which is not said.
func (s *Service) Rooms(ctx context.Context, token, id string, call int64) (talk.Breakouts, error) {
	side, err := s.inCall(ctx, token, id, call)
	if err != nil {
		return talk.Breakouts{}, err
	}
	b, err := s.d.Calls.BreakoutState(ctx, side)
	if err != nil {
		return talk.Breakouts{}, err
	}
	b.Seats = []talk.BreakoutSeat{}
	b.People = slices.DeleteFunc(b.People, func(p talk.BreakoutPerson) bool { return p.Who != b.Me && !slices.Contains(b.Hosts, p.Who) })
	return b, nil
}

// RoomJoin lets the holder of a link into their breakout room, or back.
func (s *Service) RoomJoin(ctx context.Context, token, id string, call int64, room int) (talk.Joining, error) {
	side, err := s.inCall(ctx, token, id, call)
	if err != nil {
		return talk.Joining{}, err
	}
	return s.d.Calls.BreakoutJoin(ctx, side, room)
}

// PageToken is the token in the address of a person's own page.
func PageToken(path string) (string, bool) {
	token, ok := strings.CutPrefix(path, PagePrefix)
	return strings.Trim(token, "/"), ok
}
