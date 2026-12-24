package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/appswitch"
)

// Administration, Apps: which of Hearth's apps this server offers
// (internal/appswitch; internal/apps says what goes with each). The
// server's settings win: an app they switch off, or have not set up, is
// shown read-only with the setting's name. A switch made here needs no
// restart.

type adminAppsOutput struct {
	Body struct {
		Apps []appswitch.View `json:"apps"`
	}
}

type adminAppSetInput struct {
	App  string `path:"app" maxLength:"32"`
	Body struct {
		On bool `json:"on"`
	}
}

func (s *Server) registerAdminApps() {
	tags := []string{"Administration"}
	list := func(ctx context.Context) (*adminAppsOutput, error) {
		out := &adminAppsOutput{}
		var err error
		out.Body.Apps, err = s.switches.List(ctx)
		return out, err
	}
	register(s, huma.Operation{OperationID: "admin-apps", Method: http.MethodGet, Path: "/admin/apps", Tags: tags,
		Summary: "Hearth's apps: on or off for everybody, what goes off with each, and why one cannot be switched here"}, Admin,
		func(ctx context.Context, _ *empty) (*adminAppsOutput, error) { return list(ctx) })
	register(s, huma.Operation{OperationID: "admin-app-set", Method: http.MethodPut, Path: "/admin/apps/{app}", Tags: tags,
		Summary: "Turn an app on or off for everybody (nothing is deleted; the server settings win)"}, AdminFresh,
		func(ctx context.Context, in *adminAppSetInput) (*adminAppsOutput, error) {
			if err := s.switches.Set(ctx, actor(principal(ctx)), in.App, in.Body.On); err != nil {
				return nil, err
			}
			return list(ctx)
		})
}
