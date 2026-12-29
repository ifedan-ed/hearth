package talk

import (
	"context"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/quota"
)

// Who came to a meeting (docs/decisions.md, "Meetings, one page"): for its
// organiser alone, a line per person and time held (talk_meeting_times,
// talk_meeting_people), kept as long as the meeting's row (MeetingsKept).
// Hearth knows it in two ways: LiveKit's webhook for a call of its own,
// and for every other service the link it gave someone to join with, which
// says that they opened the meeting from Hearth and nothing more. Neither
// how long anyone stayed nor what they did there is kept.

// MeetingInfo is what a list of meetings says of one of Hearth's own.
type MeetingInfo struct {
	ID        int64
	Token     string
	Title     string
	Owner     int64
	Organiser string
	Starts    time.Time
	// Ends is nil for a series without an end.
	Ends *time.Time
	// Repeats: Starts is only the first time.
	Repeats bool
	// Ended: over, ended or cancelled. Live: people are in its Talk call.
	Ended, Live bool
	Invitees    []int64
	// Records: its organiser allows recording (plugNmeet, BigBlueButton).
	Records bool
	MeetingState
}

// MeetingsOf reads meetings by id as user may see them: those they
// organise and those they were invited to; others are left out.
func (s *Service) MeetingsOf(ctx context.Context, user int64, ids []int64, now time.Time) (map[int64]MeetingInfo, error) {
	out := make(map[int64]MeetingInfo, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	q := store.New(s.d.Pool)
	rows, err := q.MeetingsByID(ctx, store.MeetingsByIDParams{Ids: ids, UserID: user})
	if err != nil {
		return nil, err
	}
	var rooms []int64
	for _, r := range rows {
		if r.RoomID != nil {
			rooms = append(rooms, *r.RoomID)
		}
	}
	live := map[int64]bool{}
	if len(rooms) > 0 {
		in, err := q.MeetingRoomsLive(ctx, rooms)
		if err != nil {
			return nil, err
		}
		for _, id := range in {
			live[id] = true
		}
	}
	for _, r := range rows {
		m := store.TalkMeetingByTokenRow(r)
		st, err := s.stateOf(ctx, m, now)
		if err != nil {
			return nil, err
		}
		out[m.ID] = MeetingInfo{ID: m.ID, Token: m.Token, Title: m.Title, Owner: m.OwnerID, Organiser: displayName(m.OwnerDisplay, m.OwnerUsername),
			Starts: m.StartsAt, Ends: m.EndsAt, Repeats: m.Repeats, Ended: m.EndedAt != nil, Live: m.RoomID != nil && live[*m.RoomID],
			Invitees: m.Invitees, Records: m.PlugnmeetRecording || m.BigbluebuttonRecording, MeetingState: st}
	}
	return out, nil
}

// arrivedBy is arrived for a meeting known by its token.
func (s *Service) arrivedBy(ctx context.Context, token string, who int64) {
	m, err := store.New(s.d.Pool).TalkMeetingByToken(ctx, token)
	if err == nil && m.RoomID != nil {
		s.arrived(ctx, *m.RoomID, who)
	}
}

// arrived notes that who (a person's id, or a guest's negated) came to the
// meeting of a room; a chat's room is no meeting and nothing is noted.
// Joining never waits on it or fails for it.
func (s *Service) arrived(ctx context.Context, room, who int64) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		m, err := q.MeetingForArrival(ctx, room)
		if db.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		at, err := q.MeetingTimeSeen(ctx, store.MeetingTimeSeenParams{MeetingID: m.ID, Repeats: m.Repeats})
		if db.NotFound(err) {
			at, err = q.MeetingTimeAdd(ctx, m.ID)
		}
		if err != nil {
			return err
		}
		if who > 0 {
			return q.MeetingUserCame(ctx, store.MeetingUserCameParams{TimeID: at, UserID: who})
		}
		return q.MeetingGuestCame(ctx, store.MeetingGuestCameParams{TimeID: at, GuestID: -who, RoomID: room})
	})
	if err != nil {
		s.d.Log.WarnContext(ctx, "talk: arrival at a meeting not noted", "room", room, "err", err)
	}
}

// adHocSpan is how long a meeting started on the spot is planned for, and
// adHocOpen how long its link works unless its organiser ends it.
const (
	adHocSpan = time.Hour
	adHocOpen = 12 * time.Hour
)

// StartNow makes a meeting for right now, on no calendar: service is
// "talk", "plugnmeet", or a provider with its connection as the editors
// send it. It gives the provider too ("" for Talk).
func (s *Service) StartNow(ctx context.Context, owner int64, title, provider, connection string) (Meeting, error) {
	start := time.Now()
	switch provider {
	case "", "plugnmeet", bigBlueButton, jitsiMeet:
	default:
		// A connected account schedules it, and only for a time to come.
		start = start.Add(3 * time.Minute)
	}
	end, until := start.Add(adHocSpan), start.Add(adHocOpen)
	if provider == "" && !s.CallsOn() {
		return Meeting{}, ErrCallsOff
	}
	var made Meeting
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		// Nobody chose this hour: a shorter limit shortens it.
		longest, err := quota.LongestMeeting(ctx, q, owner)
		if err != nil {
			return err
		}
		if longest != 0 && longest < adHocSpan {
			end = start.Add(longest)
		}
		switch provider {
		case "":
			made, err = s.CreateMeetingIn(ctx, q, owner, title, start, &end)
		case "plugnmeet":
			made, err = s.CreatePlugNmeetIn(ctx, q, owner, title, start, &end, false)
		default:
			made, err = s.CreateConferenceIn(ctx, q, owner, title, start, &end, provider, connection)
		}
		if err != nil {
			return err
		}
		_, err = q.MeetingOpenUntil(ctx, store.MeetingOpenUntilParams{UntilAt: until, Token: made.Token, OwnerID: owner})
		return err
	})
	if err != nil {
		return Meeting{}, err
	}
	return made, nil
}
