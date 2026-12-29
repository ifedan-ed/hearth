package talk

import (
	"context"
	"errors"
	"strings"
	"time"

	"hearth/internal/bigbluebutton"
	"hearth/internal/conferenceapi"
	"hearth/internal/conferenceauth"
	"hearth/internal/conferences"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jitsi"
	"hearth/internal/quota"
)

const (
	bigBlueButton = "bigbluebutton"
	jitsiMeet     = "jitsi"
)

// BigBlueButtonConnectionID identifies the public server selected by the
// operator. A replacement must never inherit earlier invitations.
func (s *Service) BigBlueButtonConnectionID() string {
	if s.d.BigBlueButton == nil {
		return ""
	}
	return s.d.BigBlueButton.ConnectionID()
}

// JitsiConnectionID identifies the configured Jitsi Meet server, as
// BigBlueButtonConnectionID does its server.
func (s *Service) JitsiConnectionID() string {
	if s.d.Jitsi == nil {
		return ""
	}
	return s.d.Jitsi.ConnectionID()
}

// serverConnection is the current connection of a configured server
// (BigBlueButton or Jitsi), and whether provider is one of those.
func (s *Service) serverConnection(provider string) (string, bool) {
	switch provider {
	case bigBlueButton:
		return s.BigBlueButtonConnectionID(), true
	case jitsiMeet:
		return s.JitsiConnectionID(), true
	}
	return "", false
}

// ConferenceConnection checks the organiser's exact choice without
// touching tokens, opening a room or making an external request.
func (s *Service) ConferenceConnection(ctx context.Context, owner int64, provider, connection string) (string, error) {
	return s.ConferenceConnectionIn(ctx, store.New(s.d.Pool), owner, provider, connection)
}

// ConferenceConnectionIn is also used after a booking acquires the owner's
// lock. Reuse its transaction, even with a pool limited to one connection.
func (s *Service) ConferenceConnectionIn(ctx context.Context, q *store.Queries, owner int64, provider, connection string) (string, error) {
	if current, server := s.serverConnection(provider); server {
		if current == "" || connection != "" && connection != current {
			return "", conferences.ErrUnavailable
		}
		active, err := q.TalkMeetingHostEnabled(ctx, owner)
		if err != nil {
			return "", err
		}
		if !active {
			return "", conferences.ErrUnavailable
		}
		return current, nil
	}
	switch conferenceapi.Provider(provider) {
	case conferenceapi.GoogleMeet, conferenceapi.Zoom, conferenceapi.Teams, conferenceapi.Webex:
	default:
		return "", conferences.ErrUnavailable
	}
	if len(connection) != 43 || s.d.Conferences == nil || s.d.Grants == nil {
		return "", conferences.ErrUnavailable
	}
	row, err := q.ConferenceTarget(ctx, store.ConferenceTargetParams{UserID: owner, Provider: provider})
	if db.NotFound(err) {
		return "", conferences.ErrUnavailable
	}
	if err != nil {
		return "", err
	}
	if row.ID != connection || row.Status != "ready" || !s.d.Grants.Registered(conferenceapi.Provider(provider), row.Registration) {
		return "", conferences.ErrUnavailable
	}
	return row.ID, nil
}

// CheckMeetingWindow validates Calendar against the saved provider. A
// policy-only edit of an active Zoom meeting needs no remote reschedule.
func (s *Service) CheckMeetingWindow(ctx context.Context, token, provider, title string, start, end time.Time) error {
	if token != "" {
		m, err := store.New(s.d.Pool).TalkMeetingByToken(ctx, token)
		if db.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		provider = meetingProvider(m)
		if provider == "" || m.EndedAt != nil ||
			m.EndsAt != nil && m.StartsAt.Equal(start) && m.EndsAt.Equal(end) && m.Title == cutTitle(title, maxMeetingTitle) {
			return nil
		}
	}
	return checkProviderWindow(provider, title, start, end)
}

// CheckMeetingLength refuses a time longer than its organiser's meetings
// may last, whichever service holds the meeting: owner's, or the one
// token names. Interviews keep the times of their day.
func (s *Service) CheckMeetingLength(ctx context.Context, owner int64, token string, start, end time.Time) error {
	q := store.New(s.d.Pool)
	if token != "" {
		m, err := q.TalkMeetingByToken(ctx, token)
		if db.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if m.EndedAt != nil || m.Interview {
			return nil
		}
		owner = m.OwnerID
	}
	return quota.CheckMeeting(ctx, q, owner, start, end)
}

