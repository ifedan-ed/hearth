package bigbluebutton

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Service opens a provider session only for a current Hearth invitation.
// The pool commits each short reservation before any provider I/O.
type Service struct {
	client *Client
	q      *store.Queries
}

// Connect pairs a configured server with its durable reservations.
func Connect(c *Client, pool *pgxpool.Pool) *Service {
	return &Service{client: c, q: store.New(pool)}
}

// ConnectionID pins the server on the invitation. A replacement secret
// for that same server must still allow the old rooms to be closed.
func (s *Service) ConnectionID() string { return s.client.ConnectionID() }

// NewRoomID gives each revision its own provider room, which says nothing
// of the invitation.
func NewRoomID() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

// Occurrence is the scheduler's current choice. Editing the schedule
// rotates RoomID while the public invitation retains its address.
type Occurrence struct {
	RoomID, ConnectionID string
	OwnerID              int64
	ExpiresAt            time.Time
	Title                string
	Limit                int
	// Longest is how long the organiser's meetings may last (0: no limit):
	// the server ends the meeting then, if ExpiresAt has not come.
	Longest time.Duration
	// Leave is the meeting's own page at Hearth, where people are sent when
	// they leave. It holds the invitation, which everyone in the meeting
	// came by; the administrator's own server learns it too.
	Leave string
	// Recorder: moderators may record the meeting.
	Recorder bool
}

// Visit comes from the invitation and a verified account or guest
// session. An anonymous guest may share the organiser's name or number.
type Visit struct {
	Occurrence      Occurrence
	UserID, GuestID int64
	GuestName       string
}

// Authorize re-reads the live invitation, session and lobby decision
// each time. It must not reuse an earlier decision or trust a form.
type Authorize func(context.Context) (Visit, error)

// admission holds the facts which must survive both network round trips.
type admission struct {
	occurrence Occurrence
	user, name string
	host       bool
}

var errChanged = fault.Conflict("bigbluebutton_changed", "The meeting changed. Join again")

func (s *Service) admit(ctx context.Context, authorize Authorize) (admission, error) {
	if authorize == nil {
		return admission{}, fault.Forbidden
	}
	v, err := authorize(ctx)
	if err != nil {
		return admission{}, err
	}
	o := v.Occurrence
	o.ExpiresAt = o.ExpiresAt.UTC().Truncate(time.Microsecond)
	if len(o.RoomID) != 32 || strings.ToLower(o.RoomID) != o.RoomID || o.ConnectionID != s.ConnectionID() ||
		o.OwnerID <= 0 || !o.ExpiresAt.After(time.Now()) || o.Limit < 1 || o.Limit > 1<<31-1 ||
		v.UserID < 0 || v.GuestID < 0 || (v.UserID == 0) == (v.GuestID == 0) {
		return admission{}, fault.Forbidden
	}
	if _, err := hex.DecodeString(o.RoomID); err != nil {
		return admission{}, fault.Forbidden
	}
	name, err := s.q.BigBlueButtonAdmission(ctx, store.BigBlueButtonAdmissionParams{
		RoomID: o.RoomID, ConnectionID: o.ConnectionID, OwnerID: o.OwnerID, Title: o.Title,
		ExpiresAt: o.ExpiresAt, Visitor: v.UserID, Guest: v.GuestID,
	})
	if db.NotFound(err) {
		return admission{}, fault.Forbidden
	}
	if err != nil {
		return admission{}, err
	}
	if v.GuestID != 0 && name != v.GuestName {
		return admission{}, fault.Forbidden
	}
	name = strings.Join(strings.Fields(name), " ")
	if v.GuestID != 0 {
		name += " (guest)" // they chose it, and may have chosen somebody's
	}
	if !label(name, 255) {
		return admission{}, fault.Forbidden
	}
	// Scope each participant id to the room and keep account numbers and
	// guest numbers in separate namespaces. Only the active owner moderates.
	mac := hmac.New(sha256.New, []byte(s.client.secret))
	fmt.Fprintf(mac, "participant/%s/%d/%d", o.RoomID, v.UserID, v.GuestID)
	return admission{occurrence: o, user: hex.EncodeToString(mac.Sum(nil)[:16]),
		name: name, host: v.UserID == o.OwnerID}, nil
}

