package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/audit"
	"hearth/internal/db/store"
	"hearth/internal/users"
)

type usersListInput struct {
	Q      string `query:"q" maxLength:"100"`
	Offset int32  `query:"offset" minimum:"0" default:"0"`
	Limit  int32  `query:"limit" minimum:"1" maximum:"200" default:"50"`
}

type usersListOutput struct {
	Body struct {
		Users []users.User `json:"users"`
		Total int64        `json:"total"`
	}
}

type userCreateInput struct {
	Body struct {
		Username    string  `json:"username" minLength:"1" maxLength:"64"`
		Email       string  `json:"email,omitempty" maxLength:"254"`
		DisplayName string  `json:"displayName,omitempty" maxLength:"128"`
		Password    string  `json:"password" maxLength:"1024"`
		Kind        string  `json:"kind,omitempty" enum:"user,guest" default:"user"`
		IsAdmin     bool    `json:"isAdmin,omitempty"`
		GroupIDs    []int64 `json:"groupIds,omitempty" maxItems:"100"`
	}
}

// userPatchInput changes what is given; fields left out stay as they are.
type userPatchInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Disabled *bool `json:"disabled,omitempty"`
		// Quota in bytes, -1 for none.
		Quota    *int64  `json:"quota,omitempty" minimum:"-1"`
		IsAdmin  *bool   `json:"isAdmin,omitempty"`
		GroupIDs []int64 `json:"groupIds,omitempty" maxItems:"100" nullable:"true"`
	}
}

type resetPasswordInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Password string `json:"password" maxLength:"1024"`
	}
}

type groupsOutput struct {
	Body struct {
		Groups []users.GroupInfo `json:"groups"`
	}
}

type groupOutput struct{ Body users.GroupInfo }

type groupMembersOutput struct {
	Body struct {
		Members []users.GroupMember `json:"members"`
	}
}

type groupAdminInput struct {
	ID   int64 `path:"id"`
	User int64 `path:"user"`
	Body struct {
		Admin bool `json:"admin"`
	}
}

type groupNameInput struct {
	Body struct {
		Name string `json:"name" maxLength:"64"`
	}
}

type groupRenameInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Name string `json:"name" maxLength:"64"`
	}
}

type auditInput struct {
	Before int64  `query:"before" minimum:"0" default:"0"`
	Prefix string `query:"prefix" enum:",signin.,security.,admin." default:""`
	Limit  int32  `query:"limit" minimum:"1" maximum:"200" default:"100"`
}

type auditOutput struct {
	Body struct {
		Entries []audit.Entry `json:"entries"`
	}
}

