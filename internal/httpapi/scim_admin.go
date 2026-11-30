package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/scim"
)

// Administration, Sign-in's provisioning part (O10): SCIM on or off, the
// address to give the directory, and a new token (shown once).

type scimAdminOutput struct {
	Body struct {
		scim.Settings
		// URL is the base address to give the directory.
		URL string `json:"url"`
	}
}

type scimAdminInput struct {
	Body struct {
		Enabled bool `json:"enabled"`
	}
}

type scimTokenOutput struct {
	Body struct {
		Token string `json:"token"`
	}
}

func (s *Server) registerSCIMAdmin() {
	tags := []string{"Administration"}
	register(s, huma.Operation{OperationID: "admin-scim", Method: http.MethodGet, Path: "/admin/scim", Tags: tags,
		Summary: "SCIM provisioning's settings"}, Admin,
		func(ctx context.Context, _ *empty) (*scimAdminOutput, error) {
			st, err := s.scim.Get(ctx)
			out := &scimAdminOutput{}
			out.Body.Settings, out.Body.URL = st, s.cfg.Origin()+SCIMPath
			return out, err
		})
	register(s, huma.Operation{OperationID: "admin-scim-set", Method: http.MethodPut, Path: "/admin/scim", Tags: tags,
		Summary: "Switch SCIM provisioning on or off"}, AdminFresh,
		func(ctx context.Context, in *scimAdminInput) (*empty, error) {
			return &empty{}, s.scim.SetEnabled(ctx, actor(principal(ctx)), in.Body.Enabled)
		})
	register(s, huma.Operation{OperationID: "admin-scim-token", Method: http.MethodPost, Path: "/admin/scim/token", Tags: tags,
		Summary: "A new token for the directory (the old one stops working); shown once"}, AdminFresh,
		func(ctx context.Context, _ *empty) (*scimTokenOutput, error) {
			tok, err := s.scim.NewToken(ctx, actor(principal(ctx)))
			out := &scimTokenOutput{}
			out.Body.Token = tok
			return out, err
		})
}