// lookup checks both parts of the provider identity. A meeting ID alone
// may refer to a different incarnation after the provider has restarted.
func (s *Service) lookup(ctx context.Context, room, id string, created int64) (Session, bool, error) {
	session, exists, err := s.client.Lookup(ctx, room)
	if exists && (session.ID != id || session.CreateTime != created) {
		return Session{}, false, errChanged
	}
	return session, exists, err
}

// prepare reserves before even looking up the room. When a prior session
// is explicitly absent, replace its long expiry with an opening lease
// first. A crash during a replacement create is then recoverable too.
func (s *Service) prepare(ctx context.Context, o Occurrence) (Session, int64, error) {
	r, err := s.q.BigBlueButtonReserve(ctx, store.BigBlueButtonReserveParams{
		RoomID: o.RoomID, ConnectionID: o.ConnectionID, OwnerID: o.OwnerID,
		ExpiresAt: o.ExpiresAt, ParticipantLimit: int32(o.Limit), Recording: o.Recorder,
	})
	if db.NotFound(err) {
		return Session{}, 0, errChanged
	}
	if err != nil {
		return Session{}, 0, err
	}
	if r.SessionID != "" {
		session, exists, err := s.lookup(ctx, o.RoomID, r.SessionID, r.CreateTime)
		if err != nil || exists {
			return session, r.Generation, err
		}
		r.Generation, err = s.q.BigBlueButtonReopen(ctx, store.BigBlueButtonReopenParams{
			RoomID: o.RoomID, ConnectionID: o.ConnectionID, Generation: r.Generation,
			SessionID: r.SessionID, CreateTime: r.CreateTime, ExpiresAt: o.ExpiresAt,
		})
		if db.NotFound(err) {
			return Session{}, 0, errChanged
		}
		if err != nil {
			return Session{}, 0, err
		}
	}
	session, err := s.client.EnsureRoom(ctx, o.RoomID, o.Title, o.Leave, o.Limit, o.Recorder, o.ExpiresAt, o.Longest)
	if err != nil {
		return Session{}, 0, err
	}
	n, err := s.q.BigBlueButtonBind(ctx, store.BigBlueButtonBindParams{
		RoomID: o.RoomID, ConnectionID: o.ConnectionID, Generation: r.Generation,
		SessionID: session.ID, CreateTime: session.CreateTime,
	})
	if err == nil && n != 1 {
		return Session{}, 0, errChanged
	}
	return session, r.Generation, err
}

// Join returns only this visitor's browser URL. Room setup can be shared,
// but both authorisation and the exchange for a temporary session are
// personal. Never persist or log the returned URL.
func (s *Service) Join(ctx context.Context, authorize Authorize) (string, error) {
	// Shorter than the two-minute opening lease, even with a lost reply.
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	first, err := s.admit(ctx, authorize)
	if err != nil {
		return "", err
	}
	o := first.occurrence
	ctx, expire := context.WithDeadline(ctx, o.ExpiresAt)
	defer expire()
	session, generation, err := s.prepare(ctx, o)
	if err != nil {
		return "", err
	}
	check := func() error {
		current, err := s.admit(ctx, authorize)
		if err == nil && current != first {
			return errChanged
		}
		return err
	}
	if err := check(); err != nil {
		return "", err
	}
	link, err := s.client.JoinURL(ctx, session, first.user, first.name, first.host)
	if err != nil {
		return "", err
	}
	if _, exists, err := s.lookup(ctx, o.RoomID, session.ID, session.CreateTime); err != nil {
		return "", err
	} else if !exists {
		return "", errChanged
	}
	if err := check(); err != nil {
		return "", err
	}
	n, err := s.q.BigBlueButtonIssued(ctx, store.BigBlueButtonIssuedParams{
		RoomID: o.RoomID, ConnectionID: o.ConnectionID, Generation: generation,
		SessionID: session.ID, CreateTime: session.CreateTime, ExpiresAt: o.ExpiresAt,
	})
	if err != nil {
		return "", err
	}
	if n != 1 {
		return "", errChanged
	}
	return link, nil
}

// Balanced says whether several servers are listed (Client.SetJoinHosts).
func (s *Service) Balanced() bool { return len(s.client.joinHosts) != 0 }

// Check is the client's connection test (Client.Check).
func (s *Service) Check(ctx context.Context) (Checked, error) { return s.client.Check(ctx) }

// Origin is the configured server's HTTPS origin, for Administration.
func (s *Service) Origin() string { return s.client.Origin() }
