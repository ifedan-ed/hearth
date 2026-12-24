package appointments

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/talk"
)

// conferences is optional. Reading the local grant and reserving the
// invitation must never make a provider request inside the booking lock.
type conferences interface {
	ConferenceConnection(ctx context.Context, owner int64, provider, connection string) (string, error)
	ConferenceConnectionIn(ctx context.Context, q *store.Queries, owner int64, provider, connection string) (string, error)
	CreateConferenceIn(ctx context.Context, q *store.Queries, owner int64, title string, start time.Time, end *time.Time, provider, connection string) (talk.Meeting, error)
}

// conferenceMover updates the original invitation in the same transaction
// as a booking. The calendar write can fail after that transaction commits.
type conferenceMover interface {
	RescheduleConferenceIn(ctx context.Context, q *store.Queries, b store.ApptBooking, start, end time.Time) error
}

// bookingRecorder is a meeting service that can allow recording in a
// booking's BigBlueButton meeting.
type bookingRecorder interface {
	BigBlueButtonRecorder() bool
	AllowRecordingIn(ctx context.Context, q *store.Queries, owner int64, token string) error
}

const (
	bigBlueButton = "bigbluebutton"
	jitsiMeet     = "jitsi"
)

var (
	delegatedID = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	serverID    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// errNoMeeting is a meeting service that answered without a meeting.
	errNoMeeting = errors.New("meeting service returned no meeting")
)

func (r Rules) hasMeeting() bool {
	return r.TalkMeeting || r.PlugNmeet || r.ConferenceProvider != ""
}

// Only an initial server selection (BigBlueButton, Jitsi) may omit the connection. The
// server pins it before saving. Delegated providers require a deliberate
// choice of the organiser's connected account.
func (r Rules) checkConference() error {
	switch r.ConferenceProvider {
	case "":
		if r.ConferenceConnectionID == "" {
			return nil
		}
	case bigBlueButton, jitsiMeet:
		if r.ConferenceConnectionID == "" || serverID.MatchString(r.ConferenceConnectionID) {
			return nil
		}
	case "google_meet", "zoom", "teams", "webex":
		if delegatedID.MatchString(r.ConferenceConnectionID) {
			return nil
		}
	default:
		return invalid("conferenceProvider", "Choose a supported meeting service")
	}
	return invalid("conferenceConnectionId", "Choose a connection for this meeting service")
}

// A routine edit must never silently move a page to a new server. An
// explicit new selection includes the new ID. Allow an owner to pause a
// page whose saved account has since been disconnected.
func (s *Service) pinConference(ctx context.Context, owner, id int64, in *PageInput) error {
	r := &in.Rules
	if len(r.Meet) == 0 {
		return s.pinWay(ctx, owner, id, in.Active, &r.ConferenceProvider, &r.ConferenceConnectionID)
	}
	for i := range r.Meet {
		if err := s.pinWay(ctx, owner, id, in.Active, &r.Meet[i].Provider, &r.Meet[i].ConnectionID); err != nil {
			return err
		}
	}
	r.repeatFirst()
	return nil
}

// pinWay does so for one connected service of the page.
func (s *Service) pinWay(ctx context.Context, owner, id int64, active bool, provider, connection *string) error {
	if *provider == "" {
		return nil
	}
	if id != 0 && (!active || *connection == "") {
		row, err := s.q.ApptPage(ctx, store.ApptPageParams{ID: id, OwnerID: owner})
		if err != nil {
			return notFound(err)
		}
		var old Rules
		if err := json.Unmarshal(row.Rules, &old); err != nil {
			return err
		}
		for _, w := range old.Ways() {
			if w.Provider != *provider {
				continue
			}
			if *connection == "" {
				*connection = w.ConnectionID
			}
			if *connection == "" {
				return invalid("conferenceConnectionId", "Choose the meeting service again")
			}
			if !active && *connection == w.ConnectionID {
				return nil
			}
		}
	}
	if c, ok := s.meetings.(conferences); ok {
		pin, err := c.ConferenceConnection(ctx, owner, *provider, *connection)
		if err == nil && pin != "" && (*connection == "" || *connection == pin) {
			*connection = pin
			return Rules{ConferenceProvider: *provider, ConferenceConnectionID: pin}.checkConference()
		}
	}
	return invalid("conferenceConnectionId", "The meeting connection is unavailable. Choose a connection again.")
}

// Migration 252 requires a single complete binding per booking. Read it
// independently of the page, including for reminders and cancellations.
func bookingConference(b store.ApptBooking) (provider, connection string) {
	if b.BigbluebuttonConnectionID != nil {
		return bigBlueButton, *b.BigbluebuttonConnectionID
	}
	if b.JitsiConnectionID != nil {
		return jitsiMeet, *b.JitsiConnectionID
	}
	if b.ConferenceProvider != nil && b.ConferenceConnectionID != nil {
		return *b.ConferenceProvider, *b.ConferenceConnectionID
	}
	return "", ""
}

