package signing

// Finishing a request: the work after its last signature (complete.go)
// or after it closed unsigned (afterClose), done so that a failure part
// of the way never leaves a request without its record.
//
// The signatures themselves are committed first and stay. What follows
// (validation data, the completed status, the sealed record, the copies
// and the mail) can fail: the PDF engine or Typst busy or down, the
// timestamp authority unreachable. So it is resumable: finish looks at
// what the request already has and does only what is missing, and when
// it fails a job (signing.finish, one per request) tries again with
// backoff. A job that has used up its attempts is listed as failed in
// Admin, Jobs, with its error, and every admin is told; Retry there, or
// `hearth signing finish`, runs it again. `hearth signing unfinished`
// lists any request still waiting.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"hearth/internal/db/store"
)

// jobFinish is the retry of a request's closing work.
const jobFinish = "signing.finish"

// finishAttempts is how often the job tries before it is failed: with the
// jobs' backoff (5 s doubling) about 20 minutes, long enough for an
// engine restart or a timestamp authority's short outage.
const finishAttempts = 9

// Unfinished is a request whose closing work is not all done.
type Unfinished struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
	Name   string `json:"name"`
	// What it lacks, in words ("record", "copies", "completion").
	Missing string `json:"missing"`
}

// Unfinished lists every request whose closing work is not all done. It
// only reads.
func (s *Service) Unfinished(ctx context.Context) ([]Unfinished, error) {
	rows, err := s.q.UnfinishedSignRequests(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Unfinished, 0, len(rows))
	for _, r := range rows {
		u := Unfinished{ID: r.ID, Status: r.Status, Name: r.Name}
		switch {
		case r.Status == "active":
			u.Missing = "completion (every signer has signed)"
		case r.NoRecord && r.Status == "completed" && r.NoCopies:
			u.Missing = "record and copies"
		case r.NoRecord:
			u.Missing = "record"
		default:
			u.Missing = "copies"
		}
		out = append(out, u)
	}
	return out, nil
}

// ErrFinishing is the answer while another run is finishing the request.
var ErrFinishing = errors.New("signing: the request is being finished elsewhere")

// finishLock is the Postgres advisory lock's first key: the second is the
// request. One run at a time per request, across instances (the signer's
// own run, the job, the command), so a record is never sealed twice.
const finishLock = 0x5167_6e46 // "SgnF"

// Finish does request id's closing work now (the command's way, and the
// job's): only what is still missing. It answers ErrFinishing while
// another run holds the request.
func (s *Service) Finish(ctx context.Context, id int64) error {
	conn, err := s.d.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var got bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1, $2)", int32(finishLock), int32(id)).Scan(&got); err != nil {
		return err
	}
	if !got {
		return ErrFinishing
	}
	// Unlocked on the same connection, whatever the context's state.
	defer conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1, $2)", int32(finishLock), int32(id))
	return s.finish(ctx, id)
}

// finish is Finish under the lock.
func (s *Service) finish(ctx context.Context, id int64) error {
	r, err := s.q.GetSignRequest(ctx, id)
	if err != nil {
		return err
	}
	switch r.Status {
	case "active":
		signers, err := s.q.ListSigners(ctx, id)
		if err != nil {
			return err
		}
		if len(signers) == 0 {
			return nil
		}
		for _, sg := range signers {
			if sg.Status != "signed" {
				return nil
			}
		}
		return s.complete(ctx, id)
	case "completed":
		return s.complete(ctx, id)
	case "declined", "cancelled", "expired":
		if r.RecordSha256 == "" {
			_, err := s.sealRecord(ctx, id)
			return err
		}
	}
	return nil
}

// finishLater hands request id's closing work to the job after a failure
// here (it is retried with backoff from now on).
func (s *Service) finishLater(ctx context.Context, id int64, cause error) {
	s.d.Log.ErrorContext(ctx, "signing: closing work failed; the job will retry it", "request", id, "err", cause)
	if s.d.Jobs == nil {
		return
	}
	if _, err := s.d.Jobs.Enqueue(ctx, jobFinish, "request-"+strconv.FormatInt(id, 10), finishJob{Request: id},
		time.Now().Add(5*time.Second)); err != nil {
		s.d.Log.ErrorContext(ctx, "signing: the closing work's retry was not queued", "request", id, "err", err)
	}
}

type finishJob struct {
	Request int64 `json:"request"`
}

// finishKind is the job: Finish, retried; on its last failure every admin
// is told.
func (s *Service) finishKind() JobKind {
	return JobKind{Name: jobFinish, MaxAttempts: finishAttempts,
		Handler: func(ctx context.Context, raw json.RawMessage) error {
			var j finishJob
			if err := json.Unmarshal(raw, &j); err != nil {
				return err
			}
			return s.Finish(ctx, j.Request)
		},
		OnFail: func(ctx context.Context, raw json.RawMessage, cause error) {
			var j finishJob
			_ = json.Unmarshal(raw, &j)
			s.tellAdmins(ctx, fmt.Sprintf("Signing request %d could not be finished: its record or copies are missing (%v)", j.Request, cause))
		},
	}
}

// tellAdmins puts a notification in every active admin's list, linking
// to Admin, Jobs, where the failed job can be retried.
func (s *Service) tellAdmins(ctx context.Context, subject string) {
	if s.d.Notes == nil {
		return
	}
	ids, err := store.New(s.d.Pool).ActiveAdminIDs(ctx)
	if err != nil {
		s.d.Log.ErrorContext(ctx, "signing: admins not found to tell", "err", err)
		return
	}
	for _, id := range ids {
		if announce, err := s.d.Notes.Notify(ctx, nil, id, "signing", truncate(subject, 300), "/admin/jobs"); err == nil {
			announce()
		}
	}
}