func checkProviderWindow(provider, title string, start, end time.Time) error {
	if !end.After(start) {
		return fault.Invalid("meeting_duration", "Choose an end after the meeting starts")
	}
	switch conferenceapi.Provider(provider) {
	case conferenceapi.Zoom:
		if !conferenceapi.ZoomWindow(start, end, time.Now()) {
			return fault.Invalid("zoom_time", "Choose a future start and a Zoom meeting of at most 24 hours")
		}
		fallthrough
	case conferenceapi.Webex:
		if !conferenceapi.WebexWindow(start, end, time.Now()) {
			return fault.Invalid("webex_time", "Choose a future start and a Webex meeting of at most 24 hours")
		}
		fallthrough
	case conferenceapi.Teams:
		if !conferenceapi.ValidTitle(cutTitle(title, maxMeetingTitle)) {
			return fault.Invalid("meeting_title", "Choose a meeting title without line breaks or other control characters")
		}
	}
	return nil
}

// CreateConference prepares an inert link for Calendar. The calendar hook
// supplies the actual time only after the event was stored successfully.
func (s *Service) CreateConference(ctx context.Context, owner int64, title, provider, connection string) (Meeting, error) {
	var made Meeting
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		var err error
		made, err = s.CreateConferenceIn(ctx, q, owner, title, time.Now(), nil, provider, connection)
		return err
	})
	if err != nil {
		return Meeting{}, err
	}
	return made, nil
}

// CreateConferenceIn saves the meeting and any dispatch request together
// with a booking. Only the booking page editor may select a default host.
func (s *Service) CreateConferenceIn(ctx context.Context, q *store.Queries, owner int64, title string, start time.Time, end *time.Time, provider, connection string) (Meeting, error) {
	if connection == "" {
		return Meeting{}, conferences.ErrUnavailable
	}
	if end != nil {
		if err := checkProviderWindow(provider, title, start, *end); err != nil {
			return Meeting{}, err
		}
	}
	pinned, err := s.ConferenceConnectionIn(ctx, q, owner, provider, connection)
	if err != nil {
		return Meeting{}, err
	}
	var row store.TalkCreateMeetingParams
	switch provider {
	case bigBlueButton:
		room := bigbluebutton.NewRoomID()
		row.BigbluebuttonConnectionID, row.BigbluebuttonRoomID = &pinned, &room
	case jitsiMeet:
		room := jitsi.NewRoomID()
		row.JitsiConnectionID, row.JitsiRoomID = &pinned, &room
	default:
		row.ConferenceProvider, row.ConferenceConnectionID = &provider, &pinned
	}
	return s.createMeetingIn(ctx, q, owner, title, start, end, row)
}

// AllowRecordingIn turns recording on for a meeting just made with a
// booking (its page's choice), in the same transaction. No room is open
// yet.
func (s *Service) AllowRecordingIn(ctx context.Context, q *store.Queries, owner int64, token string) error {
	_, err := q.TalkMeetingRecording(ctx, store.TalkMeetingRecordingParams{
		Recording: true, NextRoomID: bigbluebutton.NewRoomID(), Token: token, OwnerID: owner,
	})
	return err
}

