package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/mailprov"
)

// Administration, Mailboxes (internal/mailprov): how each new member's
// Hearth Mail mailbox is made (domain, address pattern, quota) and how
// long a deleted member's mail is kept.

type mailProvOutput struct {
	Body struct {
		Settings mailprov.ProvisioningSettings `json:"settings"`
		Status   mailprov.ProvisioningStatus   `json:"status"`
	}
}

type mailProvInput struct {
	Body mailprov.ProvisioningSettings
}

func (s *Server) registerMailProvisioning() {
	tags := []string{"Administration"}
	register(s, huma.Operation{OperationID: "admin-mail-provisioning", Method: http.MethodGet, Path: "/admin/mail/provisioning", Tags: tags,
		Summary: "How new members' Hearth Mail mailboxes are made"}, Admin,
		func(ctx context.Context, _ *empty) (*mailProvOutput, error) {
			out := &mailProvOutput{}
			var err error
			out.Body.Settings, out.Body.Status, err = s.mailprov.Get(ctx)
			return out, err
		})
	register(s, huma.Operation{OperationID: "admin-mail-provisioning-save", Method: http.MethodPut, Path: "/admin/mail/provisioning", Tags: tags,
		Summary: "Save how new members' Hearth Mail mailboxes are made"}, AdminFresh,
		func(ctx context.Context, in *mailProvInput) (*mailProvOutput, error) {
			out := &mailProvOutput{}
			var err error
			if out.Body.Settings, err = s.mailprov.Save(ctx, actor(principal(ctx)), in.Body); err != nil {
				return nil, err
			}
			_, out.Body.Status, err = s.mailprov.Get(ctx)
			return out, err
		})
}
