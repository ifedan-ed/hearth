package httpapi

import (
	"context"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/users"
)

// Invitations (docs/plans/organisations.md, O1; internal/users
// invites.go). The list and its changes are a member's routes because a
// group's admins use them too; who may see or change which invitation
// is decided by users.Service (Inviter), so a member who is neither an
// admin nor a group's admin is refused there. The link's two steps are
// public: the person has no account yet.

type invitesOutput struct {
	Body struct {
		Invites []users.Invite `json:"invites"`
		// Groups are the groups this person may invite into.
		Groups []users.Group `json:"groups"`
	}
}

type inviteCreateInput struct {
	Body struct {
		Email       string  `json:"email" maxLength:"254"`
		DisplayName string  `json:"displayName,omitempty" maxLength:"128"`
		GroupIDs    []int64 `json:"groupIds,omitempty" maxItems:"100"`
		Days        int     `json:"days" enum:"1,3,7,14,30" default:"7"`
	}
}

type inviteOutput struct{ Body users.Invite }

type inviteTokenInput struct {
	Body struct {
		Token string `json:"token" maxLength:"64"`
	}
}

type inviteOpenOutput struct{ Body users.InviteOpened }

type inviteAcceptInput struct {
	Body struct {
		Token       string `json:"token" maxLength:"64"`
		Username    string `json:"username" minLength:"1" maxLength:"64"`
		DisplayName string `json:"displayName,omitempty" maxLength:"128"`
		Password    string `json:"password" maxLength:"1024"`
	}
}

// inviter is the request's person as an inviter (refused unless an
// admin or a group's admin).
func (s *Server) inviter(ctx context.Context) (users.Inviter, error) {
	u, err := s.users.Get(ctx, principal(ctx).User.ID)
	if err != nil {
		return users.Inviter{}, err
	}
	return s.users.Inviter(ctx, u)
}

func (s *Server) registerInvites() {
	tags := []string{"Invitations"}

	register(s, huma.Operation{OperationID: "invites", Method: http.MethodGet, Path: "/admin/invites", Tags: tags,
		Summary: "Open invitations, and the groups one may invite into"}, Member,
		func(ctx context.Context, _ *empty) (*invitesOutput, error) {
			in, err := s.inviter(ctx)
			if err != nil {
				return nil, err
			}
			list, err := s.users.Invites(ctx, in)
			if err != nil {
				return nil, err
			}
			all, err := s.users.ListGroups(ctx)
			if err != nil {
				return nil, err
			}
			out := &invitesOutput{}
			out.Body.Invites, out.Body.Groups = list, []users.Group{}
			for _, g := range all {
				if in.IsAdmin || slices.Contains(in.Managed, g.ID) {
					out.Body.Groups = append(out.Body.Groups, users.Group{ID: g.ID, Name: g.Name})
				}
			}
			return out, nil
		})

	register(s, huma.Operation{OperationID: "invite-create", Method: http.MethodPost, Path: "/admin/invites", Tags: tags,
		Summary: "Invite a person by address", DefaultStatus: 201}, MemberFresh,
		func(ctx context.Context, in *inviteCreateInput) (*inviteOutput, error) {
			who, err := s.inviter(ctx)
			if err != nil {
				return nil, err
			}
			inv, err := s.users.CreateInvite(ctx, who, users.NewInvite{Email: in.Body.Email, DisplayName: in.Body.DisplayName,
				GroupIDs: in.Body.GroupIDs, Days: in.Body.Days})
			return &inviteOutput{Body: inv}, err
		})

	register(s, huma.Operation{OperationID: "invite-resend", Method: http.MethodPost, Path: "/admin/invites/{id}/resend", Tags: tags,
		Summary: "Mail a new link (the one before stops working)"}, MemberFresh,
		func(ctx context.Context, in *idPath) (*inviteOutput, error) {
			who, err := s.inviter(ctx)
			if err != nil {
				return nil, err
			}
			inv, err := s.users.ResendInvite(ctx, who, in.ID)
			return &inviteOutput{Body: inv}, err
		})

	register(s, huma.Operation{OperationID: "invite-revoke", Method: http.MethodDelete, Path: "/admin/invites/{id}", Tags: tags,
		Summary: "Revoke an invitation"}, MemberFresh,
		func(ctx context.Context, in *idPath) (*empty, error) {
			who, err := s.inviter(ctx)
			if err != nil {
				return nil, err
			}
			return &empty{}, s.users.RevokeInvite(ctx, who, in.ID)
		})

	register(s, huma.Operation{OperationID: "invite-open", Method: http.MethodPost, Path: "/invite/open", Tags: tags,
		Summary: "What an invitation's link is for", Description: "Every link that cannot be used answers the same 404, counted as a wrong try."}, Public,
		func(ctx context.Context, in *inviteTokenInput) (*inviteOpenOutput, error) {
			var got users.InviteOpened
			err := s.auth.Invitation(ctx, clientOf(ctx), users.ErrInviteGone, func() (bool, error) {
				var ok bool
				var err error
				got, ok, err = s.users.OpenInvite(ctx, in.Body.Token)
				return ok, err
			})
			return &inviteOpenOutput{Body: got}, err
		})

	register(s, huma.Operation{OperationID: "invite-accept", Method: http.MethodPost, Path: "/invite/accept", Tags: tags,
		Summary: "Make the invited account and sign in"}, Public,
		func(ctx context.Context, in *inviteAcceptInput) (*signinOutput, error) {
			var u users.User
			err := s.auth.Invitation(ctx, clientOf(ctx), users.ErrInviteGone, func() (bool, error) {
				var ok bool
				var err error
				u, ok, err = s.users.AcceptInvite(ctx, users.Accept{Token: in.Body.Token, Username: in.Body.Username,
					DisplayName: in.Body.DisplayName, Password: in.Body.Password})
				return ok, err
			})
			if err != nil {
				return nil, err
			}
			res, err := s.auth.SignInInvited(ctx, clientOf(ctx), u.ID)
			countSignin("invite", err)
			if err != nil {
				return nil, err
			}
			return s.signedIn(ctx, res)
		})
}
