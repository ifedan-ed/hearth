package talk

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/bigbluebutton"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
	"hearth/internal/pim"
	"hearth/internal/plaintext"
	"hearth/internal/plugnmeet"
	"hearth/internal/quota"
)

// Meetings (docs/decisions.md, "Talk meetings for events and bookings"):
// a call for a calendar event or a booking, as Teams' meetings. A meeting
// is a Standard room of kind "meeting" with no members, reached only by
// its link (/meet/<token>), which goes into the event (its location, its
// address and its description) and so into invitations and the booker's
// mail. Having no members, it is in nobody's room list, on the web or in
// the apps (the list's statement leaves the kind out as well).
//
// Whoever has the link comes in: a Hearth person signed in as themselves,
// anyone else as a guest under a name they type (a talk_guests row of the
// meeting's room, its link the meeting's token). The link works from the
// moment it is made until the meeting ends. The organiser and the Hearth
// people the event invites come straight in; anyone else waits in the
// lobby until one of them lets them in, unless the organiser chose "Let
// people in directly" (lobby.go). The meeting's chat is the call's own,
// over LiveKit's data channel between the browsers in it: the server
// never sees it and nothing of it outlives the call (call/chat.ts).
//
// The meeting ends MeetingGrace after the event ends, or at a time its
// organiser chose, or when the event is cancelled or deleted (the
// calendar's hook, internal/app talkmeetings.go). Ending deletes the room
// and everything in it (calls, guests, notices); only the meeting's row
// stays, with who came, so the link says "This meeting has ended" and it
// is among past meetings; it is deleted MeetingsKept after.
//
// Calls use Talk's call stack (calls.go, LiveKit) with two differences.
// The server starts a meeting's call itself, with a notice it writes (no
// device makes a key), and the call has no frame encryption: a meeting is
// Standard, so the server could read its key anyway, and a guest's
// browser has no Talk keys to open a notice with. Media travels encrypted
// between each browser and Hearth's LiveKit (DTLS-SRTP), as every WebRTC
// call does. Guests are in LiveKit under their id negated.
//
// An admin may limit how long meetings last (internal/quota meetings.go).
// A call that has run for its organiser's limit ends as when a host ends
// it for everyone (endLongCalls), and the meeting stays: its link opens
// again, so next week's call of a series starts as this week's did.

// MeetingGrace is how long a meeting's link keeps working after its event
// ends, when the organiser chose no time of their own.
const MeetingGrace = time.Hour

// MeetingsKept is how many days an ended meeting's row is kept, with who
// came (arrivals.go; nothing anyone said): so long it is among its
// people's past meetings (internal/meetings), and its link says it ended.
const MeetingsKept = 365

// MeetingEndKind is the job that ends meetings whose time is up, each
// minute, and forgets ended ones.
const MeetingEndKind = "talk.meetings_end"

// maxMeetingTitle bounds a meeting's title (the event's, cut).
const maxMeetingTitle = 1000

var (
	ErrNoMeeting = fault.New(404, "talk_no_meeting", "That meeting is not there")
	// ErrMeetingEnded: the meeting's time is up, or its event was
	// cancelled.
	ErrMeetingEnded = fault.New(410, "talk_meeting_ended", "This meeting has ended")
	// ErrNotOrganiser: only the meeting's organiser changes or ends it.
	ErrNotOrganiser = fault.New(403, "talk_not_organiser", "Only the organiser can do that")
	ErrBadUntil     = fault.Invalid("talk_bad_until", "Choose a time after now and within a year")
	// ErrNoVisitor: a call needs a signed-in person or a guest's name.
	ErrNoVisitor = fault.New(401, "talk_no_visitor", "Type your name to join")
)

// Meeting is a meeting just made: its token and its link.
type Meeting struct {
	Token string `json:"token"`
	Link  string `json:"link"`
}

// Visitor is who comes into a meeting: a Hearth person (User, their name
// as shown) or a guest of the meeting (Guest, the name they typed).
type Visitor struct {
	User  int64
	Guest int64
	Name  string
	// A browser may have several tabs joining as this visitor. Only
	// its call request and leave use these, never the media identity.
	Attempt    string `json:"-"`
	CancelJoin bool   `json:"-"`
}

