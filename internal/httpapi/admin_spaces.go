package httpapi

// Administration, Spaces (sharing step S5; internal/spaces admin.go): every
// space, its managers, its libraries' size and quota. Team folders became
// spaces, so this replaces the Team folders page. Also here: every team,
// and one person's own use, which the admins' screens read.

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/spaces"
	"hearth/internal/teams"
)

type allTeamsOutput struct {
	Body struct {
		Teams []teams.Brief `json:"teams"`
	}
}

type adminSpacesOutput struct {
	Body struct {
		Spaces []spaces.AdminSpace `json:"spaces"`
	}
}

type libraryQuotaInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Quota int64 `json:"quota" minimum:"-1" doc:"Bytes; -1 for no limit"`
	}
}

type spaceManagerInput struct {
	ID   int64 `path:"id"`
	Body struct {
		UserID int64 `json:"userId"`
	}
}

type usageOutput struct {
	Body struct {
		Used int64 `json:"used"`
	}
}

func (s *Server) registerAdminSpaces() {
	tags := []string{"Administration"}
	register(s, huma.Operation{OperationID: "admin-spaces", Method: http.MethodGet, Path: "/admin/spaces", Tags: tags,
		Summary: "Every space with its managers, size and quota"}, Admin,
		func(ctx context.Context, _ *empty) (*adminSpacesOutput, error) {
			list, err := s.spaces.AdminList(ctx)
			out := &adminSpacesOutput{}
			out.Body.Spaces = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "admin-library-quota", Method: http.MethodPut, Path: "/admin/libraries/{id}/quota", Tags: tags,
		Summary: "Set a space's library's quota"}, AdminFresh,
		func(ctx context.Context, in *libraryQuotaInput) (*empty, error) {
			return &empty{}, s.spaces.SetLibraryQuota(ctx, actor(principal(ctx)), in.ID, in.Body.Quota)
		})

	register(s, huma.Operation{OperationID: "admin-space-manager", Method: http.MethodPost, Path: "/admin/spaces/{id}/managers", Tags: tags,
		Summary: "Make a member a manager of a space"}, AdminFresh,
		func(ctx context.Context, in *spaceManagerInput) (*empty, error) {
			return &empty{}, s.spaces.AddManager(ctx, actor(principal(ctx)), in.ID, in.Body.UserID)
		})

	register(s, huma.Operation{OperationID: "admin-space-delete", Method: http.MethodDelete, Path: "/admin/spaces/{id}", Tags: tags,
		Summary: "Delete a space that is no team's, and everything in it"}, AdminFresh,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.spaces.AdminDelete(ctx, actor(principal(ctx)), in.ID)
		})

	register(s, huma.Operation{OperationID: "admin-teams", Method: http.MethodGet, Path: "/admin/teams", Tags: tags,
		Summary: "Every team"}, Admin,
		func(ctx context.Context, _ *empty) (*allTeamsOutput, error) {
			list, err := s.teams.All(ctx)
			out := &allTeamsOutput{}
			out.Body.Teams = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "admin-user-usage", Method: http.MethodGet, Path: "/admin/users/{id}/usage", Tags: tags,
		Summary: "How much storage someone's own files use"}, Admin,
		func(ctx context.Context, in *idPath) (*usageOutput, error) {
			used, err := s.files.UsageOf(ctx, in.ID)
			out := &usageOutput{}
			out.Body.Used = used
			return out, err
		})
}
