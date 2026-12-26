package httpapi

// Appointments as its owner manages it (internal/appointments does the
// work; every statement there names the owner, so one person never
// reaches another's pages, bookings or polls). The public pages people
// book and answer on are server-rendered by the package itself
// (appointments.Mount), outside this API.

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/appointments"
	"hearth/internal/fault"
)

type apptPagesOutput struct {
	Body struct {
		Pages        []appointments.Page `json:"pages"`
		TalkMeetings bool                `json:"talkMeetings"`
		PlugNmeet    bool                `json:"plugNmeet"`
		// PlugNmeetRecording: a page may allow recording its plugNmeet meetings.
		PlugNmeetRecording bool `json:"plugNmeetRecording"`
		// BigBlueButtonRecording: and its BigBlueButton meetings.
		BigBlueButtonRecording bool `json:"bigBlueButtonRecording"`
	}
}

type apptPageOutput struct{ Body appointments.Page }

type apptPageInput struct{ Body appointments.PageInput }

type apptPageUpdateInput struct {
	ID   int64 `path:"id"`
	Body appointments.PageInput
}

type apptBookingsOutput struct {
	Body struct {
		Bookings []appointments.Booking `json:"bookings"`
	}
}

type apptPastInput struct {
	After string `query:"after" maxLength:"60" doc:"next of the page before; empty for the newest"`
	Q     string `query:"q" maxLength:"200" doc:"Only bookings with this in the name, the address or the title"`
}

type apptPastBookingsOutput struct {
	Body struct {
		Bookings []appointments.Booking `json:"bookings"`
		// Next asks for the page after this one; empty on the last.
		Next string `json:"next"`
	}
}

type apptDeletePastInput struct {
	Calendar bool `query:"calendar" doc:"Remove the calendar events too"`
}

type apptDeleteBookingInput struct {
	ID       int64 `path:"id" minimum:"1"`
	Calendar bool  `query:"calendar" doc:"Remove the calendar event too"`
}

type apptBookingOutput struct{ Body appointments.Booking }

type apptPollsOutput struct {
	Body struct {
		Polls []appointments.Poll `json:"polls"`
	}
}

type apptPollOutput struct{ Body appointments.Poll }

type apptPollInput struct{ Body appointments.PollInput }

type apptPollUpdateInput struct {
	ID   int64 `path:"id"`
	Body appointments.PollInput
}

type apptScheduleInput struct {
	ID   int64 `path:"id"`
	Body struct {
		OptionID int64  `json:"optionId" doc:"The proposed time chosen"`
		Revision string `json:"revision,omitempty" maxLength:"32" doc:"The poll revision reviewed by the organiser. If it changed, returns 409 so the organiser can review the new answers."`
	}
}

type apptVotePath struct {
	ID   int64 `path:"id"`
	Vote int64 `path:"vote"`
}

