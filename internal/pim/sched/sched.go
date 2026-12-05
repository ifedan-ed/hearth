// Package sched is what happens around calendar data on the server:
// scheduling (invitations, answers and cancellations between organizer and
// attendees, RFC 6638 and iTIP, RFC 5546, with mail for people elsewhere,
// iMIP, RFC 6047), reminders (VALARM) to the second through the job
// scheduler, refreshing subscribed calendars, and publishing calendars as
// a feed and a page.
//
// It hooks into internal/pim: a Guard checks what attendees may change
// before anything is stored, and a Hook acts after each change. It never
// writes calendar data around pim: every copy it makes or answer it
// records is a pim.PutObject with Origin "scheduling", which its own hook
// then skips, so nothing loops.
package sched

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/mail"
	"hearth/internal/notifications"
	"hearth/internal/pim"
)

// Origins of writes this package makes (pim.Change.Origin).
const (
	originScheduling = "scheduling"
	// OriginDelivered is the origin for iTIP that reached a person some
	// other way and is applied as scheduling (invitations answered from
	// mail, internal/mailapp): stored without Hearth scheduling again.
	OriginDelivered    = originScheduling
	originSubscription = "subscription"
)

// Mailer sends mail (internal/mail; a nil one is mail off).
type Mailer interface {
	Enabled() bool
	Send(ctx context.Context, msg mail.Message) error
}

// Notifier stores a notification and returns its announcement
// (internal/notifications).
type Notifier interface {
	Notify(ctx context.Context, q *store.Queries, userID int64, kind, subject, link string) (func(), error)
}

// Jobs is the scheduler (internal/jobs).
type Jobs interface {
	Register(k jobs.Kind)
	Enqueue(ctx context.Context, kind, key string, payload any, runAt time.Time) (int64, error)
	// TakeWaiting takes back a waiting job by its kind and key and
	// answers its payload (a mail program's decline that a move makes
	// moot).
	TakeWaiting(ctx context.Context, kind, key string) (json.RawMessage, bool, error)
}

// Deps is what the Service is built from.
type Deps struct {
	Pool   *pgxpool.Pool
	PIM    *pim.Service
	Mailer Mailer
	Notes  Notifier
	Jobs   Jobs
	Log    *slog.Logger
	// Origin is the public address (https://hearth.example.org).
	Origin string
	// MasterKey signs the answer links in invitation mail.
	MasterKey []byte
	// AllowPrivateFeeds lets subscriptions fetch from private and loopback
	// addresses: tests on one machine only.
	AllowPrivateFeeds bool
	// FeedClient fetches subscriptions; nil: built with the address guard.
	FeedClient *http.Client
	// Now is the clock (tests); nil: time.Now.
	Now func() time.Time
}

// Service schedules, reminds, refreshes and publishes.
type Service struct {
	pool    *pgxpool.Pool
	q       *store.Queries
	pim     *pim.Service
	mailer  Mailer
	notes   Notifier
	jobs    Jobs
	log     *slog.Logger
	origin  string
	linkKey []byte
	feeds   *http.Client
	now     func() time.Time
}

// New makes the Service and hooks it into the store. Call Register to
// give the scheduler its kinds.
func New(d Deps) *Service {
	m := hmac.New(sha256.New, d.MasterKey)
	m.Write([]byte("pim-imip-answer"))
	s := &Service{pool: d.Pool, q: store.New(d.Pool), pim: d.PIM, mailer: d.Mailer, notes: d.Notes, jobs: d.Jobs,
		log: d.Log, origin: strings.TrimRight(d.Origin, "/"), linkKey: m.Sum(nil), feeds: d.FeedClient, now: d.Now}
	if s.now == nil {
		s.now = time.Now
	}
	if s.feeds == nil {
		s.feeds = feedClient(d.AllowPrivateFeeds)
	}
	d.PIM.AddGuard(s)
	d.PIM.AddHook(s)
	return s
}

