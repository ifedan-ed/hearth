package httpapi

import (
	"context"
	"net/http"
	"reflect"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/copilot"
)

// The Copilot in a Talk room (internal/talk copilot.go, internal/copilot
// talk.go; decisions.md, "The Copilot in a Talk room"): the room's switch,
// and a question with the messages the asking device opened. Members
// only (guests have no Copilot). The question's route checks the switch
// before it reads anything of the body's meaning, and stores and logs
// none of it.

type talkCopilotInput struct {
	Room int64 `path:"room"`
	Body struct {
		On bool `json:"on"`
	}
}

type talkAskInput struct {
	Room int64 `path:"room"`
	Body struct {
		Question string              `json:"question" minLength:"1" maxLength:"16000" doc:"What the member asked, after \"@Copilot\""`
		Messages []copilot.ChatLine `json:"messages" maxItems:"50" doc:"The room's recent messages as the device opened them, oldest first"`
	}
}

type talkMakePictureInput struct {
	Room int64 `path:"room"`
	Body struct {
		Prompt string `json:"prompt" maxLength:"8000" doc:"What the picture shows"`
	}
}

type talkPictureOutput struct {
	Body struct {
		Data   []byte `json:"data"`
		Mime   string `json:"mime"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	}
}

func (s *Server) registerTalkCopilot() {
	tags := []string{"talk"}
	event := s.api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[copilot.TurnEvent](), true, "")
	stream := map[string]*huma.Response{"200": {Description: "Server-sent events, one JSON TurnEvent per data line",
		Content: map[string]*huma.MediaType{"text/event-stream": {Schema: event}}}}

	// A picture for the smart picker's AI image: made by the person's image
	// model under the organisation's AI policy and handed back to the
	// device, which seals it into the chat; nothing kept.
	register(s, huma.Operation{OperationID: "talk-make-picture", Method: http.MethodPost, Path: "/talk/rooms/{room}/make-picture", Tags: tags,
		Summary: "Make a picture from words with the person's image model, for their device to seal into the chat (nothing stored)"}, TalkRoomMember,
		func(ctx context.Context, in *talkMakePictureInput) (*talkPictureOutput, error) {
			if s.copilot == nil {
				return nil, copilot.ErrOff
			}
			pic, err := s.copilot.MakePicture(ctx, cuser(principal(ctx)), in.Body.Prompt)
			if err != nil {
				return nil, err
			}
			out := &talkPictureOutput{}
			out.Body.Data, out.Body.Mime, out.Body.Width, out.Body.Height = pic.Data, pic.Mime, pic.Width, pic.Height
			return out, nil
		})

	register(s, huma.Operation{OperationID: "talk-copilot", Method: http.MethodPut, Path: "/talk/rooms/{room}/copilot", Tags: tags,
		Summary: "Let the Copilot into a chat or send it out (a direct chat: either person; a group: its owner)"}, TalkRoomMember,
		func(ctx context.Context, in *talkCopilotInput) (*empty, error) {
			if s.copilot == nil {
				return nil, copilot.ErrOff
			}
			return nil, s.talk.SetCopilot(ctx, talkPerson(principal(ctx)), talkRole(ctx), in.Room, in.Body.On)
		})

	register(s, huma.Operation{OperationID: "talk-copilot-ask", Method: http.MethodPost, Path: "/talk/rooms/{room}/copilot/ask", Tags: tags,
		Responses: stream, Summary: "Ask the Copilot in a chat it is in, with the recent messages the device opened; the answer streamed as text events (nothing stored)"},
		TalkRoomMember,
		func(ctx context.Context, in *talkAskInput) (*huma.StreamResponse, error) {
			if s.copilot == nil {
				return nil, copilot.ErrOff
			}
			if err := s.talk.CopilotOn(ctx, in.Room); err != nil {
				return nil, err
			}
			p := cuser(principal(ctx))
			task := copilot.ChatTask{Question: in.Body.Question, Lines: in.Body.Messages}
			return s.copilotStream(func(ctx context.Context, emit copilot.Emit) error {
				start := time.Now()
				first := 0
				res, err := s.copilot.ChatTask(ctx, p, task, func(t string) {
					if first == 0 {
						first = max(1, int(time.Since(start).Milliseconds()))
					}
					emit(copilot.TurnEvent{Type: "text", Text: t})
				})
				if err != nil {
					return err
				}
				emit(copilot.TurnEvent{Type: "done", FirstMs: first, Run: &copilot.RunInfo{Model: res.Model, State: "done",
					TokensIn: res.Usage.PromptTokens, TokensOut: res.Usage.CompletionTokens, TookMs: int(time.Since(start).Milliseconds())}})
				return nil
			}), nil
		})
}
