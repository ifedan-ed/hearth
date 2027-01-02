package pim

// Server-side access for work no person is asking for at that moment:
// scheduling delivering an invitation into someone's calendar, a reminder
// firing, a subscription refreshing. Each acts as the collection's owner,
// so every write still goes through PutObject's checks, sync tokens and
// hooks.

import (
	"context"
	"errors"
	"time"

	"github.com/emersion/go-ical"
	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
)

// Owner is a collection's owner and the collection as they see it.
func (s *Service) Owner(ctx context.Context, collectionID int64) (User, Collection, error) {
	r, err := s.q.GetCollection(ctx, collectionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, Collection{}, ErrNotFound
	}
	if err != nil {
		return User{}, Collection{}, err
	}
	u, err := s.UserByID(ctx, r.OwnerID)
	if err != nil {
		return User{}, Collection{}, err
	}
	return u, s.view(r, u.Username, AccessOwner, u.Zone), nil
}

// UserByID loads a person as the store sees them, with their own
// mailbox's address (Addressed).
func (s *Service) UserByID(ctx context.Context, id int64) (User, error) {
	r, err := s.q.GetUser(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, err
	}
	return s.Addressed(ctx, UserOf(r)), nil
}

// ObjectByID finds a resource by its id.
func (s *Service) ObjectByID(ctx context.Context, id int64) (Object, error) {
	r, err := s.q.GetObjectByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Object{}, ErrNotFound
	}
	if err != nil {
		return Object{}, err
	}
	return objectOf(r), nil
}

// CopiesOf lists every calendar resource with this UID in calendars the
// person owns (an attendee's copy of an invitation, an organizer's event).
func (s *Service) CopiesOf(ctx context.Context, userID int64, uid string) ([]Object, error) {
	rows, err := s.q.ObjectsWithUID(ctx, store.ObjectsWithUIDParams{OwnerID: userID, Uid: uid})
	if err != nil {
		return nil, err
	}
	out := make([]Object, len(rows))
	for i, r := range rows {
		out[i] = objectOf(r)
	}
	return out, nil
}

// DefaultCalendar is where invitations to a person land (RFC 6638
// schedule-default-calendar-URL): their "personal" calendar when it takes
// events, else their first own calendar that does.
func (s *Service) DefaultCalendar(ctx context.Context, u User) (Collection, error) {
	if err := s.EnsureDefaults(ctx, u); err != nil {
		return Collection{}, err
	}
	own, err := s.q.OwnCollections(ctx, u.ID)
	if err != nil {
		return Collection{}, err
	}
	zone, err := s.zoneOf(ctx, u)
	if err != nil {
		return Collection{}, err
	}
	var first *Collection
	for _, r := range own {
		c := s.view(r, u.Username, AccessOwner, zone)
		if c.Kind != KindCalendar || !c.Has(CompEvent) {
			continue
		}
		if c.URI == DefaultCalendar {
			return c, nil
		}
		if first == nil {
			first = &c
		}
	}
	if first == nil {
		return Collection{}, ErrNotFound
	}
	return *first, nil
}

// Zone is the zone a collection's floating and all-day times are read in:
// its own, else the given fallback (its owner's), else UTC.
func (c Collection) Zone(fallback *time.Location) *time.Location {
	if l := LoadZone(c.TimeZone); l != nil {
		return l
	}
	if fallback != nil {
		return fallback
	}
	return time.UTC
}

// DueSubscriptions lists subscriptions whose refresh is due.
func (s *Service) DueSubscriptions(ctx context.Context, limit int) ([]Collection, error) {
	rows, err := s.q.DueSubscriptions(ctx, int32(limit))
	if err != nil {
		return nil, err
	}
	out := make([]Collection, len(rows))
	for i, r := range rows {
		out[i] = s.view(r, "", AccessOwner, nil)
	}
	return out, nil
}

// SetRefreshResult records a subscription's refresh ("" for success).
func (s *Service) SetRefreshResult(ctx context.Context, id int64, errText string) error {
	if len(errText) > 500 {
		errText = errText[:500]
	}
	return s.q.SetRefreshResult(ctx, store.SetRefreshResultParams{ID: id, RefreshError: errText})
}

// ETag is the entity tag a resource with this text has.
func ETag(data []byte) string { return etagOf(data) }

// FirstOccurrence is a calendar text's first occurrence (for saying when
// an event is in a mail), read in zone.
func FirstOccurrence(data []byte, zone *time.Location) (Occurrence, bool) {
	cal, err := ParseICS(data)
	if err != nil {
		return Occurrence{}, false
	}
	return FirstOccurrenceOf(cal, zone)
}

// FirstOccurrenceOf is FirstOccurrence for a parsed calendar. Calendars
// with METHOD (iTIP messages) are read too.
func FirstOccurrenceOf(cal *ical.Calendar, zone *time.Location) (Occurrence, bool) {
	saved := cal.Props[ical.PropMethod]
	delete(cal.Props, ical.PropMethod)
	o, err := readObject(cal, zone)
	if saved != nil {
		cal.Props[ical.PropMethod] = saved
	}
	if err != nil {
		return Occurrence{}, false
	}
	occ := o.Occurrences(time.Unix(0, 0), time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), 1)
	if len(occ) == 0 {
		return Occurrence{}, false
	}
	return occ[0], true
}

// OccurrencesIn expands a parsed calendar over [from, to), at most limit.
func OccurrencesIn(cal *ical.Calendar, zone *time.Location, from, to time.Time, limit int) ([]Occurrence, error) {
	o, err := readObject(cal, zone)
	if err != nil {
		return nil, err
	}
	return o.Occurrences(from, to, limit), nil
}