// identity is how LiveKit and the call's people name a visitor: a
// person's id, or a guest's negated.
func (v Visitor) identity() int64 {
	if v.User != 0 {
		return v.User
	}
	return -v.Guest
}

// shown is the visitor's name for others to read: a guest chose theirs
// and may have chosen somebody's here, so it says that they are a guest.
func (v Visitor) shown() string {
	if v.User == 0 {
		return v.Name + " (guest)"
	}
	return v.Name
}

// MeetingView is what the meeting's page shows.
type MeetingView struct {
	Title     string     `json:"title"`
	Organiser string     `json:"organiser"`
	StartsAt  time.Time  `json:"startsAt"`
	EndsAt    *time.Time `json:"endsAt,omitempty"`
	// Until: when the link stops working (absent: not by itself).
	Until *time.Time `json:"until,omitempty"`
	// UntilSet: the organiser chose Until themselves.
	UntilSet bool `json:"untilSet"`
	// CallEnds: when the call going on ends because it will have lasted as
	// long as the organiser's meetings may, if that is before Until.
	CallEnds *time.Time `json:"callEnds,omitempty"`
	Ended    bool       `json:"ended"`
	// Organising: the one asking is the organiser (they may change Until
	// and end it).
	Organising bool `json:"organising"`
	// Me: the name the one asking joins under ("" for a visitor who has
	// not typed one yet).
	Me string `json:"me"`
	// Provider is absent for ordinary Talk meetings.
	Provider      string `json:"provider,omitempty"`
	ProviderState string `json:"providerState,omitempty"`
	// Calls: the selected service is configured. Call: the Talk call in progress, if any.
	Calls bool  `json:"calls"`
	Call  *Call `json:"call,omitempty"`
	// Door: "Let people in directly" is on (nobody waits).
	Door bool `json:"door"`
	// Lobby: where the one asking stands (lobby.go: "" straight in,
	// "ask", "waiting", "admitted", "refused").
	Lobby string `json:"lobby,omitempty"`
	// Admits: the one asking may let others in (the organiser and the
	// event's Hearth people); Waiting is then who waits.
	Admits  bool     `json:"admits"`
	Waiting []Waiter `json:"waiting,omitempty"`
	// DialIn: the numbers and PIN to join by phone (dialin.go), while
	// the meeting is open on a server with dial-in.
	DialIn *DialIn `json:"dialIn,omitempty"`
	// Recording: the meeting may be recorded: the organiser allows it in
	// this plugNmeet or BigBlueButton meeting, or its hosts can record it
	// here (recording.go). Everyone is told; the call shows when it is.
	// Recorder: the one asking may change that (the organiser, with a
	// recorder on the provider).
	Recording bool `json:"recording,omitempty"`
	Recorder  bool `json:"recorder,omitempty"`
}

// meetingPath is a meeting's page (pim.MeetingPath).
func meetingPath(m store.TalkMeetingByTokenRow) string {
	return pim.MeetingPath(m.Token, meetingProvider(m) != "")
}

// meetingExpiry is when a meeting with these times ends by itself: nil
// for a series without an end.
func meetingExpiry(end *time.Time) *time.Time {
	if end == nil {
		return nil
	}
	t := end.Add(MeetingGrace)
	return &t
}

// cutTitle keeps a title within n characters.
func cutTitle(t string, n int) string {
	t = strings.TrimSpace(t)
	if t == "" {
		t = "Meeting"
	}
	if utf8.RuneCountInString(t) <= n {
		return t
	}
	return string([]rune(t)[:n])
}

// CreateMeeting makes a meeting for an event or a booking of owner's:
// its room and its row, in one transaction. end nil: a series without an
// end, which ends only when the organiser says.
func (s *Service) CreateMeeting(ctx context.Context, owner int64, title string, start time.Time, end *time.Time) (Meeting, error) {
	var m Meeting
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		var err error
		m, err = s.CreateMeetingIn(ctx, q, owner, title, start, end)
		return err
	})
	if err != nil {
		return Meeting{}, err
	}
	return m, nil
}

