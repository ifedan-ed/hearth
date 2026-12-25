package backup

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	hmail "hearth/internal/mail"
)

// fakeMailer records what would be sent; refuse makes one address fail.
type fakeMailer struct {
	on     bool
	refuse string
	sent   []hmail.Message
}

func (f *fakeMailer) Enabled() bool { return f.on }

func (f *fakeMailer) Send(_ context.Context, m hmail.Message) error {
	if m.To == f.refuse {
		return errors.New("refused")
	}
	f.sent = append(f.sent, m)
	return nil
}

func mailService(m Mailer, admins []string, err error) *Service {
	return &Service{d: Deps{
		Mailer: m, Origin: "https://hearth.example.org",
		AdminEmails: func(context.Context) ([]string, error) { return admins, err },
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	}}
}

// TestFailureMailsEveryAdmin: a failed backup reaches each admin's
// mailbox on its own, with the cause and the backups page, and one
// refused address does not stop the others.
func TestFailureMailsEveryAdmin(t *testing.T) {
	m := &fakeMailer{on: true, refuse: "b@example.org"}
	mailService(m, []string{"a@example.org", "b@example.org", "c@example.org"}, nil).
		mailAdmins(context.Background(), "The backup failed: restic: repository is locked")
	if len(m.sent) != 2 || m.sent[0].To != "a@example.org" || m.sent[1].To != "c@example.org" {
		t.Fatalf("sent: %+v", m.sent)
	}
	got := m.sent[0]
	if got.Subject != "Hearth Suite backup failed" ||
		!strings.Contains(got.Text, "The backup failed: restic: repository is locked") ||
		!strings.Contains(got.Text, "https://hearth.example.org/admin/backups") {
		t.Fatalf("mail: %+v", got)
	}
}

// TestFailureMailOff: no mail set up, or no admin list, sends nothing and
// does not fail.
func TestFailureMailOff(t *testing.T) {
	off := &fakeMailer{on: false}
	mailService(off, []string{"a@example.org"}, nil).mailAdmins(context.Background(), "x")
	if len(off.sent) != 0 {
		t.Fatalf("sent with mail off: %+v", off.sent)
	}
	mailService(nil, []string{"a@example.org"}, nil).mailAdmins(context.Background(), "x")
	on := &fakeMailer{on: true}
	mailService(on, nil, errors.New("db down")).mailAdmins(context.Background(), "x")
	if len(on.sent) != 0 {
		t.Fatalf("sent without addresses: %+v", on.sent)
	}
}
