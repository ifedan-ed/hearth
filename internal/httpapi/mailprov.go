package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/mailprov"
)

// Administration, Mailboxes (internal/mailprov): how each new member's
// Hearth Mail mailbox is made (domain, address pattern, quota) and how
// long a deleted member's mail is kept; and the reconcile's last run
// (what it changed, what it could not do) with a way to run it now.

type mailProvOutput struct {
	Body struct {
		Settings mailprov.ProvisioningSettings `json:"settings"`
		Status   mailprov.ProvisioningStatus   `json:"status"`
		// Reconcile is the last comparison with Hearth Mail's directory;
		// absent when none ran yet.
		Reconcile *mailprov.ReconcileReport `json:"reconcile,omitempty"`
		// Passwords: linked mailboxes' own passwords kept as Mail app
		// passwords (mailprov passwordimport.go); absent without Hearth
		// Mail.
		Passwords *mailprov.PasswordImports `json:"passwords,omitempty"`
	}
}

// mailProv fills the page's answer.
func (s *Server) mailProv(ctx context.Context) (*mailProvOutput, error) {
	out := &mailProvOutput{}
	var err error
	if out.Body.Settings, out.Body.Status, err = s.mailprov.Get(ctx); err != nil {
		return nil, err
	}
	if out.Body.Reconcile, err = s.mailprov.LastReconcile(ctx); err != nil {
		return nil, err
	}
	out.Body.Passwords, err = s.mailprov.PasswordImportState(ctx)
	return out, err
}

type mailProvInput struct {
	Body mailprov.ProvisioningSettings
}

func (s *Server) registerMailProvisioning() {
	tags := []string{"Administration"}
	register(s, huma.Operation{OperationID: "admin-mail-provisioning", Method: http.MethodGet, Path: "/admin/mail/provisioning", Tags: tags,
		Summary: "How new members' Hearth Mail mailboxes are made"}, Admin,
		func(ctx context.Context, _ *empty) (*mailProvOutput, error) { return s.mailProv(ctx) })
	register(s, huma.Operation{OperationID: "admin-mail-provisioning-save", Method: http.MethodPut, Path: "/admin/mail/provisioning", Tags: tags,
		Summary: "Save how new members' Hearth Mail mailboxes are made"}, AdminFresh,
		func(ctx context.Context, in *mailProvInput) (*mailProvOutput, error) {
			if _, err := s.mailprov.Save(ctx, actor(principal(ctx)), in.Body); err != nil {
				return nil, err
			}
			return s.mailProv(ctx)
		})
	register(s, huma.Operation{OperationID: "admin-mail-reconcile", Method: http.MethodPost, Path: "/admin/mail/reconcile", Tags: tags,
		Summary: "Compare Hearth's people with Hearth Mail's directory now", DefaultStatus: http.StatusAccepted}, AdminFresh,
		func(ctx context.Context, _ *empty) (*empty, error) { return &empty{}, s.mailprov.CheckNow(ctx) })
	register(s, huma.Operation{OperationID: "admin-mail-password-import", Method: http.MethodPost, Path: "/admin/mail/password-import", Tags: tags,
		Summary: "Keep linked mailboxes' own passwords as Mail app passwords now", DefaultStatus: http.StatusAccepted}, AdminFresh,
		func(ctx context.Context, _ *empty) (*empty, error) { return &empty{}, s.mailprov.ImportNow(ctx) })
}