// CreateMeetingIn writes only to the caller's transaction. Appointments
// uses it under the owner's lock so the room and reservation commit
// together. No call server request belongs inside that lock.
func (s *Service) CreateMeetingIn(ctx context.Context, q *store.Queries, owner int64, title string, start time.Time, end *time.Time) (Meeting, error) {
	return s.createMeetingIn(ctx, q, owner, title, start, end, store.TalkCreateMeetingParams{})
}

func (s *Service) createMeetingIn(ctx context.Context, q *store.Queries, owner int64, title string, start time.Time, end *time.Time, row store.TalkCreateMeetingParams) (Meeting, error) {
	token := newLinkToken()
	title = cutTitle(title, maxMeetingTitle)
	room, err := q.TalkCreateMeetingRoom(ctx, store.TalkCreateMeetingRoomParams{Name: cutTitle(title, 200), CreatedBy: &owner})
	if err != nil {
		return Meeting{}, err
	}
	row.Token, row.RoomID, row.OwnerID, row.Title = token, &room, owner, title
	row.StartsAt, row.EndsAt, row.ExpiresAt = start, end, meetingExpiry(end)
	_, err = q.TalkCreateMeeting(ctx, row)
	if err != nil {
		return Meeting{}, err
	}
	elsewhere := row.PlugnmeetConnectionID != nil || row.BigbluebuttonConnectionID != nil || row.JitsiConnectionID != nil || row.ConferenceProvider != nil
	return Meeting{Token: token, Link: strings.TrimRight(s.d.Origin, "/") + pim.MeetingPath(token, elsewhere)}, nil
}

// CalendarOwner resolves the original event, independent of any copied
// iCalendar properties. An attendee's calendar cannot control the room.
func (s *Service) CalendarOwner(ctx context.Context, token string, object, owner, actor int64) (int64, error) {
	host, err := store.New(s.d.Pool).TalkCalendarOwner(ctx, store.TalkCalendarOwnerParams{
		Token: token, ObjectID: object, CalendarOwner: owner, Actor: actor,
	})
	if db.NotFound(err) {
		return 0, nil
	}
	return host, err
}

// MeetingEvent is the original calendar resource and the version that
// triggered a hook. A deletion has no new ETag.
type MeetingEvent struct {
	Token, ETag, UID       string
	ObjectID, CollectionID int64
	BookingMove            bool
	FirstEnd               *time.Time
	// Repeats: the event is a series.
	Repeats bool
}

// ScheduleMeeting sets a schedule directly, without a calendar hook.
func (s *Service) ScheduleMeeting(ctx context.Context, owner int64, token, title string, start time.Time, end *time.Time, invitees []int64) error {
	return s.scheduleMeeting(ctx, owner, token, title, start, end, invitees, nil)
}

// ScheduleCalendarMeeting follows the original event's time, title and
// invitees. The version check and update share a statement so that a
// delayed hook cannot roll back a newer edit or calendar move.
func (s *Service) ScheduleCalendarMeeting(ctx context.Context, owner int64, event MeetingEvent, title string, start time.Time, end *time.Time, invitees []int64) error {
	// The calendar summary can include the visitor's name and private
	// edits, and the meeting's page shows its title to anyone with the
	// link: only the booking's public title goes to it, whichever service
	// holds the meeting. Booking identity and title are fixed when the
	// reservation is made.
	if strings.HasPrefix(event.UID, "appt-") {
		b, err := store.New(s.d.Pool).ApptBookingByUID(ctx, event.UID)
		if err != nil && !db.NotFound(err) {
			return err
		}
		if err == nil && b.OwnerID == owner && b.Meeting != nil && *b.Meeting == event.Token {
			title = b.Title
		}
	}
	return s.scheduleMeeting(ctx, owner, event.Token, title, start, end, invitees, &event)
}

