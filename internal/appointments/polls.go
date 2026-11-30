package appointments

// Date polls: the owner proposes times, shares the link, and people say
// yes, maybe or no to each with their name (an email is optional and
// only used to invite them). The owner picks the winning time and it
// becomes an event in their calendar with everyone who gave an address
// invited: written as an ordinary event (pim.CreateEvent), so Calendar's
// scheduling sends the invitations and brings back the answers.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/mail"
	"hearth/internal/pim"
)

// Poll is a date poll as its owner sees it.
type Poll struct {
	ID          int64  `json:"id"`
	Token       string `json:"token"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Location    string `json:"location"`
	Zone        string `json:"zone"`
	CalendarID  int64  `json:"calendarId"`
	// Closed with Chosen when a time was picked (and the event made).
	Closed  bool         `json:"closed"`
	Chosen  int64        `json:"chosen"`
	Votes   int32        `json:"votes"`
	Options []PollOption `json:"options"`
	People  []PollVote   `json:"people"`
	Created time.Time    `json:"created"`
}

// PollOption is one proposed time with its counts.
type PollOption struct {
	ID    int64     `json:"id"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	Yes   int       `json:"yes"`
	Maybe int       `json:"maybe"`
}

// PollVote is one participant's answers, option id to yes, maybe or no.
type PollVote struct {
	ID      int64             `json:"id"`
	Name    string            `json:"name"`
	Email   string            `json:"email"`
	Answers map[string]string `json:"answers"`
}

// PollInput is a new poll or a change to one. Options are matched by
// their times: ones that stay keep their answers.
type PollInput struct {
	Title       string     `json:"title" minLength:"1" maxLength:"200"`
	Description string     `json:"description" maxLength:"5000"`
	Location    string     `json:"location" maxLength:"2000"`
	Zone        string     `json:"zone" maxLength:"64"`
	CalendarID  int64      `json:"calendarId"`
	Options     []Interval `json:"options" minItems:"1" maxItems:"60"`
}

// answerValues are what a participant may say to one time.
var answerValues = map[string]bool{"yes": true, "maybe": true, "no": true}

func (in *PollInput) clean() error {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return fault.Invalid("title", "Give the poll a name")
	}
	if pim.LoadZone(in.Zone) == nil {
		return fault.Invalid("zone", "Unknown time zone")
	}
	if len(in.Options) == 0 || len(in.Options) > 60 {
		return fault.Invalid("options", "Propose one to sixty times")
	}
	for _, o := range in.Options {
		if !o.End.After(o.Start) || o.End.Sub(o.Start) > 24*time.Hour {
			return fault.Invalid("options", "A time ends after it starts, within a day")
		}
	}
	return nil
}

func (s *Service) pollOf(ctx context.Context, q *store.Queries, r store.ApptPoll, votes int32, full bool) (Poll, error) {
	p := Poll{ID: r.ID, Token: r.Token, URL: s.origin + "/p/poll/" + r.Token, Title: r.Title, Description: r.Description,
		Location: r.Location, Zone: r.Zone, Closed: r.ClosedAt != nil, Votes: votes, Created: r.CreatedAt,
		Options: []PollOption{}, People: []PollVote{}}
	if r.CalendarID != nil {
		p.CalendarID = *r.CalendarID
	}
	if r.ChosenOption != nil {
		p.Chosen = *r.ChosenOption
	}
	if !full {
		return p, nil
	}
	opts, err := q.ApptPollOptions(ctx, r.ID)
	if err != nil {
		return p, err
	}
	vs, err := q.ApptPollVotes(ctx, r.ID)
	if err != nil {
		return p, err
	}
	idx := map[string]int{}
	for i, o := range opts {
		p.Options = append(p.Options, PollOption{ID: o.ID, Start: o.StartsAt, End: o.EndsAt})
		idx[strconv.FormatInt(o.ID, 10)] = i
	}
	for _, v := range vs {
		pv := PollVote{ID: v.ID, Name: v.Name, Email: v.Email, Answers: map[string]string{}}
		_ = json.Unmarshal(v.Answers, &pv.Answers)
		for k, a := range pv.Answers {
			if i, ok := idx[k]; ok {
				switch a {
				case "yes":
					p.Options[i].Yes++
				case "maybe":
					p.Options[i].Maybe++
				}
			}
		}
		p.People = append(p.People, pv)
	}
	p.Votes = int32(len(vs))
	return p, nil
}

// Polls lists a person's polls, newest first, without their answers.
func (s *Service) Polls(ctx context.Context, u pim.User) ([]Poll, error) {
	rows, err := s.q.ApptPolls(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Poll, 0, len(rows))
	for _, r := range rows {
		p, _ := s.pollOf(ctx, s.q, store.ApptPoll{ID: r.ID, OwnerID: r.OwnerID, Token: r.Token, Title: r.Title, Description: r.Description,
			Location: r.Location, Zone: r.Zone, CalendarID: r.CalendarID, ChosenOption: r.ChosenOption, EventUid: r.EventUid,
			ClosedAt: r.ClosedAt, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}, r.Votes, false)
		out = append(out, p)
	}
	return out, nil
}