// RescheduleConferenceIn moves the meeting under the booking's owner lock.
// Talk bookings share the guard on the original slot, owner and live
// room. The same update checks the connection for external meetings.
func (s *Service) RescheduleConferenceIn(ctx context.Context, q *store.Queries, b store.ApptBooking, start, end time.Time) error {
	if b.Meeting == nil || !end.After(start) {
		return conferences.ErrUnavailable
	}
	switch {
	case b.PlugnmeetConnectionID == nil && b.BigbluebuttonConnectionID == nil && b.JitsiConnectionID == nil &&
		b.ConferenceProvider == nil && b.ConferenceConnectionID == nil:
		if !s.CallsOn() {
			return conferences.ErrUnavailable
		}
	case b.PlugnmeetConnectionID != nil:
		if *b.PlugnmeetConnectionID == "" || *b.PlugnmeetConnectionID != s.PlugNmeetConnectionID() {
			return ErrPlugNmeetOff
		}
		active, err := q.TalkMeetingHostEnabled(ctx, b.OwnerID)
		if err != nil {
			return err
		}
		if !active {
			return ErrPlugNmeetOff
		}
	case b.BigbluebuttonConnectionID != nil && *b.BigbluebuttonConnectionID != "":
		if _, err := s.ConferenceConnectionIn(ctx, q, b.OwnerID, bigBlueButton, *b.BigbluebuttonConnectionID); err != nil {
			return err
		}
	case b.JitsiConnectionID != nil && *b.JitsiConnectionID != "":
		if _, err := s.ConferenceConnectionIn(ctx, q, b.OwnerID, jitsiMeet, *b.JitsiConnectionID); err != nil {
			return err
		}
	case b.ConferenceProvider != nil && b.ConferenceConnectionID != nil:
		if err := checkProviderWindow(*b.ConferenceProvider, b.Title, start, end); err != nil {
			return err
		}
		if _, err := s.ConferenceConnectionIn(ctx, q, b.OwnerID, *b.ConferenceProvider, *b.ConferenceConnectionID); err != nil {
			return err
		}
	default:
		return conferences.ErrUnavailable
	}
	n, err := q.TalkRescheduleConference(ctx, store.TalkRescheduleConferenceParams{
		Token: *b.Meeting, OwnerID: b.OwnerID, PreviousStart: b.StartsAt, PreviousEnd: b.EndsAt,
		StartsAt: start, EndsAt: end, NextRoomID: bigbluebutton.NewRoomID(), Grace: MeetingGrace.Seconds(),
		PlugnmeetConnectionID: b.PlugnmeetConnectionID, BigbluebuttonConnectionID: b.BigbluebuttonConnectionID,
		JitsiConnectionID:  b.JitsiConnectionID,
		ConferenceProvider: b.ConferenceProvider, ConferenceConnectionID: b.ConferenceConnectionID,
	})
	if err != nil {
		return err
	}
	if n != 1 {
		return conferences.ErrUnavailable
	}
	return nil
}

// MeetingUsesProvider checks the saved choice independently of the
// client's description, including when a service has been disabled.
func (s *Service) MeetingUsesProvider(ctx context.Context, token string) (bool, error) {
	return store.New(s.d.Pool).TalkMeetingUsesProvider(ctx, token)
}

func meetingProvider(m store.TalkMeetingByTokenRow) string {
	switch {
	case m.PlugnmeetConnectionID != nil:
		return "plugnmeet"
	case m.BigbluebuttonConnectionID != nil:
		return bigBlueButton
	case m.JitsiConnectionID != nil:
		return jitsiMeet
	case m.ConferenceProvider != nil:
		return *m.ConferenceProvider
	default:
		return ""
	}
}

func conferenceRef(m store.TalkMeetingByTokenRow) conferences.Ref {
	if m.ConferenceProvider == nil || m.ConferenceConnectionID == nil || m.ConferenceRevision == nil {
		return conferences.Ref{}
	}
	return conferences.Ref{MeetingID: m.ID, Revision: *m.ConferenceRevision, Binding: conferenceauth.Binding{
		OwnerID: m.OwnerID, Provider: conferenceapi.Provider(*m.ConferenceProvider), ConnectionID: *m.ConferenceConnectionID,
	}}
}

func (s *Service) bigBlueButtonReady(m store.TalkMeetingByTokenRow) bool {
	return m.BigbluebuttonConnectionID != nil && *m.BigbluebuttonConnectionID != "" &&
		*m.BigbluebuttonConnectionID == s.BigBlueButtonConnectionID() && m.BigbluebuttonRoomID != nil &&
		m.EndsAt != nil && m.ExpiresAt != nil && m.EndedAt == nil
}

func (s *Service) jitsiReady(m store.TalkMeetingByTokenRow) bool {
	return m.JitsiConnectionID != nil && *m.JitsiConnectionID != "" &&
		*m.JitsiConnectionID == s.JitsiConnectionID() && m.JitsiRoomID != nil &&
		m.EndsAt != nil && m.ExpiresAt != nil && m.EndedAt == nil
}

func (s *Service) providerStatus(ctx context.Context, m store.TalkMeetingByTokenRow, out *MeetingView) error {
	switch out.Provider {
	case "plugnmeet":
		if out.Calls = s.plugNmeetReady(m); !out.Calls {
			out.ProviderState = string(conferences.Unavailable)
		}
	case bigBlueButton, jitsiMeet:
		out.Calls = s.bigBlueButtonReady(m) || s.jitsiReady(m)
		if out.Calls {
			out.ProviderState = string(conferences.Ready)
		} else {
			out.ProviderState = string(conferences.Unavailable)
		}
	default:
		state, err := s.d.Conferences.Status(ctx, conferenceRef(m))
		if err != nil {
			return err
		}
		out.ProviderState, out.Calls = string(state), state == conferences.Ready
	}
	return nil
}

