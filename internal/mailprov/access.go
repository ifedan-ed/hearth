package mailprov

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/jobs"
)

// A disabled person's mailboxes on the mail server.
//
// Where the mail server asks Hearth about every password (Hearth Mail,
// hearthChecked), a disabled person is refused there and nothing is done
// here. Any other mail server (Stalwart, Inbuxa, or Hearth Mail without
// the channel) checks the mailbox's own password and the ones made for
// phone profiles itself, and would go on letting the phone in. So the
// mailboxes the person owns are shut on that server (Client.SetSignIn) and
// opened again when they are enabled; no password is touched, and the
// phone goes on as before. Only where that cannot be done (the server
// refuses it, or the mailbox is not recorded as theirs and others may
// use it) are the phone's passwords revoked.
//
// Enabling also connects web Mail again: the server refused Hearth's own
// sign-in meanwhile, and the person cannot sign in to a mailbox Hearth
// keeps for them.
//
// It is a job, started only by an account being disabled or enabled
// (users.OnDisable), so neither waits on the mail server; it goes by how
// the account is when it runs, and is tried again until the server
// answers.
const kindAccess = "mail.access"

func (s *Service) registerAccess(r *jobs.Runner) {
	r.Register(jobs.Kind{Name: kindAccess, MaxAttempts: 12, Timeout: 2 * time.Minute, Handler: func(ctx context.Context, p json.RawMessage) error {
		var in struct {
			UserID int64 `json:"u"`
		}
		if err := json.Unmarshal(p, &in); err != nil {
			return jobs.Permanent(err)
		}
		return s.withLock(ctx, func() error { return s.followAccess(ctx, in.UserID) })
	}})
}

// AccessChanged hears an account disabled or enabled (a users.Toggle).
func (s *Service) AccessChanged(ctx context.Context, userID int64, _ bool) error {
	if s.d.Client == nil || s.d.Jobs == nil {
		return nil
	}
	_, err := s.d.Jobs.Enqueue(ctx, kindAccess, strconv.FormatInt(userID, 10), map[string]int64{"u": userID}, time.Now())
	return err
}

// followAccess brings the person's mailboxes in step with their account.
func (s *Service) followAccess(ctx context.Context, userID int64) error {
	q := store.New(s.d.Pool)
	row, err := q.GetUser(ctx, userID)
	if db.NotFound(err) {
		return nil // deleted meanwhile
	}
	if err != nil {
		return err
	}
	boxes, err := q.MailboxesOf(ctx, &userID)
	if err != nil {
		return err
	}
	if row.DisabledAt != nil {
		return s.shut(ctx, userID, boxes)
	}
	return s.reopen(ctx, userID, boxes)
}

// shut lets nobody sign in to a disabled person's mailboxes.
func (s *Service) shut(ctx context.Context, userID int64, boxes []store.MailProvisioned) error {
	done := []string{}
	for _, m := range boxes {
		if hearth, err := s.hearthChecked(ctx, m.Address); err != nil {
			return err
		} else if hearth {
			continue
		}
		err := s.d.Client.SetSignIn(ctx, m.RemoteID, false)
		var se *SetError
		switch {
		case err == nil:
			done = append(done, strings.ToLower(m.Address))
		case errors.As(err, &se) || errors.Is(err, ErrUnknownMethod):
			s.d.Log.WarnContext(ctx, "mailprov: a disabled person's mailbox could not be shut; their phone passwords for it are revoked", "address", m.Address, "err", err)
		default:
			return err // tried again; nothing is revoked for it
		}
	}
	left, err := store.New(s.d.Pool).DetachDevicePasswordsOf(ctx, store.DetachDevicePasswordsOfParams{UserID: userID, Shut: done})
	if err != nil {
		return err
	}
	return s.revokeDevicePasswords(ctx, left...)
}

// reopen undoes shut, and connects the mailboxes that are signed out in
// the person's web Mail.
func (s *Service) reopen(ctx context.Context, userID int64, boxes []store.MailProvisioned) error {
	if len(boxes) == 0 {
		return nil
	}
	u, err := s.d.Person(ctx, userID)
	if err != nil {
		return err
	}
	accounts, err := s.d.Mail.Accounts(ctx, u)
	if err != nil {
		return err
	}
	var firstErr error
	for _, m := range boxes {
		err := s.d.Client.SetSignIn(ctx, m.RemoteID, true)
		for _, a := range accounts {
			if err == nil && a.Owned && a.NeedsSignIn && strings.EqualFold(a.Username, m.Address) {
				err = s.connectMailbox(ctx, u, refOf(m), "")
			}
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