// meetingAvailable checks only the locally stored grant. An existing
// booking always uses its original account, even after a page edit.
func (s *Service) meetingAvailable(ctx context.Context, o offer, b *store.ApptBooking) bool {
	if b != nil {
		return s.canMoveMeeting(ctx, s.q, *b)
	}
	r := o.rules
	if r.ConferenceProvider != "" {
		c, ok := s.meetings.(conferences)
		if !ok || r.ConferenceConnectionID == "" {
			return false
		}
		pin, err := c.ConferenceConnection(ctx, o.owner.ID, r.ConferenceProvider, r.ConferenceConnectionID)
		return err == nil && pin == r.ConferenceConnectionID
	}
	return (!r.PlugNmeet || s.PlugNmeetOn()) && (!r.TalkMeeting || s.TalkMeetingsOn())
}

// Calendar and CalDAV keep the service selected at booking time.
// Use the writer's transaction. No provider request, refresh or
// second connection belongs under the calendar and invitation locks.
func (s *Service) checkBookingConnection(ctx context.Context, q *store.Queries, b store.ApptBooking) error {
	if b.PlugnmeetConnectionID != nil {
		if s.PlugNmeetOn() && s.meetings.PlugNmeetConnectionID() == *b.PlugnmeetConnectionID {
			active, err := q.TalkMeetingHostEnabled(ctx, b.OwnerID)
			if err != nil {
				return err
			}
			if active {
				return nil
			}
		}
	} else if provider, connection := bookingConference(b); provider != "" && connection != "" {
		if c, ok := s.meetings.(conferences); ok {
			pin, err := c.ConferenceConnectionIn(ctx, q, b.OwnerID, provider, connection)
			if err == nil && pin == connection {
				return nil
			}
		}
	}
	return fault.Conflict("booking_meeting_unavailable", "This appointment's meeting service is unavailable. Restore the original connection or cancel the appointment and book again.")
}

// A closed invitation and a connection that cannot currently schedule
// moves are different. Only the former removes Join from the public page.
// Reuse this read for Change time. Older adapters own their own links.
func (s *Service) bookingInvitation(ctx context.Context, q *store.Queries, b store.ApptBooking) (m store.TalkMeetingByTokenRow, closed bool, err error) {
	if _, ok := s.meetings.(conferenceMover); !ok || b.Meeting == nil {
		return m, false, nil
	}
	m, err = q.TalkMeetingByToken(ctx, *b.Meeting)
	if errors.Is(err, errNoRows) {
		return m, true, nil
	}
	if err != nil {
		return m, false, err
	}
	return m, m.OwnerDisabled || m.RoomID == nil || m.EndedAt != nil || m.ExpiresAt != nil && !m.ExpiresAt.After(s.now()), nil
}

// Check the exact invitation as well as the connection before offering
// to move. The write repeats the checks under the reservation lock.
func (s *Service) canMoveMeeting(ctx context.Context, q *store.Queries, b store.ApptBooking) bool {
	m, closed, err := s.bookingInvitation(ctx, q, b)
	return err == nil && !closed && s.canMoveInvitation(ctx, q, b, m)
}

func (s *Service) canMoveInvitation(ctx context.Context, q *store.Queries, b store.ApptBooking, m store.TalkMeetingByTokenRow) bool {
	provider, connection := bookingConference(b)
	native := provider == "" && b.PlugnmeetConnectionID == nil
	if b.Meeting == nil {
		return native
	}
	_, transactional := s.meetings.(conferenceMover)
	switch {
	case native:
		if !s.TalkMeetingsOn() {
			return false
		}
		if !transactional {
			return true
		}
	case b.PlugnmeetConnectionID != nil:
		if !s.PlugNmeetOn() || s.meetings.PlugNmeetConnectionID() != *b.PlugnmeetConnectionID {
			return false
		}
		if !transactional {
			return true
		}
	default:
		c, ok := s.meetings.(conferences)
		if !ok || !transactional || connection == "" {
			return false
		}
		pin, err := c.ConferenceConnectionIn(ctx, q, b.OwnerID, provider, connection)
		if err != nil || pin != connection {
			return false
		}
	}
	if m.OwnerID != b.OwnerID || m.ExpiresAt == nil || !m.StartsAt.Equal(b.StartsAt) ||
		m.EndsAt == nil || !m.EndsAt.Equal(b.EndsAt) {
		return false
	}
	if native {
		return m.PlugnmeetConnectionID == nil && m.BigbluebuttonConnectionID == nil && m.JitsiConnectionID == nil &&
			m.ConferenceProvider == nil && m.ConferenceConnectionID == nil
	}
	if b.PlugnmeetConnectionID != nil {
		return m.PlugnmeetConnectionID != nil && *m.PlugnmeetConnectionID == *b.PlugnmeetConnectionID && m.PlugnmeetRoomID != nil
	}
	if provider == bigBlueButton {
		return m.BigbluebuttonConnectionID != nil && *m.BigbluebuttonConnectionID == connection && m.BigbluebuttonRoomID != nil
	}
	if provider == jitsiMeet {
		return m.JitsiConnectionID != nil && *m.JitsiConnectionID == connection && m.JitsiRoomID != nil
	}
	return m.ConferenceProvider != nil && *m.ConferenceProvider == provider &&
		m.ConferenceConnectionID != nil && *m.ConferenceConnectionID == connection
}