// How a meeting stands for its organiser (MeetingStates): what its page
// would tell them, before they open it.
const (
	// MeetingOpen: whoever has the link can come in.
	MeetingOpen = "open"
	// MeetingPreparing: the service is still making it.
	MeetingPreparing = "preparing"
	// MeetingFailed: the service refused to make it.
	MeetingFailed = "failed"
	// MeetingUncertain: the service may have made it; it never said.
	MeetingUncertain = "uncertain"
	// MeetingUnavailable: its service or account is not connected now.
	MeetingUnavailable = "unavailable"
	// MeetingEnded: over, ended or cancelled.
	MeetingEnded = "ended"
)

// MeetingState is one meeting's state and its service ("" for Talk).
type MeetingState struct {
	State, Provider string
}

// MeetingStates says how owner's meetings stand at now, by their tokens.
// One that is not there (forgotten, MeetingsKept days after its end) is
// left out. No provider is asked. The meetings come in one read; each
// open one of a connected account takes one more by its key.
func (s *Service) MeetingStates(ctx context.Context, owner int64, tokens []string, now time.Time) (map[string]MeetingState, error) {
	rows, err := store.New(s.d.Pool).TalkOwnMeetings(ctx, store.TalkOwnMeetingsParams{Tokens: tokens, OwnerID: owner})
	if err != nil {
		return nil, err
	}
	out := make(map[string]MeetingState, len(rows))
	for _, r := range rows {
		m := store.TalkMeetingByTokenRow(r)
		st, err := s.stateOf(ctx, m, now)
		if err != nil {
			return nil, err
		}
		out[m.Token] = st
	}
	return out, nil
}

// stateOf is one meeting's state at now.
func (s *Service) stateOf(ctx context.Context, m store.TalkMeetingByTokenRow, now time.Time) (MeetingState, error) {
	st := MeetingState{Provider: meetingProvider(m), State: MeetingOpen}
	v := MeetingView{Provider: st.Provider, Calls: s.CallsOn()}
	switch {
	case m.OwnerDisabled || m.EndedAt != nil || m.RoomID == nil || m.ExpiresAt != nil && !m.ExpiresAt.After(now):
		st.State = MeetingEnded
		v.Calls = true
	case st.Provider != "":
		if err := s.providerStatus(ctx, m, &v); err != nil {
			return MeetingState{}, err
		}
	}
	if !v.Calls {
		switch conferences.State(v.ProviderState) {
		case conferences.Pending:
			st.State = MeetingPreparing
		case conferences.Failed:
			st.State = MeetingFailed
		case conferences.Uncertain:
			st.State = MeetingUncertain
		default:
			st.State = MeetingUnavailable
		}
	}
	return st, nil
}

// A join may include several checks around a provider round trip. Only
// the first knocks. A later check can neither switch visitors nor reopen
// the lobby for someone who was refused in the meantime.
func (s *Service) checkProviderVisitor(ctx context.Context, q *store.Queries, m store.TalkMeetingByTokenRow, visitor func(context.Context) (Visitor, error), first *int64) (Visitor, error) {
	if visitor == nil {
		return Visitor{}, ErrNoVisitor
	}
	v, err := visitor(ctx)
	if err != nil {
		return Visitor{}, err
	}
	if v.identity() == 0 || v.User != 0 && v.Guest != 0 {
		return Visitor{}, ErrNoVisitor
	}
	if *first == 0 {
		if err := s.knock(ctx, q, m, v); err != nil {
			return Visitor{}, err
		}
		*first = v.identity()
		return v, nil
	}
	if v.identity() != *first {
		return Visitor{}, ErrNoVisitor
	}
	state, err := lobbyOf(ctx, q, m, v)
	if err != nil {
		return Visitor{}, err
	}
	switch state {
	case LobbyNone, LobbyAdmitted:
		return v, nil
	case LobbyRefused:
		return Visitor{}, ErrTurnedAway
	default:
		return Visitor{}, ErrLobby
	}
}

var (
	// ErrMeetingBusy: the meeting service has no server free.
	ErrMeetingBusy = fault.New(503, "meeting_service_busy", "The meeting service has no room free now. Try again in a few minutes")
	// ErrMeetingSetup: the administrator has to finish the service's setup.
	ErrMeetingSetup = fault.New(503, "meeting_service_setup", "The meeting service is not fully set up. Ask your administrator")
)

