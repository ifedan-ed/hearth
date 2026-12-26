package backup

import (
	"context"
	"encoding/json"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/jobs"
)

// lastDaily is the latest moment at hour:minute in zone at or before now.
func lastDaily(now time.Time, hour, minute int, zone *time.Location) time.Time {
	n := now.In(zone)
	t := time.Date(n.Year(), n.Month(), n.Day(), hour, minute, 0, 0, zone)
	if t.After(n) {
		t = t.AddDate(0, 0, -1)
	}
	return t
}

// lastWeekly is the latest moment on weekday at hour in zone at or before
// now.
func lastWeekly(now time.Time, weekday, hour int, zone *time.Location) time.Time {
	t := lastDaily(now, hour, 0, zone)
	for int(t.Weekday()) != weekday {
		t = t.AddDate(0, 0, -1)
	}
	return t
}

// NextRun is when the nightly run is next due (zero when it is off).
func (s *Service) NextRun(set Plan) time.Time {
	if !set.Schedule || set.Kind == "" || !s.Enabled() {
		return time.Time{}
	}
	return lastDaily(s.d.Now(), set.Hour, set.Minute, s.d.Zone).AddDate(0, 0, 1)
}

// NextTest is when the weekly restore test is next due.
func (s *Service) NextTest(set Plan) time.Time {
	if !set.Test || set.Kind == "" || !s.Enabled() {
		return time.Time{}
	}
	return lastWeekly(s.d.Now(), set.TestWeekday, set.TestHour, s.d.Zone).AddDate(0, 0, 7)
}

// tick queues the nightly run and the weekly test when their time has
// come and they have not started since. A server that was down at that
// time catches up when it is back.
func (s *Service) tick(ctx context.Context, _ json.RawMessage) error {
	if !s.Enabled() {
		return nil
	}
	q := store.New(s.d.Pool)
	if err := q.EnsureBackupSettings(ctx); err != nil {
		return err
	}
	set, err := q.BackupSettings(ctx)
	if err != nil || set.Kind == "" {
		return err
	}
	// A run whose server died is marked failed once no lease can still
	// hold it (the job itself runs again).
	if err := q.FailStaleBackupRuns(ctx, s.d.Now().Add(-runTimeout-time.Hour)); err != nil {
		return err
	}
	now := s.d.Now()
	due := func(kind string, at time.Time) (bool, error) {
		last, err := q.BackupRuns(ctx, store.BackupRunsParams{Kinds: []string{kind}, Lim: 1})
		if err != nil {
			return false, err
		}
		return len(last) == 0 || last[0].StartedAt.Before(at), nil
	}
	if set.ScheduleOn {
		ok, err := due("backup", lastDaily(now, int(set.Hour), int(set.Minute), s.d.Zone))
		if err != nil {
			return err
		}
		if ok {
			if _, err := s.d.Jobs.EnqueueAt(ctx, kindRun, "scheduled", nil, now, jobs.PriorityNormal); err != nil {
				return err
			}
		}
	}
	// After Hearth's own, so the two that go together run in that order.
	if at, ok := s.mailTime(toSettings(loaded{row: set}), toMailPlan(set)); ok {
		ok, err := due("mail", at)
		if err != nil {
			return err
		}
		if ok {
			if _, err := s.d.Jobs.EnqueueAt(ctx, kindMail, "scheduled", nil, now, jobs.PriorityNormal); err != nil {
				return err
			}
		}
	}
	if set.TestOn {
		if _, err := q.LastBackupRun(ctx, "backup"); db.NotFound(err) {
			_, err = q.LastBackupRun(ctx, "mail")
			if db.NotFound(err) {
				return nil // nothing to test yet
			} else if err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		ok, err := due("test", lastWeekly(now, int(set.TestWeekday), int(set.TestHour), s.d.Zone))
		if err != nil {
			return err
		}
		if ok {
			if _, err := s.d.Jobs.EnqueueAt(ctx, kindTest, "scheduled", nil, now, jobs.PriorityNormal); err != nil {
				return err
			}
		}
	}
	return nil
}

// BackUpNow queues a run at once, and the mail's after it when the two go
// together.
func (s *Service) BackUpNow(ctx context.Context, by int64) error {
	if !s.Enabled() {
		return ErrOff
	}
	if _, err := s.d.Jobs.EnqueueAt(ctx, kindRun, "now", map[string]any{"by": by}, s.d.Now(), jobs.PriorityInteractive); err != nil {
		return err
	}
	set, err := store.New(s.d.Pool).BackupSettings(ctx)
	if err != nil || s.d.MailPool == nil || !set.MailOn || set.MailApart {
		return err
	}
	return s.BackUpMailNow(ctx, by)
}

// TestNow queues a restore test at once.
func (s *Service) TestNow(ctx context.Context, by int64) error {
	if !s.Enabled() {
		return ErrOff
	}
	_, err := s.d.Jobs.EnqueueAt(ctx, kindTest, "now", map[string]any{"by": by}, s.d.Now(), jobs.PriorityInteractive)
	return err
}