func (s *Server) registerAdmin() {
	tags := []string{"Admin"}
	register(s, huma.Operation{OperationID: "admin-users", Method: http.MethodGet, Path: "/admin/users", Tags: tags,
		Summary: "List accounts"}, Admin,
		func(ctx context.Context, in *usersListInput) (*usersListOutput, error) {
			list, total, err := s.users.List(ctx, in.Q, in.Offset, in.Limit)
			out := &usersListOutput{}
			out.Body.Users, out.Body.Total = list, total
			return out, err
		})

	register(s, huma.Operation{OperationID: "admin-user-create", Method: http.MethodPost, Path: "/admin/users", Tags: tags,
		Summary: "Create an account", DefaultStatus: 201}, AdminFresh,
		func(ctx context.Context, in *userCreateInput) (*userOutput, error) {
			b := in.Body
			u, err := s.users.Create(ctx, actor(principal(ctx)), users.NewUser{Username: b.Username, Email: b.Email,
				DisplayName: b.DisplayName, Password: b.Password, Kind: b.Kind, IsAdmin: b.IsAdmin, GroupIDs: b.GroupIDs})
			return &userOutput{Body: u}, err
		})

	register(s, huma.Operation{OperationID: "admin-user", Method: http.MethodGet, Path: "/admin/users/{id}", Tags: tags,
		Summary: "One account"}, Admin,
		func(ctx context.Context, in *idPath) (*userOutput, error) {
			u, err := s.users.Get(ctx, in.ID)
			return &userOutput{Body: u}, err
		})

	register(s, huma.Operation{OperationID: "admin-user-update", Method: http.MethodPatch, Path: "/admin/users/{id}", Tags: tags,
		Summary: "Disable or enable, make or unmake admin, set groups"}, AdminFresh,
		func(ctx context.Context, in *userPatchInput) (*userOutput, error) {
			a := actor(principal(ctx))
			if in.Body.Disabled != nil {
				if err := s.users.SetDisabled(ctx, a, in.ID, *in.Body.Disabled); err != nil {
					return nil, err
				}
			}
			if in.Body.IsAdmin != nil {
				if err := s.users.SetAdmin(ctx, a, in.ID, *in.Body.IsAdmin); err != nil {
					return nil, err
				}
			}
			if in.Body.Quota != nil {
				if err := s.files.SetUserQuota(ctx, a, in.ID, *in.Body.Quota); err != nil {
					return nil, err
				}
			}
			if in.Body.GroupIDs != nil {
				if err := s.users.SetGroups(ctx, a, in.ID, in.Body.GroupIDs); err != nil {
					return nil, err
				}
			}
			u, err := s.users.Get(ctx, in.ID)
			return &userOutput{Body: u}, err
		})

	register(s, huma.Operation{OperationID: "admin-user-password", Method: http.MethodPost, Path: "/admin/users/{id}/password", Tags: tags,
		Summary: "Set someone's password (their sessions and app passwords end)"}, AdminFresh,
		func(ctx context.Context, in *resetPasswordInput) (*empty, error) {
			return &empty{}, s.users.ResetPassword(ctx, actor(principal(ctx)), in.ID, in.Body.Password)
		})

	register(s, huma.Operation{OperationID: "admin-user-reset-two-factor", Method: http.MethodPost, Path: "/admin/users/{id}/reset-two-factor", Tags: tags,
		Summary: "Remove someone's second factors"}, AdminFresh,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.users.ResetTwoFactor(ctx, actor(principal(ctx)), in.ID)
		})

	register(s, huma.Operation{OperationID: "admin-user-delete", Method: http.MethodDelete, Path: "/admin/users/{id}", Tags: tags,
		Summary: "Delete an account (under a retention policy: disabled until its kept days pass)"}, AdminFresh,
		func(ctx context.Context, in *idPath) (*userDeleteOutput, error) {
			d, err := s.users.Delete(ctx, actor(principal(ctx)), in.ID)
			if err != nil || d.KeptUntil == nil {
				return &userDeleteOutput{Status: http.StatusNoContent}, err
			}
			return &userDeleteOutput{Status: http.StatusOK, Body: &d}, nil
		})

	register(s, huma.Operation{OperationID: "admin-groups", Method: http.MethodGet, Path: "/admin/groups", Tags: tags,
		Summary: "List groups"}, Admin,
		func(ctx context.Context, _ *empty) (*groupsOutput, error) {
			list, err := s.users.ListGroups(ctx)
			out := &groupsOutput{}
			out.Body.Groups = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "admin-group-create", Method: http.MethodPost, Path: "/admin/groups", Tags: tags,
		Summary: "Create a group", DefaultStatus: 201}, AdminFresh,
		func(ctx context.Context, in *groupNameInput) (*groupOutput, error) {
			g, err := s.users.CreateGroup(ctx, actor(principal(ctx)), in.Body.Name)
			return &groupOutput{Body: g}, err
		})

	register(s, huma.Operation{OperationID: "admin-group-rename", Method: http.MethodPatch, Path: "/admin/groups/{id}", Tags: tags,
		Summary: "Rename a group"}, AdminFresh,
		func(ctx context.Context, in *groupRenameInput) (*empty, error) {
			return &empty{}, s.users.RenameGroup(ctx, actor(principal(ctx)), in.ID, in.Body.Name)
		})

	register(s, huma.Operation{OperationID: "admin-group-delete", Method: http.MethodDelete, Path: "/admin/groups/{id}", Tags: tags,
		Summary: "Delete a group"}, AdminFresh,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.users.DeleteGroup(ctx, actor(principal(ctx)), in.ID)
		})

	register(s, huma.Operation{OperationID: "admin-group-members", Method: http.MethodGet, Path: "/admin/groups/{id}/members", Tags: tags,
		Summary: "A group's members"}, Admin,
		func(ctx context.Context, in *idPath) (*groupMembersOutput, error) {
			list, err := s.users.GroupMembers(ctx, in.ID)
			out := &groupMembersOutput{}
			out.Body.Members = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "admin-group-admin", Method: http.MethodPut, Path: "/admin/groups/{id}/admins/{user}", Tags: tags,
		Summary: "Make a member one of the group's admins, or no longer one"}, AdminFresh,
		func(ctx context.Context, in *groupAdminInput) (*empty, error) {
			return &empty{}, s.users.SetGroupAdmin(ctx, actor(principal(ctx)), in.ID, in.User, in.Body.Admin)
		})

	register(s, huma.Operation{OperationID: "admin-audit", Method: http.MethodGet, Path: "/admin/audit", Tags: tags,
		Summary: "The audit log, newest first"}, Admin,
		func(ctx context.Context, in *auditInput) (*auditOutput, error) {
			list, err := audit.List(ctx, store.New(s.pool), in.Before, in.Prefix, in.Limit)
			out := &auditOutput{}
			out.Body.Entries = list
			return out, err
		})
}

// userDeleteOutput is 204 when the account went, or 200 with the day it
// goes when a retention policy keeps it until then (users.Deletion).
type userDeleteOutput struct {
	Status int
	Body   *users.Deletion
}
