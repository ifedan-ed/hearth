package files

import (
	"context"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/quota"
)

// Setting storage quotas: a person's own, a group's and the default
// (Administration > Users and Groups). Which of them applies to whom is
// internal/quota's rule; these only store a setting, record it in the
// audit log and drop the cached mount tables that hold the old limit.
// (A space's library's quota is Spaces' to set.)

// errQuotaValue refuses an own quota that is neither bytes nor one of
// quota.OwnNone and quota.OwnNoLimit.
var errQuotaValue = fault.Invalid("quota_value", "Use a size, -1 for none of their own or -2 for no limit")

// SetUserQuota sets a person's own quota: bytes, quota.OwnNone (a
// group's or the default applies) or quota.OwnNoLimit (no limit,
// whatever their groups and the default).
func (s *Service) SetUserQuota(ctx context.Context, actor audit.Actor, userID, own int64) error {
	stored, ok := quota.DBOwn(own)
	if !ok {
		return errQuotaValue
	}
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		n, err := q.SetUserQuota(ctx, store.SetUserQuotaParams{ID: userID, QuotaBytes: stored})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, actor, audit.UserQuotaChanged, audit.UserTarget(userID, ""), map[string]any{"quota": own})
	})
	if err == nil {
		s.Invalidate(userID)
	}
	return err
}

// DefaultQuota is the default quota in bytes (-1: none).
func (s *Service) DefaultQuota(ctx context.Context) (int64, error) {
	rows, err := store.New(s.pool).DefaultQuota(ctx)
	if err != nil || len(rows) == 0 || rows[0] == nil {
		return -1, err
	}
	return *rows[0], nil
}

// SetDefaultQuota sets the quota of everyone with none of their own and
// no group's (bytes; -1: none). Everyone's cached limits go, since it may
// be anyone's.
func (s *Service) SetDefaultQuota(ctx context.Context, actor audit.Actor, bytes int64) error {
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if err := q.SetDefaultQuota(ctx, orNone(bytes)); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.DefaultQuotaChanged, audit.Target{Type: "storage_settings", Name: "Default quota"}, map[string]any{"quota": bytes})
	})
	if err == nil {
		s.Invalidate()
	}
	return err
}

// SetGroupQuota sets a group's quota (bytes; -1: none). Everyone's cached
// limits go rather than only the members': a change to a group is rare,
// and the cache holds a few seconds at most anyway.
func (s *Service) SetGroupQuota(ctx context.Context, actor audit.Actor, groupID, bytes int64) error {
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		name, err := q.SetGroupQuota(ctx, store.SetGroupQuotaParams{ID: groupID, QuotaBytes: orNone(bytes)})
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.GroupQuotaChanged, audit.Target{Type: "group", ID: groupID, Name: name},
			map[string]any{"quota": bytes})
	})
	if err == nil {
		s.Invalidate()
	}
	return err
}

// orNone stores a limit in bytes, a negative one as NULL: none.
func orNone(bytes int64) *int64 {
	if bytes < 0 {
		return nil
	}
	return &bytes
}

// UsageOf is how much of their own storage a person uses.
func (s *Service) UsageOf(ctx context.Context, userID int64) (int64, error) {
	return store.New(s.pool).StorageRootSize(ctx, homeKey(userID))
}
