package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/digest"
)

type digestAdminOutput struct{ Body digest.SummaryView }

type digestAdminInput struct{ Body digest.SummarySettings }

type digestPreviewOutput struct {
	Body struct {
		SentTo string `json:"sentTo"`
	}
}

// registerDigest is the weekly summary for admins (internal/digest): its
// settings, and a preview sent now to the admin who asks.
func (s *Server) registerDigest() {
	tags := []string{"Weekly summary"}
	register(s, huma.Operation{OperationID: "admin-digest", Method: http.MethodGet, Path: "/admin/digest", Tags: tags,
		Summary: "The weekly summary's settings, who gets it and when it goes next"}, Admin,
		func(ctx context.Context, _ *struct{}) (*digestAdminOutput, error) {
			v, err := s.digest.Admin(ctx)
			return &digestAdminOutput{Body: v}, err
		})

	register(s, huma.Operation{OperationID: "admin-digest-set", Method: http.MethodPut, Path: "/admin/digest", Tags: tags,
		Summary: "Change the weekly summary's settings"}, AdminFresh,
		func(ctx context.Context, in *digestAdminInput) (*digestAdminOutput, error) {
			v, err := s.digest.SetAdmin(ctx, in.Body)
			return &digestAdminOutput{Body: v}, err
		})

	register(s, huma.Operation{OperationID: "admin-digest-preview", Method: http.MethodPost, Path: "/admin/digest/preview", Tags: tags,
		Summary: "Send the summary of the last seven days to your own address now"}, Admin,
		func(ctx context.Context, _ *struct{}) (*digestPreviewOutput, error) {
			to := ""
			if e := principal(ctx).User.Email; e != nil {
				to = *e
			}
			out := &digestPreviewOutput{}
			out.Body.SentTo = to
			return out, s.digest.Preview(ctx, to)
		})
}
