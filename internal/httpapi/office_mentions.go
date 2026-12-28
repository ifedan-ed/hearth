package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/office"
)

type officePeopleInput struct {
	ID int64  `path:"id" doc:"The document's file id"`
	Q  string `query:"q" maxLength:"100" doc:"What is typed after the @"`
}

type officePeopleOutput struct {
	Body struct {
		People []office.OfficeMentionable `json:"people"`
	}
}

type officeMentionInput struct {
	ID   int64 `path:"id" doc:"The document's file id"`
	Body office.Mentions
}

type officeMentionOutput struct{ Body office.Mentioned }

// registerOfficeMentions registers what the editor's comments need of
// Hearth (internal/office mentions.go). Guests have them too: they comment
// in the documents they may change.
func (s *Server) registerOfficeMentions() {
	tags := []string{"Office"}

	register(s, huma.Operation{OperationID: "office-mention-people", Method: http.MethodGet, Path: "/office/files/{id}/people", Tags: tags,
		Summary: "People to mention in a comment of a document: those who can open it, then others you can find"}, Browser,
		func(ctx context.Context, in *officePeopleInput) (*officePeopleOutput, error) {
			list, err := s.office.MentionPeople(ctx, principal(ctx).User, in.ID, in.Q)
			out := &officePeopleOutput{}
			out.Body.People = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "office-mention", Method: http.MethodPost, Path: "/office/files/{id}/mentions", Tags: tags,
		Summary: "Tell the people a document's comment names, those who can open it"}, Browser,
		func(ctx context.Context, in *officeMentionInput) (*officeMentionOutput, error) {
			out, err := s.office.Mention(ctx, principal(ctx).User, in.ID, in.Body)
			return &officeMentionOutput{Body: out}, err
		})
}
