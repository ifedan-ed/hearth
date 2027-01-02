// Package appointments is Hearth's Appointments app, as Microsoft
// Bookings and Calendly: booking pages people book a time on without
// signing in, and date polls where people say which proposed times suit
// them.
//
// It stands on Calendar (internal/pim): a page's free times are its
// owner's free time in the calendars they chose, within weekly hours
// (avail.go); a booking is an event in the owner's calendar with the
// booker as attendee. The booker's mail (confirmation with the event
// attached, reminders, changes) is written here and goes out through
// Hearth's mail settings as a queued job; the event is written as
// scheduling (sched.OriginDelivered) so Calendar does not send a second,
// generic invitation. What the owner later does to the event in Calendar
// is followed by a hook (hook.go): deleting it cancels the booking,
// moving it moves the booking. Appointments sends the booker's update.
// Calendar schedules only the additional guests.
//
// The public pages are server-rendered HTML (public.go) under /p/book and
// /p/poll: no sign-in, no web app, one small stylesheet and script.
package appointments

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
	"hearth/internal/mail"
	"hearth/internal/pim"
	"hearth/internal/talk"
	"hearth/internal/theming"
)

// Mailer sends mail (internal/mail; nil or disabled: mail off).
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
}

// Limiter is the one control on the public forms: how many submissions
// one link takes in a window (limit.go). Nil: no limit (tests).
type Limiter interface {
	Allow(ctx context.Context, key string) (bool, error)
}

// Deps is what the Service is built from.
type Deps struct {
	Pool   *pgxpool.Pool
	PIM    *pim.Service
	Mailer Mailer
	Notes  Notifier
	Jobs   Jobs
	Limit  Limiter
	// AddressLimit counts what visitors have mailed to one address
	// (AddressMails in AddressWindow). Nil: no limit (tests).
	AddressLimit Limiter
	Log          *slog.Logger
	// Origin is the public address (https://hearth.example.org).
	Origin string
	// MasterKey makes the secrets in bookers' links (bookingToken).
	MasterKey []byte
	// Look is the public pages' colours and name; nil: the default's.
	Look theming.Looks
	// Now is the clock (tests); nil: time.Now.
	Now func() time.Time
}

// Meetings manages the invitations attached to bookings. An installation
// with calls switched off can still cancel a previously saved meeting.
type Meetings interface {
	CallsOn() bool
	PlugNmeetConnectionID() string
	// PlugNmeetRecorder: organisers may allow recording in plugNmeet meetings.
	PlugNmeetRecorder() bool
	CreatePlugNmeetIn(ctx context.Context, q *store.Queries, owner int64, title string, start time.Time, end *time.Time, record bool) (talk.Meeting, error)
	CreateMeetingIn(ctx context.Context, q *store.Queries, owner int64, title string, start time.Time, end *time.Time) (talk.Meeting, error)
	// OpenDoorIn lets people come into the meeting without waiting.
	OpenDoorIn(ctx context.Context, q *store.Queries, owner int64, token string) error
	EndMeetingOf(ctx context.Context, owner int64, token string) error
	// MeetingDialIn is the line telling how to join by phone ("" with
	// no dial-in).
	MeetingDialIn(ctx context.Context, token string) string
}

// Service is the Appointments app.
type Service struct {
	look   theming.Looks
	pool   *pgxpool.Pool
	q      *store.Queries
	pim    *pim.Service
	mailer Mailer
	notes  Notifier
	jobs   Jobs
	limit  Limiter
	// addressLimit is per recipient over every page (limit.go).
	addressLimit Limiter
	log          *slog.Logger
	origin       string
	// linkKey signs the bookers' links, derived from the master key.
	linkKey []byte
	now     func() time.Time
	// meetings is set once at startup (SetMeetings).
	meetings Meetings
	// beforeEventDelete runs between a cancellation's read of the
	// calendar event and its delete; set by tests only, to land an edit
	// there.
	beforeEventDelete func()
}

// SetMeetings gives the Service Talk's meetings, for pages that make one
// per booking. Called once at start, before any request.
func (s *Service) SetMeetings(m Meetings) { s.meetings = m }

// TalkMeetingsOn is the booking capability. Messaging alone cannot
// provide a call, even when the owner can open Talk.
func (s *Service) TalkMeetingsOn() bool { return s.meetings != nil && s.meetings.CallsOn() }

