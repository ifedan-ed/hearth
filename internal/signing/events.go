package signing

// The audit trail's storage: every event of a request is appended through
// appendEvent, which holds the request's row lock while it reads the last
// event and writes the next, so the hash chain (internal/signing/trail)
// never forks however many people act on one request at once.

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/signing/trail"
)

// Event kinds in the audit trail. The list is the trail's vocabulary; the
// screens and the signing record name each.
const (
	evCreated        = "created"
	evSent           = "sent"
	evViewed         = "viewed"
	evCodeSent       = "code_sent"
	evVerified       = "verified"
	evVerifyFailed   = "verify_failed"
	evConsented      = "consented"
	evPaperRequested = "paper_requested"
	evDocumentViewed = "document_viewed"
	evSigned         = "signed"
	evDeclined       = "declined"
	evReminded       = "reminded"
	evCancelled      = "cancelled"
	evExpired        = "expired"
	evCompleted      = "completed"
	evSealed         = "sealed"
	evCopySent       = "copy_sent"
	evCopySaved      = "copy_saved"
	evDownloaded     = "downloaded"
	evArchiveRenewed = "archive_renewed"
	evHold           = "legal_hold"
	evSignerAdded    = "signer_added"
	evAssigned       = "signer_assigned"
	evUnassignedOut  = "placeholder_removed"
)

// entry is one event to record.
type entry struct {
	signer        *int64
	kind, actor   string
	client        Client
	before, after string
	detail        string
}

// appendEvent adds e to request's trail through q, which must be a
// transaction's (the request's row lock is held until it ends). Callers
// that already hold the lock in the same transaction are fine; a caller
// holding it in another transaction must not call this (it would wait for
// itself), which is why recordEvent opens its own.
func (s *Service) appendEvent(ctx context.Context, q *store.Queries, request int64, e entry) error {
	if _, err := q.LockSignRequest(ctx, request); err != nil {
		return err
	}
	var last *trail.Event
	row, err := q.LastSignEvent(ctx, request)
	switch {
	case err == nil:
		l := toTrailEvent(row)
		last = &l
	case !errors.Is(err, pgx.ErrNoRows):
		return err
	}
	ev := trail.Event{
		// Postgres keeps microseconds: the time hashed is the time stored.
		At: s.now().UTC().Truncate(time.Microsecond), Kind: e.kind, Actor: truncate(e.actor, 400),
		IP: e.client.IP, UserAgent: truncate(e.client.UserAgent, 400), SHA256Before: e.before, SHA256After: e.after,
		Detail: truncate(e.detail, 2000),
	}
	if e.signer != nil {
		ev.Signer = *e.signer
	}
	ev = trail.Next(request, last, ev)
	return q.AddSignEvent(ctx, store.AddSignEventParams{RequestID: request, SignerID: e.signer, At: ev.At, Kind: ev.Kind,
		Actor: ev.Actor, Ip: ev.IP, UserAgent: ev.UserAgent, Sha256Before: ev.SHA256Before, Sha256After: ev.SHA256After,
		Detail: ev.Detail, Seq: int32(ev.Seq), PrevHash: ev.Prev, Hash: ev.Hash})
}

// recordEvent adds e in a transaction of its own.
func (s *Service) recordEvent(ctx context.Context, request int64, e entry) error {
	tx, err := s.d.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := s.appendEvent(ctx, s.q.WithTx(tx), request, e); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// toTrailEvent is a stored event as the hash rule reads it.
func toTrailEvent(r store.SignEvent) trail.Event {
	e := trail.Event{Seq: int(r.Seq), At: r.At, Kind: r.Kind, Actor: r.Actor, IP: r.Ip, UserAgent: r.UserAgent,
		SHA256Before: r.Sha256Before, SHA256After: r.Sha256After, Detail: r.Detail, Prev: r.PrevHash, Hash: r.Hash}
	if r.SignerID != nil {
		e.Signer = *r.SignerID
	}
	return e
}

// trailOf is a request's whole trail, checked: the events, and the head
// or the place it breaks.
func (s *Service) trailOf(ctx context.Context, q *store.Queries, request int64) ([]trail.Event, string, error) {
	rows, err := q.ListSignEvents(ctx, request)
	if err != nil {
		return nil, "", err
	}
	events := make([]trail.Event, len(rows))
	for i, r := range rows {
		events[i] = toTrailEvent(r)
	}
	head, verr := trail.Verify(request, events)
	return events, head, verr
}

// trailBroken is the trail package's verdict on a broken chain, which the
// owner's screen shows rather than failing on.
type trailBroken = trail.Broken
