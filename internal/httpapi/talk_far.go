package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// Chats with people of other servers (internal/talk far.go). Who asks to
// chat comes with the room list (List.Asking); the chat itself is a room
// like any other, on the routes of talk.go.

type talkFarStartInput struct {
	Body struct {
		Address string `json:"address" minLength:"3" maxLength:"400" doc:"name@server"`
		// Encrypted: the server cannot read it (else Standard).
		Encrypted bool `json:"encrypted,omitempty" doc:"Start an Encrypted chat; without it a Standard one. Two people can have one of each"`
	}
}

type talkFarPath struct {
	ID int64 `path:"id" minimum:"1" doc:"Who asks (List.asking)"`
}

func (s *Server) registerTalkFar(need func() error) {
	tags := []string{"Talk"}
	register(s, huma.Operation{OperationID: "talk-far-start", Method: http.MethodPost, Path: "/talk/far", Tags: tags,
		Summary: "Start a chat with somebody of another server by their address, or give the one there is (a chat they asked for is accepted)"}, Member,
		func(ctx context.Context, in *talkFarStartInput) (*talkCreatedOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			id, err := s.talk.StartFar(ctx, talkPerson(principal(ctx)), in.Body.Address, in.Body.Encrypted)
			out := &talkCreatedOutput{}
			out.Body.ID = id
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-far-accept", Method: http.MethodPost, Path: "/talk/far/{id}/accept", Tags: tags,
		Summary: "Accept the chat somebody of another server asks for, and give it"}, Member,
		func(ctx context.Context, in *talkFarPath) (*talkCreatedOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			id, err := s.talk.AcceptFar(ctx, talkPerson(principal(ctx)), in.ID)
			out := &talkCreatedOutput{}
			out.Body.ID = id
			return out, err
		})

	register(s, huma.Operation{OperationID: "talk-far-decline", Method: http.MethodPost, Path: "/talk/far/{id}/decline", Tags: tags,
		Summary: "Decline the chat somebody of another server asks for", DefaultStatus: 204}, Member,
		func(ctx context.Context, in *talkFarPath) (*empty, error) {
			if err := need(); err != nil {
				return nil, err
			}
			return nil, s.talk.DeclineFar(ctx, talkPerson(principal(ctx)), in.ID)
		})
}
