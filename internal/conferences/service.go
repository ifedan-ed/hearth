// Package conferences reconciles scheduled Talk invitations with an
// organiser's delegated meeting account. Calendar and appointment writes
// enqueue work in their own transaction. Only Work calls the provider.
package conferences

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/conferenceapi"
	"hearth/internal/conferenceauth"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/secretbox"
)

// Ref identifies the exact invitation the caller authorised. It never
// follows changes to a booking page's defaults or a replacement account.
type Ref struct {
	MeetingID int64
	Revision  int64
	Binding   conferenceauth.Binding
}

// State describes guest access, not credentials or provider replies.
type State string

const (
	Pending     State = "pending"
	Ready       State = "ready"
	Uncertain   State = "uncertain"
	Failed      State = "failed"
	Unavailable State = "unavailable"
)

// Refusals never contain a guest URL, remote ID or details of the account.
var (
	ErrPending     = fault.Conflict("conference_pending", "This meeting is being prepared. Try again shortly.")
	ErrUnavailable = fault.Conflict("conference_unavailable", "This meeting is unavailable. Contact the organiser.")
	errConfig      = errors.New("invalid meeting scheduler settings")
)

// Service keeps no meeting or credential cache. A change to a grant or
// reservation must take effect on every instance.
type Service struct {
	q     *store.Queries
	auth  *conferenceauth.Service
	links *secretbox.Box
	// log and notify report permanent failures (SetNotices); nil in
	// tests that do not look at them.
	log    *slog.Logger
	notify Notifier
}

func New(pool *pgxpool.Pool, auth *conferenceauth.Service, masterKey []byte) (*Service, error) {
	if pool == nil || auth == nil {
		return nil, errConfig
	}
	box, err := guestBox(masterKey)
	if err != nil {
		return nil, err
	}
	return &Service{q: store.New(pool), auth: auth, links: box}, nil
}

// Status verifies usability just as GuestURL does. Damaged ciphertext or
// an invalid provider address must never count as a ready booking.
func (s *Service) Status(ctx context.Context, ref Ref) (State, error) {
	state, _, err := s.access(ctx, ref)
	return state, err
}

// GuestURL is for an authorised visitor's explicit join only. The caller
// resolves the invitation and lobby before this read, then returns the
// result privately, without putting it in the invitation or a log.
func (s *Service) GuestURL(ctx context.Context, ref Ref) (string, error) {
	state, link, err := s.access(ctx, ref)
	if err != nil {
		return "", err
	}
	switch state {
	case Ready:
		return link, nil
	case Pending:
		return "", ErrPending
	default:
		return "", ErrUnavailable
	}
}

func (s *Service) access(ctx context.Context, ref Ref) (State, string, error) {
	b := ref.Binding
	if s == nil || ref.MeetingID <= 0 || ref.Revision <= 0 || b.OwnerID <= 0 || b.ConnectionID == "" {
		return Unavailable, "", nil
	}
	r, err := s.q.ConferenceAccess(ctx, store.ConferenceAccessParams{
		MeetingID: ref.MeetingID, Revision: ref.Revision, OwnerID: b.OwnerID,
		Provider: string(b.Provider), ConnectionID: b.ConnectionID,
	})
	if db.NotFound(err) {
		return Unavailable, "", nil
	}
	if err != nil {
		return Unavailable, "", err
	}
	if !s.auth.Registered(b.Provider, r.Registration) {
		return Unavailable, "", nil
	}
	switch r.Status {
	case "ready":
	case "refreshing", "checking":
		if time.Since(r.UpdatedAt) < time.Minute {
			return Pending, "", nil
		}
		return Unavailable, "", nil
	default:
		return Unavailable, "", nil
	}
	switch r.State {
	case "pending", "running":
		return Pending, "", nil
	case "uncertain":
		return Uncertain, "", nil
	case "ready":
		// ConferenceAccess already matched the exact invitation and
		// admission revision. Only a change to the external schedule
		// requires a new receipt and encryption context.
		if r.AppliedRevision == r.ScheduleRevision {
			ref.Revision = r.AppliedRevision
			if link, ok := s.open(ref, r.RemoteID, r.GuestSealed); ok {
				return Ready, link, nil
			}
		}
	}
	return Failed, "", nil
}

// open validates even a previously accepted link against today's provider
// policy, including Zoom's guest-only path and query allowlist.
func (s *Service) open(ref Ref, remote string, sealed []byte) (string, bool) {
	plain, err := s.links.Open(sealed, ref.context(remote))
	if err != nil || !conferenceapi.ValidJoinURL(ref.Binding.Provider, remote, string(plain)) {
		return "", false
	}
	return string(plain), true
}
