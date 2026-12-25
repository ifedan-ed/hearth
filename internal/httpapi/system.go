package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/mail"
	"hearth/internal/sysinfo"
)

type systemOutput struct{ Body *sysinfo.Overview }

type mailServerOutput struct {
	Body struct {
		// Configured: MAIL_* is set; without it Hearth sends no mail
		// (invitations, sign-in codes, shares by mail, the summary).
		Configured bool `json:"configured"`
		// Settings are absent when it is not.
		Settings *mail.Settings `json:"settings,omitempty"`
		// To is the test's default address: the admin's own, or "".
		To string `json:"to"`
	}
}

type mailTestInput struct {
	Body struct {
		To string `json:"to" minLength:"3" maxLength:"254"`
	}
}

type mailTestOutput struct{ Body mail.Answer }

var (
	errMailOff         = fault.New(503, "mail_off", "Mail is not set up on this server")
	errMailPlaceholder = fault.New(400, "placeholder_address", "That address cannot receive mail")
)

// registerSystem is Administration, System (internal/sysinfo: the server,
// Hearth's processes, the database, the lanes, the services, the people)
// and Administration, Mail server: the outgoing mail's settings as the
// deployment set them, read-only here (docs/decisions.md, "Mail server
// settings stay with the deployment"), and a test message that shows
// the server's own answer.
func (s *Server) registerSystem() {
	tags := []string{"Administration"}
	register(s, huma.Operation{OperationID: "admin-system", Method: http.MethodGet, Path: "/admin/system", Tags: tags,
		Summary: "The server and Hearth now and over the last hour"}, Admin,
		func(ctx context.Context, _ *struct{}) (*systemOutput, error) {
			o, err := s.system.Overview(ctx)
			return &systemOutput{Body: o}, err
		})

	register(s, huma.Operation{OperationID: "admin-mail-server", Method: http.MethodGet, Path: "/admin/mail-server", Tags: tags,
		Summary: "The outgoing mail's settings (read-only: set at deploy)"}, Admin,
		func(ctx context.Context, _ *struct{}) (*mailServerOutput, error) {
			out := &mailServerOutput{}
			if set, ok := s.mailer.Settings(); ok {
				out.Body.Settings, out.Body.Configured = &set, true
			}
			if e := principal(ctx).User.Email; e != nil {
				out.Body.To = *e
			}
			return out, nil
		})

	register(s, huma.Operation{OperationID: "admin-mail-server-test", Method: http.MethodPost, Path: "/admin/mail-server/test", Tags: tags,
		Summary: "Send a test message and give the mail server's answer"}, AdminFresh,
		func(ctx context.Context, in *mailTestInput) (*mailTestOutput, error) {
			// Never to a placeholder (mail.Placeholder): it would bounce,
			// or reach someone who never asked for it.
			if mail.Placeholder(in.Body.To) {
				return nil, errMailPlaceholder
			}
			name := "Hearth"
			if inst, err := s.theming.Instance(ctx); err == nil && inst.Name != "" {
				name = inst.Name
			}
			a, err := s.mailer.Test(ctx, in.Body.To, mail.Suite(name))
			if errors.Is(err, mail.ErrOff) {
				return nil, errMailOff
			}
			if err != nil {
				return nil, fault.New(400, "bad_address", "Not a mail address")
			}
			return &mailTestOutput{Body: a}, nil
		})
}
