package shares

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"hearth/internal/jobs"
	"hearth/internal/ocm"
)

// Word is what another server is told of a share: that it was accepted,
// declined or taken back. It is said at once; when it does not arrive, a
// job says it again until it does (TellKind).
type Word struct {
	Server  string `json:"server"`
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Grantee string `json:"grantee,omitempty"`
	// Resource is what the share is called there; empty: as that server's
	// version calls a folder (IsDir) or a file.
	Resource string `json:"resource,omitempty"`
	IsDir    bool   `json:"isDir,omitempty"`
	// Secret is the share's, sealed.
	Secret []byte `json:"secret"`
}

const (
	// TellKind is the job that says a Word again.
	TellKind = "shares.tell"
	// TellAttempts is how often: hourly after the first hours, for a month.
	TellAttempts = 730

	wordContext = "ocm-word"
)

// SetAgain wires the job runner in.
func (s *Service) SetAgain(f func(ctx context.Context, w Word, at time.Time) error) { s.again = f }

// tellServer tells another server of a share, in the background: nobody
// waits for a server that is away.
func (s *Service) tellServer(ctx context.Context, w Word, secret string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		err := s.say(ctx, w, secret)
		if err == nil {
			return
		}
		s.log.WarnContext(ctx, "OCM notification not delivered", "kind", w.Kind, "err", err)
		if jobs.IsPermanent(err) || s.again == nil {
			return
		}
		if w.Secret, err = s.box.Seal([]byte(secret), wordContext); err == nil {
			err = s.again(ctx, w, time.Now().Add(10*time.Second))
		}
		if err != nil {
			s.log.ErrorContext(ctx, "OCM notification not booked again", "kind", w.Kind, "err", err)
		}
	}()
}

// Tell says a Word again, for the job.
func (s *Service) Tell(ctx context.Context, w Word) error {
	secret, err := s.box.Open(w.Secret, wordContext)
	if err != nil {
		return jobs.Permanent(err)
	}
	return s.say(ctx, w, string(secret))
}

// say sends it. A server that heard it and refuses is not told again: it
// has no such share, or knows already.
func (s *Service) say(ctx context.Context, w Word, secret string) error {
	if !s.ocm.Enabled() {
		return jobs.Permanent(ocm.ErrOff)
	}
	doc, err := s.ocm.Discover(ctx, w.Server)
	if err != nil {
		return err
	}
	// The secret, and the id beside the notification, are the first
	// version's; today's names the share in "file".
	status, _, err := s.ocm.Post(ctx, w.Server, "/notifications", ocmNotification{NotificationType: w.Kind, SenderDomain: s.ocm.Host(),
		ResourceType: cmp.Or(w.Resource, resourceType(doc, w.IsDir)), ProviderID: FlexString(w.ID),
		Notification: NotificationDetails{Message: w.Kind, SharedSecret: secret, Grantee: w.Grantee, File: NotificationFile{ProviderID: FlexString(w.ID)}}})
	switch {
	case err != nil:
		return err
	case status < 300:
		return nil
	}
	err = errors.New(fmt.Sprint("answered ", status))
	if status < 500 && status != http.StatusUnauthorized && status != http.StatusTooManyRequests {
		return jobs.Permanent(err)
	}
	return err
}
