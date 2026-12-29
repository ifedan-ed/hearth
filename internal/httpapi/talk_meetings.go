package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/auth/session"
	"hearth/internal/fault"
	"hearth/internal/meetrec"
	"hearth/internal/pim"
	"hearth/internal/talk"
)

// Talk meetings (internal/talk meetings.go): the meeting's page asks by
// the link's token, signed in or not. A signed-in person comes in as
// themselves; anyone else types a name and gets a guest's token, sent
// back in X-Talk-Guest. The event routes (events.go) make and drop an
// event's meeting through eventMeeting.

type meetPath struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
}

type meetInput struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
	TalkGuestAuth
}

type meetViewOutput struct{ Body talk.MeetingView }

type meetProviderOutput struct {
	ReferrerPolicy string `header:"Referrer-Policy"`
	CacheControl   string `header:"Cache-Control"`
	Body           struct {
		URL string `json:"url"`
	}
}

type meetGuestInput struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
	Body  struct {
		Name string `json:"name" minLength:"1" maxLength:"400"`
	}
}

type meetGuestOutput struct{ Body talk.MeetingGuestSession }

type meetCallInput struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
	TalkGuestAuth
	Attempt string `header:"X-Talk-Attempt" maxLength:"64" pattern:"^[A-Za-z0-9_-]+$" doc:"A fresh identifier for this join, reused on retries and sent on leave"`
	Body    struct {
		Video bool `json:"video"`
	}
}

type meetLeaveInput struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
	Call  int64  `path:"call"`
	TalkGuestAuth
	Attempt string `header:"X-Talk-Attempt" maxLength:"64" pattern:"^[A-Za-z0-9_-]+$" doc:"The identifier sent when joining"`
	Cancel  bool   `header:"X-Talk-Cancel" doc:"Cancel a pending join without hanging up an established connection"`
}

type meetDoorInput struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
	Body  struct {
		Open bool `json:"open" doc:"Let people in directly: nobody waits in the lobby"`
	}
}

type meetRecordingInput struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
	Body  struct {
		Allow bool `json:"allow" doc:"Moderators may record this plugNmeet or BigBlueButton meeting; everyone in it is shown that it records"`
	}
}

type meetRecordingsOutput struct {
	Body struct {
		Recordings []meetrec.Saved `json:"recordings"`
	}
}

type meetLobbyInput struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
	Body  struct {
		Who   []int64 `json:"who,omitempty" maxItems:"100" doc:"Who to let in or turn away, as the call knows them; absent: everyone waiting"`
		Admit bool    `json:"admit" doc:"true lets them in, false turns them away"`
	}
}

type meetUntilInput struct {
	Token string `path:"token" pattern:"^[A-Za-z0-9_-]{22}$"`
	Body  struct {
		Until *time.Time `json:"until,omitempty" doc:"When the link stops working; absent: the event's end and an hour"`
	}
}

// meetVisitor is who asks: the signed-in person (by the cookie's full
// session; the access step checked its CSRF token on a change), else the
// guest whose token came, else nobody yet (zero).
func (s *Server) meetVisitor(ctx context.Context, token, guest string) (talk.Visitor, error) {
	if sess := cookieSession(ctx); sess != nil && sess.State == session.Full {
		if row, err := s.users.Row(ctx, sess.UserID); err == nil && row != nil && row.DisabledAt == nil {
			name := row.DisplayName
			if name == "" {
				name = row.Username
			}
			return talk.Visitor{User: row.ID, Name: name}, nil
		}
	}
	if guest == "" {
		return talk.Visitor{}, nil
	}
	return s.talk.MeetingGuest(ctx, token, guest)
}

