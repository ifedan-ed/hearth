package files

import (
	"context"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/files/section"
	"hearth/internal/storage"
)

// What the tests of this package reach into (files_test is another
// package): the hook between an operation's steps, a way to make an
// operation's record fail, the deadlocks met, and a service whose holds
// hold nothing, for showing once that each race test fails without them.

// SetCrashHook calls fn at each named point between two steps of an
// operation (hold.go lists them).
func (s *Service) SetCrashHook(fn func(point string)) { s.crashAt = fn }

// SetClock makes the service read the time from fn (nil: time.Now).
func (s *Service) SetClock(fn func() time.Time) { s.clock = fn }

// FailRowsAt makes an operation's recording transaction fail where fn
// returns an error ("rows": before it begins, "commit": when everything
// but the commit is done); nil ends it.
func (s *Service) FailRowsAt(fn func(point string) error) { s.failAt = fn }

// DeadlocksMet is how many deadlocks the service met and ran again.
func (s *Service) DeadlocksMet() int64 { return s.deadlocks.Load() }

// WithoutHolds makes the service's holds exclude nobody.
func (s *Service) WithoutHolds() {
	s.sections = section.Unlocked(s.pool, int(s.pool.Config().MaxConns)/2, s.log)
}

// ReconcileWith is a listing of folder dir of storage key as if the
// backend had answered infos (read earlier: a listing that looked before a
// move committed), for the test that such a listing removes nothing that
// moved.
func (s *Service) ReconcileWith(ctx context.Context, key string, dir store.FsEntry, infos []storage.Info) ([]store.FsEntry, error) {
	b, _, err := s.backendFor(ctx, key)
	if err != nil {
		return nil, err
	}
	return s.reconcile(ctx, key, b, dir, infos, false)
}

// SetSessionTiming shortens upload sessions' lease and finish wait, and
// sets the clock they are judged by (nil: the real one).
func (s *Service) SetSessionTiming(lease, wait time.Duration, clock func() time.Time) {
	if clock == nil {
		clock = time.Now
	}
	s.sessions.timing.lease, s.sessions.timing.wait, s.sessions.timing.clock = lease, wait, clock
}

// SetManifestChunksMax lowers the most chunks a manifest may hold for the
// cutting job, to reach `large` without a file of tens of gigabytes.
func (s *Service) SetManifestChunksMax(n int) { s.cuts.chunksMax = n }

// NumberedName and MountName are placement.go's naming, for its edge cases.
var (
	NumberedName = numberedName
	MountName    = mountName
)