// MeetingBooker is the address a booking's event (by its UID) was made
// with, "" for any other event.
func (s *Service) MeetingBooker(ctx context.Context, uid string) (string, error) {
	if !strings.HasPrefix(uid, "appt-") {
		return "", nil
	}
	b, err := store.New(s.d.Pool).ApptBookingByUID(ctx, uid)
	if db.NotFound(err) {
		return "", nil
	}
	return b.Email, err
}

func (s *Service) scheduleMeeting(ctx context.Context, owner int64, token, title string, start time.Time, end *time.Time, invitees []int64, event *MeetingEvent) error {
	if invitees == nil {
		invitees = []int64{}
	}
	args := store.TalkScheduleMeetingParams{Title: cutTitle(title, maxMeetingTitle),
		StartsAt: start, EndsAt: end, Invitees: invitees, Grace: MeetingGrace.Seconds(), Token: token, OwnerID: owner, NextRoomID: plugnmeet.NewRoomID()}
	if event != nil {
		args.ExpectedObjectID, args.ExpectedCollectionID, args.ExpectedEtag = &event.ObjectID, event.CollectionID, event.ETag
		args.BookingMove, args.FirstEnd, args.Repeats = event.BookingMove, event.FirstEnd, event.Repeats
	}
	_, err := store.New(s.d.Pool).TalkScheduleMeeting(ctx, args)
	if db.NotFound(err) {
		return nil
	}
	return err
}

// EndMeetingOf ends owner's meeting at once (its event was cancelled or
// deleted, or the organiser pressed End). Someone else's token, or one
// ended already, changes nothing.
func (s *Service) EndMeetingOf(ctx context.Context, owner int64, token string) error {
	return s.endMeetingOf(ctx, owner, token, nil)
}

// EndCalendarMeeting retires a removed link even if another edit has
// since changed the title. A newer active copy on the original event
// must survive a delayed cancellation.
func (s *Service) EndCalendarMeeting(ctx context.Context, owner int64, event MeetingEvent) error {
	return s.endMeetingOf(ctx, owner, event.Token, &event)
}

func (s *Service) endMeetingOf(ctx context.Context, owner int64, token string, event *MeetingEvent) error {
	m, err := store.New(s.d.Pool).TalkMeetingByToken(ctx, token)
	if db.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if m.OwnerID != owner {
		return ErrNotOrganiser
	}
	_, err = s.endMeeting(ctx, m.ID, false, event)
	return err
}

// Lock the original object before the meeting, in the same order as
// calendar writes. If it disappeared, a replacement may now own the
// invitation. Unbound legacy meetings still follow their organiser.
func (event MeetingEvent) shouldEnd(ctx context.Context, q *store.Queries, id int64) (bool, error) {
	changed, err := q.TalkMeetingEventForEnd(ctx, store.TalkMeetingEventForEndParams{
		ObjectID: event.ObjectID, ExpectedCollectionID: event.CollectionID, ExpectedEtag: event.ETag,
	})
	if db.NotFound(err) {
		bound, err := q.TalkMeetingEventBinding(ctx, id)
		if db.NotFound(err) {
			return true, nil
		}
		return bound == event.ObjectID, err
	}
	if err != nil {
		return false, err
	}
	if changed == "" {
		return true, nil
	}
	current, cancelled := pim.MeetingOf(changed)
	return cancelled || current != event.Token, nil
}

// closeProviderRooms closes the plugNmeet and BigBlueButton rooms that a
// change just retired now, rather than at the clean-up job's next minute:
// people told the meeting is over, or is not recorded, must not be left in
// a room that goes on, and may be recording. The job still closes them
// within the minute if this fails.
func (s *Service) closeProviderRooms(ctx context.Context) {
	if s.d.Jobs == nil {
		return
	}
	for kind, on := range map[string]bool{plugnmeet.CleanupKind: s.d.PlugNmeet != nil, bigbluebutton.CleanupKind: s.d.BigBlueButton != nil} {
		if !on {
			continue
		}
		if _, err := s.d.Jobs.RunNow(context.WithoutCancel(ctx), kind, jobs.RecurringKey); err != nil {
			s.d.Log.WarnContext(ctx, "talk: provider room closes at the next minute", "kind", kind, "err", err)
		}
	}
}

