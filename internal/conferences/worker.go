package conferences

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	api "hearth/internal/conferenceapi"
	"hearth/internal/conferenceauth"
	"hearth/internal/db"
	"hearth/internal/db/store"
)

const (
	concurrency = 4
	maxAttempts = 8
	// Each HTTP request also has the client's ten-second timeout. Allow
	// for OAuth refresh, identity, createOrGet and a confirming PATCH.
	// Even with the checkpoint this is well inside the 90-second lease.
	dispatchTimeout = 45 * time.Second
	storeTimeout    = 5 * time.Second
)

// Work consumes at most limit due commands (up to 64 per call). One
// indexed statement suffices when idle. Each free slot can take another
// command independently of a slow provider. No DB transaction spans an
// OAuth or conference request. Provider failures are recorded as fixed
// states, never returned as arbitrary remote text.
func (s *Service) Work(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		return 0, nil
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	limit = min(limit, 64)
	first, err := s.claim(ctx, min(limit, concurrency))
	if err != nil || len(first) == 0 {
		return 0, err
	}
	var remaining atomic.Int32
	if len(first) == concurrency {
		remaining.Store(int32(limit - len(first)))
	}
	var processed atomic.Int32
	var workers sync.WaitGroup
	failures := make([]error, len(first))
	for i, job := range first {
		workers.Go(func() {
			for {
				processed.Add(1)
				if err := s.handle(ctx, job); err != nil {
					failures[i] = err
					return
				}
				if ctx.Err() != nil || remaining.Add(-1) < 0 {
					return
				}
				next, err := s.claim(ctx, 1)
				if err != nil || len(next) == 0 {
					failures[i] = err
					return
				}
				job = next[0]
			}
		})
	}
	workers.Wait()
	return int(processed.Load()), errors.Join(append(failures, ctx.Err())...)
}

func (s *Service) claim(ctx context.Context, limit int) ([]store.ConferenceOccurrence, error) {
	read, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	return s.q.ConferenceClaim(read, int32(limit))
}

// handle persists an acknowledgement even if the caller goes away
// during HTTP. The generation protects a reclaimed lease. The SQL
// acknowledgement preserves receipts across concurrent moves and ends.
func (s *Service) handle(ctx context.Context, job store.ConferenceOccurrence) error {
	if job.State != "running" {
		// An expired non-idempotent create was parked by the claim, once:
		// the organiser hears that it may not have been made.
		s.reportFailure(ctx, job, store.ConferenceCompleteRow{State: job.State, Retired: job.Retired}, failure{cause: errExhausted})
		return nil
	}
	ref := Ref{MeetingID: job.MeetingID, Revision: job.Revision, Binding: conferenceauth.Binding{
		OwnerID: job.OwnerID, Provider: api.Provider(job.Provider), ConnectionID: job.ConnectionID,
	}}
	out := store.ConferenceCompleteParams{
		MeetingID: job.MeetingID, Revision: job.Revision, Generation: job.Generation, OwnerID: job.OwnerID,
		Provider: job.Provider, ConnectionID: job.ConnectionID, RemoteID: job.RemoteID,
		GuestSealed: job.GuestSealed, AppliedRevision: job.AppliedRevision,
		Result: string(Failed), DelaySeconds: -1,
	}
	run, stop := context.WithTimeout(ctx, dispatchTimeout)
	var f failure
	localErr := s.dispatch(run, ref, job, &out, &f)
	stop()
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	done, err := s.q.ConferenceComplete(write, out)
	if db.NotFound(err) {
		// The lease was taken over; its new holder reports.
		return localErr
	}
	if err == nil && out.DelaySeconds < 0 {
		// No retry is due (a Teams create with an unknown outcome is
		// tried again while it reads uncertain). Only the worker whose lease wrote the state tells the
		// organiser, after the write and outside any provider request,
		// and only of the state the row now holds: an edit made during
		// the request leaves it pending for the newer revision.
		s.reportFailure(write, job, done, f)
	}
	return errors.Join(localErr, err)
}

