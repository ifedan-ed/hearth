package talk

import (
	"context"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/meetrec"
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
		m, err = s.CreatePlugNmeetIn(ctx, q, owner, title, time.Now(), nil, false)
		return err
	})
	if err != nil {
		return Meeting{}, err
	}
	return m, nil
}

// CreatePlugNmeetIn pins the connection and the opaque room in the
// caller's transaction. No provider traffic occurs until someone joins.
// record allows recording (a booking page's choice); it needs a recorder
// on the provider.
func (s *Service) CreatePlugNmeetIn(ctx context.Context, q *store.Queries, owner int64, title string, start time.Time, end *time.Time, record bool) (Meeting, error) {
	connection := s.PlugNmeetConnectionID()
	if connection == "" {
		return Meeting{}, ErrPlugNmeetOff
	}
	if record && !s.PlugNmeetRecorder() {
		return Meeting{}, ErrNoRecorder
	}
	enabled, err := q.TalkMeetingHostEnabled(ctx, owner)
	if err != nil {
		return Meeting{}, err
	}
	if !enabled {
		return Meeting{}, fault.Forbidden
	}
	room := plugnmeet.NewRoomID()
	return s.createMeetingIn(ctx, q, owner, title, start, end, store.TalkCreateMeetingParams{
		PlugnmeetConnectionID: &connection, PlugnmeetRoomID: &room, PlugnmeetRecording: record,
	})
}

func (s *Service) plugNmeetReady(m store.TalkMeetingByTokenRow) bool {
	return m.PlugnmeetConnectionID != nil && *m.PlugnmeetConnectionID != "" &&
		*m.PlugnmeetConnectionID == s.PlugNmeetConnectionID() && m.PlugnmeetRoomID != nil &&
		m.EndsAt != nil && m.ExpiresAt != nil && m.EndedAt == nil
}

// A provider requires a finite capacity for a meeting. Keep this policy
// fixed for the life of a room. No recording (unless the organiser allows
// it) or delegated host by default.
const plugNmeetParticipants = 100

// plugNmeetOccurrence is a ready meeting's room (plugNmeetReady).
func plugNmeetOccurrence(m store.TalkMeetingByTokenRow) plugnmeet.Occurrence {
	return plugnmeet.Occurrence{
		RoomID: *m.PlugnmeetRoomID, ConnectionID: *m.PlugnmeetConnectionID, OwnerID: m.OwnerID,
		ExpiresAt: *m.ExpiresAt, Title: m.Title, Preset: plugnmeet.Meeting, Limit: plugNmeetParticipants,
		Recorder: m.PlugnmeetRecording, MeetingID: m.ID,
	}
}

// tellInPlugNmeet shows the organiser, inside the plugNmeet room, that
// someone waits in Hearth's lobby. Beside the visitor's knock, which never
// waits for it: Hearth's own notification has gone out either way.
func (s *Service) tellInPlugNmeet(ctx context.Context, m store.TalkMeetingByTokenRow, name string) {
	if s.d.PlugNmeet == nil || !s.plugNmeetReady(m) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	go func() {
		defer cancel()
		if err := s.d.PlugNmeet.TellHost(ctx, plugNmeetOccurrence(m), name+" is waiting. Let them in on the Hearth page"); err != nil {
			s.d.Log.Warn("talk: plugNmeet not told of the lobby", "meeting", m.ID, "err", err)
		}
	}()
}

// plugNmeetVisit reads the current invitation and visitor on every check.
// Only the first check needs to knock. Subsequent checks must see an
// admission, without rewriting the lobby row or notifying the host again.
func (s *Service) plugNmeetVisit(token string, visitor func(context.Context) (Visitor, error), first *int64) plugnmeet.Authorize {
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
		v, err := s.checkProviderVisitor(ctx, q, m, visitor, first)
		if err != nil {
			return out, err
		}
		out.Occurrence = plugNmeetOccurrence(m)
		out.UserID, out.GuestID = v.User, v.Guest
		if v.Guest != 0 {
			out.GuestName = v.Name
		}
		return out, nil
	}
}

// JoinPlugNmeet issues a short-lived URL for a verified visitor. No direct or
// group call, Talk meeting or guest token for another room can use it.
func (s *Service) JoinPlugNmeet(ctx context.Context, token string, visitor func(context.Context) (Visitor, error)) (string, error) {
	if s.d.PlugNmeet == nil {
		return "", ErrPlugNmeetOff
	}
	var first int64
	url, err := s.d.PlugNmeet.Join(ctx, s.plugNmeetVisit(token, visitor, &first))
	if err == nil {
		s.arrivedBy(ctx, token, first)
	}
	return url, err
}

// ErrNoRecorder: recording was asked for where the provider has no recorder.
var ErrNoRecorder = fault.Invalid("plugnmeet_no_recorder", "This meeting service cannot record")

// PlugNmeetRecorder says whether organisers may allow recording in
// plugNmeet meetings (the provider has a recorder: PLUGNMEET_RECORDING).
func (s *Service) PlugNmeetRecorder() bool { return s.d.PlugNmeet.Recorder() }

// BigBlueButtonRecorder says the same of BigBlueButton meetings
// (BIGBLUEBUTTON_RECORDING).
func (s *Service) BigBlueButtonRecorder() bool { return s.d.BigBlueButton.Recorder() }

// SetMeetingRecording is the organiser's "Allow recording" for a plugNmeet
// or BigBlueButton meeting. A change moves the meeting to a new provider room with the new
// policy; people in a session open at that moment join again.
func (s *Service) SetMeetingRecording(ctx context.Context, owner int64, token string, on bool) error {
	q := store.New(s.d.Pool)
	m, err := s.openMeeting(ctx, q, token)
	if err != nil {
		return err
	}
	if m.OwnerID != owner {
		return ErrNotOrganiser
	}
	recorder, was := s.PlugNmeetRecorder(), m.PlugnmeetRecording
	if m.BigbluebuttonConnectionID != nil {
		recorder, was = s.BigBlueButtonRecorder(), m.BigbluebuttonRecording
	}
	if on && !recorder {
		return ErrNoRecorder
	}
	if !s.plugNmeetReady(m) && !s.bigBlueButtonReady(m) {
		return ErrPlugNmeetOff
	}
	_, err = q.TalkMeetingRecording(ctx, store.TalkMeetingRecordingParams{
		Recording: on, NextRoomID: plugnmeet.NewRoomID(), Token: token, OwnerID: owner,
	})
	if err == nil && was != on {
		s.closeProviderRooms(ctx)
	}
	return orEnded(err)
}

// MeetingRecordings lists the recordings of a meeting saved in its
// organiser's Files, for the organiser only (others: ErrNotOrganiser).
func (s *Service) MeetingRecordings(ctx context.Context, owner int64, token string) ([]meetrec.Saved, error) {
	q := store.New(s.d.Pool)
	m, err := q.TalkMeetingByToken(ctx, token)
	if db.NotFound(err) {
		return nil, ErrNoMeeting
	}
	if err != nil {
		return nil, err
	}
	if m.OwnerID != owner {
		return nil, ErrNotOrganiser
	}
	return meetrec.MeetingRecordings(ctx, q, m.ID, owner)
}
