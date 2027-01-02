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
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	netmail "net/mail"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/mail"
	"hearth/internal/notifications"
	"hearth/internal/pim"
	"hearth/internal/theming"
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

// OwnMail sends mail from a person's own Hearth Mail mailbox
// (internal/mailapp): invitations they organize and their answers go
// out as them, DKIM-signed for their domain by the mail server, with a
// copy in their Sent folder, instead of from Hearth's address.
type OwnMail interface {
	// SendOwn sends a complete message (raw) from the person's mailbox
	// whose address is from. It fails when that mailbox is not connected
	// and signed in; the scheduler retries and, in the end, tells them.
	SendOwn(ctx context.Context, userID int64, from string, raw []byte) error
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
	// Look is the public pages' colours and name; nil: the default's.
	Look theming.Looks
	// Now is the clock (tests); nil: time.Now.
	Now func() time.Time
}

// Service schedules, reminds, refreshes and publishes.
type Service struct {
	look   theming.Looks
	pool   *pgxpool.Pool
	q      *store.Queries
	pim    *pim.Service
	mailer Mailer
	// own sends from people's own mailboxes (UseOwnMail); nil: every
	// calendar mail goes from Hearth's mailer.
	own     OwnMail
	notes   Notifier
	jobs    Jobs
	log     *slog.Logger
	origin  string
	linkKey []byte
	feeds   *http.Client
	now     func() time.Time
	// rooms lets one room be booked at a time (holdingRoom).
	rooms sync.Mutex
}

