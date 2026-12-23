package talk

import (
	"context"
	"slices"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/notifications"
)

// A meeting's lobby (docs/decisions.md, "Talk meetings: the lobby and the
// chat"). Whoever has the link may ask to come in; the organiser and the
// Hearth people among the event's attendees (talk_meetings.invitees, kept
// by the calendar hook) come in without asking, and so does everyone when
// the organiser chose "Let people in directly" (open_door). Anyone else
// knocks: their knock is a row in talk_meeting_waits, part of the meeting's
// room, so it goes when the meeting ends.
//
// Who lets people in follows Talk's rooms: in a group any member may add
// people and only the owner may take them out; in a meeting the members
// are the organiser and the event's Hearth people, so each of them may let
// someone in or turn them away, and only the organiser changes the door.
//
// The waiting page knocks every few seconds by asking for the call
// (MeetingCall): the knock is the request that gets them in the moment
// they are let in, and one gone quiet for twenty seconds is no longer
// listed. Those in the call hear of a newcomer over LiveKit's data
// channel (topic "hearth.lobby"), so their page asks for the list at once
// instead of polling.

// Refusals of the lobby.
var (
	// ErrLobby: the visitor knocked and waits to be let in.
	ErrLobby = fault.New(409, "talk_meeting_lobby", "Waiting for someone to let you in")
	// ErrTurnedAway: someone in the meeting decided not to let them in.
	ErrTurnedAway = fault.New(403, "talk_meeting_turned_away", "You were not let into this meeting")
	// ErrNotAdmitter: only the organiser and the event's Hearth people
	// let others in.
	ErrNotAdmitter = fault.New(403, "talk_not_admitter", "Only the organiser and the people invited can let others in")
)

// LobbyTopic is the data channel topic that says a meeting's lobby
// changed.
const LobbyTopic = "hearth.lobby"

// Lobby states as the meeting's page sees them for its visitor.
const (
	LobbyNone     = ""         // comes straight in
	LobbyAsk      = "ask"      // will wait to be let in
	LobbyWaiting  = "waiting"  // knocked, waits
	LobbyAdmitted = "admitted" // was let in
	LobbyRefused  = "refused"  // was turned away
)

// Waiter is someone waiting in a meeting's lobby, as those who let people
// in see them.
type Waiter struct {
	// Who is how the call knows them: a person's id, a guest's negated.
	Who   int64     `json:"who"`
	Name  string    `json:"name"`
	Since time.Time `json:"since"`
}

// invited: the visitor is the organiser or one of the event's Hearth
// people. They come in freely and may let others in.
func invited(m store.TalkMeetingByTokenRow, v Visitor) bool {
	return v.User != 0 && (v.User == m.OwnerID || slices.Contains(m.Invitees, v.User))
}

// lobbyOf is where the visitor stands: straight in, or their knock's
// state (LobbyAsk before the first).
func lobbyOf(ctx context.Context, q *store.Queries, m store.TalkMeetingByTokenRow, v Visitor) (string, error) {
	if m.OpenDoor || invited(m, v) {
		return LobbyNone, nil
	}
	st, err := q.TalkMeetingWaitState(ctx, store.TalkMeetingWaitStateParams{RoomID: *m.RoomID, Who: v.identity()})
	if db.NotFound(err) {
		return LobbyAsk, nil
	}
	return st, err
}

// knock is the visitor asking to come in: nil once they may (straight in
// or let in), ErrLobby while they wait, ErrTurnedAway when refused. A
// first knock (or one after a long silence) tells those in the call, and
// any knock the organiser when nobody there can let them in.
func (s *Service) knock(ctx context.Context, q *store.Queries, m store.TalkMeetingByTokenRow, v Visitor) error {
	if m.OpenDoor || invited(m, v) {
		return nil
	}
	k, err := q.TalkMeetingKnock(ctx, store.TalkMeetingKnockParams{RoomID: *m.RoomID, Who: v.identity(), Name: v.Name})
	if err != nil {
		return err
	}
	switch k.State {
	case LobbyAdmitted:
		return nil
	case LobbyRefused:
		return ErrTurnedAway
	}
	nudged := k.Fresh && s.tellLobby(ctx, q, *m.RoomID)
	if !k.Told && !s.heardInside(ctx, q, m) {
		s.tellOrganiser(ctx, q, m, v)
	}
	if k.Fresh && !nudged {
		s.tellInPlugNmeet(ctx, m, v.Name)
	}
	return ErrLobby
}

// heardInside: someone who may let people in is in the meeting's Talk
// call, where their page shows who waits. A guest there cannot, whoever
// else has the page open. One whose browser went away is in the call for
// LiveKit a little longer: every knock asks again, so that only delays the
// notification.
func (s *Service) heardInside(ctx context.Context, q *store.Queries, m store.TalkMeetingByTokenRow) bool {
	if s.d.LiveKit == nil {
		return false
	}
	c, err := q.TalkLiveCall(ctx, *m.RoomID)
	return err == nil && slices.ContainsFunc(c.People, func(id int64) bool { return id > 0 && invited(m, Visitor{User: id}) })
}

