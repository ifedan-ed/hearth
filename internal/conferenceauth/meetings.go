package conferenceauth

import (
	"context"
	"errors"
	"time"

	"hearth/internal/conferenceapi"
	"hearth/internal/db"
	"hearth/internal/db/store"
)

// Binding is recorded on an occurrence at scheduling time. A later change
// to the organiser's provider defaults cannot transfer it to another host.
type Binding struct {
	OwnerID      int64
	Provider     conferenceapi.Provider
	ConnectionID string
}

// transition checks the generation and prior state in the same statement.
// In particular, a late network reply cannot change a newly renewed grant.
func (s *Service) transition(ctx context.Context, c *store.ConferenceConnection, next string) error {
	n, err := s.q.ConferenceTransition(ctx, store.ConferenceTransitionParams{
		UserID: c.UserID, ID: c.ID, Provider: c.Provider, Registration: c.Registration,
		Generation: c.Generation, PriorStatus: c.Status, NextStatus: next,
	})
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrBusy
	}
	c.Status = next
	return nil
}

// A caller can go away while an external refresh is in flight. Finish the
// database write within a short independent deadline in that case, without
// starting any new provider call for the cancelled request.
func checkpoint(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
}

// rotate reserves the current token exactly once, across all instances.
// If the process disappears, 'refreshing' stays claimed until the member
// signs in again. A timeout does not prove a rotation didn't take place.
func (s *Service) rotate(ctx context.Context, c *store.ConferenceConnection, cfg conferenceapi.OAuthConfig) error {
	refresh, err := s.refresh.Open(c.RefreshSealed, binding(*c))
	if err != nil {
		return ErrReconnect
	}
	if err := s.transition(ctx, c, refreshing); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		write, cancel := checkpoint(ctx)
		defer cancel()
		return errors.Join(err, s.transition(write, c, ready))
	}
	pair, err := s.client.Refresh(ctx, cfg, string(refresh))
	write, cancel := checkpoint(ctx)
	defer cancel()
	if err != nil {
		if errors.Is(err, conferenceapi.ErrRateLimited) || errors.Is(err, conferenceapi.ErrNotDispatched) {
			// A definite rejection, or a request that never left, did not
			// rotate the credential. Leave the provider's requested backoff
			// available to the scheduler.
			if release := s.transition(write, c, ready); release != nil {
				return release
			}
			return err
		}
		if stop := s.transition(write, c, reconnect); stop != nil {
			return stop
		}
		return errors.Join(ErrReconnect, ctx.Err())
	}
	return s.save(write, c, pair, checking)
}

// verify checks a staged token under the original provider and organiser.
// A temporary failure leaves the replacement encrypted and unusable until
// Identity succeeds. A later operation can repeat this read safely.
func (s *Service) verify(ctx context.Context, c *store.ConferenceConnection, access string) error {
	want := conferenceapi.Host{Provider: conferenceapi.Provider(c.Provider), OrganizationID: c.OrgID, UserID: c.HostID}
	if time.Until(c.ExpiresAt) <= 0 {
		if err := s.transition(ctx, c, reconnect); err != nil {
			return err
		}
		return ErrReconnect
	}
	got, err := s.client.Identity(ctx, want.Provider, access)
	if err == nil && want.SameAccount(got) {
		return s.transition(ctx, c, ready)
	}
	if err != nil && !errors.Is(err, conferenceapi.ErrAuth) && !errors.Is(err, conferenceapi.ErrForbidden) &&
		!errors.Is(err, conferenceapi.ErrIdentity) && !errors.Is(err, conferenceapi.ErrNotFound) {
		if errors.Is(err, conferenceapi.ErrRateLimited) {
			return err
		}
		// No meeting request was sent. Keep profile errors distinct from
		// an uncertain meeting creation.
		return errors.Join(ErrBusy, ctx.Err())
	}
	if stop := s.transition(ctx, c, reconnect); stop != nil {
		return stop
	}
	if err == nil {
		return ErrHost
	}
	return ErrReconnect
}

