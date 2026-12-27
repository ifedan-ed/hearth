package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/talk"
)

// Invitations between servers, and the people of other servers one is in
// touch with (internal/talk invites.go): Settings, Other servers, and the
// page an invitation's link opens. They work without Talk too.

type serverContactsInput struct {
	Q      string `query:"q" maxLength:"200" doc:"Part of a name or address"`
	Limit  int32  `query:"limit" minimum:"1" maximum:"200" default:"50"`
	Offset int32  `query:"offset" minimum:"0"`
}

type serverContactsOutput struct {
	Body struct {
		People []talk.ServerContact `json:"people"`
		Total  int64                `json:"total"`
	}
}

type serverInvitesOutput struct {
	Body struct {
		Invitations []talk.Invitation `json:"invitations"`
	}
}

type serverInviteOutput struct{ Body talk.Invitation }

type serverInviteAcceptInput struct {
	Body struct {
		Invitation string `json:"invitation" minLength:"1" maxLength:"1000" doc:"Its link, or its code (token@server, plain or in base64)"`
	}
}

type serverContactOutput struct{ Body talk.ServerContact }

type serverInvitePath struct {
	Token string `path:"token" maxLength:"100"`
}

type serverInviteOpenOutput struct{ Body talk.OpenInvitation }

type serverInviteDialogInput struct {
	Token  string `path:"token" maxLength:"100"`
	Server string `query:"server" required:"true" maxLength:"400" doc:"cloud.example.org, or name@cloud.example.org"`
}

type serverInviteDialogOutput struct {
	Body struct {
		URL string `json:"url"`
	}
}

func (s *Server) registerServerInvites() {
	tags := []string{"Sharing"}
	register(s, huma.Operation{OperationID: "server-contacts", Method: http.MethodGet, Path: "/server-contacts", Tags: tags,
		Summary: "The people of other servers one is in touch with"}, Member,
		func(ctx context.Context, in *serverContactsInput) (*serverContactsOutput, error) {
			out := &serverContactsOutput{}
			var err error
			out.Body.People, out.Body.Total, err = s.invites.ServerContacts(ctx, principal(ctx).User.ID, in.Q, in.Limit, in.Offset)
			return out, err
		})

	register(s, huma.Operation{OperationID: "server-contact-remove", Method: http.MethodDelete, Path: "/server-contacts/{id}", Tags: tags,
		Summary: "Take somebody of another server one has no chat with out of one's contacts", DefaultStatus: 204}, Member,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return nil, s.invites.DropServerContact(ctx, principal(ctx).User.ID, in.ID)
		})

	register(s, huma.Operation{OperationID: "server-invites", Method: http.MethodGet, Path: "/server-invites", Tags: tags,
		Summary: "One's invitations to people of other servers that nobody has accepted yet"}, Member,
		func(ctx context.Context, _ *empty) (*serverInvitesOutput, error) {
			out := &serverInvitesOutput{}
			var err error
			out.Body.Invitations, err = s.invites.Invitations(ctx, principal(ctx).User.ID)
			return out, err
		})

	register(s, huma.Operation{OperationID: "server-invite-create", Method: http.MethodPost, Path: "/server-invites", Tags: tags,
		Summary: "Invite somebody of another server: gives the link to send them, good for one person and 30 days", DefaultStatus: 201}, Member,
		func(ctx context.Context, _ *empty) (*serverInviteOutput, error) {
			i, err := s.invites.Invite(ctx, principal(ctx).User.ID)
			return &serverInviteOutput{Body: i}, err
		})

	register(s, huma.Operation{OperationID: "server-invite-delete", Method: http.MethodDelete, Path: "/server-invites/{id}", Tags: tags,
		Summary: "Take an invitation back", DefaultStatus: 204}, Member,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return nil, s.invites.DropInvitation(ctx, principal(ctx).User.ID, in.ID)
		})

	register(s, huma.Operation{OperationID: "server-invite-accept", Method: http.MethodPost, Path: "/server-invites/accept", Tags: tags,
		Summary: "Accept the invitation of somebody of another server, and give that person"}, Member,
		func(ctx context.Context, in *serverInviteAcceptInput) (*serverContactOutput, error) {
			c, err := s.invites.AcceptInvite(ctx, principal(ctx).User.ID, in.Body.Invitation)
			return &serverContactOutput{Body: c}, err
		})

	// The page of an invitation's link: whoever has the link.
	register(s, huma.Operation{OperationID: "server-invite-open", Method: http.MethodGet, Path: "/server-invites/open/{token}", Tags: tags,
		Summary: "What an invitation's link shows whoever opens it"}, Public,
		func(ctx context.Context, in *serverInvitePath) (*serverInviteOpenOutput, error) {
			o, err := s.invites.OpenInvite(ctx, in.Token)
			return &serverInviteOpenOutput{Body: o}, err
		})

	register(s, huma.Operation{OperationID: "server-invite-dialog", Method: http.MethodGet, Path: "/server-invites/open/{token}/dialog", Tags: tags,
		Summary: "The page on the invited person's own server where they accept the invitation"}, Public,
		func(ctx context.Context, in *serverInviteDialogInput) (*serverInviteDialogOutput, error) {
			out := &serverInviteDialogOutput{}
			var err error
			out.Body.URL, err = s.invites.InviteDialog(ctx, in.Token, in.Server)
			return out, err
		})
}