// Job kinds.
const (
	kindMail          = "pim.imip"
	kindAlarm         = "pim.alarm"
	kindSubscriptions = "pim.subscriptions"
	kindInboxTrim     = "pim.inbox_trim"
	// kindDecline sends the decline of a copy a mail program deleted,
	// after declineDelay (schedule.go phoneCopyChanged).
	kindDecline = "pim.decline_later"
)

// Register gives the scheduler this package's kinds.
func (s *Service) Register() {
	s.jobs.Register(jobs.Kind{Name: kindMail, Handler: s.sendQueued, MaxAttempts: 8})
	s.jobs.Register(jobs.Kind{Name: kindDecline, Handler: s.sendDecline})
	s.jobs.Register(jobs.Kind{Name: kindAlarm, Handler: s.fire, Timeout: time.Minute})
	// Due subscriptions are looked for every minute (a new one is fetched
	// within a minute of being added); each has its own interval.
	s.jobs.Register(jobs.Kind{Name: kindSubscriptions, Every: time.Minute, Timeout: 10 * time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		return s.RefreshDue(ctx)
	}})
	// Clients delete what they processed; what they never collect goes
	// after 90 days.
	s.jobs.Register(jobs.Kind{Name: kindInboxTrim, Every: 24 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		_, err := s.pim.TrimInbox(ctx, 90*24*time.Hour)
		return err
	}})
}

// queuedMail is a mail waiting in the scheduler (so a slow or failing
// mail server never holds up saving an event, and is retried).
type queuedMail struct {
	Message mail.Message `json:"message"`
}

func (s *Service) queueMail(ctx context.Context, m mail.Message) {
	if _, err := s.jobs.Enqueue(ctx, kindMail, "", queuedMail{Message: m}, s.now()); err != nil {
		s.log.WarnContext(ctx, "calendar mail not queued", "to", m.To, "err", err)
	}
}

func (s *Service) sendQueued(ctx context.Context, payload json.RawMessage) error {
	var q queuedMail
	if err := json.Unmarshal(payload, &q); err != nil {
		return jobs.Permanent(err)
	}
	if !s.mailer.Enabled() {
		return jobs.Permanent(mail.ErrOff)
	}
	return s.mailer.Send(ctx, q.Message)
}

// mailOn says whether mail can go out (a nil interface or a nil *Mailer
// inside it are both off).
func (s *Service) mailOn() bool { return s.mailer != nil && s.mailer.Enabled() }

// notify stores a calendar notification and announces it; failures are
// logged.
func (s *Service) notify(ctx context.Context, userID int64, subject string) {
	s.notifyAs(ctx, userID, notifications.KindCalendar, subject, "/calendar")
}

// notifyAs is notify with its kind and link (a task's reminder opens the
// task).
func (s *Service) notifyAs(ctx context.Context, userID int64, kind, subject, link string) {
	if s.notes == nil {
		return
	}
	announce, err := s.notes.Notify(ctx, nil, userID, kind, subject, link)
	if err != nil {
		s.log.WarnContext(ctx, "calendar notification not stored", "err", err)
		return
	}
	announce()
}

// Changed is the pim Hook: scheduling first, then reminders. Moves, its
// own writes, migrated copies and imports (pim.Silent) schedule nothing;
// reminders are planned for every change, and only ever after now, so a
// copied past event never rings.
func (s *Service) Changed(ctx context.Context, c pim.Change) {
	if c.Collection.Kind != pim.KindCalendar {
		return
	}
	if c.Origin != originScheduling && c.Origin != "move" && !pim.Silent(c.Origin) {
		if err := s.schedule(ctx, c); err != nil {
			s.log.WarnContext(ctx, "scheduling failed", "collection", c.Collection.ID, "err", err)
		}
	}
	if c.New != nil {
		if err := s.planAlarms(ctx, *c.New, c.Collection); err != nil {
			s.log.WarnContext(ctx, "reminders not planned", "object", c.New.ID, "err", err)
		}
	}
}
