package signing

// Retention: how long Hearth keeps its own record of signing requests,
// from the admins' settings, applied by a daily job.
//
//   - A completed request (its stored document, record, signers, fields
//     and audit trail) goes keep_completed_days after it was completed.
//   - A declined, cancelled or expired one goes keep_closed_days after it
//     closed.
//   - The identity evidence (the codes mailed, where to, failed tries, and
//     the browsers' proofs of a passed check) goes keep_evidence_days after
//     the request closed; the trail keeps what the check found.
//
// 0 keeps for ever. A request on legal hold is kept whatever these say,
// and cannot be deleted by its sender either. What deletion never
// touches: the files saved into people's own folders (theirs to keep) and
// the certificates Hearth's authority issued (public, and needed to keep
// the revocation list whole). Each removal is in the admins' audit log.

import (
	"context"
	"strconv"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db/store"
)

const jobRetention = "signing.retention"

// cutoff is now minus days, or nil for 0 (kept for ever).
func cutoff(now time.Time, days int32) *time.Time {
	if days == 0 {
		return nil
	}
	t := now.Add(-time.Duration(days) * 24 * time.Hour)
	return &t
}

// ApplyRetention removes what the settings no longer keep (the daily job).
func (s *Service) ApplyRetention(ctx context.Context) error {
	set, err := s.settings(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	due, err := s.q.PastRetention(ctx, store.PastRetentionParams{
		CompletedBefore: cutoff(now, set.KeepCompletedDays), ClosedBefore: cutoff(now, set.KeepClosedDays)})
	if err != nil {
		return err
	}
	for _, r := range due {
		if err := s.q.DeleteSignRequest(ctx, r.ID); err != nil {
			return err
		}
		if err := audit.Record(ctx, s.q, audit.Actor{Name: "Hearth"}, "signing.request_removed",
			audit.Target{Type: "sign_request", ID: r.ID, Name: r.Name},
			map[string]any{"status": r.Status, "owner": strconv.FormatInt(r.OwnerID, 10), "reason": "retention"}); err != nil {
			return err
		}
	}
	if c := cutoff(now, set.KeepEvidenceDays); c != nil {
		if _, err := s.q.DeleteSignEvidence(ctx, c); err != nil {
			return err
		}
		if _, err := s.q.ClearSignBrowserProofs(ctx, c); err != nil {
			return err
		}
	}
	return nil
}