// Move the original room with its reservation. An ended invitation
// must reject even a form the visitor opened before the organiser
// closed it. Older implementations rely on the calendar hook.
func (s *Service) moveBookingMeeting(ctx context.Context, q *store.Queries, b store.ApptBooking, start, end time.Time) error {
	provider, _ := bookingConference(b)
	if b.Meeting != nil {
		if c, ok := s.meetings.(conferenceMover); ok {
			if err := c.RescheduleConferenceIn(ctx, q, b, start, end); err != nil {
				return ErrMeetingUnavailable
			}
			return nil
		}
	}
	if provider != "" || !s.canMoveMeeting(ctx, q, b) {
		return ErrMeetingUnavailable
	}
	return nil
}

// createBookingMeeting writes the invitation and its account snapshot
// in the reservation transaction. A failure rolls both back.
func (s *Service) createBookingMeeting(ctx context.Context, q *store.Queries, o offer, b *store.ApptCreateBookingParams) error {
	r := o.rules
	if !r.hasMeeting() {
		return nil
	}
	// Whoever has the link reads the meeting's title: never the personal
	// calendar summary.
	title := b.Title
	var m talk.Meeting
	var err error
	switch {
	case r.ConferenceProvider != "":
		c, ok := s.meetings.(conferences)
		if !ok || r.ConferenceConnectionID == "" || r.checkConference() != nil {
			return ErrMeetingUnavailable
		}
		m, err = c.CreateConferenceIn(ctx, q, b.OwnerID, title, b.StartsAt, &b.EndsAt, r.ConferenceProvider, r.ConferenceConnectionID)
		switch r.ConferenceProvider {
		case bigBlueButton:
			b.BigbluebuttonConnectionID = &r.ConferenceConnectionID
			// As for plugNmeet below: without a recorder now, made without.
			if rec, ok := s.meetings.(bookingRecorder); ok && err == nil && r.PlugNmeetRecording && rec.BigBlueButtonRecorder() {
				err = rec.AllowRecordingIn(ctx, q, b.OwnerID, m.Token)
			}
		case jitsiMeet:
			b.JitsiConnectionID = &r.ConferenceConnectionID
		default:
			b.ConferenceProvider, b.ConferenceConnectionID = &r.ConferenceProvider, &r.ConferenceConnectionID
		}
	case r.PlugNmeet && s.PlugNmeetOn():
		connection := s.meetings.PlugNmeetConnectionID()
		b.PlugnmeetConnectionID = &connection
		// A page's recording outlives the recorder: the meeting is then made
		// without it rather than refused.
		m, err = s.meetings.CreatePlugNmeetIn(ctx, q, b.OwnerID, title, b.StartsAt, &b.EndsAt, r.PlugNmeetRecording && s.meetings.PlugNmeetRecorder())
	case r.TalkMeeting && s.TalkMeetingsOn():
		m, err = s.meetings.CreateMeetingIn(ctx, q, b.OwnerID, title, b.StartsAt, &b.EndsAt)
	default:
		return ErrMeetingUnavailable
	}
	if err == nil && m.Token == "" {
		err = errNoMeeting
	}
	if err == nil && !r.VisitorsWait {
		// Who booked has the link from Hearth itself and is expected: they
		// come straight in, unless the page says they wait, and the
		// organiser may still change it on the meeting's page.
		err = s.meetings.OpenDoorIn(ctx, q, b.OwnerID, m.Token)
	}
	if err != nil {
		// The cause, never the meeting's link: errors here are the
		// services' fixed refusals or the database's.
		s.log.ErrorContext(ctx, "booking meeting creation failed", "page", o.page.ID, "err", err)
		return ErrMeetingUnavailable
	}
	b.Meeting = &m.Token
	return nil
}
