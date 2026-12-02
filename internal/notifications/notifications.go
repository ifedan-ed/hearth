// Package notifications is what appears under the bell: stored in Postgres,
// announced to the person's open tabs through the event stream, and pushed
// to their phones (internal/push).
package notifications

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/events"
)

// Kinds of notification made in phase 0.
const (
	KindSecurity = "security" // something changed on your account's security
	KindTeam     = "team"     // you were added to a team
	KindGroup    = "group"    // an admin added you to a group
	KindShare    = "share"    // something was shared with you
	KindCalendar = "calendar" // an invitation, an answer to one, or a reminder
	KindMail     = "mail"     // back from snooze, no reply yet, a mail that could not be sent
	KindServer   = "server"   // admins: a part of the server stopped working (the virus scanner)
	KindDeck     = "deck"     // a board shared with you, a card assigned to you or due, a mention
	KindFiles    = "files"    // a download from a link is done, or failed
	KindTasks    = "tasks"    // a task's reminder
)

// Notification as the web app shows it.
type Notification struct {
	ID        int64      `json:"id"`
	Kind      string     `json:"kind"`
	Subject   string     `json:"subject"`
	Link      string     `json:"link"`
	CreatedAt time.Time  `json:"createdAt"`
	ReadAt    *time.Time `json:"readAt,omitempty"`
}

func fromRow(r store.Notification) Notification {
	return Notification{ID: r.ID, Kind: r.Kind, Subject: r.Subject, Link: r.Link, CreatedAt: r.CreatedAt, ReadAt: r.ReadAt}
}

// Pusher sends a stored notification to a person's phones without
// waiting (internal/push.Service).
type Pusher interface {
	Push(userID int64, n Notification)
}

// Service stores and announces notifications.
type Service struct {
	pool *pgxpool.Pool
	hub  *events.Hub
	push Pusher
}

// New makes the Service. push is nil where no phone is ever told (tests
// and command-line tools); the server always passes internal/push.
func New(pool *pgxpool.Pool, hub *events.Hub, push Pusher) *Service {
	return &Service{pool: pool, hub: hub, push: push}
}

// Notify stores a notification through q (the transaction of what caused
// it, or nil for the pool) and returns a function that announces it, to be
// called once that transaction has committed: a tab must not hear of a
// notification that then rolls back.
func (s *Service) Notify(ctx context.Context, q *store.Queries, userID int64, kind, subject, link string) (func(), error) {
	if q == nil {
		q = store.New(s.pool)
	}
	row, err := q.CreateNotification(ctx, store.CreateNotificationParams{UserID: userID, Kind: kind, Subject: subject, Link: link})
	if err != nil {
		return nil, err
	}
	return func() {
		// Best effort: the notification is stored either way, and a tab that
		// missed the event sees it on its next load.
		n := fromRow(row)
		_ = s.hub.Publish(context.WithoutCancel(ctx), []int64{userID}, nil, events.Notification, n)
		if s.push != nil {
			s.push.Push(userID, n)
		}
	}, nil
}

// List returns the newest notifications and how many are unread.
func (s *Service) List(ctx context.Context, userID int64, limit int32) ([]Notification, int64, error) {
	q := store.New(s.pool)
	rows, err := q.ListNotifications(ctx, store.ListNotificationsParams{UserID: userID, Limit: limit})
	if err != nil {
		return nil, 0, err
	}
	unread, err := q.CountUnreadNotifications(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	out := make([]Notification, 0, len(rows))
	for _, r := range rows {
		out = append(out, fromRow(r))
	}
	return out, unread, nil
}

// Unread counts unread notifications (the bell's badge).
func (s *Service) Unread(ctx context.Context, userID int64) (int64, error) {
	return store.New(s.pool).CountUnreadNotifications(ctx, userID)
}

// MarkRead marks one (id > 0) or all (id == 0) as read.
func (s *Service) MarkRead(ctx context.Context, userID, id int64) error {
	q := store.New(s.pool)
	if id == 0 {
		return q.MarkAllNotificationsRead(ctx, userID)
	}
	return q.MarkNotificationRead(ctx, store.MarkNotificationReadParams{ID: id, UserID: userID})
}

// Delete removes one notification.
func (s *Service) Delete(ctx context.Context, userID, id int64) error {
	return store.New(s.pool).DeleteNotification(ctx, store.DeleteNotificationParams{ID: id, UserID: userID})
}