// JoinConference issues an admitted visitor's guest link. OAuth settings,
// host controls and provider credentials never cross this boundary.
func (s *Service) JoinConference(ctx context.Context, token string, visitor func(context.Context) (Visitor, error)) (string, error) {
	var first int64
	url, err := s.joinConference(ctx, token, visitor, &first)
	if err == nil {
		s.arrivedBy(ctx, token, first)
	}
	return url, err
}

// joinConference leaves in first who the link was issued to.
func (s *Service) joinConference(ctx context.Context, token string, visitor func(context.Context) (Visitor, error), first *int64) (string, error) {
	q := store.New(s.d.Pool)
	m, err := s.openMeeting(ctx, q, token)
	if err != nil {
		return "", err
	}
	if m.BigbluebuttonConnectionID != nil && s.d.BigBlueButton != nil {
		link, err := s.d.BigBlueButton.Join(ctx, func(ctx context.Context) (bigbluebutton.Visit, error) {
			var out bigbluebutton.Visit
			current, err := s.openMeeting(ctx, q, token)
			if err != nil {
				return out, err
			}
			if !s.bigBlueButtonReady(current) || m.BigbluebuttonRoomID == nil || *current.BigbluebuttonRoomID != *m.BigbluebuttonRoomID {
				return out, conferences.ErrUnavailable
			}
			v, err := s.checkProviderVisitor(ctx, q, current, visitor, first)
			if err != nil {
				return out, err
			}
			longest, err := quota.LongestMeeting(ctx, q, current.OwnerID)
			if err != nil {
				return out, err
			}
			out.Occurrence = bigbluebutton.Occurrence{
				Longest: longest,
				RoomID:  *current.BigbluebuttonRoomID, ConnectionID: *current.BigbluebuttonConnectionID,
				OwnerID: current.OwnerID, ExpiresAt: *current.ExpiresAt, Title: current.Title, Limit: plugNmeetParticipants,
				Recorder: current.BigbluebuttonRecording,
				// The page reads ?left (web/src/screens/meet/Meeting.tsx).
				Leave: strings.TrimRight(s.d.Origin, "/") + meetingPath(current) + "?left=1",
			}
			out.UserID, out.GuestID = v.User, v.Guest
			if v.Guest != 0 {
				out.GuestName = v.Name
			}
			return out, nil
		})
		// A balancer's servers (Scalelite) can be too few or not all listed:
		// neither is a fault of the person joining.
		var host *bigbluebutton.JoinHostError
		switch {
		case errors.As(err, &host):
			s.d.Log.WarnContext(ctx, "talk: BigBlueButton sends people to a server not listed in BIGBLUEBUTTON_JOIN_HOSTS", "host", host.Host)
			return "", ErrMeetingSetup
		case s.d.BigBlueButton.Balanced() && bigbluebutton.Busy(err):
			return "", ErrMeetingBusy
		}
		return link, err
	}
	if m.JitsiConnectionID != nil && s.d.Jitsi != nil {
		return s.d.Jitsi.Join(ctx, func(ctx context.Context) (jitsi.Visit, error) {
			var out jitsi.Visit
			current, err := s.openMeeting(ctx, q, token)
			if err != nil {
				return out, err
			}
			if !s.jitsiReady(current) || m.JitsiRoomID == nil || *current.JitsiRoomID != *m.JitsiRoomID {
				return out, conferences.ErrUnavailable
			}
			v, err := s.checkProviderVisitor(ctx, q, current, visitor, first)
			if err != nil {
				return out, err
			}
			out.Occurrence = jitsi.Occurrence{
				RoomID: *current.JitsiRoomID, ConnectionID: *current.JitsiConnectionID,
				OwnerID: current.OwnerID, ExpiresAt: *current.ExpiresAt, Title: current.Title,
			}
			out.UserID, out.GuestID = v.User, v.Guest
			if v.Guest != 0 {
				out.GuestName = v.Name
			}
			return out, nil
		})
	}
	ref := conferenceRef(m)
	if ref.Revision <= 0 || s.d.Conferences == nil {
		return "", conferences.ErrUnavailable
	}
	if _, err := s.checkProviderVisitor(ctx, q, m, visitor, first); err != nil {
		return "", err
	}
	current, err := s.openMeeting(ctx, q, token)
	if err != nil {
		return "", err
	}
	if conferenceRef(current) != ref {
		return "", conferences.ErrUnavailable
	}
	if _, err := s.checkProviderVisitor(ctx, q, current, visitor, first); err != nil {
		return "", err
	}
	// The last read verifies the exact invitation revision, the grant and
	// the enabled host together. A disconnect during admission takes effect.
	return s.d.Conferences.GuestURL(ctx, ref)
}