// endMeeting ends one meeting: its row says so and lets go of the room,
// and the room is deleted with everything in it (messages, guests, calls)
// in the same transaction; then a call going on is closed in LiveKit, its
// breakout rooms too, so whoever is still in it is put out.
func (s *Service) endMeeting(ctx context.Context, id int64, dueOnly bool, event *MeetingEvent) (bool, error) {
	var call int64
	var rooms int // the call's breakout rooms
	var ended bool
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if event != nil {
			if ok, err := event.shouldEnd(ctx, q, id); err != nil || !ok {
				return err
			}
		}
		end := q.TalkEndMeeting
		if dueOnly {
			end = q.TalkEndMeetingDue
		}
		room, err := end(ctx, id)
		if db.NotFound(err) || (err == nil && room == nil) {
			return nil // ended already
		}
		if err != nil {
			return err
		}
		// Its PIN finds nothing from now on, and may be drawn again.
		if err := q.TalkEndMeetingPin(ctx, id); err != nil {
			return err
		}
		if c, err := q.TalkLiveCall(ctx, *room); err == nil {
			call = c.ID
			// The plan goes with the room.
			if rooms, err = s.breakoutRooms(ctx, q, call); err != nil {
				return err
			}
		} else if !db.NotFound(err) {
			return err
		}
		ended = true
		return q.TalkDeleteMeetingRoom(ctx, *room)
	})
	if ended && err == nil {
		s.closeProviderRooms(ctx)
	}
	if err != nil || call == 0 || s.d.LiveKit == nil {
		return ended && err == nil, err
	}
	if err := s.d.LiveKit.deleteRoom(ctx, call); err != nil {
		s.d.Log.Warn("talk: ended meeting's call not closed", "call", call, "err", err)
	}
	s.closeRooms(ctx, call, rooms)
	return ended, nil
}

// callEnds is when a meeting's call started at start ends for having
// lasted as long as its organiser's meetings may; nil when the meeting
// itself ends first, or nothing limits it.
func callEnds(ctx context.Context, q *store.Queries, m store.TalkMeetingByTokenRow, start time.Time) (*time.Time, error) {
	if m.Interview {
		return nil, nil
	}
	longest, err := quota.LongestMeeting(ctx, q, m.OwnerID)
	if err != nil || longest == 0 {
		return nil, err
	}
	end := start.Add(longest)
	if m.ExpiresAt != nil && !end.Before(*m.ExpiresAt) {
		return nil, nil
	}
	return &end, nil
}

// endLongCalls ends the meetings' calls that have lasted as long as their
// organiser's meetings may, as a host's "End for everyone" does (EndCall):
// everyone is out, breakout rooms close and a recording is kept. Only
// meetings' calls, never a chat's, nor an interview's.
func (s *Service) endLongCalls(ctx context.Context, q *store.Queries) error {
	if s.d.LiveKit == nil {
		return nil
	}
	calls, err := q.TalkMeetingCallsOn(ctx)
	if err != nil || len(calls) == 0 {
		return err
	}
	owners := make([]int64, len(calls))
	for i, c := range calls {
		owners[i] = c.OwnerID
	}
	limits, err := quota.ReadMeetings(ctx, q, owners...)
	if err != nil {
		return err
	}
	for _, c := range calls {
		longest := quota.Longest(limits[c.OwnerID])
		if longest == 0 || time.Since(c.StartedAt) < longest {
			continue
		}
		row, err := q.TalkCallEnded(ctx, c.ID)
		if db.NotFound(err) {
			continue // over meanwhile
		}
		if err != nil {
			return err
		}
		s.ended(ctx, callOf(row))
	}
	return nil
}

// EndDueMeetings is the ending job: calls that lasted as long as they may
// end (endLongCalls), every meeting whose time is up ends, and ended ones
// older than MeetingsKept days are forgotten. It gives how many meetings
// it ended.
func (s *Service) EndDueMeetings(ctx context.Context) (int, error) {
	q := store.New(s.d.Pool)
	if err := s.endLongCalls(ctx, q); err != nil {
		return 0, err
	}
	ids, err := q.TalkMeetingsDue(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		ended, err := s.endMeeting(ctx, id, true, nil)
		if err != nil {
			return n, err
		}
		if ended {
			n++
		}
	}
	_, err = q.TalkForgetMeetings(ctx, MeetingsKept)
	return n, err
}

