// Package pim holds calendars, address books and task lists: the store
// that CalDAV, CardDAV and the web app all read and write, so a change made
// in one is seen by the others at once.
//
// A collection is a calendar (events and tasks), an address book, or a
// subscription to a calendar elsewhere. Each holds resources as the text a
// client sent (iCalendar or vCard), checked on the way in and indexed by
// the few things the server searches by: UID, the time span a calendar
// object covers (every occurrence included), and the words search reads.
//
// Who may see what is decided here and nowhere else: the owner has
// everything; a share gives read or read and write to a person, a group or
// a team; a subscription is read-only for everyone (only its refresh
// writes). Other packages hook in after each change (scheduling, reminders,
// live updates) through Hook.
package pim

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Kinds of collection.
const (
	KindCalendar     = "calendar"
	KindAddressBook  = "addressbook"
	KindSubscription = "subscription"
)

// Access to a collection.
type Access int

const (
	// AccessNone: not visible.
	AccessNone Access = iota
	// AccessRead: read its resources.
	AccessRead
	// AccessWrite: also add, change and delete resources.
	AccessWrite
	// AccessOwner: also change, share and delete the collection.
	AccessOwner
)

// MaxObjectSize bounds one resource (a contact with a photo fits easily).
const MaxObjectSize = 10 << 20

// Refusals.
var (
	ErrNotFound     = fault.New(404, "not_found", "Not found")
	ErrForbidden    = fault.New(403, "no_permission", "You may not do that here")
	ErrExists       = fault.Conflict("exists", "Something with this name is already there")
	ErrPrecondition = fault.New(412, "precondition_failed", "It changed in the meantime; reload and try again")
	ErrUIDConflict  = fault.Conflict("uid_conflict", "Another item in this collection has the same UID")
	ErrTooLarge     = fault.New(413, "too_large", "This item is too large")
	ErrWrongKind    = fault.Invalid("wrong_kind", "This item does not belong in this kind of collection")
	ErrLastOne      = fault.Conflict("last_collection", "Keep at least one calendar and one address book")
	ErrBadZone      = fault.Invalid("timezone", "Unknown time zone")
)

// Invalid is a resource that is not valid iCalendar or vCard, or breaks a
// CalDAV or CardDAV rule (the DAV layer turns it into the precondition the
// RFC names).
type Invalid struct{ Reason string }

func (e *Invalid) Error() string { return "invalid: " + e.Reason }

// AsInvalid reports whether err is a refused resource.
func AsInvalid(err error) (*Invalid, bool) {
	var i *Invalid
	ok := errors.As(err, &i)
	return i, ok
}

// User is who is asking.
type User struct {
	ID       int64
	Username string
	// Email is their account's address (scheduling knows them by it).
	Email string
	// Mailbox is the address of their own Hearth Mail mailbox, when they
	// have one (mail_accounts.native), else empty. Scheduling knows them
	// by it too: invitations they organize carry it as ORGANIZER, so
	// answers by mail come back to the mailbox Hearth follows, and an
	// invitation sent to it is theirs. Filled by UserByID, LocalUser and
	// Addressed; a User built elsewhere has it empty until Addressed.
	Mailbox     string
	DisplayName string
	Guest       bool
	// Zone is their time zone, for floating times; nil is UTC.
	Zone *time.Location
	// zonePicked: they chose Zone, UTC included (PickedZone).
	zonePicked bool
}

// PickedZone is the time zone the person chose in Settings, or nil when
// they never did: a time is then said to them in the event's own zone.
func (u User) PickedZone() *time.Location {
	if u.zonePicked || u.Zone != time.UTC {
		return u.Zone
	}
	return nil
}

// Is says whether an address (mailto: or bare, any case) is the
// person's: their account's or their own mailbox's.
func (u User) Is(address string) bool {
	a := strings.TrimPrefix(FoldAddress(address), "mailto:")
	if a == "" {
		return false
	}
	return (u.Email != "" && a == FoldAddress(u.Email)) || (u.Mailbox != "" && a == FoldAddress(u.Mailbox))
}

