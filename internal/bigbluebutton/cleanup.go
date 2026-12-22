package bigbluebutton

import (
	"context"
	"errors"
	"sync"
	"time"

	"hearth/internal/db/store"
)

// end refuses to tear down a different incarnation. Only a create that
// did not leave a receipt needs ending by the reserved room alone.
func (s *Service) end(ctx context.Context, r store.BigBlueButtonClaimCleanupRow) error {
	if r.SessionID != "" {
		if _, exists, err := s.lookup(ctx, r.RoomID, r.SessionID, r.CreateTime); err != nil || !exists {
			return err
		}
	}
	return s.client.End(ctx, r.RoomID)
}

// CleanupKind is the minute job that runs Cleanup (internal/app).
const CleanupKind = "bigbluebutton.cleanup"

// Cleanup is the minute job. Each claim takes up to eight rooms on this
// server. A slow response does not block the rest, and a failed or
// interrupted end is retried once the claim's lease expires.
func (s *Service) Cleanup(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	connection := s.ConnectionID()
	due, err := s.q.BigBlueButtonClaimCleanup(ctx, connection)
	if err != nil {
		return err
	}
	errs := make([]error, len(due)+1)
	var wg sync.WaitGroup
	for i, r := range due {
		wg.Go(func() {
			if err := s.end(ctx, r); err != nil {
				errs[i] = err
				return
			}
			errs[i] = s.q.BigBlueButtonCleanupDone(ctx, store.BigBlueButtonCleanupDoneParams{
				ConnectionID: connection, RoomID: r.RoomID, Generation: r.Generation,
			})
		})
	}
	errs[len(due)] = s.q.BigBlueButtonPurgeCleanup(ctx)
	wg.Wait()
	return errors.Join(errs...)
}