// PlugNmeetOn is independent of Talk's LiveKit calls.
func (s *Service) PlugNmeetOn() bool {
	return s.meetings != nil && s.meetings.PlugNmeetConnectionID() != ""
}

// BigBlueButtonRecordingOn: a booking page may allow recording its
// BigBlueButton meetings.
func (s *Service) BigBlueButtonRecordingOn() bool {
	c, ok := s.meetings.(bookingRecorder)
	return ok && c.BigBlueButtonRecorder()
}

// PlugNmeetRecordingOn: a booking page may allow recording its plugNmeet meetings.
func (s *Service) PlugNmeetRecordingOn() bool {
	return s.PlugNmeetOn() && s.meetings.PlugNmeetRecorder()
}

// New makes the Service and hooks it into the calendar store. Call
// Register to give the scheduler its kinds.
func New(d Deps) *Service {
	m := hmac.New(sha256.New, d.MasterKey)
	m.Write([]byte("appointments-links"))
	s := &Service{pool: d.Pool, q: store.New(d.Pool), pim: d.PIM, mailer: d.Mailer, notes: d.Notes, jobs: d.Jobs, limit: d.Limit, addressLimit: d.AddressLimit,
		log: d.Log, origin: strings.TrimRight(d.Origin, "/"), linkKey: m.Sum(nil), look: d.Look, now: d.Now}
	if s.now == nil {
		s.now = time.Now
	}
	d.PIM.AddHook(s)
	d.PIM.SetBookingConnectionCheck(s.checkBookingConnection)
	return s
}

// Job kinds.
const (
	kindMail       = "appointments.mail"
	kindReminder   = "appointments.reminder"
	kindRepairMove = "appointments.repair_move"
)

// Register gives the scheduler this package's kinds.
func (s *Service) Register() {
	s.jobs.Register(jobs.Kind{Name: kindMail, Handler: s.sendQueued, MaxAttempts: jobs.MailAttempts, OnFail: s.mailFailed})
	s.jobs.Register(jobs.Kind{Name: kindReminder, Handler: s.remind, Timeout: time.Minute})
	s.jobs.Register(jobs.Kind{Name: kindRepairMove, Handler: s.repairMove, Timeout: 30 * time.Second, MaxAttempts: 5})
}

// Errors the screens show.
var (
	ErrNotFound           = fault.New(404, "not_found", "Not found")
	ErrSlotTaken          = fault.Conflict("slot_taken", "This time is no longer free")
	ErrBookingChanged     = fault.Conflict("booking_changed", "This booking changed. Open your booking link to see its current details.")
	ErrOver               = fault.Conflict("booking_over", "This booking is over")
	ErrUnavailable        = fault.Conflict("unavailable", "This page takes no bookings now")
	ErrMeetingUnavailable = fault.New(503, "meeting_unavailable", "The video meeting could not be arranged. Try again later.")
	ErrClosed             = fault.Conflict("poll_closed", "This poll is closed")
	ErrAddressBusy        = fault.New(429, "too_many", "This address has had too many booking mails today. Contact the organiser, or try again tomorrow")
	ErrBusy               = fault.New(429, "too_many", "Too many at once; try again in a few minutes")
	ErrSlugTaken          = fault.Conflict("slug_taken", "This address is taken")
	ErrBadEmail           = fault.Invalid("email", "Give a real email address")
	errNoWay              = fault.Invalid("how", "Choose how to meet")
)

// newToken is a secret for a link: 24 random bytes, and the SHA-256 the
// database keeps (a leaked table opens no booking).
func newToken() (token string, hash []byte) {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, tokenHash(token)
}

func tokenHash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// randomHex is n random bytes as hex (event UIDs, poll addresses).
func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// mailOn says whether mail can go out.
func (s *Service) mailOn() bool { return s.mailer != nil && s.mailer.Enabled() }

// queuedMail is a mail waiting in the scheduler, so a slow or failing
// mail server never holds up a booking, and is retried.
type queuedMail struct {
	Message mail.Message `json:"message"`
	// Cancellations and jobs already in the queue before this field
	// was added have no slot to check.
	Booking *mailSlot `json:"booking,omitempty"`
	// BookingID is the booking whose booker this mail is for, to tell its
	// owner when their address is refused (mailFailed); 0 for other mail.
	BookingID int64 `json:"bookingId,omitempty"`
}