func (s *Server) registerTalkMeetings(need func() error) {
	tags := []string{"Talk"}

	register(s, huma.Operation{OperationID: "talk-meeting", Method: http.MethodGet, Path: "/talk/meet/{token}", Tags: tags,
		Summary: "A meeting by its link: title, times, whether it ended, the call going on and who is asking"}, Public,
		func(ctx context.Context, in *meetInput) (*meetViewOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			v, err := s.meetVisitor(ctx, in.Token, in.Guest)
			if err != nil {
				// A guest token gone (the meeting ended, or another's):
				// the page asks for a name again.
				v = talk.Visitor{}
			}
			m, err := s.talk.MeetingFor(ctx, in.Token, v)
			return &meetViewOutput{Body: m}, err
		})

	register(s, huma.Operation{OperationID: "talk-meeting-guest", Method: http.MethodPost, Path: "/talk/meet/{token}/guest", Tags: tags,
		Summary: "Come into a meeting by its link as a guest, under a name: gives the guest's token"}, Public,
		func(ctx context.Context, in *meetGuestInput) (*meetGuestOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			g, err := s.talk.MeetingGuestJoin(ctx, in.Token, in.Body.Name)
			return &meetGuestOutput{Body: g}, err
		})

	register(s, huma.Operation{OperationID: "talk-meeting-call", Method: http.MethodPost, Path: "/talk/meet/{token}/call", Tags: tags,
		Summary: "Join the meeting's call (starting it when nobody is in): LiveKit's address and a token"}, Public,
		func(ctx context.Context, in *meetCallInput) (*talkJoiningOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			v, err := s.meetVisitor(ctx, in.Token, in.Guest)
			if err != nil {
				return nil, err
			}
			v.Attempt = in.Attempt
			j, err := s.talk.MeetingCall(ctx, in.Token, v, in.Body.Video)
			return &talkJoiningOutput{Body: j}, err
		})

	register(s, huma.Operation{OperationID: "talk-meeting-stop-waiting", Method: http.MethodPost, Path: "/talk/meet/{token}/stop-waiting", Tags: tags,
		Summary: "Stop waiting to be let into the meeting"}, Public,
		func(ctx context.Context, in *meetInput) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			v, err := s.meetVisitor(ctx, in.Token, in.Guest)
			if err != nil {
				return nil, err
			}
			return &empty{}, s.talk.StopWaiting(ctx, in.Token, v)
		})

	// Both routes re-read the session and admission around provider I/O.
	// Keep guest links out of HTTP caches and referring requests.
	joinProvider := func(managed bool) func(context.Context, *meetInput) (*meetProviderOutput, error) {
		return func(ctx context.Context, in *meetInput) (*meetProviderOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			join := s.talk.JoinPlugNmeet
			if managed {
				join = s.talk.JoinConference
			}
			url, err := join(ctx, in.Token, func(ctx context.Context) (talk.Visitor, error) {
				if sess := cookieSession(ctx); sess != nil && sess.State == session.Full {
					live, err := s.auth.Sessions().GetByID(ctx, sess.ID)
					if err != nil {
						return talk.Visitor{}, err
					}
					if live == nil || live.State != session.Full || live.UserID != sess.UserID {
						return talk.Visitor{}, talk.ErrNoVisitor
					}
					return s.meetVisitor(ctx, in.Token, "")
				}
				return s.meetVisitor(ctx, in.Token, in.Guest)
			})
			if err != nil {
				return nil, err
			}
			out := &meetProviderOutput{CacheControl: "private, no-store", ReferrerPolicy: "no-referrer"}
			out.Body.URL = url
			return out, nil
		}
	}
	register(s, huma.Operation{OperationID: "talk-meeting-plugnmeet", Method: http.MethodPost, Path: "/talk/meet/{token}/plugnmeet", Tags: tags,
		Summary: "Join an authorised plugNmeet meeting with a short-lived link"}, Public, joinProvider(false))
	register(s, huma.Operation{OperationID: "talk-meeting-conference", Method: http.MethodPost, Path: "/talk/meet/{token}/conference", Tags: tags,
		Summary: "Join a scheduled provider meeting after admission"}, Public, joinProvider(true))

	register(s, huma.Operation{OperationID: "talk-meeting-leave", Method: http.MethodPost, Path: "/talk/meet/{token}/calls/{call}/leave", Tags: tags,
		Summary: "Hang up in the meeting's call"}, Public,
		func(ctx context.Context, in *meetLeaveInput) (*talkCallOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			v, err := s.meetVisitor(ctx, in.Token, in.Guest)
			if err != nil {
				return nil, err
			}
			if v == (talk.Visitor{}) {
				return nil, talk.ErrNoVisitor
			}
			v.Attempt, v.CancelJoin = in.Attempt, in.Cancel
			c, err := s.talk.MeetingLeave(ctx, in.Token, v, in.Call)
			return &talkCallOutput{Body: c}, err
		})

	register(s, huma.Operation{OperationID: "talk-meeting-until", Method: http.MethodPut, Path: "/talk/meet/{token}/until", Tags: tags,
		Summary: "The organiser sets when the meeting's link stops working (or back to the event's end and an hour)"}, Member,
		func(ctx context.Context, in *meetUntilInput) (*meetViewOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			p := principal(ctx)
			if err := s.talk.SetMeetingUntil(ctx, p.User.ID, in.Token, in.Body.Until); err != nil {
				return nil, err
			}
			v, _ := s.meetVisitor(ctx, in.Token, "")
			m, err := s.talk.MeetingFor(ctx, in.Token, v)
			return &meetViewOutput{Body: m}, err
		})

	register(s, huma.Operation{OperationID: "talk-meeting-door", Method: http.MethodPut, Path: "/talk/meet/{token}/door", Tags: tags,
		Summary: "The organiser's \"Let people in directly\": on, nobody waits in the lobby and those waiting come in"}, Member,
		func(ctx context.Context, in *meetDoorInput) (*meetViewOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			if err := s.talk.SetMeetingDoor(ctx, principal(ctx).User.ID, in.Token, in.Body.Open); err != nil {
				return nil, err
			}
			v, _ := s.meetVisitor(ctx, in.Token, "")
			m, err := s.talk.MeetingFor(ctx, in.Token, v)
			return &meetViewOutput{Body: m}, err
		})

	register(s, huma.Operation{OperationID: "talk-meeting-recording", Method: http.MethodPut, Path: "/talk/meet/{token}/recording", Tags: tags,
		Summary: "The organiser allows recording in a plugNmeet or BigBlueButton meeting, or stops allowing it (an open session moves to a new room)"}, Member,
		func(ctx context.Context, in *meetRecordingInput) (*meetViewOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			if err := s.talk.SetMeetingRecording(ctx, principal(ctx).User.ID, in.Token, in.Body.Allow); err != nil {
				return nil, err
			}
			v, _ := s.meetVisitor(ctx, in.Token, "")
			m, err := s.talk.MeetingFor(ctx, in.Token, v)
			return &meetViewOutput{Body: m}, err
		})

	register(s, huma.Operation{OperationID: "talk-meeting-recordings", Method: http.MethodGet, Path: "/talk/meet/{token}/recordings", Tags: tags,
		Summary: "The organiser's recordings of a meeting, saved in their Files"}, Member,
		func(ctx context.Context, in *meetPath) (*meetRecordingsOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			list, err := s.talk.MeetingRecordings(ctx, principal(ctx).User.ID, in.Token)
			if err != nil {
				return nil, err
			}
			out := &meetRecordingsOutput{}
			out.Body.Recordings = list
			return out, nil
		})

	register(s, huma.Operation{OperationID: "talk-meeting-lobby", Method: http.MethodPost, Path: "/talk/meet/{token}/lobby", Tags: tags,
		Summary: "Let people waiting in the meeting's lobby in, or turn them away, also out of the call (the organiser and the event's Hearth people)"}, Member,
		func(ctx context.Context, in *meetLobbyInput) (*meetViewOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			v := talk.Visitor{User: principal(ctx).User.ID}
			if err := s.talk.DecideLobby(ctx, in.Token, v, in.Body.Who, in.Body.Admit); err != nil {
				return nil, err
			}
			mv, _ := s.meetVisitor(ctx, in.Token, "")
			m, err := s.talk.MeetingFor(ctx, in.Token, mv)
			return &meetViewOutput{Body: m}, err
		})

	register(s, huma.Operation{OperationID: "talk-meeting-end", Method: http.MethodPost, Path: "/talk/meet/{token}/end", Tags: tags,
		Summary: "The organiser ends the meeting now: the call closes and the room's data is deleted"}, Member,
		func(ctx context.Context, in *meetPath) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return &empty{}, s.talk.EndMeetingOf(ctx, principal(ctx).User.ID, in.Token)
		})
}

