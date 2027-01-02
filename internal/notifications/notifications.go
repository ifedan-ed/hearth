// Package notifications is what appears under the bell: stored in Postgres,
// announced to the person's open tabs through the event stream, pushed
// to their phones (internal/push), and, for a mention, mailed to them
// unless they switched that off (Prefs).
package notifications

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/events"
	hmail "hearth/internal/mail"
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
	KindMention  = "mention"  // someone mentioned you in a comment (also mailed: Prefs)
	KindTalk     = "talk"     // a call, replies in a thread, a reminder set in a chat
	KindForms    = "forms"    // an answer to one of your forms (also mailed when the form says so: MailTo)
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
// waiting (internal/push.Service); Badge tells them, silently and once
// for a run of changes, the person's unread count after notifications
// were read or removed, which is also when their apps withdraw what the
// phone still shows of them.
type Pusher interface {
	Push(userID int64, n Notification)
	Badge(userID int64)
}

// Mailer sends mail (internal/mail; a nil one is mail switched off).
type Mailer interface {
	Enabled() bool
	Send(ctx context.Context, msg hmail.Message) error
}

// Service stores and announces notifications.
type Service struct {
	pool *pgxpool.Pool
	hub  *events.Hub
	push Pusher
	// mail, origin and log mail mentions (SetMail); mail nil sends none.
	mail   Mailer
	origin string
	log    *slog.Logger
	// apps says which notifications belong to an app that is off (SetApps;
	// nil: none).
	apps Apps
}

// Apps says whether a notification is not to be made, because the app it
// is from, or leads to, is switched off on this server
// (internal/appswitch).
type Apps interface {
	Mutes(ctx context.Context, kind, link string) bool
}

// SetApps gives the Service the switches. Set once at start, before any
// Notify.
func (s *Service) SetApps(a Apps) { s.apps = a }

// New makes the Service. push is nil where no phone is ever told (tests
// and command-line tools); the server always passes internal/push.
func New(pool *pgxpool.Pool, hub *events.Hub, push Pusher) *Service {
	return &Service{pool: pool, hub: hub, push: push}
}

// SetMail lets mentions be mailed: m sends, origin makes the link whole
// (https://hearth.example). Set once at start, before any Notify.
func (s *Service) SetMail(m Mailer, origin string, log *slog.Logger) {
	if m != nil && m.Enabled() {
		s.mail, s.origin, s.log = m, origin, log
	}
}

// Prefs are what a person is told by mail.
type Prefs struct {
	// MailMentions: a mention is mailed as well (on by default).
	MailMentions bool `json:"mailMentions"`
}

// GetPrefs is a person's choices.
func (s *Service) GetPrefs(ctx context.Context, userID int64) (Prefs, error) {
	on, err := store.New(s.pool).GetNotificationPrefs(ctx, userID)
	return Prefs{MailMentions: on}, err
}

// SetPrefs keeps a person's choices.
func (s *Service) SetPrefs(ctx context.Context, userID int64, p Prefs) error {
	return store.New(s.pool).SetNotificationPrefs(ctx, store.SetNotificationPrefsParams{UserID: userID, MailMentions: p.MailMentions})
}

// mailTimeout bounds one mention's mail, sent after the request ended.
const mailTimeout = time.Minute

// mailMention mails a mention to the person's address, when they have
// one and want it: the subject and the link, nothing of the comment.
func (s *Service) mailMention(ctx context.Context, userID int64, subject, link string) {
	s.mailOne(ctx, userID, subject, link, "You can stop these mails in Settings, Profile.", store.New(s.pool).MentionMailAddress)
}

// MailTo mails a notification's subject and link to the person's
// address, without waiting, for a module that mails by a setting of its
// own (a form's "Email me each answer": where to stop them is said in
// stop). Nothing is sent when mail is not set up or the person has no
// address.
func (s *Service) MailTo(ctx context.Context, userID int64, subject, link, stop string) {
	if s.mail == nil || s.apps != nil && s.apps.Mutes(ctx, "", link) {
		return
	}
	go s.mailOne(ctx, userID, subject, link, stop, store.New(s.pool).NotificationMailAddress)
}

