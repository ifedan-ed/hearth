package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/talk"
)

// Recording a call (internal/talk recording.go): whether the one asking
// may, starting and stopping it, under a chat's call and under a
// meeting's, and the call as the recorder's own page joins it.

type callRecordingOutput struct{ Body talk.CallRecording }

type recorderJoinInput struct {
	Body struct {
		Token string `json:"token" maxLength:"4096" doc:"The token LiveKit's recorder made for the page"`
	}
}

type recorderJoinOutput struct{ Body talk.RecorderCall }

func (s *Server) registerTalkRecording(need func() error) {
	tags := []string{"Talk"}
	chat := func(ctx context.Context, in *talkCallPath) (talk.CallSide, error) {
		if err := need(); err != nil {
			return talk.CallSide{}, err
		}
		return s.talk.ChatCallSide(ctx, talkPerson(principal(ctx)), talkRole(ctx), in.Room, in.Call)
	}
	meet := func(ctx context.Context, in *meetBreakoutsInput) (talk.CallSide, error) {
		if err := need(); err != nil {
			return talk.CallSide{}, err
		}
		v, err := s.meetVisitor(ctx, in.Token, in.Guest)
		if err != nil {
			return talk.CallSide{}, err
		}
		return s.talk.MeetingCallSide(ctx, in.Token, v, in.Call)
	}
	chatPath := "/talk/rooms/{room}/calls/{call}/recording"
	meetPath := "/talk/meet/{token}/calls/{call}/recording"

	register(s, huma.Operation{OperationID: "talk-call-recording", Method: http.MethodGet, Path: chatPath, Tags: tags,
		Summary: "Whether the one asking may record the chat's call"}, TalkRoom,
		func(ctx context.Context, in *talkCallPath) (*callRecordingOutput, error) {
			side, err := chat(ctx, in)
			if err != nil {
				return nil, err
			}
			r, err := s.talk.RecordingFor(ctx, side)
			return &callRecordingOutput{Body: r}, err
		})
	register(s, huma.Operation{OperationID: "talk-call-recording-start", Method: http.MethodPost, Path: chatPath, Tags: tags,
		Summary: "Record the call of a Standard chat (the chat's owner; either person in a direct chat)"}, TalkRoom,
		func(ctx context.Context, in *talkCallPath) (*empty, error) {
			side, err := chat(ctx, in)
			if err != nil {
				return nil, err
			}
			return nil, s.talk.StartRecording(ctx, side)
		})
	register(s, huma.Operation{OperationID: "talk-call-recording-stop", Method: http.MethodDelete, Path: chatPath, Tags: tags,
		Summary: "Stop recording the chat's call"}, TalkRoom,
		func(ctx context.Context, in *talkCallPath) (*empty, error) {
			side, err := chat(ctx, in)
			if err != nil {
				return nil, err
			}
			return nil, s.talk.StopRecording(ctx, side)
		})

	register(s, huma.Operation{OperationID: "talk-meeting-call-recording", Method: http.MethodGet, Path: meetPath, Tags: tags,
		Summary: "Whether the one asking may record the meeting's call"}, Public,
		func(ctx context.Context, in *meetBreakoutsInput) (*callRecordingOutput, error) {
			side, err := meet(ctx, in)
			if err != nil {
				return nil, err
			}
			r, err := s.talk.RecordingFor(ctx, side)
			return &callRecordingOutput{Body: r}, err
		})
	register(s, huma.Operation{OperationID: "talk-meeting-call-recording-start", Method: http.MethodPost, Path: meetPath, Tags: tags,
		Summary: "Record the meeting's call (a host)"}, Public,
		func(ctx context.Context, in *meetBreakoutsInput) (*empty, error) {
			side, err := meet(ctx, in)
			if err != nil {
				return nil, err
			}
			return nil, s.talk.StartRecording(ctx, side)
		})
	register(s, huma.Operation{OperationID: "talk-meeting-call-recording-stop", Method: http.MethodDelete, Path: meetPath, Tags: tags,
		Summary: "Stop recording the meeting's call"}, Public,
		func(ctx context.Context, in *meetBreakoutsInput) (*empty, error) {
			side, err := meet(ctx, in)
			if err != nil {
				return nil, err
			}
			return nil, s.talk.StopRecording(ctx, side)
		})

	register(s, huma.Operation{OperationID: "talk-recorder-join", Method: http.MethodPost, Path: "/talk/recorder", Tags: tags,
		Summary: "LiveKit's recorder: the call its page records, with the media key of a Standard chat's"}, Public,
		func(ctx context.Context, in *recorderJoinInput) (*recorderJoinOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			r, err := s.talk.RecorderJoin(ctx, in.Body.Token)
			return &recorderJoinOutput{Body: r}, err
		})
}
