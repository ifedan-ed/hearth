package plugnmeet

import (
	"context"
	"errors"
	"sync"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
)

// CleanupKind is the minute job that runs Cleanup (internal/app).
const CleanupKind = "plugnmeet.cleanup"

// A reservation belongs to one generation of a room. A worker claiming
// the room or the scheduler retiring it invalidates every older attempt.
// The provider can create a room even if our connection then breaks, so
// the reservation must be durable before EnsureRoom starts.
type reservation struct {
	room       string
	generation int64
	sid        string
}

func (s *Service) reserve(ctx context.Context, o Occurrence, prior store.PlugnmeetAdmissionRow) (reservation, error) {
	var ended string
	if prior.Ended {
		ended = prior.PreviousSid
	}
	generation, err := s.q.PlugnmeetReserve(ctx, store.PlugnmeetReserveParams{
		RoomID: o.RoomID, ConnectionID: s.connection, ExpiresAt: o.ExpiresAt, EndedSid: ended,
	})
	if db.NotFound(err) {
		return reservation{}, errChanged
	}
	return reservation{room: o.RoomID, generation: generation}, err
}

// A provider can lose a session without delivering its end notification.
// In that case the existing lease lasts until invitation expiry. Restore
// the short opening lease before creating a replacement, so a crash
// between create and getActiveRoomInfo cannot orphan the new session.
func (s *Service) prepare(ctx context.Context, o Occurrence, prior store.PlugnmeetAdmissionRow, r reservation) error {
	if prior.PreviousSid != "" && !prior.Ended {
		active, err := s.client.Active(ctx, o.RoomID)
		if err != nil || active {
			return err
		}
		prior.Ended = true
		next, err := s.reserve(ctx, o, prior)
		if err != nil {
			return err
		}
		if next.generation != r.generation {
			return errChanged
		}
	}
	return s.client.EnsureRoom(ctx, o.RoomID, o.Title, o.Preset, o.Limit, o.Recorder)
}

// An interrupted browser must not prevent us scheduling a second check
// after cancellation. Even if this update fails, the original lease
// still schedules cleanup after a crash.
func (s *Service) aborted(ctx context.Context, r reservation) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return s.q.PlugnmeetAborted(ctx, store.PlugnmeetAbortedParams{
		RoomID: r.room, ConnectionID: s.connection, Generation: r.generation, Sid: r.sid,
	})
}

func (s *Service) issued(ctx context.Context, r reservation) error {
	n, err := s.q.PlugnmeetIssued(ctx, store.PlugnmeetIssuedParams{
		RoomID: r.room, ConnectionID: s.connection, Generation: r.generation, Sid: r.sid,
	})
	if err != nil {
		return err
	}
	if n != 1 {
		return errChanged
	}
	return nil
}

// Cleanup is the minute job. Claim only this API account's rooms in one
// short database statement. An interrupted or failed end is retried once
// its lease expires. End handles a lost acknowledgement or a room that
// never existed. Keep unrelated rooms moving if one provider call stalls.
func (s *Service) Cleanup(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	due, err := s.q.PlugnmeetClaimCleanup(ctx, s.connection)
	if err != nil {
		return err
	}
	// The query bounds this batch to eight rooms, even after an outage.
	errs := make([]error, len(due)+1)
	var wg sync.WaitGroup
	for i, r := range due {
		wg.Go(func() {
			if err := s.client.End(ctx, r.RoomID); err != nil {
				errs[i] = err
				return
			}
			errs[i] = s.q.PlugnmeetCleanupDone(ctx, store.PlugnmeetCleanupDoneParams{
				ConnectionID: s.connection, RoomID: r.RoomID, Generation: r.Generation,
			})
		})
	}
	errs[len(due)] = s.q.PlugnmeetPurgeCleanup(ctx)
	wg.Wait()
	return errors.Join(errs...)
}