// mailOne mails a subject and a link to the address addr finds for the
// person (none: nothing sent), after the request that caused it.
func (s *Service) mailOne(ctx context.Context, userID int64, subject, link, stop string, addr func(context.Context, int64) (string, error)) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mailTimeout)
	defer cancel()
	to, err := addr(ctx, userID)
	if db.NotFound(err) {
		return
	}
	if err == nil {
		err = s.mail.Send(ctx, hmail.Notice(to, subject, s.origin+link, stop, s.origin))
	}
	if err != nil {
		s.log.WarnContext(ctx, "notifications: not mailed", "user", userID, "err", err)
	}
}

// Notify stores a notification through q (the transaction of what caused
// it, or nil for the pool) and returns a function that announces it, to be
// called once that transaction has committed: a tab must not hear of a
// notification that then rolls back.
func (s *Service) Notify(ctx context.Context, q *store.Queries, userID int64, kind, subject, link string) (func(), error) {
	if s.apps != nil && s.apps.Mutes(ctx, kind, link) {
		// Not kept for later either: a reminder is of no use once its
		// time has passed.
		return func() {}, nil
	}
	if q == nil {
		q = store.New(s.pool)
	}
	// A subject can quote another server's answer: what Postgres refuses in
	// a text is left out, so the person is told all the same.
	subject = strings.ReplaceAll(strings.ToValidUTF8(subject, ""), "\x00", "")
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
		if kind == KindMention && s.mail != nil {
			go s.mailMention(ctx, userID, subject, link)
		}
	}, nil
}

// kinds is a list of kinds for the store, never nil (NULL there would leave
// out everything).
func kinds(without []string) []string { return append([]string{}, without...) }

// List returns the newest notifications and how many are unread, leaving
// out the kinds in without: what the asking app does not show.
func (s *Service) List(ctx context.Context, userID int64, limit int32, without ...string) ([]Notification, int64, error) {
	return s.Before(ctx, userID, 0, limit, without...)
}

// Before is List of the notifications older than one, by its id (0: from
// the newest): the page after the one it ends.
func (s *Service) Before(ctx context.Context, userID, before int64, limit int32, without ...string) ([]Notification, int64, error) {
	q := store.New(s.pool)
	rows, err := q.ListNotifications(ctx, store.ListNotificationsParams{UserID: userID, BeforeID: before, Without: kinds(without), Lim: limit})
	if err != nil {
		return nil, 0, err
	}
	unread, err := s.Unread(ctx, userID, without...)
	if err != nil {
		return nil, 0, err
	}
	out := make([]Notification, 0, len(rows))
	for _, r := range rows {
		out = append(out, fromRow(r))
	}
	return out, unread, nil
}

// Unread counts unread notifications (the bell's badge), less the kinds in
// without.
func (s *Service) Unread(ctx context.Context, userID int64, without ...string) (int64, error) {
	return store.New(s.pool).CountUnreadNotifications(ctx, store.CountUnreadNotificationsParams{UserID: userID, Without: kinds(without)})
}

// Change is what the event stream says when a person's notifications
// changed (events.Notifications), so every open tab and app of theirs
// follows at once: T is "read" (ID, or 0 for all), "removed" (ID) or
// "cleared" (every one up to Through, or all for 0). IDs names them all
// when only some were read or removed at once; ID is then the newest, for
// a tab from before IDs. Unread is the count left.
type Change struct {
	T       string  `json:"t"`
	ID      int64   `json:"id,omitempty"`
	IDs     []int64 `json:"ids,omitempty"`
	Through int64   `json:"through,omitempty"`
	Unread  int64   `json:"unread"`
}

// changed tells the person's open tabs and apps (the event stream) and
// their phones (a silent push: the icon's count, and the app withdraws
// what it had shown of them) that their notifications changed. Best
// effort, as Notify's announcement: the change is stored either way and
// a tab or phone that missed it sees it on its next load.
func (s *Service) changed(ctx context.Context, userID int64, c Change) {
	ctx = context.WithoutCancel(ctx)
	if n, err := s.Unread(ctx, userID); err == nil {
		c.Unread = n
	}
	_ = s.hub.Publish(ctx, []int64{userID}, nil, events.Notifications, c)
	if s.push != nil {
		s.push.Badge(userID)
	}
}

