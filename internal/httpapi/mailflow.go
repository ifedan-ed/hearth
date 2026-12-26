package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/mailadmin"
)

// Administration, Mailboxes, Mail flow (internal/mailadmin): the alarm
// for when mail stops, the mail that waits, what happened to a message,
// whether others accept a domain's mail, and the addresses the mail
// server shuts out.

type mailAlarmOutput struct{ Body mailadmin.MailAlarm }

type mailAlarmInput struct {
	Body struct {
		Enabled bool `json:"enabled"`
	}
}

type mailWaitingOutput struct{ Body mailadmin.WaitingMail }

type mailTracksInput struct {
	Body struct {
		// Address: whose mail, sent or received; a domain for all of its.
		Address string `json:"address" minLength:"1" maxLength:"320"`
		// From and Until bound the time looked at: the day as the person
		// asking has it.
		From  time.Time `json:"from"`
		Until time.Time `json:"until"`
	}
}

type mailTracksOutput struct{ Body mailadmin.MailTracks }

type mailCheckOutput struct{ Body mailadmin.DomainCheck }

type mailBlockedOutput struct{ Body mailadmin.BlockedAddresses }

type mailAllowInput struct {
	Body struct {
		// Address is an IP address or a network (192.0.2.0/24).
		Address string `json:"address" minLength:"1" maxLength:"64"`
		Note    string `json:"note,omitempty" maxLength:"200"`
	}
}

func (s *Server) registerMailFlow() {
	op := func(id, method, path, summary string) huma.Operation {
		o := huma.Operation{OperationID: id, Method: method, Path: path, Tags: []string{"Administration"}, Summary: summary}
		return o
	}
	m := s.mailadmin

	register(s, op("admin-mail-alarm", http.MethodGet, "/admin/mail/alarm", "Whether administrators are told when mail stops, and what is wrong now"), Admin,
		func(ctx context.Context, _ *empty) (*mailAlarmOutput, error) {
			a, err := m.Alarm(ctx)
			return &mailAlarmOutput{Body: a}, err
		})
	register(s, op("admin-mail-alarm-set", http.MethodPut, "/admin/mail/alarm", "Tell administrators when mail stops, or not"), AdminFresh,
		func(ctx context.Context, in *mailAlarmInput) (*empty, error) {
			return &empty{}, m.SetAlarm(ctx, actor(principal(ctx)), in.Body.Enabled)
		})

	register(s, op("admin-mail-waiting", http.MethodGet, "/admin/mail/waiting", "The mail that has not gone out yet, and why"), Admin,
		func(ctx context.Context, _ *empty) (*mailWaitingOutput, error) {
			w, err := m.Waiting(ctx)
			return &mailWaitingOutput{Body: w}, err
		})
	// A try makes nothing here: 204.
	try := op("admin-mail-waiting-try", http.MethodPost, "/admin/mail/waiting/{id}/try", "Try to deliver a waiting message now")
	try.DefaultStatus = http.StatusNoContent
	register(s, try, AdminFresh,
		func(ctx context.Context, in *mailDomainPath) (*empty, error) {
			return &empty{}, m.TryNow(ctx, actor(principal(ctx)), in.ID)
		})
	register(s, op("admin-mail-waiting-cancel", http.MethodDelete, "/admin/mail/waiting/{id}", "Cancel a waiting message"), AdminFresh,
		func(ctx context.Context, in *mailDomainPath) (*empty, error) {
			return &empty{}, m.CancelWaiting(ctx, actor(principal(ctx)), in.ID)
		})

	// A look at whose mail went where: a POST, since it is written to the
	// audit log and an address does not belong in the server's request log.
	register(s, op("admin-mail-tracks", http.MethodPost, "/admin/mail/tracks", "What happened to the mail from or to an address"), Admin,
		func(ctx context.Context, in *mailTracksInput) (*mailTracksOutput, error) {
			t, err := m.FindMail(ctx, actor(principal(ctx)), in.Body.Address, in.Body.From, in.Body.Until)
			return &mailTracksOutput{Body: t}, err
		})

	register(s, op("admin-mail-domain-check", http.MethodPost, "/admin/mail/domains/{id}/check", "Whether others accept a domain's mail"), Admin,
		func(ctx context.Context, in *mailDomainPath) (*mailCheckOutput, error) {
			d, err := m.CheckDomain(ctx, in.ID)
			return &mailCheckOutput{Body: d}, err
		})

	register(s, op("admin-mail-blocked", http.MethodGet, "/admin/mail/blocked", "The addresses Hearth Mail shuts out, and the ones it never does"), Admin,
		func(ctx context.Context, _ *empty) (*mailBlockedOutput, error) {
			b, err := m.Blocked(ctx)
			return &mailBlockedOutput{Body: b}, err
		})
	register(s, op("admin-mail-blocked-letin", http.MethodDelete, "/admin/mail/blocked/{id}", "Let a blocked address in again"), AdminFresh,
		func(ctx context.Context, in *mailDomainPath) (*empty, error) {
			return &empty{}, m.LetIn(ctx, actor(principal(ctx)), in.ID)
		})
	allow := op("admin-mail-allowed-add", http.MethodPost, "/admin/mail/allowed", "Never shut an address out")
	allow.DefaultStatus = http.StatusNoContent
	register(s, allow, AdminFresh,
		func(ctx context.Context, in *mailAllowInput) (*empty, error) {
			return &empty{}, m.AlwaysAllow(ctx, actor(principal(ctx)), in.Body.Address, in.Body.Note)
		})
	register(s, op("admin-mail-allowed-remove", http.MethodDelete, "/admin/mail/allowed/{id}", "Take an address off the always-allowed list"), AdminFresh,
		func(ctx context.Context, in *mailDomainPath) (*empty, error) {
			return &empty{}, m.Disallow(ctx, actor(principal(ctx)), in.ID)
		})
}