// withAccess is private so a caller cannot retain an access token. The
// callback is the sole meeting dispatch, including on an uncertain reply.
func (s *Service) withAccess(ctx context.Context, b Binding, dispatch func(string) error) error {
	reg, ok := s.regs[b.Provider]
	if !ok {
		return ErrUnavailable
	}
	if b.OwnerID <= 0 || !validID(b.ConnectionID) {
		return ErrDisconnected
	}
	c, err := s.q.ConferenceForMeeting(ctx, store.ConferenceForMeetingParams{
		UserID: b.OwnerID, Provider: string(b.Provider), ID: b.ConnectionID, Registration: reg.id,
	})
	if db.NotFound(err) {
		return ErrDisconnected
	}
	if err != nil {
		return err
	}
	switch c.Status {
	case ready:
		if time.Until(c.ExpiresAt) <= time.Minute {
			if err := s.rotate(ctx, &c, reg.cfg); err != nil {
				return err
			}
		}
	case checking:
		// An earlier request durably saved the pair before verification.
	case refreshing:
		if time.Since(c.UpdatedAt) >= time.Minute {
			return ErrReconnect
		}
		return ErrBusy
	default:
		return ErrReconnect
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	plain, err := s.access.Open(c.AccessSealed, binding(c))
	if err != nil {
		return ErrReconnect
	}
	access := string(plain)
	if c.Status == checking {
		if err := s.verify(ctx, &c, access); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	err = dispatch(access)
	if errors.Is(err, conferenceapi.ErrAuth) {
		if stop := s.transition(ctx, &c, reconnect); stop != nil {
			return stop
		}
		return ErrReconnect
	}
	return err
}

// Create preserves a partial provider reference on an ambiguous result so
// the owning scheduler can reconcile it. Never replay a create here.
func (s *Service) Create(ctx context.Context, b Binding, schedule conferenceapi.Schedule) (conferenceapi.Meeting, error) {
	var meeting conferenceapi.Meeting
	dispatched := false
	err := s.withAccess(ctx, b, func(token string) error {
		dispatched = true
		var err error
		meeting, err = s.client.Create(ctx, b.Provider, token, schedule)
		return err
	})
	// A cancelled grant lookup or refresh checkpoint can fail with the
	// same error as an interrupted create. Only the former is safe to retry.
	if err != nil && !dispatched {
		err = errors.Join(conferenceapi.ErrNotDispatched, err)
	}
	return meeting, err
}

// Update changes one scheduled Zoom, Teams or Webex occurrence.
func (s *Service) Update(ctx context.Context, b Binding, id string, schedule conferenceapi.Schedule) (conferenceapi.Meeting, error) {
	if b.Provider == conferenceapi.GoogleMeet {
		return conferenceapi.Meeting{}, conferenceapi.ErrUnsupported
	}
	var meeting conferenceapi.Meeting
	err := s.withAccess(ctx, b, func(token string) error {
		var err error
		meeting, err = s.client.Update(ctx, b.Provider, token, id, schedule)
		return err
	})
	return meeting, err
}

// Delete cancels one scheduled Zoom, Teams or Webex meeting.
func (s *Service) Delete(ctx context.Context, b Binding, id string) error {
	if b.Provider == conferenceapi.GoogleMeet {
		return conferenceapi.ErrUnsupported
	}
	return s.withAccess(ctx, b, func(token string) error {
		return s.client.Delete(ctx, b.Provider, token, id)
	})
}

// EndActiveConference ends a Google Meet session. The space survives it.
func (s *Service) EndActiveConference(ctx context.Context, b Binding, space string) error {
	if b.Provider != conferenceapi.GoogleMeet {
		return conferenceapi.ErrUnsupported
	}
	return s.withAccess(ctx, b, func(token string) error {
		return s.client.EndActiveConference(ctx, token, space)
	})
}
