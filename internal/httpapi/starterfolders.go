package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/starterfolders"
)

// The folders for new accounts (internal/starterfolders): the list
// admins keep in Administration, Files. Reading and writing it is for
// admins only; the folders themselves are made by the accounts' own
// creation, not through the API.

type starterFoldersOutput struct {
	Body starterfolders.NewAccountFolders
}

type starterFoldersInput struct {
	Body starterfolders.NewAccountFolders
}

func (s *Server) registerStarterFolders() {
	tags := []string{"Files"}
	register(s, huma.Operation{OperationID: "admin-starter-folders", Method: http.MethodGet, Path: "/admin/files/new-account-folders", Tags: tags,
		Summary: "The folders made for every new account"}, Admin,
		func(ctx context.Context, _ *struct{}) (*starterFoldersOutput, error) {
			v, err := s.starter.Settings(ctx)
			return &starterFoldersOutput{Body: v}, err
		})

	register(s, huma.Operation{OperationID: "admin-starter-folders-set", Method: http.MethodPut, Path: "/admin/files/new-account-folders", Tags: tags,
		Summary: "Set the folders made for every new account (an empty list for none)"}, AdminFresh,
		func(ctx context.Context, in *starterFoldersInput) (*starterFoldersOutput, error) {
			v, err := s.starter.SetSettings(ctx, actor(principal(ctx)), in.Body)
			return &starterFoldersOutput{Body: v}, err
		})
}
