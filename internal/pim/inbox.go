package pim

// The scheduling inbox (RFC 6638 2.2): iTIP messages delivered to a person
// (invitations, replies, cancellations), as CalDAV clients list and delete
// them. Scheduling (internal/pim/sched) writes here; the DAV layer and the
// web app read.

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
)

// InboxItem is one delivered scheduling message.
type InboxItem struct {
	URI     string
	ETag    string
	Data    string
	Method  string
	UID     string
	Created time.Time
}

func inboxOf(r store.PimInbox) InboxItem {
	return InboxItem{URI: r.Uri, ETag: r.Etag, Data: r.Data, Method: r.Method, UID: r.Uid, Created: r.CreatedAt}
}

// Deliver puts a scheduling message in a person's inbox. uri names it
// (the same uri again replaces it).
func (s *Service) Deliver(ctx context.Context, userID int64, uri, method, uid string, data []byte) (InboxItem, error) {
	r, err := s.q.InboxPut(ctx, store.InboxPutParams{UserID: userID, Uri: uri, Etag: etagOf(data), Data: string(data), Method: method, Uid: uid})
	if err != nil {
		return InboxItem{}, err
	}
	s.publish(ctx, []int64{userID}, "pim.inbox", map[string]any{"uri": uri, "method": method})
	return inboxOf(r), nil
}

// Inbox lists a person's scheduling messages, oldest first.
func (s *Service) Inbox(ctx context.Context, u User) ([]InboxItem, error) {
	rows, err := s.q.InboxList(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	out := make([]InboxItem, len(rows))
	for i, r := range rows {
		out[i] = inboxOf(r)
	}
	return out, nil
}

// InboxItemAt finds one message.
func (s *Service) InboxItemAt(ctx context.Context, u User, uri string) (InboxItem, error) {
	r, err := s.q.InboxGet(ctx, store.InboxGetParams{UserID: u.ID, Uri: uri})
	if errors.Is(err, pgx.ErrNoRows) {
		return InboxItem{}, ErrNotFound
	}
	if err != nil {
		return InboxItem{}, err
	}
	return inboxOf(r), nil
}

// RemoveInboxItem deletes one message (a client has processed it).
func (s *Service) RemoveInboxItem(ctx context.Context, u User, uri string) error {
	if _, err := s.InboxItemAt(ctx, u, uri); err != nil {
		return err
	}
	return s.q.InboxDelete(ctx, store.InboxDeleteParams{UserID: u.ID, Uri: uri})
}

// TrimInbox forgets messages older than keep.
func (s *Service) TrimInbox(ctx context.Context, keep time.Duration) (int64, error) {
	return s.q.InboxTrim(ctx, s.now().Add(-keep))
}

// UserOf builds the User a store row describes (its zone included).
func UserOf(r store.User) User {
	u := User{ID: r.ID, Username: r.Username, DisplayName: r.DisplayName, Guest: r.Kind == "guest", Zone: time.UTC}
	if r.Email != nil {
		u.Email = *r.Email
	}
	if l := LoadZone(r.Timezone); l != nil {
		u.Zone = l
	}
	return u
}

// LocalUser finds an account by email address (scheduling: is this
// attendee someone here?).
func (s *Service) LocalUser(ctx context.Context, email string) (User, bool, error) {
	r, err := s.q.UserByEmail(ctx, email)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, err
	}
	u := User{ID: r.ID, Username: r.Username, DisplayName: r.DisplayName}
	if r.Email != nil {
		u.Email = *r.Email
	}
	return u, true, nil
}

// SetTimeZone sets a person's zone ("" for none).
func (s *Service) SetTimeZone(ctx context.Context, u User, tz string) error {
	if tz != "" && LoadZone(tz) == nil {
		return ErrBadZone
	}
	return s.q.SetUserTimezone(ctx, store.SetUserTimezoneParams{ID: u.ID, Timezone: tz})
}