// PollFor reads one of a person's polls with its times and answers.
func (s *Service) PollFor(ctx context.Context, u pim.User, id int64) (Poll, error) {
	r, err := s.q.ApptPoll(ctx, store.ApptPollParams{ID: id, OwnerID: u.ID})
	if err != nil {
		return Poll{}, notFound(err)
	}
	return s.pollOf(ctx, s.q, r, 0, true)
}

// CreatePoll makes a poll.
func (s *Service) CreatePoll(ctx context.Context, u pim.User, in PollInput) (Poll, error) {
	if err := in.clean(); err != nil {
		return Poll{}, err
	}
	if err := s.writableCalendar(ctx, u, in.CalendarID); err != nil {
		return Poll{}, err
	}
	var out Poll
	err := s.tx(ctx, func(q *store.Queries) error {
		r, err := q.ApptCreatePoll(ctx, store.ApptCreatePollParams{OwnerID: u.ID, Token: randomHex(12), Title: in.Title,
			Description: in.Description, Location: in.Location, Zone: in.Zone, CalendarID: &in.CalendarID})
		if err != nil {
			return err
		}
		for _, o := range in.Options {
			if err := q.ApptAddPollOption(ctx, store.ApptAddPollOptionParams{PollID: r.ID, StartsAt: o.Start, EndsAt: o.End}); err != nil {
				return err
			}
		}
		out, err = s.pollOf(ctx, q, r, 0, true)
		return err
	})
	return out, err
}

// UpdatePoll changes an open poll: its words and its times (a time
// taken away takes its answers with it).
func (s *Service) UpdatePoll(ctx context.Context, u pim.User, id int64, in PollInput) (Poll, error) {
	if err := in.clean(); err != nil {
		return Poll{}, err
	}
	if err := s.writableCalendar(ctx, u, in.CalendarID); err != nil {
		return Poll{}, err
	}
	var out Poll
	err := s.tx(ctx, func(q *store.Queries) error {
		cur, err := q.ApptPoll(ctx, store.ApptPollParams{ID: id, OwnerID: u.ID})
		if err != nil {
			return notFound(err)
		}
		if cur.ClosedAt != nil {
			return ErrClosed
		}
		r, err := q.ApptUpdatePoll(ctx, store.ApptUpdatePollParams{ID: id, OwnerID: u.ID, Title: in.Title, Description: in.Description,
			Location: in.Location, Zone: in.Zone, CalendarID: &in.CalendarID})
		if err != nil {
			return err
		}
		have, err := q.ApptPollOptions(ctx, id)
		if err != nil {
			return err
		}
		for _, h := range have {
			keep := slices.ContainsFunc(in.Options, func(o Interval) bool { return o.Start.Equal(h.StartsAt) && o.End.Equal(h.EndsAt) })
			if !keep {
				if err := q.ApptDeletePollOption(ctx, store.ApptDeletePollOptionParams{ID: h.ID, PollID: id}); err != nil {
					return err
				}
			}
		}
		for _, o := range in.Options {
			if err := q.ApptAddPollOption(ctx, store.ApptAddPollOptionParams{PollID: id, StartsAt: o.Start, EndsAt: o.End}); err != nil {
				return err
			}
		}
		out, err = s.pollOf(ctx, q, r, 0, true)
		return err
	})
	return out, err
}

