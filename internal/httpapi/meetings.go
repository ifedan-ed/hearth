package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/meetings"
)

// The Meetings page (internal/meetings): one person's coming and past
// meetings of every service, one of them, and starting one now.

type meetingsOutput struct {
	Body struct {
		Meetings []meetings.Meeting `json:"meetings"`
		Next     string             `json:"next,omitempty" doc:"Asks for the page after, as after; absent on the last"`
		Zone     string             `json:"zone" doc:"The person's time zone; empty: the browser's"`
	}
}

type meetingsPastInput struct {
	Q     string `query:"q" maxLength:"200" doc:"Only meetings whose title has this"`
	After string `query:"after" maxLength:"80" doc:"The next of the page before"`
}

type meetingKeyInput struct {
	Key string `path:"key" maxLength:"50"`
}

type meetingShareInput struct {
	Key  string `path:"key" maxLength:"50"`
	File int64  `path:"file"`
}

type meetingOutput struct {
	Body struct {
		meetings.MeetingDetail
		Zone string `json:"zone"`
	}
}

type meetNowInput struct {
	Body struct {
		Title   string `json:"title" minLength:"1" maxLength:"200"`
		Service string `json:"service" maxLength:"200" doc:"talk, plugnmeet, or new:<provider>:<connection> as an event's talkMeeting"`
	}
}

type meetNowOutput struct {
	Body struct {
		Token   string `json:"token" doc:"The meeting's page"`
		Service string `json:"service"`
		Link    string `json:"link"`
	}
}

func (s *Server) registerMeetings() {
	tags := []string{"Meetings"}
	one := func(ctx context.Context, d meetings.MeetingDetail, err error) (*meetingOutput, error) {
		if err != nil {
			return nil, err
		}
		out := &meetingOutput{}
		out.Body.MeetingDetail, out.Body.Zone = d, principal(ctx).User.Timezone
		return out, nil
	}

	register(s, huma.Operation{OperationID: "meetings-coming", Method: http.MethodGet, Path: "/meetings/coming", Tags: tags,
		Summary: "Your meetings going on and to come, soonest first: those you organise and those you were invited to"}, Browser,
		func(ctx context.Context, _ *empty) (*meetingsOutput, error) {
			p := principal(ctx)
			list, err := s.meetings.Coming(ctx, puser(p))
			out := &meetingsOutput{}
			out.Body.Meetings, out.Body.Zone = list, p.User.Timezone
			return out, err
		})

	register(s, huma.Operation{OperationID: "meetings-past", Method: http.MethodGet, Path: "/meetings/past", Tags: tags,
		Summary: "Your past meetings of the last year, newest first, a page at a time"}, Browser,
		func(ctx context.Context, in *meetingsPastInput) (*meetingsOutput, error) {
			p := principal(ctx)
			list, next, err := s.meetings.Past(ctx, puser(p), in.Q, in.After)
			out := &meetingsOutput{}
			out.Body.Meetings, out.Body.Next, out.Body.Zone = list, next, p.User.Timezone
			return out, err
		})

	register(s, huma.Operation{OperationID: "meetings-get", Method: http.MethodGet, Path: "/meetings/{key}", Tags: tags,
		Summary: "One of your meetings: who was invited, its recordings you may open and, for its organiser, who came"}, Browser,
		func(ctx context.Context, in *meetingKeyInput) (*meetingOutput, error) {
			d, err := s.meetings.Get(ctx, puser(principal(ctx)), in.Key)
			return one(ctx, d, err)
		})

	register(s, huma.Operation{OperationID: "meetings-start", Method: http.MethodPost, Path: "/meetings", Tags: tags,
		Summary: "Start a meeting right now, on no calendar", DefaultStatus: 201}, Member,
		func(ctx context.Context, in *meetNowInput) (*meetNowOutput, error) {
			m, service, err := s.meetings.Start(ctx, principal(ctx).User.ID, in.Body.Title, in.Body.Service)
			out := &meetNowOutput{}
			out.Body.Token, out.Body.Link, out.Body.Service = m.Token, m.Link, service
			return out, err
		})

	register(s, huma.Operation{OperationID: "meetings-delete", Method: http.MethodDelete, Path: "/meetings/{key}", Tags: tags,
		Summary: "Delete a past meeting you organised, with who came; its event, booking and recordings stay"}, Member,
		func(ctx context.Context, in *meetingKeyInput) (*empty, error) {
			return &empty{}, s.meetings.Delete(ctx, puser(principal(ctx)), in.Key)
		})

	register(s, huma.Operation{OperationID: "meetings-remove", Method: http.MethodPost, Path: "/meetings/{key}/remove", Tags: tags,
		Summary: "Take a meeting you were invited to, or an event of your calendar, off your Meetings page; nothing else changes"}, Browser,
		func(ctx context.Context, in *meetingKeyInput) (*empty, error) {
			return &empty{}, s.meetings.Remove(ctx, puser(principal(ctx)), in.Key)
		})

	register(s, huma.Operation{OperationID: "meetings-share-recording", Method: http.MethodPost, Path: "/meetings/{key}/recordings/{file}/share", Tags: tags,
		Summary: "Share a recording of your meeting with the people invited: an ordinary share of the file, view only"}, Member,
		func(ctx context.Context, in *meetingShareInput) (*meetingOutput, error) {
			d, err := s.meetings.ShareRecording(ctx, puser(principal(ctx)), in.Key, in.File)
			return one(ctx, d, err)
		})
}
