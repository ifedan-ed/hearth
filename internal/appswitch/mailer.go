package appswitch

import (
	"context"

	hmail "hearth/internal/mail"
)

// Mailer is Hearth's outgoing mail for one app: while the app is off its
// mail is dropped, as its notifications are. A reminder whose time passes
// meanwhile is not sent later.
type Mailer struct {
	*hmail.Mailer
	s   *Service
	app string
}

// Mail gives an app its mailer over m.
func (s *Service) Mail(app string, m *hmail.Mailer) Mailer { return Mailer{Mailer: m, s: s, app: app} }

// Send implements the apps' Mailer interfaces.
func (m Mailer) Send(ctx context.Context, msg hmail.Message) error {
	if m.s.Off(ctx, m.app) {
		return nil
	}
	return m.Mailer.Send(ctx, msg)
}