// mailSlot identifies the reservation the letter describes. A calendar
// edit can change the end alone or move the event to another calendar.
type mailSlot struct {
	ID       int64     `json:"id"`
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	Reminder bool      `json:"reminder,omitempty"`
	// A move back to the same time still supersedes an earlier letter.
	// Jobs queued before the revision was added retain the slot check.
	Revision *int64 `json:"revision,omitempty"`
}

// queueMail sends a message by the scheduler, never to a placeholder.
func (s *Service) queueMail(ctx context.Context, q queuedMail) {
	if !s.mailOn() || mail.Placeholder(q.Message.To) {
		return
	}
	if _, err := s.jobs.Enqueue(ctx, kindMail, "", q, s.now()); err != nil {
		s.log.WarnContext(ctx, "appointment mail not queued", "err", err)
	}
}

func (s *Service) sendQueued(ctx context.Context, payload json.RawMessage) error {
	var q queuedMail
	if err := json.Unmarshal(payload, &q); err != nil {
		return jobs.Permanent(err)
	}
	if !s.mailOn() {
		return jobs.Permanent(mail.ErrOff)
	}
	if slot := q.Booking; slot != nil {
		// Check on every attempt, including retries after a mail outage.
		// Release the database connection before contacting the mailer.
		b, err := s.q.ApptBookingByID(ctx, slot.ID)
		if errors.Is(err, errNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if b.Status != "booked" || b.CalendarID == nil || b.Email != q.Message.To ||
			slot.Revision != nil && b.CalendarMoveRevision != *slot.Revision ||
			!b.StartsAt.Equal(slot.Start) || !b.EndsAt.Equal(slot.End) {
			return nil
		}
		now := s.now()
		if !b.EndsAt.After(now) || slot.Reminder && !b.StartsAt.After(now) {
			return nil
		}
		if b.Meeting != nil {
			// The organiser may have ended the meeting while this
			// letter was waiting for delivery. Keep the reservation.
			_, closed, err := s.bookingInvitation(ctx, s.q, b)
			if err != nil {
				return err
			}
			if closed {
				q.Message, err = s.closedMeetingMessage(ctx, b, q.Message, slot.Reminder)
				if err != nil {
					return err
				}
			}
		}
	}
	return s.mailer.Send(ctx, q.Message)
}

// mailFailed tells a booking's owner that the booker's address is refused
// for good: once a booking, however many mails it gets, and kept with the
// booking for the owner's list.
func (s *Service) mailFailed(ctx context.Context, payload json.RawMessage, err error) {
	var q queuedMail
	if !mail.IsRefused(err) || json.Unmarshal(payload, &q) != nil || q.BookingID == 0 {
		return
	}
	b, err := s.q.ApptMailRefused(ctx, q.BookingID)
	if errors.Is(err, errNoRows) {
		return // told already, or the booking is gone
	}
	if err != nil {
		s.log.WarnContext(ctx, "refused booking mail not kept", "booking", q.BookingID, "err", err)
		return
	}
	s.notify(ctx, b.OwnerID, mail.Undelivered(b.Email), linkBooking(b))
}

// notify tells the owner, in the one notification stream; link opens
// what it is about.
func (s *Service) notify(ctx context.Context, userID int64, subject, link string) {
	if s.notes == nil {
		return
	}
	announce, err := s.notes.Notify(ctx, nil, userID, "calendar", subject, link)
	if err != nil {
		s.log.WarnContext(ctx, "appointment notification not stored", "err", err)
		return
	}
	announce()
}

// tx runs fn in a transaction.
func (s *Service) tx(ctx context.Context, fn func(q *store.Queries) error) error {
	t, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = t.Rollback(ctx) }()
	if err := fn(s.q.WithTx(t)); err != nil {
		return err
	}
	return t.Commit(ctx)
}

// errNoRows is a statement that found nothing.
var errNoRows = pgx.ErrNoRows

func notFound(err error) error {
	if errors.Is(err, errNoRows) {
		return ErrNotFound
	}
	return err
}

// ownerName is how the owner is named to bookers.
func ownerName(u pim.User) string {
	if u.DisplayName != "" {
		return u.DisplayName
	}
	return u.Username
}
