package mailprov

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/orgpolicy"
)

// A person's legal hold (docs/plans/organisations.md, O7) reaches the
// Hearth Mail mailbox Hearth made for them as a hold of the mail server's
// own (Client.Hold), so nothing of it is destroyed whichever client
// deletes, and what is deleted stays in the server's archive. Placing and
// releasing are jobs, tried again until the server answers: an admin's
// hold never waits on the mail server. The hourly round places any hold
// still missing (a mailbox made after the hold, a server that was down).
// Mailboxes on other servers are held through Hearth only (mailapp
// hold.go).

// Job kinds.
const (
	kindHold    = "mail.hold"
	kindRelease = "mail.hold_release"
	kindHolds   = "mail.holds"
)

// holdRef is the reference of a person's hold on the mail server.
func holdRef(userID int64) string { return "hearth:hold:" + strconv.FormatInt(userID, 10) }

func (s *Service) registerHoldJobs(r *jobs.Runner) {
	r.Register(jobs.Kind{Name: kindHold, MaxAttempts: 12, Timeout: time.Minute, Handler: func(ctx context.Context, p json.RawMessage) error {
		var in struct {
			UserID int64 `json:"u"`
		}
		if err := json.Unmarshal(p, &in); err != nil {
			return jobs.Permanent(err)
		}
		return s.PlaceHolds(ctx, in.UserID)
	}})
	r.Register(jobs.Kind{Name: kindRelease, MaxAttempts: 12, Timeout: time.Minute, Handler: func(ctx context.Context, p json.RawMessage) error {
		var in struct {
			Hold string `json:"h"`
		}
		if err := json.Unmarshal(p, &in); err != nil || in.Hold == "" {
			return jobs.Permanent(errors.New("mailprov: a release without a hold"))
		}
		return s.releaseUnused(ctx, in.Hold)
	}})
	r.Register(jobs.Kind{Name: kindHolds, Every: time.Hour, Timeout: 5 * time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		return s.PlaceHolds(ctx, 0)
	}})
}

// HoldChanged hears a person's hold put on or released (orgpolicy's
// OnHold) and queues the mail server's side.
func (s *Service) HoldChanged(ctx context.Context, c orgpolicy.HoldChange) {
	if s.d.Jobs == nil || s.d.Client == nil {
		return
	}
	var err error
	if c.On {
		_, err = s.d.Jobs.Enqueue(ctx, kindHold, "u"+strconv.FormatInt(c.UserID, 10), map[string]int64{"u": c.UserID}, time.Now())
	} else if c.MailHold != "" {
		_, err = s.d.Jobs.Enqueue(ctx, kindRelease, c.MailHold, map[string]string{"h": c.MailHold}, time.Now())
	}
	if err != nil {
		s.d.Log.ErrorContext(ctx, "mail hold not queued", "user", c.UserID, "err", err)
	}
}

// PlaceHolds makes sure that one held person (or every one, userID 0) has
// a hold on the mail server over every mailbox they own: one hold per
// person, placed when it is missing and widened when they own more
// mailboxes than it covers. It is never narrowed: a mailbox moved to
// someone else meanwhile stays held until the release. A hold released
// while this ran is released there at once.
func (s *Service) PlaceHolds(ctx context.Context, userID int64) error {
	if s.d.Client == nil {
		return nil
	}
	q := store.New(s.d.Pool)
	rows, err := q.LegalHoldsForMail(ctx, userID)
	if err != nil {
		return err
	}
	var firstErr error
	for _, r := range rows {
		ref := holdRef(r.UserID)
		reason := r.Reason
		if reason == "" {
			reason = "Legal hold in Hearth"
		}
		id, covered, err := s.d.Client.HoldByReference(ctx, ref)
		switch missing := without(r.RemoteIds, covered); {
		case err != nil:
		case id == "":
			id, err = s.d.Client.Hold(ctx, r.RemoteIds, "Hearth legal hold", ref, reason)
		case len(missing) > 0:
			err = s.d.Client.WidenHold(ctx, id, append(covered, missing...), reason)
		}
		if err == nil && id != r.MailHold {
			var n int64
			if n, err = q.SetLegalHoldMail(ctx, store.SetLegalHoldMailParams{UserID: r.UserID, MailHold: id}); err == nil && n == 0 {
				err = s.ReleaseMailHold(ctx, id) // released in Hearth meanwhile
			}
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// without is the entries of list that are not in have.
func without(list, have []string) []string {
	var out []string
	for _, x := range list {
		if !slices.Contains(have, x) {
			out = append(out, x)
		}
	}
	return out
}

// releaseUnused is the job's release: not of a hold that is in use again.
// A person held anew while the mail server was away keeps the hold that
// was to be released, when that job runs first (PlaceHolds finds it by
// its reference).
func (s *Service) releaseUnused(ctx context.Context, id string) error {
	if used, err := store.New(s.d.Pool).MailHoldInUse(ctx, id); err != nil || used {
		return err
	}
	return s.ReleaseMailHold(ctx, id)
}

// ReleaseMailHold releases a hold on the mail server (the job
// mail.hold_release); one gone there already is done.
func (s *Service) ReleaseMailHold(ctx context.Context, id string) error {
	if s.d.Client == nil {
		return nil
	}
	err := s.d.Client.Release(ctx, id, "Released in Hearth")
	var se *SetError
	if errors.As(err, &se) && se.Type == "notFound" {
		return nil // gone there already
	}
	return err
}