var errConferenceSeries = fault.Invalid("conference_series", "Choose a single event for a provider meeting")
var errPlugNmeetSeries = fault.Invalid("plugnmeet_series", "Choose a single event for a plugNmeet meeting")

// eventMeeting makes or drops an event's Talk meeting before it is saved
// by the web's event routes; old is the token the stored event has ("" for
// a new one). "new" makes a meeting (its times are set by the calendar
// hook once the event is stored, internal/app talkmeetings.go) and puts
// its link in the event; "" where the event had one takes the link out
// (the hook ends the meeting); a token other than the stored one is never
// taken from the client. It gives the token it made, so a failed save can
// end it again.
func (s *Server) eventMeeting(ctx context.Context, u pim.User, c pim.Collection, e *pim.Event, saved pim.MeetingEdit) (string, error) {
	old := saved.Token
	owner := u.ID
	elsewhere := e.TalkMeeting == pim.MeetingPlugNmeetNew || strings.HasPrefix(e.TalkMeeting, pim.MeetingConferenceNew)
	if e.TalkMeeting != "" && (old != "" || elsewhere || e.TalkMeeting == pim.MeetingNew) {
		if old == "" && elsewhere && c.OwnerID != owner {
			return "", fault.Invalid("meeting_calendar", "Choose one of your own calendars to create this meeting")
		}
		if s.talk != nil {
			start, end, err := s.pim.MeetingWindow(u, c, *e)
			if err != nil {
				return "", err
			}
			provider, _, _ := strings.Cut(strings.TrimPrefix(e.TalkMeeting, pim.MeetingConferenceNew), ":")
			// A booking's private summary is not the title that was
			// scheduled. Validate against its saved, public title.
			title := e.Title
			if old != "" && saved.BookingTitle != "" {
				title = saved.BookingTitle
			}
			if old != "" || elsewhere {
				if err := s.talk.CheckMeetingWindow(ctx, old, provider, title, start, end); err != nil {
					return "", err
				}
			}
			// One saved for longer than meetings may last now can still be
			// changed in other ways.
			if !start.Equal(saved.Start) || !end.Equal(saved.End) {
				if err := s.talk.CheckMeetingLength(ctx, owner, old, start, end); err != nil {
					return "", err
				}
			}
		}
	}
	choice, managed := strings.CutPrefix(e.TalkMeeting, pim.MeetingConferenceNew)
	switch {
	case (managed || e.TalkMeeting == pim.MeetingNew || e.TalkMeeting == pim.MeetingPlugNmeetNew) && old != "":
		e.TalkMeeting = old
	case managed:
		if s.talk == nil {
			return "", errTalkOff
		}
		if e.RRule != "" || e.RecurrenceID != "" {
			return "", errConferenceSeries
		}
		provider, connection, ok := strings.Cut(choice, ":")
		if !ok || connection == "" || strings.Contains(connection, ":") {
			return "", fault.Invalid("conference_choice", "Choose a connected meeting account")
		}
		m, err := s.talk.CreateConference(ctx, owner, e.Title, provider, connection)
		if err != nil {
			return "", err
		}
		*e = pim.WithMeetingLink(*e, m.Token, m.Link, "")
		return m.Token, nil
	case e.TalkMeeting == pim.MeetingPlugNmeetNew:
		if s.talk == nil {
			return "", talk.ErrPlugNmeetOff
		}
		if e.RRule != "" || e.RecurrenceID != "" {
			return "", errPlugNmeetSeries
		}
		m, err := s.talk.CreatePlugNmeet(ctx, owner, e.Title)
		if err != nil {
			return "", err
		}
		*e = pim.WithMeetingLink(*e, m.Token, m.Link, "")
		return m.Token, nil
	case e.TalkMeeting == pim.MeetingNew:
		if s.talk == nil {
			return "", errTalkOff
		}
		if !s.talk.CallsOn() {
			return "", talk.ErrCallsOff
		}
		m, err := s.talk.CreateMeeting(ctx, owner, e.Title, time.Now(), nil)
		if err != nil {
			return "", err
		}
		*e = pim.WithMeetingLink(*e, m.Token, m.Link, s.talk.MeetingDialIn(ctx, m.Token))
		return m.Token, nil
	case e.TalkMeeting == "" && old != "":
		dial := ""
		if s.talk != nil {
			dial = s.talk.MeetingDialIn(ctx, old)
		}
		for _, page := range []string{pim.MeetPagePrefix, pim.JoinPagePrefix} {
			*e = pim.WithoutMeetingLink(*e, s.cfg.Origin()+page+old, dial)
		}
	default:
		e.TalkMeeting = old
	}
	return "", nil
}