// SetMeetingUntil sets when the organiser's meeting stops (nil: back to
// the end and MeetingGrace).
func (s *Service) SetMeetingUntil(ctx context.Context, owner int64, token string, until *time.Time) error {
	if until != nil && (!until.After(time.Now()) || until.After(time.Now().AddDate(1, 0, 0))) {
		return ErrBadUntil
	}
	q := store.New(s.d.Pool)
	m, err := q.TalkMeetingByToken(ctx, token)
	if db.NotFound(err) {
		return ErrNoMeeting
	}
	if err != nil {
		return err
	}
	if m.OwnerID != owner {
		return ErrNotOrganiser
	}
	if m.EndedAt != nil {
		return ErrMeetingEnded
	}
	changed, err := q.TalkMeetingUntil(ctx, store.TalkMeetingUntilParams{UntilAt: until, Grace: MeetingGrace.Seconds(), Token: token, OwnerID: owner, NextRoomID: plugnmeet.NewRoomID()})
	if db.NotFound(err) {
		return ErrMeetingEnded
	}
	moved := func(was, now *string) bool { return was != nil && now != nil && *was != *now }
	if err == nil && (moved(m.PlugnmeetRoomID, changed.PlugnmeetRoomID) || moved(m.BigbluebuttonRoomID, changed.BigbluebuttonRoomID)) {
		s.closeProviderRooms(ctx)
	}
	return err
}

// openMeeting reads a meeting by its token: ErrNoMeeting for none,
// ErrMeetingEnded for one over (or due: the job may not have run yet), or
// whose organiser's account is disabled: nobody holds it, and it opens
// again if the account does.
func (s *Service) openMeeting(ctx context.Context, q *store.Queries, token string) (store.TalkMeetingByTokenRow, error) {
	m, err := q.TalkMeetingByToken(ctx, token)
	if db.NotFound(err) {
		return m, ErrNoMeeting
	}
	if err != nil {
		return m, err
	}
	if m.OwnerDisabled || m.EndedAt != nil || m.RoomID == nil || (m.ExpiresAt != nil && !m.ExpiresAt.After(time.Now())) {
		return m, ErrMeetingEnded
	}
	return m, nil
}

// MeetingFor is the meeting's page for a visitor (zero: someone who has
// not given a name yet). An ended meeting gives its title and Ended, not
// an error, so the page can say so.
func (s *Service) MeetingFor(ctx context.Context, token string, v Visitor) (MeetingView, error) {
	q := store.New(s.d.Pool)
	m, err := s.openMeeting(ctx, q, token)
	if errors.Is(err, ErrNoMeeting) {
		return MeetingView{}, err
	}
	out := MeetingView{Title: m.Title, Organiser: displayName(m.OwnerDisplay, m.OwnerUsername), StartsAt: m.StartsAt, EndsAt: m.EndsAt,
		Until: m.ExpiresAt, UntilSet: m.UntilAt != nil, Organising: v.User != 0 && v.User == m.OwnerID, Me: v.Name, Calls: s.CallsOn(), Door: m.OpenDoor}
	out.Provider = meetingProvider(m)
	if out.Provider != "" {
		out.Calls = false
	}
	if m.PlugnmeetConnectionID != nil {
		out.Recording = m.PlugnmeetRecording
		out.Recorder = out.Organising && s.PlugNmeetRecorder()
	}
	if m.BigbluebuttonConnectionID != nil {
		out.Recording = m.BigbluebuttonRecording
		out.Recorder = out.Organising && s.BigBlueButtonRecorder()
	}
	if errors.Is(err, ErrMeetingEnded) {
		out.Ended = true
		return out, nil
	}
	if err != nil {
		return MeetingView{}, err
	}
	if out.Provider != "" {
		if err := s.providerStatus(ctx, m, &out); err != nil {
			return MeetingView{}, err
		}
	} else {
		if c, err := q.TalkLiveCall(ctx, *m.RoomID); err == nil {
			call := callOf(c)
			out.Call = &call
			if out.CallEnds, err = callEnds(ctx, q, m, c.StartedAt); err != nil {
				return MeetingView{}, err
			}
		} else if !db.NotFound(err) {
			return MeetingView{}, err
		}
		out.Recording = s.RecorderOn() && !m.Interview
		if out.DialIn, err = s.dialInOf(ctx, q, m.ID); err != nil {
			return MeetingView{}, err
		}
	}
	if v.identity() != 0 {
		if out.Lobby, err = lobbyOf(ctx, q, m, v); err != nil {
			return MeetingView{}, err
		}
	}
	if invited(m, v) {
		out.Admits = true
		if out.Waiting, err = waiting(ctx, q, *m.RoomID); err != nil {
			return MeetingView{}, err
		}
	}
	return out, nil
}