// tellOrganiser notifies the organiser that someone waits, when nobody who
// may let them in is in a call of Talk's to see it: they are not there, or
// inside another service's meeting, whose page does not show Hearth's
// lobby. Once while anyone waits, and read when they are let in or turned
// away.
func (s *Service) tellOrganiser(ctx context.Context, q *store.Queries, m store.TalkMeetingByTokenRow, v Visitor) {
	if s.d.Notify == nil {
		return
	}
	if n, err := q.TalkMeetingTell(ctx, store.TalkMeetingTellParams{RoomID: *m.RoomID, Who: v.identity()}); err != nil || n == 0 {
		return
	}
	announce, err := s.d.Notify.Notify(ctx, nil, m.OwnerID, notifications.KindCalendar, v.Name+" is waiting to join "+m.Title, meetingPath(m))
	if err != nil {
		s.d.Log.Warn("talk: organiser not told of the lobby", "err", err)
		return
	}
	announce()
}

// tellLobby nudges those in the meeting's call that the lobby changed;
// their pages ask for it again. Nobody in a call: nobody to nudge (pages
// outside a call ask now and then by themselves), and false.
func (s *Service) tellLobby(ctx context.Context, q *store.Queries, room int64) bool {
	if s.d.LiveKit == nil {
		return false
	}
	c, err := q.TalkLiveCall(ctx, room)
	if err != nil {
		return false
	}
	if err := s.d.LiveKit.sendData(ctx, c.ID, LobbyTopic, []byte(`{"lobby":1}`)); err != nil {
		s.d.Log.Warn("talk: lobby not told", "call", c.ID, "err", err)
	}
	return true
}

// waiting lists who waits now, for someone who may let them in.
func waiting(ctx context.Context, q *store.Queries, room int64) ([]Waiter, error) {
	rows, err := q.TalkMeetingWaiting(ctx, room)
	if err != nil {
		return nil, err
	}
	out := make([]Waiter, len(rows))
	for i, r := range rows {
		out[i] = Waiter{Who: r.Who, Name: r.Name, Since: r.AskedAt}
	}
	return out, nil
}

// DecideLobby lets people in (admit) or turns them away, by who the call
// knows them as; none named: everyone waiting. Only the organiser and the
// event's Hearth people decide.
func (s *Service) DecideLobby(ctx context.Context, token string, v Visitor, who []int64, admit bool) error {
	q := store.New(s.d.Pool)
	m, err := s.openMeeting(ctx, q, token)
	if err != nil {
		return err
	}
	if !invited(m, v) {
		return ErrNotAdmitter
	}
	state := LobbyRefused
	if admit {
		state = LobbyAdmitted
	}
	if who == nil {
		who = []int64{}
	}
	n, err := q.TalkMeetingDecide(ctx, store.TalkMeetingDecideParams{State: state, RoomID: *m.RoomID, Who: who})
	if err == nil && n > 0 {
		s.tellLobby(ctx, q, *m.RoomID)
		if s.d.Notify != nil {
			if w, err := waiting(ctx, q, *m.RoomID); err == nil && len(w) == 0 {
				_ = s.d.Notify.ReadAt(ctx, m.OwnerID, notifications.KindCalendar, meetingPath(m), "")
			}
		}
	}
	return err
}

// SetMeetingDoor is the organiser's "Let people in directly": open, nobody
// waits from now on, and those waiting are let in.
func (s *Service) SetMeetingDoor(ctx context.Context, owner int64, token string, open bool) error {
	q := store.New(s.d.Pool)
	m, err := s.openMeeting(ctx, q, token)
	if err != nil {
		return err
	}
	if m.OwnerID != owner {
		return ErrNotOrganiser
	}
	if _, err := q.TalkMeetingDoor(ctx, store.TalkMeetingDoorParams{OpenDoor: open, Token: token, OwnerID: owner}); err != nil {
		return orEnded(err)
	}
	if open {
		return s.DecideLobby(ctx, token, Visitor{User: owner}, nil, true)
	}
	return nil
}

// OpenDoorIn opens the door of a meeting just made, in the caller's
// transaction (a booking: who booked is expected).
func (s *Service) OpenDoorIn(ctx context.Context, q *store.Queries, owner int64, token string) error {
	_, err := q.TalkMeetingDoor(ctx, store.TalkMeetingDoorParams{OpenDoor: true, Token: token, OwnerID: owner})
	return orEnded(err)
}

// orEnded: a meeting row not updated is one that ended meanwhile.
func orEnded(err error) error {
	if db.NotFound(err) {
		return ErrMeetingEnded
	}
	return err
}
