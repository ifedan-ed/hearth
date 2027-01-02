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
		u.Zone, u.zonePicked = l, true
	}
	return u
}

// LocalUser finds a person here by an address (scheduling: is this
// attendee or organizer someone here?): their account's address, else
// their own Hearth Mail mailbox's (one person's only; two holding one
// address is a mistake in the setup and it is nobody's). The User comes
// with Mailbox filled.
func (s *Service) LocalUser(ctx context.Context, email string) (User, bool, error) {
	r, err := s.q.UserByEmail(ctx, email)
	if errors.Is(err, pgx.ErrNoRows) {
		rows, err := s.q.UsersByNativeMailbox(ctx, email)
		if err != nil {
			return User{}, false, err
		}
		// lower() finds the candidates; only the address itself folded A
		// to Z counts (a lookalike is another address).
		var ids []int64
		for _, r := range rows {
			if FoldAddress(r.Stored) == FoldAddress(email) {
				ids = append(ids, r.ID)
			}
		}
		if len(ids) != 1 {
			return User{}, false, nil
		}
		u, err := s.UserByID(ctx, ids[0])
		return u, err == nil, err
	}
	if err != nil {
		return User{}, false, err
	}
	u := User{ID: r.ID, Username: r.Username, DisplayName: r.DisplayName}
	if r.Email != nil {
		u.Email = *r.Email
	}
	return s.Addressed(ctx, u), true, nil
}

// Addressed fills in the person's own mailbox address (User.Mailbox)
// when it is not known yet: one indexed read. Where it cannot be read the
// person is known by their account's address alone, as before mailboxes.
func (s *Service) Addressed(ctx context.Context, u User) User {
	if u.Mailbox != "" || u.ID == 0 {
		return u
	}
	boxes, err := s.q.NativeMailboxOf(ctx, u.ID)
	if err != nil {
		if s.log != nil {
			s.log.WarnContext(ctx, "pim: own mailbox not read", "user", u.ID, "err", err)
		}
		return u
	}
	if len(boxes) > 0 {
		u.Mailbox = boxes[0]
	}
	return u
}

// SetTimeZone sets a person's zone ("" for none).
func (s *Service) SetTimeZone(ctx context.Context, u User, tz string) error {
	if tz != "" && LoadZone(tz) == nil {
		return ErrBadZone
	}
	return s.q.SetUserTimezone(ctx, store.SetUserTimezoneParams{ID: u.ID, Timezone: tz})
}