// changedEach is changed for some of a person's notifications (t: "read"
// or "removed"), all named in one event however many: "all of them" would
// take the others from the open tabs too, and an event each would run
// past what a stream holds for a slow reader (events.Sub).
func (s *Service) changedEach(ctx context.Context, userID int64, t string, ids []int64) {
	if len(ids) > 0 {
		s.changed(ctx, userID, Change{T: t, ID: slices.Max(ids), IDs: ids})
	}
}

// MarkRead marks one (id > 0) or all (id == 0) as read, all but the kinds
// in without: an app marks what it shows. When that read something, the
// person's other tabs and phones are told (changed); reading what was read
// already tells them nothing.
func (s *Service) MarkRead(ctx context.Context, userID, id int64, without ...string) error {
	q := store.New(s.pool)
	if id != 0 {
		n, err := q.MarkNotificationRead(ctx, store.MarkNotificationReadParams{ID: id, UserID: userID})
		if err == nil && n > 0 {
			s.changed(ctx, userID, Change{T: "read", ID: id})
		}
		return err
	}
	ids, err := q.MarkAllNotificationsRead(ctx, store.MarkAllNotificationsReadParams{UserID: userID, Without: kinds(without)})
	switch {
	case err != nil:
		return err
	case len(without) > 0:
		s.changedEach(ctx, userID, "read", ids)
	case len(ids) > 0:
		s.changed(ctx, userID, Change{T: "read"})
	}
	return nil
}

// ReadAt marks a person's unread notifications of one kind that open link
// and whose subject begins with one of begins as read: a ringing call's,
// once they took it on any device, so no phone goes on showing it, and
// Talk's once what they tell of was read there.
func (s *Service) ReadAt(ctx context.Context, userID int64, kind, link string, begins ...string) error {
	subjects := make([]string, len(begins))
	for i, b := range begins {
		subjects[i] = b + "%"
	}
	ids, err := store.New(s.pool).MarkNotificationsReadAt(ctx, store.MarkNotificationsReadAtParams{UserID: userID, Kind: kind, Link: link, Subjects: subjects})
	if err != nil {
		return err
	}
	s.changedEach(ctx, userID, "read", ids)
	return nil
}

// RemoveAt removes people's notifications of one kind that open link, or
// something in it (link with a query): the place is gone for them, as a
// Talk chat they deleted. Their tabs and phones are told.
func (s *Service) RemoveAt(ctx context.Context, userIDs []int64, kind, link string) error {
	rows, err := store.New(s.pool).DeleteNotificationsAt(ctx, store.DeleteNotificationsAtParams{Users: userIDs, Kind: kind, Link: link})
	if err != nil {
		return err
	}
	of := map[int64][]int64{}
	for _, r := range rows {
		of[r.UserID] = append(of[r.UserID], r.ID)
	}
	for user, ids := range of {
		s.changedEach(ctx, user, "removed", ids)
	}
	return nil
}

// Delete removes one notification; the person's other tabs and phones
// are told when there was one to remove.
func (s *Service) Delete(ctx context.Context, userID, id int64) error {
	n, err := store.New(s.pool).DeleteNotification(ctx, store.DeleteNotificationParams{ID: id, UserID: userID})
	if err == nil && n > 0 {
		s.changed(ctx, userID, Change{T: "removed", ID: id})
	}
	return err
}

// Clear removes every notification of the person up to through, the
// newest one the asker had listed (0: every one), so one that arrived
// since is not deleted unseen, but those of the kinds in without, which
// the asking app never showed; the other tabs and phones are told.
func (s *Service) Clear(ctx context.Context, userID, through int64, without ...string) error {
	ids, err := store.New(s.pool).DeleteNotificationsThrough(ctx, store.DeleteNotificationsThroughParams{UserID: userID, Through: through, Without: kinds(without)})
	switch {
	case err != nil:
		return err
	case len(without) > 0:
		s.changedEach(ctx, userID, "removed", ids)
	case len(ids) > 0:
		s.changed(ctx, userID, Change{T: "cleared", Through: through})
	}
	return nil
}