// MeetingGuestSession is a guest's way into a meeting: the token to send
// with each request (X-Talk-Guest) and the name they joined under.
type MeetingGuestSession struct {
	Token string `json:"token"`
	Name  string `json:"name"`
}

// MeetingGuestJoin lets a visitor with the link in under the name they
// typed. The same one control as a chat's link (guestAllow).
func (s *Service) MeetingGuestJoin(ctx context.Context, token, name string) (MeetingGuestSession, error) {
	name = strings.Join(strings.Fields(plaintext.Typed(name)), " ")
	if name == "" || utf8.RuneCountInString(name) > MaxGuestName {
		return MeetingGuestSession{}, ErrBadGuestName
	}
	q := store.New(s.d.Pool)
	m, err := s.openMeeting(ctx, q, token)
	if err != nil {
		return MeetingGuestSession{}, err
	}
	if err := s.guestAllow(ctx, "join:"+strconv.FormatInt(*m.RoomID, 10)); err != nil {
		return MeetingGuestSession{}, err
	}
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	secret := base64.RawURLEncoding.EncodeToString(raw)
	if _, err := q.TalkGuestAdd(ctx, store.TalkGuestAddParams{RoomID: *m.RoomID, Name: name, TokenHash: guestHash(secret), Link: token}); err != nil {
		return MeetingGuestSession{}, err
	}
	return MeetingGuestSession{Token: secret, Name: name}, nil
}

// NamedGuest is somebody another part of Hearth lets into a meeting under a
// name it vouches for (an interview day's people), known there by a secret
// of its making: the same secret is the same person, whenever they come back.
func (s *Service) NamedGuest(ctx context.Context, token, secret, name string) (Visitor, error) {
	v, err := s.MeetingGuest(ctx, token, secret)
	if !errors.Is(err, ErrNoGuest) {
		return v, err
	}
	q := store.New(s.d.Pool)
	m, err := s.openMeeting(ctx, q, token)
	if err != nil {
		return Visitor{}, err
	}
	_, err = q.TalkGuestAdd(ctx, store.TalkGuestAddParams{RoomID: *m.RoomID, Name: name, TokenHash: guestHash(secret), Link: token})
	if err != nil && !db.IsUniqueViolation(err) {
		return Visitor{}, err
	}
	// Somebody pressing twice was added by the other press.
	return s.MeetingGuest(ctx, token, secret)
}

// MeetingGuest is the guest a token belongs to in this meeting, while it
// is open; ErrNoGuest otherwise (another meeting's or a chat's guest too).
func (s *Service) MeetingGuest(ctx context.Context, token, secret string) (Visitor, error) {
	if secret == "" || len(secret) > 64 {
		return Visitor{}, ErrNoGuest
	}
	g, err := store.New(s.d.Pool).TalkMeetingGuest(ctx, store.TalkMeetingGuestParams{TokenHash: guestHash(secret), Meeting: token})
	if db.NotFound(err) {
		return Visitor{}, ErrNoGuest
	}
	if err != nil {
		return Visitor{}, err
	}
	return Visitor{Guest: g.ID, Name: g.Name}, nil
}