// unmakeMeeting ends a meeting made for a save that failed, so no meeting
// is left that no event names.
func (s *Server) unmakeMeeting(ctx context.Context, owner int64, made string, saved error) {
	if made == "" || saved == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.talk.EndMeetingOf(ctx, owner, made); err != nil {
		s.log.WarnContext(ctx, "talk: meeting of an event not saved left open", "err", err)
	}
}

// namesMeeting: a text holds the address of a meeting's page.
func namesMeeting(s string) bool {
	return strings.Contains(s, pim.MeetPagePrefix) || strings.Contains(s, pim.JoinPagePrefix)
}

// storedMeeting is the meeting token of the stored event an update
// changes. Read only when the update could touch a meeting: it asks for
// one, names one, or still carries a meeting's link.
func (s *Server) storedMeeting(ctx context.Context, u pim.User, c pim.Collection, in *eventUpdateInput) (pim.MeetingEdit, error) {
	e := &in.Body.Event
	if e.TalkMeeting == "" && !namesMeeting(e.Description+" "+e.Location+" "+e.URL) {
		return pim.MeetingEdit{}, nil
	}
	old, err := s.pim.MeetingForEdit(ctx, u, c, in.URI, in.Body.ETag)
	if err != nil {
		return pim.MeetingEdit{}, err
	}
	// A client can omit the version, clear the rule or address only a
	// detached occurrence. A new external room requires a saved one-off.
	in.Body.ETag = old.ETag
	if old.BookingTitle != "" && e.TalkMeeting != old.Token {
		return pim.MeetingEdit{}, pim.ErrBookingMeeting
	}
	series := old.Recurring || e.RRule != "" || e.RecurrenceID != "" || in.Body.RecurrenceID != ""
	if (series || old.Detached) && strings.HasPrefix(e.TalkMeeting, pim.MeetingConferenceNew) {
		return pim.MeetingEdit{}, errConferenceSeries
	}
	if (series || old.Detached) && e.TalkMeeting == pim.MeetingPlugNmeetNew {
		return pim.MeetingEdit{}, errPlugNmeetSeries
	}
	if e.TalkMeeting == pim.MeetingNew && old.Token == "" {
		// The calendar hook schedules and closes the master's room. A
		// room made only for an override would never get an end date.
		if old.Detached {
			return pim.MeetingEdit{}, fault.Invalid("meeting_detached", "Create a separate event to add a Talk meeting to this invitation")
		}
		if old.Recurring && in.Body.Scope == pim.ScopeThis {
			return pim.MeetingEdit{}, fault.Invalid("meeting_occurrence", "To add a Talk meeting, choose “All events” or “This and following”. To change only this event, turn off “Add Talk meeting”.")
		}
	}
	if series && old.Token != "" && e.TalkMeeting != "" && s.talk != nil {
		external, err := s.talk.MeetingUsesProvider(ctx, old.Token)
		if err != nil {
			return pim.MeetingEdit{}, err
		}
		if external {
			if plug, err := s.talk.MeetingUsesPlugNmeet(ctx, old.Token); err != nil {
				return pim.MeetingEdit{}, err
			} else if plug {
				return pim.MeetingEdit{}, fault.Invalid("plugnmeet_series", "Remove the plugNmeet meeting before repeating this event")
			}
			return pim.MeetingEdit{}, fault.Invalid("conference_series", "Remove the meeting before repeating this event")
		}
	}
	if old.Token != "" && e.TalkMeeting != "" {
		// Not found: the update itself says so.
		if was, err := s.pim.GetEvent(ctx, u, c, in.URI, in.Body.RecurrenceID); err == nil {
			if start, end, err := s.pim.MeetingWindow(u, c, was); err == nil {
				old.Start, old.End = start, end
			}
		}
	}
	return old, nil
}