func (s *Server) registerAppointments() {
	tags := []string{"Appointments"}
	register(s, huma.Operation{OperationID: "appt-pages", Method: http.MethodGet, Path: "/appointments/pages", Tags: tags,
		Summary: "Your booking pages"}, Member,
		func(ctx context.Context, _ *struct{}) (*apptPagesOutput, error) {
			list, err := s.appts.Pages(ctx, puser(principal(ctx)))
			out := &apptPagesOutput{}
			out.Body.Pages = list
			out.Body.TalkMeetings = s.appts.TalkMeetingsOn()
			out.Body.PlugNmeet = s.appts.PlugNmeetOn()
			out.Body.PlugNmeetRecording = s.appts.PlugNmeetRecordingOn()
			out.Body.BigBlueButtonRecording = s.appts.BigBlueButtonRecordingOn()
			return out, err
		})
	register(s, huma.Operation{OperationID: "appt-page-create", Method: http.MethodPost, Path: "/appointments/pages", Tags: tags,
		Summary: "Make a booking page", DefaultStatus: 201}, Member,
		func(ctx context.Context, in *apptPageInput) (*apptPageOutput, error) {
			p, err := s.appts.CreatePage(ctx, puser(principal(ctx)), in.Body)
			return &apptPageOutput{Body: p}, err
		})
	register(s, huma.Operation{OperationID: "appt-page-update", Method: http.MethodPut, Path: "/appointments/pages/{id}", Tags: tags,
		Summary: "Change a booking page"}, Member,
		func(ctx context.Context, in *apptPageUpdateInput) (*apptPageOutput, error) {
			p, err := s.appts.UpdatePage(ctx, puser(principal(ctx)), in.ID, in.Body)
			return &apptPageOutput{Body: p}, err
		})
	register(s, huma.Operation{OperationID: "appt-page-delete", Method: http.MethodDelete, Path: "/appointments/pages/{id}", Tags: tags,
		Summary: "Delete a booking page (its bookings stay)"}, Member,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.appts.DeletePage(ctx, puser(principal(ctx)), in.ID)
		})
	// The editor's preview: the public page as a page of its own, for a
	// frame, since the app's policy and Trusted Types forbid writing it
	// in from the page (as the signing mails' preview). Only a frame of
	// Hearth's own may ask: elsewhere, a link to it would show anyone's
	// words on Hearth's address.
	type previewInput struct {
		Draft    string `query:"draft" maxLength:"16000" doc:"The title and rules as JSON, without links, numbers or accounts"`
		Step     string `query:"step" enum:"time,details,done"`
		Language string `header:"Accept-Language"`
		Dest     string `header:"Sec-Fetch-Dest"`
		Site     string `header:"Sec-Fetch-Site"`
	}
	register(s, withBytes("The page", []string{"text/html"}, huma.Operation{OperationID: "appt-page-preview", Method: http.MethodGet, Path: "/appointments/preview", Tags: tags,
		Summary: "A step of a booking page as visitors see it, from unsaved settings, for the editor's frame"}), Member,
		func(ctx context.Context, in *previewInput) (*huma.StreamResponse, error) {
			if in.Dest != "" && in.Dest != "iframe" || in.Site != "" && in.Site != "same-origin" {
				return nil, fault.Forbidden
			}
			html, policy, err := s.appts.Preview(ctx, puser(principal(ctx)), in.Draft, in.Step, in.Language)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "text/html; charset=utf-8")
				hctx.SetHeader("Cache-Control", "no-store")
				hctx.SetHeader("X-Content-Type-Options", "nosniff")
				hctx.SetHeader("X-Frame-Options", "SAMEORIGIN")
				hctx.SetHeader("Content-Security-Policy", policy)
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write([]byte(html))
			}}, nil
		})
	register(s, huma.Operation{OperationID: "appt-bookings", Method: http.MethodGet, Path: "/appointments/bookings", Tags: tags,
		Summary: "Your coming bookings"}, Member,
		func(ctx context.Context, _ *struct{}) (*apptBookingsOutput, error) {
			list, err := s.appts.Bookings(ctx, puser(principal(ctx)))
			out := &apptBookingsOutput{}
			out.Body.Bookings = list
			return out, err
		})
	register(s, huma.Operation{OperationID: "appt-bookings-past", Method: http.MethodGet, Path: "/appointments/bookings/past", Tags: tags,
		Summary: "Your bookings that are over or cancelled, newest first, a page at a time"}, Member,
		func(ctx context.Context, in *apptPastInput) (*apptPastBookingsOutput, error) {
			list, next, err := s.appts.PastBookings(ctx, puser(principal(ctx)), in.Q, in.After)
			out := &apptPastBookingsOutput{}
			out.Body.Bookings, out.Body.Next = list, next
			return out, err
		})
	register(s, huma.Operation{OperationID: "appt-booking-cancel", Method: http.MethodPost, Path: "/appointments/bookings/{id}/cancel", Tags: tags,
		Summary: "Cancel a booking (the booker is told)"}, Member,
		func(ctx context.Context, in *idPath) (*apptBookingOutput, error) {
			b, err := s.appts.CancelOwn(ctx, puser(principal(ctx)), in.ID)
			return &apptBookingOutput{Body: b}, err
		})
	register(s, huma.Operation{OperationID: "appt-booking-delete", Method: http.MethodDelete, Path: "/appointments/bookings/{id}", Tags: tags,
		Summary: "Delete a booking that is over or cancelled, with what its booker gave (nobody is told)"}, Member,
		func(ctx context.Context, in *apptDeleteBookingInput) (*empty, error) {
			_, err := s.appts.DeletePast(ctx, puser(principal(ctx)), in.ID, in.Calendar)
			return &empty{}, err
		})
	register(s, huma.Operation{OperationID: "appt-bookings-clear", Method: http.MethodDelete, Path: "/appointments/bookings/past", Tags: tags,
		Summary: "Delete all your bookings that are over or cancelled, with what their bookers gave (nobody is told)"}, Member,
		func(ctx context.Context, in *apptDeletePastInput) (*empty, error) {
			_, err := s.appts.DeletePast(ctx, puser(principal(ctx)), 0, in.Calendar)
			return &empty{}, err
		})
	register(s, huma.Operation{OperationID: "appt-polls", Method: http.MethodGet, Path: "/appointments/polls", Tags: tags,
		Summary: "Your date polls"}, Member,
		func(ctx context.Context, _ *struct{}) (*apptPollsOutput, error) {
			list, err := s.appts.Polls(ctx, puser(principal(ctx)))
			out := &apptPollsOutput{}
			out.Body.Polls = list
			return out, err
		})
	register(s, huma.Operation{OperationID: "appt-poll-create", Method: http.MethodPost, Path: "/appointments/polls", Tags: tags,
		Summary: "Make a date poll", DefaultStatus: 201}, Member,
		func(ctx context.Context, in *apptPollInput) (*apptPollOutput, error) {
			p, err := s.appts.CreatePoll(ctx, puser(principal(ctx)), in.Body)
			return &apptPollOutput{Body: p}, err
		})
	register(s, huma.Operation{OperationID: "appt-poll", Method: http.MethodGet, Path: "/appointments/polls/{id}", Tags: tags,
		Summary: "One date poll with its times and answers"}, Member,
		func(ctx context.Context, in *idPath) (*apptPollOutput, error) {
			p, err := s.appts.PollFor(ctx, puser(principal(ctx)), in.ID)
			return &apptPollOutput{Body: p}, err
		})
	register(s, huma.Operation{OperationID: "appt-poll-update", Method: http.MethodPut, Path: "/appointments/polls/{id}", Tags: tags,
		Summary: "Change an open date poll"}, Member,
		func(ctx context.Context, in *apptPollUpdateInput) (*apptPollOutput, error) {
			p, err := s.appts.UpdatePoll(ctx, puser(principal(ctx)), in.ID, in.Body)
			return &apptPollOutput{Body: p}, err
		})
	register(s, huma.Operation{OperationID: "appt-poll-delete", Method: http.MethodDelete, Path: "/appointments/polls/{id}", Tags: tags,
		Summary: "Delete a date poll"}, Member,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.appts.DeletePoll(ctx, puser(principal(ctx)), in.ID)
		})
	register(s, huma.Operation{OperationID: "appt-poll-schedule", Method: http.MethodPost, Path: "/appointments/polls/{id}/schedule", Tags: tags,
		Summary: "Schedule a poll time and invite people who answered yes or maybe and gave an email address"}, Member,
		func(ctx context.Context, in *apptScheduleInput) (*apptPollOutput, error) {
			p, err := s.appts.ScheduleIfCurrent(ctx, puser(principal(ctx)), in.ID, in.Body.OptionID, in.Body.Revision)
			return &apptPollOutput{Body: p}, err
		})
	register(s, huma.Operation{OperationID: "appt-poll-vote-delete", Method: http.MethodDelete, Path: "/appointments/polls/{id}/votes/{vote}", Tags: tags,
		Summary: "Remove one participant's answers"}, Member,
		func(ctx context.Context, in *apptVotePath) (*empty, error) {
			return &empty{}, s.appts.DeleteVote(ctx, puser(principal(ctx)), in.ID, in.Vote)
		})
}
