package users

import (
	"context"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/quota"
)

// Setting how long meetings may last: a person's own limit, a group's and
// the site's (Administration > Users, Groups and Meetings), in minutes.
// Which of them applies to whom is internal/quota's rule, as for storage.

var errMeetingLimit = fault.Invalid("meeting_limit", "Use 1 to 525600 minutes, or no limit")

// SetMeetingLimit sets a person's own limit: minutes, quota.OwnNone (a
// group's or the site's applies) or quota.OwnNoLimit.
func (s *Service) SetMeetingLimit(ctx context.Context, actor audit.Actor, id, own int64) error {
	stored, ok := quota.DBOwn(own)
	if !ok || own == 0 || own > quota.MaxMeetingMinutes {
		return errMeetingLimit
	}
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		name, err := q.SetUserMeetingLimit(ctx, store.SetUserMeetingLimitParams{ID: id, MeetingMinutes: stored})
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.UserMeetingLimitChanged, audit.UserTarget(id, name), map[string]any{"minutes": own})
	})
}

// SiteMeetingLimit is the site's limit in minutes (-1: none).
func (s *Service) SiteMeetingLimit(ctx context.Context) (int64, error) {
	rows, err := store.New(s.pool).SiteMeetingLimit(ctx)
	if err != nil || len(rows) == 0 || rows[0] == nil {
		return -1, err
	}
	return *rows[0], nil
}

// SetSiteMeetingLimit sets the limit of everyone with none of their own
// and no group's (minutes; -1: none).
func (s *Service) SetSiteMeetingLimit(ctx context.Context, actor audit.Actor, minutes int64) error {
	stored, err := minutesOrNone(minutes)
	if err != nil {
		return err
	}
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if err := q.SetSiteMeetingLimit(ctx, stored); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.MeetingLimitChanged, audit.Target{Type: "meeting_limit", Name: "Longest meeting"}, map[string]any{"minutes": minutes})
	})
}

// SetGroupMeetingLimit sets a group's limit (minutes; -1: none).
func (s *Service) SetGroupMeetingLimit(ctx context.Context, actor audit.Actor, group, minutes int64) error {
	stored, err := minutesOrNone(minutes)
	if err != nil {
		return err
	}
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		name, err := q.SetGroupMeetingLimit(ctx, store.SetGroupMeetingLimitParams{ID: group, MeetingMinutes: stored})
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.GroupMeetingLimitChanged, groupTarget(group, name), map[string]any{"minutes": minutes})
	})
}

// minutesOrNone is a limit as stored: NULL for none.
func minutesOrNone(minutes int64) (*int64, error) {
	switch {
	case minutes == -1:
		return nil, nil
	case minutes < 1 || minutes > quota.MaxMeetingMinutes:
		return nil, errMeetingLimit
	}
	return &minutes, nil
}