// Organizes says whether an ORGANIZER or ATTENDEE value is the person: one
// of their addresses, or their principal's (some clients write that).
func (u User) Organizes(value string) bool {
	a := strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(value)), "mailto:"), "/")
	return a != "" && (u.Is(a) || a == strings.ToLower("/remote.php/dav/principals/users/"+u.Username))
}

// ServerSchedules says whether the server schedules for an ORGANIZER or
// ATTENDEE (SCHEDULE-AGENT absent or SERVER; CLIENT and NONE mean hands
// off).
func ServerSchedules(p *ical.Prop) bool {
	a := strings.ToUpper(p.Params.Get("SCHEDULE-AGENT"))
	return a == "" || a == "SERVER"
}

// OrganizerAddress is the address the person organizes events as: their
// own mailbox's when they have one (answers by mail then reach a mailbox
// Hearth follows, and the invitations go out from it), else their
// account's.
func (u User) OrganizerAddress() string {
	if u.Mailbox != "" {
		return u.Mailbox
	}
	return u.Email
}

// Collection is a calendar, address book or subscription as one user sees
// it (their own colour and name for a shared one).
type Collection struct {
	ID          int64    `json:"id"`
	OwnerID     int64    `json:"ownerId"`
	OwnerName   string   `json:"owner"`
	Kind        string   `json:"kind"`
	URI         string   `json:"uri"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Color       string   `json:"color"`
	Order       int32    `json:"order"`
	TimeZone    string   `json:"timeZone"`
	Components  []string `json:"components"`
	// Sections are a task list's sections in order (Tasks): an empty one
	// stays, and a task names its own (X-HEARTH-SECTION).
	Sections    []string   `json:"sections"`
	SyncToken   int64      `json:"syncToken"`
	Access      Access     `json:"-"`
	Writable    bool       `json:"writable"`
	Owned       bool       `json:"owned"`
	Hidden      bool       `json:"hidden"`
	SourceURL   string     `json:"sourceUrl,omitempty"` // a subscription's address, told to its owner only
	Refresh     int32      `json:"refreshSeconds,omitempty"`
	RefreshedAt *time.Time `json:"refreshedAt,omitempty"`
	RefreshErr  string     `json:"refreshError,omitempty"`
	Published   bool       `json:"published"`
	PublishTok  string     `json:"-"`
	UpdatedAt   time.Time  `json:"updatedAt"`
	// Own values, before a sharee's preferences replaced them.
	OwnName  string `json:"-"`
	OwnColor string `json:"-"`
	// seenIn is the time zone of the person it is seen as: what its
	// floating and all-day times are read in when it has none of its own.
	seenIn *time.Location
}

// Has says whether a calendar takes this component.
func (c Collection) Has(comp string) bool {
	if c.Kind == KindAddressBook {
		return comp == CompCard
	}
	for _, x := range c.Components {
		if x == comp {
			return true
		}
	}
	return false
}

// Object is one stored resource.
type Object struct {
	ID           int64
	CollectionID int64
	URI          string
	UID          string
	ETag         string
	Component    string
	Data         string
	Size         int32
	Modified     time.Time
	Created      time.Time
	Start, End   *time.Time
	Title        string
}

func objectOf(r store.PimObject) Object {
	return Object{ID: r.ID, CollectionID: r.CollectionID, URI: r.Uri, UID: r.Uid, ETag: r.Etag, Component: r.Component,
		Data: r.Data, Size: r.Size, Modified: r.ModifiedAt, Created: r.CreatedAt, Start: r.FirstStart, End: r.LastEnd, Title: r.Title}
}

// Change is what a Hook hears: a resource added, changed or deleted. Old
// is nil for an addition, New nil for a deletion.
type Change struct {
	Actor      User
	Collection Collection
	Old, New   *Object
	// Origin says who made it: "dav", "web", "import", "subscription",
	// "scheduling" (a hook's own writes, which it skips), "restore".
	Origin string
	// BookingMove marks a committed reservation or address-only move.
	// Hooks must not replay its slot.
	BookingMove bool
	// NoScheduleReply as in Put.
	NoScheduleReply bool
	// MailProgram as in Put.
	MailProgram bool
	// CollectionGone: the whole calendar was deleted, and Old was a booking
	// or a meeting of its owner's to come in it (cancelled.go). Old has no
	// Data when a booking had no event.
	CollectionGone bool
}

// Booking is a booking's row as this change found it. The database has
// taken a deleted calendar out of the row by the time the hooks read it.
func (c Change) Booking(b store.ApptBooking) store.ApptBooking {
	if c.CollectionGone && b.CalendarID == nil {
		b.CalendarID = &c.Collection.ID
	}
	return b
}

// OriginImport marks what a person brings in from a file (.ics or .vcf
// import). It schedules nothing either: a file of meetings is a record of
// them, not a request to send each attendee an invitation (or each
// organizer an answer) again. Reminders still follow it, from now on only.
const OriginImport = "import"

// OriginRestore marks calendars and contacts brought back from a backup
// (internal/backup): what they say happened long ago, so they schedule
// nothing either.
const OriginRestore = "restore"

// Silent says whether a change from origin is stored as it came and sends
// no scheduling message (invitation, answer, cancellation): copies,
// imports and restores. internal/pim/sched holds both its guard and its hook to it, so
// a new way to bring data in is made quiet in one place.
func Silent(origin string) bool {
	return origin == OriginImport || origin == OriginRestore
}

// Hook runs after a change is committed. Errors are logged, not returned:
// the change has happened.
type Hook interface {
	Changed(ctx context.Context, c Change)
}

// Guard runs before a calendar resource is stored and may change it or
// refuse it (scheduling uses it: an attendee may change only their own
// reply). data is the text about to be stored.
type Guard interface {
	BeforeStore(ctx context.Context, actor User, coll Collection, old *Object, data []byte, origin string) ([]byte, error)
}

// Publisher sends live updates (internal/events.Hub).
type Publisher interface {
	Publish(ctx context.Context, users []int64, sessions []string, typ string, data any) error
}

// Service is the store.
type Service struct {
	pool              *pgxpool.Pool
	q                 *store.Queries
	log               *slog.Logger
	hooks             []Hook
	guards            []Guard
	events            Publisher
	now               func() time.Time
	bookingConnection func(context.Context, *store.Queries, store.ApptBooking) error
}

// Deps is what the Service is built from.
type Deps struct {
	Pool   *pgxpool.Pool
	Log    *slog.Logger
	Events Publisher
	// Now is the clock (nil: time.Now). What a task does on a date (a
	// completed repeating task moves to its next occurrence after now)
	// reads it, so a test sets a fixed moment and never depends on the
	// day it runs.
	Now func() time.Time
}

// New makes the Service.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{pool: d.Pool, q: store.New(d.Pool), log: d.Log, events: d.Events, now: d.Now}
}

// AddHook adds a hook run after every change.
func (s *Service) AddHook(h Hook) { s.hooks = append(s.hooks, h) }

// AddGuard adds a check run before calendar resources are stored.
func (s *Service) AddGuard(g Guard) { s.guards = append(s.guards, g) }

// SetBookingConnectionCheck installs Appointments' check for a new
// time on an existing booking. It must use only the transaction passed
// in and local settings. It cannot call a provider or acquire an owner lock.
func (s *Service) SetBookingConnectionCheck(check func(context.Context, *store.Queries, store.ApptBooking) error) {
	s.bookingConnection = check
}

// etagOf is a resource's entity tag: its text's hash.
func etagOf(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:16])
}