// dispatch performs at most one create and, only for a reconciled Teams
// meeting, one subsequent update. A known resource is never recreated.
func (s *Service) dispatch(ctx context.Context, ref Ref, job store.ConferenceOccurrence, out *store.ConferenceCompleteParams, f *failure) error {
	b := ref.Binding
	if job.Attempts > maxAttempts {
		// Exhaustion through repeated worker crashes is subject to the
		// same bound as explicit retries. A create may have committed.
		if !job.Retired && job.RemoteID == "" {
			out.Result = string(Uncertain)
			f.cause = errExhausted
		}
		return nil
	}
	if ctx.Err() != nil {
		f.cause = ctx.Err()
		retry(job, out, nil)
		return nil
	}
	if job.Retired {
		var err error
		switch {
		case job.RemoteID == "":
			// Cancelled before it was ever dispatched.
		case b.Provider == api.GoogleMeet:
			err = s.auth.EndActiveConference(ctx, b, job.RemoteID)
		default:
			err = s.auth.Delete(ctx, b, job.RemoteID)
		}
		if err == nil || errors.Is(err, api.ErrNotFound) {
			out.Result = "retired"
		} else {
			providerFailure(job, out, f, err, false)
		}
		return nil
	}
	row, err := s.q.ConferenceSchedule(ctx, store.ConferenceScheduleParams{
		MeetingID: job.MeetingID, Revision: job.Revision, OwnerID: b.OwnerID,
		Provider: job.Provider, ConnectionID: b.ConnectionID,
	})
	if db.NotFound(err) {
		// Superseded or removed. A newer revision will be
		// requeued by ConferenceComplete without sending this one.
		return nil
	}
	if err != nil || ctx.Err() != nil {
		// Kept in case this was the last attempt (reportFailure).
		f.cause = errors.Join(err, ctx.Err())
		retry(job, out, nil)
		return err
	}
	f.title = row.Title
	if !row.Unexpired {
		// The organiser can still extend the link before the expiry
		// sweep. Defer this unsent command within its existing budget.
		f.cause = errExpired
		retry(job, out, nil)
		return nil
	}
	if row.EndsAt == nil || !row.EndsAt.After(row.StartsAt) {
		return nil
	}
	schedule := api.Schedule{Title: row.Title, StartsAt: row.StartsAt, EndsAt: *row.EndsAt, ExternalID: job.ExternalID}
	var m api.Meeting
	update := job.RemoteID != ""
	if !update {
		m, err = s.auth.Create(ctx, b, schedule)
		// The provider client can return a validated resource ID even
		// on an ambiguous response. Save it for an eventual retirement.
		if m.ID != "" && len(m.ID) <= 2048 && utf8.ValidString(m.ID) {
			out.RemoteID = m.ID
		}
		if err != nil {
			providerFailure(job, out, f, err, true)
			return nil
		}
		if out.RemoteID == "" || !api.ValidJoinURL(b.Provider, out.RemoteID, m.JoinURL) {
			providerFailure(job, out, f, api.ErrAmbiguous, true)
			return nil
		}
		// createOrGet can return an earlier schedule, e.g. after a lost
		// create followed by a move. Its URL alone proves no revision.
		update = b.Provider == api.Teams && m.Existing
	}
	if update {
		// Meet has no scheduled title or times. Zoom's PATCH returns
		// no URL. Neither Zoom nor Webex moves a meeting that has begun
		// (a title or an end changed in a calendar app), and its link goes
		// on working: nothing is sent then. Authenticate the old link
		// before reusing any of these.
		begun := (b.Provider == api.Zoom || b.Provider == api.Webex) &&
			!row.StartsAt.Truncate(time.Second).After(time.Now())
		if b.Provider == api.GoogleMeet || b.Provider == api.Zoom || begun {
			old := ref
			old.Revision = job.AppliedRevision
			link, ok := s.open(old, job.RemoteID, job.GuestSealed)
			if !ok {
				return nil
			}
			m = api.Meeting{ID: job.RemoteID, JoinURL: link}
		}
		if b.Provider != api.GoogleMeet && !begun {
			changed, err := s.auth.Update(ctx, b, out.RemoteID, schedule)
			if err != nil {
				providerFailure(job, out, f, err, false)
				return nil
			}
			if changed.ID != out.RemoteID {
				providerFailure(job, out, f, api.ErrAmbiguous, false)
				return nil
			}
			if b.Provider != api.Zoom || changed.JoinURL != "" {
				m = changed
			}
		}
	}
	if !api.ValidJoinURL(b.Provider, out.RemoteID, m.JoinURL) {
		providerFailure(job, out, f, api.ErrAmbiguous, false)
		return nil
	}
	sealed, err := s.links.Seal([]byte(m.JoinURL), ref.context(out.RemoteID))
	if err != nil {
		return err
	}
	out.GuestSealed, out.AppliedRevision, out.Result = sealed, job.Revision, string(Ready)
	return nil
}

// A caller may see cancellation, a failed response decode or an unknown
// transport error after the provider committed a create. Retry only
// definitive preflight failures, explicit throttling or creation with
// Teams' original externalId. Moves and closes can use their recorded ID.
func providerFailure(job store.ConferenceOccurrence, out *store.ConferenceCompleteParams, f *failure, err error, creating bool) {
	// Kept whatever the result: reportFailure tells the organiser only
	// when it ends as Failed or Uncertain, not while a retry is due.
	f.cause = err
	switch {
	case errors.Is(err, api.ErrRateLimited), errors.Is(err, conferenceauth.ErrBusy),
		errors.Is(err, conferenceauth.ErrReconnect), errors.Is(err, conferenceauth.ErrUnavailable):
		retry(job, out, err)
	case errors.Is(err, api.ErrInvalid), errors.Is(err, api.ErrRejected), errors.Is(err, api.ErrUnsupported),
		errors.Is(err, api.ErrAuth), errors.Is(err, api.ErrForbidden), errors.Is(err, api.ErrNotFound),
		errors.Is(err, conferenceauth.ErrHost), errors.Is(err, conferenceauth.ErrDisconnected):
		// Definite refusal. A later edit may retry a corrected schedule.
	case errors.Is(err, api.ErrNotDispatched):
		retry(job, out, err)
	case creating:
		if api.Provider(job.Provider) == api.Teams {
			retry(job, out, err)
		}
		out.Result = string(Uncertain)
	default:
		retry(job, out, err)
	}
}

// Exponential backoff with a small deterministic spread. Never shorten
// Retry-After or leave an unreachable provider spinning on the due index.
func retry(job store.ConferenceOccurrence, out *store.ConferenceCompleteParams, err error) {
	if job.Attempts >= maxAttempts {
		return
	}
	seconds := int64(10) << max(0, job.Attempts-1)
	delay := time.Duration(seconds+job.MeetingID%7) * time.Second
	delay = max(delay, api.RetryAfter(err))
	if delay > 24*time.Hour {
		return
	}
	out.Result = string(Pending)
	out.DelaySeconds = int32((delay + time.Second - 1) / time.Second)
}
