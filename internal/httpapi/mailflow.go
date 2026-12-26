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
// server shuts out; and what goes with a mailbox or a domain: forwarding,
// the catch-all, spam for everyone, deleted mail put back.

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

type mailForwardInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body mailadmin.MailboxForward
}

type mailCatchAllInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body struct {
		// Address of the mailbox; empty: unknown addresses are refused.
		Address string `json:"address" maxLength:"320"`
	}
}

type mailSpamOutput struct{ Body mailadmin.SpamControl }

type mailSpamStrengthInput struct {
	Body struct {
		Strength string `json:"strength" enum:"off,lenient,normal,strict"`
	}
}

type mailSpamSenderInput struct {
	Body struct {
		// Sender is an address, or a domain for all of its addresses.
		Sender  string `json:"sender" minLength:"1" maxLength:"253"`
		Blocked bool   `json:"blocked"`
	}
}

type mailDeletedKeptOutput struct{ Body mailadmin.DeletedMailKept }

type mailDeletedKeptInput struct{ Body mailadmin.DeletedMailKept }

type mailDeletedOutput struct{ Body mailadmin.DeletedMail }

type mailPutBackInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body struct {
		// Messages to put back; none: all of the mailbox's.
		Messages []string `json:"messages" maxItems:"200"`
	}
}

type mailPutBackOutput struct {
	Body struct {
		// Asked is how many messages the server is putting back.
		Asked int `json:"asked"`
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

	// Forwarding, the catch-all, spam for everyone, deleted mail.
	register(s, op("admin-mail-mailbox-forward", http.MethodPut, "/admin/mail/mailboxes/{id}/forward", "Forward a mailbox's mail to another address, or stop"), AdminFresh,
		func(ctx context.Context, in *mailForwardInput) (*empty, error) {
			return &empty{}, m.SetForward(ctx, actor(principal(ctx)), in.ID, in.Body)
		})
	register(s, op("admin-mail-domain-catch-all", http.MethodPut, "/admin/mail/domains/{id}/catch-all", "Send mail to a domain's unknown addresses to a mailbox, or refuse it"), AdminFresh,
		func(ctx context.Context, in *mailCatchAllInput) (*empty, error) {
			return &empty{}, m.SetCatchAll(ctx, actor(principal(ctx)), in.ID, in.Body.Address)
		})
	register(s, op("admin-mail-spam", http.MethodGet, "/admin/mail/spam", "The spam filter's strength, and the senders refused or let through for everyone"), Admin,
		func(ctx context.Context, _ *empty) (*mailSpamOutput, error) {
			c, err := m.Spam(ctx)
			return &mailSpamOutput{Body: c}, err
		})
	register(s, op("admin-mail-spam-strength", http.MethodPut, "/admin/mail/spam", "Set the spam filter's strength"), AdminFresh,
		func(ctx context.Context, in *mailSpamStrengthInput) (*empty, error) {
			return &empty{}, m.SetSpamStrength(ctx, actor(principal(ctx)), in.Body.Strength)
		})
	sender := op("admin-mail-spam-sender-add", http.MethodPost, "/admin/mail/spam/senders", "Refuse a sender, or always let one through, for everyone")
	sender.DefaultStatus = http.StatusNoContent
	register(s, sender, AdminFresh,
		func(ctx context.Context, in *mailSpamSenderInput) (*empty, error) {
			return &empty{}, m.AddSpamSender(ctx, actor(principal(ctx)), in.Body.Sender, in.Body.Blocked)
		})
	register(s, op("admin-mail-spam-sender-remove", http.MethodDelete, "/admin/mail/spam/senders/{id}", "Take a sender off its list"), AdminFresh,
		func(ctx context.Context, in *mailDomainPath) (*empty, error) {
			return &empty{}, m.RemoveSpamSender(ctx, actor(principal(ctx)), in.ID)
		})
	register(s, op("admin-mail-deleted-kept", http.MethodGet, "/admin/mail/deleted-mail", "How long deleted mail is kept"), Admin,
		func(ctx context.Context, _ *empty) (*mailDeletedKeptOutput, error) {
			k, err := m.DeletedKept(ctx)
			return &mailDeletedKeptOutput{Body: k}, err
		})
	register(s, op("admin-mail-deleted-kept-set", http.MethodPut, "/admin/mail/deleted-mail", "Keep deleted mail for some days, or not"), AdminFresh,
		func(ctx context.Context, in *mailDeletedKeptInput) (*empty, error) {
			return &empty{}, m.SetDeletedKept(ctx, actor(principal(ctx)), in.Body)
		})
	register(s, op("admin-mail-mailbox-deleted", http.MethodGet, "/admin/mail/mailboxes/{id}/deleted", "A mailbox's deleted mail that can come back"), Admin,
		func(ctx context.Context, in *mailDomainPath) (*mailDeletedOutput, error) {
			p := principal(ctx)
			d, err := m.Deleted(ctx, actor(p), p.User.ID, in.ID)
			return &mailDeletedOutput{Body: d}, err
		})
	back := op("admin-mail-mailbox-put-back", http.MethodPost, "/admin/mail/mailboxes/{id}/deleted/restore", "Put a mailbox's deleted mail back")
	back.DefaultStatus = http.StatusOK
	register(s, back, AdminFresh,
		func(ctx context.Context, in *mailPutBackInput) (*mailPutBackOutput, error) {
			out := &mailPutBackOutput{}
			var err error
			out.Body.Asked, err = m.PutBack(ctx, actor(principal(ctx)), in.ID, in.Body.Messages)
			return out, err
		})
}
