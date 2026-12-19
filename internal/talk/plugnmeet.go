package talk

import (
	"context"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/plugnmeet"
)

// No external address or credential goes into a meeting's link. A new
// connection cannot take over invitations made under an old account.
var ErrPlugNmeetOff = fault.New(503, "plugnmeet_unavailable", "This meeting service is unavailable. Try again later")

func (s *Service) PlugNmeetConnectionID() string {
	if s.d.PlugNmeet == nil {
		return ""
	}
	return s.d.PlugNmeet.ConnectionID()
}

// MeetingUsesPlugNmeet distinguishes external invitations on an edit.
// The event stores only the token, so mutable invitation text is irrelevant.
func (s *Service) MeetingUsesPlugNmeet(ctx context.Context, token string) (bool, error) {
	return store.New(s.d.Pool).TalkMeetingUsesPlugNmeet(ctx, token)
}

// CreatePlugNmeet makes a pending link. Only the calendar hook can set
// its real times. A failed or delayed save cannot open an unbounded room.
func (s *Service) CreatePlugNmeet(ctx context.Context, owner int64, title string) (Meeting, error) {
	var m Meeting
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		var err error
		m, err = s.CreatePlugNmeetIn(ctx, q, owner, title, time.Now(), nil)
		return err
	})
	if err != nil {
		return Meeting{}, err
	}
	return m, nil
}

// CreatePlugNmeetIn pins the connection and the opaque room in the
// caller's transaction. No provider traffic occurs until someone joins.
func (s *Service) CreatePlugNmeetIn(ctx context.Context, q *store.Queries, owner int64, title string, start time.Time, end *time.Time) (Meeting, error) {
	connection := s.PlugNmeetConnectionID()
	if connection == "" {
		return Meeting{}, ErrPlugNmeetOff
	}
	enabled, err := q.TalkMeetingHostEnabled(ctx, owner)
	if err != nil {
		return Meeting{}, err
	}
	if !enabled {
		return Meeting{}, fault.Forbidden
	}
	return s.createMeetingIn(ctx, q, owner, title, start, end, connection)
}

func (s *Service) plugNmeetReady(m store.TalkMeetingByTokenRow) bool {
	return m.PlugnmeetConnectionID != nil && *m.PlugnmeetConnectionID != "" &&
		*m.PlugnmeetConnectionID == s.PlugNmeetConnectionID() && m.PlugnmeetRoomID != nil &&
		m.EndsAt != nil && m.ExpiresAt != nil && m.EndedAt == nil
}

// A provider requires a finite capacity for a meeting. Keep this policy
// fixed for the life of a room. No recording or delegated host by default.
const plugNmeetParticipants = 100

// plugNmeetVisit reads the current invitation and visitor on every check.
// Only the first check needs to knock. Subsequent checks must see an
// admission, without rewriting the lobby row or notifying the host again.
func (s *Service) plugNmeetVisit(token string, visitor func(context.Context) (Visitor, error)) plugnmeet.Authorize {
	knocked := false
	return func(ctx context.Context) (plugnmeet.Visit, error) {
		var out plugnmeet.Visit
		q := store.New(s.d.Pool)
		m, err := s.openMeeting(ctx, q, token)
		if err != nil {
			return out, err
		}
		if !s.plugNmeetReady(m) {
			return out, ErrPlugNmeetOff
		}
		v, err := visitor(ctx)
		if err != nil {
			return out, err
		}
		if v.identity() == 0 {
			return out, ErrNoVisitor
		}
		if !knocked {
			if err := s.knock(ctx, q, m, v); err != nil {
				return out, err
			}
			knocked = true
		} else {
			state, err := lobbyOf(ctx, q, m, v)
			if err != nil {
				return out, err
			}
			switch state {
			case LobbyNone, LobbyAdmitted:
			case LobbyRefused:
				return out, ErrTurnedAway
			default:
				return out, ErrLobby
			}
		}
		out.Occurrence = plugnmeet.Occurrence{
			RoomID: *m.PlugnmeetRoomID, ConnectionID: *m.PlugnmeetConnectionID, OwnerID: m.OwnerID,
			ExpiresAt: *m.ExpiresAt, Title: m.Title, Preset: plugnmeet.Meeting, Limit: plugNmeetParticipants,
		}
		out.UserID, out.GuestID = v.User, v.Guest
		if v.Guest != 0 {
			out.GuestName = v.Name
		}
		return out, nil
	}
}

// RescheduleConferenceIn moves the original room under the reservation
// lock. A stale tab must never move a replacement or a closed meeting.
func (s *Service) RescheduleConferenceIn(ctx context.Context, q *store.Queries, b store.ApptBooking, start, end time.Time) error {
	if b.Meeting == nil || !end.After(start) || b.PlugnmeetConnectionID == nil ||
		*b.PlugnmeetConnectionID == "" || *b.PlugnmeetConnectionID != s.PlugNmeetConnectionID() {
		return ErrPlugNmeetOff
	}
	active, err := q.TalkMeetingHostEnabled(ctx, b.OwnerID)
	if err != nil {
		return err
	}
	if !active {
		return ErrPlugNmeetOff
	}
	n, err := q.TalkRescheduleConference(ctx, store.TalkRescheduleConferenceParams{
		Token: *b.Meeting, OwnerID: b.OwnerID, PreviousStart: b.StartsAt, PreviousEnd: b.EndsAt,
		StartsAt: start, EndsAt: end, NextRoomID: plugnmeet.NewRoomID(), Grace: MeetingGrace.Seconds(),
		PlugnmeetConnectionID: b.PlugnmeetConnectionID,
	})
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrPlugNmeetOff
	}
	return nil
}

// JoinPlugNmeet issues a short-lived URL for a verified visitor. No direct or
// group call, Talk meeting or guest token for another room can use it.
func (s *Service) JoinPlugNmeet(ctx context.Context, token string, visitor func(context.Context) (Visitor, error)) (string, error) {
	if s.d.PlugNmeet == nil {
		return "", ErrPlugNmeetOff
	}
	return s.d.PlugNmeet.Join(ctx, s.plugNmeetVisit(token, visitor))
}