// MeetingCall puts a visitor into the meeting's call: the one going on,
// or a new one the server starts with a notice of its own (sender 0, no
// key: meetings' calls have no frame encryption, above). Two starting at
// once: one call, as StartCall. A visitor who must wait knocks instead
// (lobby.go): ErrLobby until someone lets them in, and their page asks
// again every few seconds, which is how they join the moment they are.
func (s *Service) MeetingCall(ctx context.Context, token string, v Visitor, video bool) (Joining, error) {
	if s.d.LiveKit == nil {
		return Joining{}, ErrCallsOff
	}
	if v.identity() == 0 {
		return Joining{}, ErrNoVisitor
	}
	q := store.New(s.d.Pool)
	m, err := s.openMeeting(ctx, q, token)
	if err != nil {
		return Joining{}, err
	}
	if meetingProvider(m) != "" {
		return Joining{}, ErrElsewhere
	}
	if err := s.knock(ctx, q, m, v); err != nil {
		return Joining{}, err
	}
	room := *m.RoomID
	row, err := q.TalkLiveCall(ctx, room)
	if err == nil && meetingCallPending(row) {
		row, err = s.pendingMeetingCall(ctx, room, v, 0, nil)
	}
	if db.NotFound(err) {
		row, err = s.startMeetingCall(ctx, q, room, v, video)
	}
	if err != nil {
		return Joining{}, orNoCall(err)
	}
	tok, err := s.callToken(ctx, q, row.ID, 0, v.identity(), v.Name)
	if err != nil {
		return Joining{}, err
	}
	return Joining{Call: callOf(row), URL: s.d.LiveKit.URL, Token: tok}, nil
}

// startMeetingCall starts the meeting's call: a call that never got
// anyone in is over first, then the server's notice, then the call row
// (or the one someone else started meanwhile).
func (s *Service) startMeetingCall(ctx context.Context, q *store.Queries, room int64, v Visitor, video bool) (store.TalkCall, error) {
	if err := q.TalkEndStaleCall(ctx, room); err != nil {
		return store.TalkCall{}, err
	}
	sent, err := s.Post(ctx, room, Poster{Bot: "meeting", Name: "Meeting"}, noticeKind, 0, map[string]any{"notice": "call", "video": video})
	if err != nil {
		return store.TalkCall{}, err
	}
	start := store.TalkStartCallParams{RoomID: room, StartSeq: sent.Seq, Video: video}
	if v.User != 0 {
		start.StartedBy = &v.User
	}
	return s.pendingMeetingCall(ctx, room, v, 0, &start)
}

// MeetingLeave is a visitor hanging up: out of the call at once, and the
// call is over when nobody is left (a meeting is never a direct chat).
func (s *Service) MeetingLeave(ctx context.Context, token string, v Visitor, call int64) (Call, error) {
	if s.d.LiveKit == nil {
		return Call{}, ErrCallsOff
	}
	q := store.New(s.d.Pool)
	m, err := q.TalkMeetingByToken(ctx, token)
	if err != nil || m.RoomID == nil {
		return Call{}, ErrNoCall
	}
	row, err := q.TalkCallByID(ctx, store.TalkCallByIDParams{ID: call, RoomID: *m.RoomID})
	if err != nil {
		return Call{}, orNoCall(err)
	}
	if row.EndedAt != nil || (v.CancelJoin && !meetingCallPending(row)) {
		// Another tab may already be connected as this visitor.
		return callOf(row), nil
	}
	var left store.TalkCall
	if meetingCallPending(row) {
		left, err = s.pendingMeetingCall(ctx, row.RoomID, v, call, nil)
	} else {
		left, err = q.TalkCallLeft(ctx, store.TalkCallLeftParams{ID: call, UserID: v.identity(), HungUp: true})
	}
	if db.NotFound(err) {
		current, err := q.TalkCallByID(ctx, store.TalkCallByIDParams{ID: call, RoomID: *m.RoomID})
		return callOf(current), orNoCall(err)
	}
	if err != nil {
		return Call{}, err
	}
	c := callOf(left)
	if c.EndedAt != nil {
		s.ended(ctx, c)
	}
	return c, nil
}