// DeletePoll removes a poll and its answers (an event made from it stays).
func (s *Service) DeletePoll(ctx context.Context, u pim.User, id int64) error {
	n, err := s.q.ApptDeletePoll(ctx, store.ApptDeletePollParams{ID: id, OwnerID: u.ID})
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// DeleteVote removes one participant's answers from a poll of the owner's.
func (s *Service) DeleteVote(ctx context.Context, u pim.User, pollID, voteID int64) error {
	n, err := s.q.ApptDeleteVote(ctx, store.ApptDeleteVoteParams{ID: voteID, OwnerID: u.ID, PollID: pollID})
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// Schedule closes a poll on one of its times: an event in the poll's
// calendar, with every participant who gave a real address invited.
func (s *Service) Schedule(ctx context.Context, u pim.User, id, optionID int64) (Poll, error) {
	r, err := s.q.ApptPoll(ctx, store.ApptPollParams{ID: id, OwnerID: u.ID})
	if err != nil {
		return Poll{}, notFound(err)
	}
	if r.ClosedAt != nil {
		return Poll{}, ErrClosed
	}
	p, err := s.pollOf(ctx, s.q, r, 0, true)
	if err != nil {
		return Poll{}, err
	}
	i := slices.IndexFunc(p.Options, func(o PollOption) bool { return o.ID == optionID })
	if i < 0 {
		return Poll{}, ErrNotFound
	}
	if r.CalendarID == nil {
		return Poll{}, fault.Invalid("calendarId", "Choose a calendar of yours for the event")
	}
	coll, err := s.pim.Collection(ctx, u, *r.CalendarID)
	if err != nil || !coll.Writable {
		return Poll{}, fault.Invalid("calendarId", "Choose a calendar of yours for the event")
	}
	opt := p.Options[i]
	loc := zoneOf(r.Zone)
	ev := pim.Event{Title: r.Title, Location: r.Location, Description: r.Description, TimeZone: loc.String(),
		Start: opt.Start.In(loc).Format("2006-01-02T15:04:05"), End: opt.End.In(loc).Format("2006-01-02T15:04:05")}
	seen := map[string]bool{strings.ToLower(u.Email): true}
	for _, v := range p.People {
		e := strings.ToLower(strings.TrimSpace(v.Email))
		if e == "" || seen[e] || mail.Placeholder(e) || v.Answers[strconv.FormatInt(optionID, 10)] == "no" {
			continue
		}
		seen[e] = true
		ev.Attendees = append(ev.Attendees, pim.Attendee{Email: e, Name: v.Name, Role: "REQ-PARTICIPANT", PartStat: "NEEDS-ACTION", RSVP: true})
	}
	made, err := s.pim.CreateEvent(ctx, u, coll, ev)
	if err != nil {
		return Poll{}, err
	}
	closed, err := s.q.ApptClosePoll(ctx, store.ApptClosePollParams{ID: id, ChosenOption: &optionID, EventUid: made.UID})
	if errors.Is(err, errNoRows) {
		return Poll{}, ErrClosed
	}
	if err != nil {
		return Poll{}, err
	}
	return s.pollOf(ctx, s.q, closed, 0, true)
}

// VoteInput is what a participant sends.
type VoteInput struct {
	Name    string
	Email   string
	Answers map[int64]string
}

// pollByToken reads a poll by its public address, with its times and
// answers.
func (s *Service) pollByToken(ctx context.Context, token string) (store.ApptPoll, Poll, error) {
	r, err := s.q.ApptPollByToken(ctx, token)
	if err != nil {
		return r, Poll{}, notFound(err)
	}
	p, err := s.pollOf(ctx, s.q, r, 0, true)
	return r, p, err
}

// Vote records a participant's answers, or changes them when voteToken
// names their earlier ones. It returns the secret that lets them change
// their answers later.
func (s *Service) Vote(ctx context.Context, pollToken, voteToken string, in VoteInput) (string, error) {
	r, p, err := s.pollByToken(ctx, pollToken)
	if err != nil {
		return "", err
	}
	if r.ClosedAt != nil {
		return "", ErrClosed
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Email = strings.TrimSpace(in.Email)
	if in.Name == "" || len(in.Name) > 200 {
		return "", fault.Invalid("name", "Give your name")
	}
	if in.Email != "" && (len(in.Email) > 320 || mail.Placeholder(in.Email)) {
		return "", ErrBadEmail
	}
	answers := map[string]string{}
	for _, o := range p.Options {
		a := in.Answers[o.ID]
		if !answerValues[a] {
			a = "no"
		}
		answers[strconv.FormatInt(o.ID, 10)] = a
	}
	raw, _ := json.Marshal(answers)
	if voteToken != "" {
		v, err := s.q.ApptPollVoteByToken(ctx, store.ApptPollVoteByTokenParams{TokenHash: tokenHash(voteToken), PollID: r.ID})
		if err == nil {
			_, err = s.q.ApptUpdateVote(ctx, store.ApptUpdateVoteParams{ID: v.ID, Name: in.Name, Email: in.Email, Answers: raw})
			return voteToken, err
		}
		if !errors.Is(err, errNoRows) {
			return "", err
		}
	}
	token, hash := newToken()
	if _, err := s.q.ApptCreateVote(ctx, store.ApptCreateVoteParams{PollID: r.ID, Name: in.Name, Email: in.Email, Answers: raw, TokenHash: hash}); err != nil {
		return "", err
	}
	s.notify(ctx, r.OwnerID, in.Name+" answered "+r.Title, "/appointments/polls/"+strconv.FormatInt(r.ID, 10))
	return token, nil
}

// myVote is a participant's own answers, by their secret.
func (s *Service) myVote(ctx context.Context, pollID int64, voteToken string) (store.ApptPollVote, bool) {
	if voteToken == "" {
		return store.ApptPollVote{}, false
	}
	v, err := s.q.ApptPollVoteByToken(ctx, store.ApptPollVoteByTokenParams{TokenHash: tokenHash(voteToken), PollID: pollID})
	return v, err == nil
}

// voteAnswers reads a stored vote's answers (option id to yes, maybe, no).
func voteAnswers(v store.ApptPollVote) map[string]string {
	out := map[string]string{}
	_ = json.Unmarshal(v.Answers, &out)
	return out
}