// New makes the Service and hooks it into the store. Call Register to
// give the scheduler its kinds.
func New(d Deps) *Service {
	m := hmac.New(sha256.New, d.MasterKey)
	m.Write([]byte("pim-imip-answer"))
	s := &Service{pool: d.Pool, q: store.New(d.Pool), pim: d.PIM, mailer: d.Mailer, notes: d.Notes, jobs: d.Jobs,
		log: d.Log, origin: strings.TrimRight(d.Origin, "/"), linkKey: m.Sum(nil), feeds: d.FeedClient, look: d.Look, now: d.Now}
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
	s.jobs.Register(jobs.Kind{Name: kindMail, Handler: s.sendQueued, MaxAttempts: jobs.MailAttempts, OnFail: s.mailFailed, ReplaceWaitingOnly: true})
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

// UseOwnMail lets calendar mail go from people's own mailboxes. Set once
// at start-up, before the first change is scheduled.
func (s *Service) UseOwnMail(o OwnMail) { s.own = o }

// queuedMail is a mail waiting in the scheduler (so a slow or failing
// mail server never holds up saving an event, and is retried). With
// From set it goes from that person's own mailbox (OwnMail), else from
// Hearth's mailer.
type queuedMail struct {
	Message mail.Message `json:"message"`
	Booking *bookingRef  `json:"booking,omitempty"`
	// UserID is the person whose mail it is (0 for a reminder). From and
	// FromName, set when it goes from their own mailbox, are its address
	// and their name.
	UserID   int64  `json:"userId,omitempty"`
	From     string `json:"from,omitempty"`
	FromName string `json:"fromName,omitempty"`
	// Title is the event's, for telling them when it could not be sent.
	Title string `json:"title,omitempty"`
}

func (s *Service) queueMail(ctx context.Context, q queuedMail) {
	// If a guest is removed, invited back and removed again while
	// delivery is waiting, only their last cancellation belongs in
	// the queue. Requests and in-progress deliveries stay independent.
	key := ""
	if q.Booking != nil && q.Booking.ID != 0 && q.Message.Method == MethodCancel {
		key = fmt.Sprintf("booking-%d-cancel-%x", q.Booking.ID, sha256.Sum256([]byte(addr(q.Message.To))))
	}
	if _, err := s.jobs.Enqueue(ctx, kindMail, key, q, s.now()); err != nil {
		s.log.WarnContext(ctx, "calendar mail not queued", "to", q.Message.To, "err", err)
	}
}

func (s *Service) sendQueued(ctx context.Context, payload json.RawMessage) error {
	var q queuedMail
	if err := json.Unmarshal(payload, &q); err != nil {
		return jobs.Permanent(err)
	}
	if ok, err := s.bookingMailCurrent(ctx, q); err != nil || !ok {
		return err
	}
	if q.From != "" {
		if s.own == nil {
			return jobs.Permanent(errors.New("calendar mail: no mailbox to send from"))
		}
		to, err := netmail.ParseAddress(q.Message.To)
		if err != nil {
			return jobs.Permanent(err)
		}
		raw, err := mail.Compose(netmail.Address{Name: q.FromName, Address: q.From}, to, q.Message)
		if err != nil {
			return jobs.Permanent(err)
		}
		return s.own.SendOwn(ctx, q.UserID, q.From, raw)
	}
	if !s.mailOn() {
		return jobs.Permanent(mail.ErrOff)
	}
	return s.mailer.Send(ctx, q.Message)
}

// mailFailed tells the person whose own mailbox could not send a
// calendar mail, after the last try: a guest who was never invited must
// not go unnoticed. (Hearth's mailer failing is the administrator's,
// and logged by the scheduler as before.) A guest's address refused for
// good is told to the organiser whichever way the mail went.
func (s *Service) mailFailed(ctx context.Context, payload json.RawMessage, err error) {
	var q queuedMail
	if json.Unmarshal(payload, &q) != nil || q.UserID == 0 {
		return
	}
	if mail.IsRefused(err) && (q.Message.Method == MethodRequest || q.Message.Method == MethodCancel) {
		s.guestRefused(ctx, q)
		return
	}
	if q.From == "" {
		return
	}
	s.log.WarnContext(ctx, "calendar mail not sent from the person's mailbox", "user", q.UserID, "err", err)
	s.notify(ctx, q.UserID, fmt.Sprintf("Not sent from %s: \"%s\" to %s", q.From, q.Title, q.Message.To))
}

// guestRefused tells an organiser that a guest's address does not take
// mail, with a link to the event: once per event and address, not again
// for each change to the event.
func (s *Service) guestRefused(ctx context.Context, q queuedMail) {
	link, end := s.eventLink(ctx, q)
	subject := mail.Undelivered(q.Message.To)
	told, err := s.q.NotificationGiven(ctx, store.NotificationGivenParams{UserID: q.UserID, Subject: subject, LinkEnd: end})
	if err != nil {
		s.log.WarnContext(ctx, "calendar notification not looked up", "err", err)
	}
	if !told {
		s.notifyAs(ctx, q.UserID, notifications.KindCalendar, subject, link)
	}
}

// eventLink opens the organiser's event an invitation is for, on its day
// (Calendar.tsx reads ?event=<calendar>/<uri>/); end is the part that
// stays when the event moves. Calendar itself when the event is gone.
func (s *Service) eventLink(ctx context.Context, q queuedMail) (link, end string) {
	const calendar = "/calendar"
	msg, err := pim.ParseICS(q.Message.Calendar)
	if err != nil {
		return calendar, calendar
	}
	u, err := s.pim.UserByID(ctx, q.UserID)
	if err != nil {
		return calendar, calendar
	}
	copies, _ := s.pim.CopiesOf(ctx, q.UserID, uidOf(msg))
	for _, cp := range copies {
		cal, err := pim.ParseICS([]byte(cp.Data))
		if err != nil {
			continue
		}
		if r, _ := roleOf(u, cal); r != roleOrganizer {
			continue
		}
		zone := u.Zone
		if zone == nil {
			zone = time.UTC
		}
		if occ, ok := pim.FirstOccurrence([]byte(cp.Data), zone); ok {
			end = "?event=" + url.QueryEscape(fmt.Sprintf("%d/%s/", cp.CollectionID, cp.URI))
			return "/calendar/day/" + occ.Start.In(zone).Format(time.DateOnly) + end, end
		}
	}
	return calendar, calendar
}

// mailOn says whether Hearth's own mailer can send (a nil interface or a
// nil *Mailer inside it are both off).
func (s *Service) mailOn() bool { return s.mailer != nil && s.mailer.Enabled() }

// ownMailbox says whether a person's calendar mail goes from their own
// mailbox: they have one (pim.User.Mailbox) and Hearth can send from
// mailboxes. One rule, no second try from Hearth's address: a mail that
// cannot leave their mailbox is retried there and then reported to them
// (mailFailed), never sent from somewhere they did not choose.
func (s *Service) ownMailbox(u pim.User) bool { return u.Mailbox != "" && s.own != nil }

// canMail says whether calendar mail from this person can go at all.
func (s *Service) canMail(u pim.User) bool { return s.ownMailbox(u) || s.mailOn() }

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

// Changed schedules before planning the owner's reminders. Appointments
// delivers the visitor's own mail, but a public move or cancellation may
// still need to reach guests the organiser added in Calendar.
func (s *Service) Changed(ctx context.Context, c pim.Change) {
	if c.Collection.Kind != pim.KindCalendar {
		return
	}
	// A move is normally an address change. A floating booking that
	// changed instant in another zone needs a fresh invitation on arrival.
	move := c.Origin == "move"
	if (!move || c.New != nil && !c.BookingMove) && !pim.Silent(c.Origin) && (c.Origin != originScheduling || c.BookingMove || c.New == nil) {
		handled, err := s.scheduleBooking(ctx, c)
		if errors.Is(err, errOldBookingChange) {
			return
		}
		if !handled && err == nil && !move && c.Origin != originScheduling {
			err = s.schedule(ctx, c)
		}
		if err != nil {
			s.log.WarnContext(ctx, "scheduling failed", "collection", c.Collection.ID, "err", err)
		}
	}
	if c.New != nil {
		if err := s.planAlarms(ctx, *c.New, c.Collection); err != nil {
			s.log.WarnContext(ctx, "reminders not planned", "object", c.New.ID, "err", err)
		}
	}
}
