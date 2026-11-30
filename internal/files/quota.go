package files

import (
	"context"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
)

// A person's quota: what their own files may hold. (Team folders, which
// had quotas of their own, became spaces' libraries in sharing step S5;
// a library's quota is Spaces' to set.)

// SetUserQuota sets a person's quota (-1: none).
func (s *Service) SetUserQuota(ctx context.Context, actor audit.Actor, userID, quota int64) error {
	var qb *int64
	if quota >= 0 {
		qb = &quota
	}
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		n, err := q.SetUserQuota(ctx, store.SetUserQuotaParams{ID: userID, QuotaBytes: qb})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, actor, audit.UserQuotaChanged, audit.UserTarget(userID, ""), map[string]any{"quota": quota})
	})
	if err == nil {
		s.Invalidate(userID)
	}
	return err
}

// UsageOf is how much of their own storage a person uses.
func (s *Service) UsageOf(ctx context.Context, userID int64) (int64, error) {
	return store.New(s.pool).StorageRootSize(ctx, homeKey(userID))
}
