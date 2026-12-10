package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/auth"
)

// Remote wipe (docs/plans/organisations.md, O9): an admin wipes a
// person's devices (Administration, Users), or the person their own
// (Settings, Security), both with a fresh confirmation. auth.WipeDevices
// does it; the apps that come back are told device_wiped.

type wipeOutput struct{ Body auth.Wiped }

func (s *Server) registerWipe() {
	register(s, huma.Operation{OperationID: "admin-user-wipe", Method: http.MethodPost, Path: "/admin/users/{id}/wipe", Tags: []string{"Administration"},
		Summary: "Wipe a person's devices: every session, sync device and app password ends; the apps delete Hearth's data"}, AdminFresh,
		func(ctx context.Context, in *idPath) (*wipeOutput, error) {
			w, err := s.auth.WipeDevices(ctx, actor(principal(ctx)), in.ID)
			return &wipeOutput{Body: w}, err
		})

	register(s, huma.Operation{OperationID: "me-wipe", Method: http.MethodPost, Path: "/me/wipe", Tags: []string{"Security"},
		Summary: "Wipe all one's devices (a lost phone): this browser is signed out too"}, Fresh,
		func(ctx context.Context, _ *empty) (*wipeOutput, error) {
			p := principal(ctx)
			w, err := s.auth.WipeDevices(ctx, actor(p), p.User.ID)
			return &wipeOutput{Body: w}, err
		})
}
