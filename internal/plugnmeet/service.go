package plugnmeet

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Service binds provider sessions to invitations authorised by Hearth.
// It owns neither a calendar event nor a conversation.
type Service struct {
	client     *Client
	q          *store.Queries
	connection string
	// recorder: the provider has a recorder, so organisers may allow
	// recording (SetRecorder, recording.go).
	recorder bool
}

// Connect associates a configured server and API account with its own
// receipts. Rotating the secret within that account preserves the binding.
func Connect(c *Client, pool *pgxpool.Pool) *Service {
	sum := sha256.Sum256([]byte(c.origin + "\x00" + c.key))
	return &Service{client: c, q: store.New(pool), connection: hex.EncodeToString(sum[:])}
}

// ConnectionID is the non-secret identifier the scheduler pins when the
// organiser selects this provider. Changing servers never moves a meeting.
func (s *Service) ConnectionID() string { return s.connection }

// NewRoomID gives the scheduler an opaque id to persist once per occurrence
// revision, separate from the invitation token in the shared link.
func NewRoomID() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

// Occurrence is a scheduler's immutable choice. A changed time, owner or
// policy needs a new revision and room. Only one occurrence uses a room.
type Occurrence struct {
	RoomID, ConnectionID string
	OwnerID              int64
	ExpiresAt            time.Time
	Title                string
	Preset               Preset
	Limit                int
	Recorder             bool
	// MeetingID is the Hearth meeting the room is opened for, so a
	// recording finished after the room changed still finds it.
	MeetingID int64
}

// Visit is read by the invitation service from the current invitation
// and the visitor's verified session. Exactly one id is positive. Only
// a verified guest session supplies a name. Account names come from users.
type Visit struct {
	Occurrence      Occurrence
	UserID, GuestID int64
	GuestName       string
	DelegatedHosts  []int64
}

// Authorize checks the invitation, its selected provider, the organiser's
// rights and the visitor's access again each time. It must read server
// state, never bind a request body to Visit or cache the initial result.
type Authorize func(context.Context) (Visit, error)

// admission contains just the checked facts a join must hold throughout.
// If the identity or role changes, discard the in-flight provider token.
type admission struct {
	occurrence Occurrence
	user, name string
	host       bool
}

var errChanged = fault.Conflict("plugnmeet_changed", "The meeting changed. Join again")

// policy distinguishes incompatible room settings even if a scheduler
// accidentally reuses an id for a revision that changed them.
func (o Occurrence) policy() string { return fmt.Sprintf("%s/%d/%t", o.Preset, o.Limit, o.Recorder) }

// admit checks account state and derives the role. A guest with the
// organiser's numeric id or display name is still a guest. Participant
// identifiers are scoped to one room and do not reveal account numbers.
func (s *Service) admit(ctx context.Context, authorize Authorize) (admission, store.PlugnmeetAdmissionRow, error) {
	var a admission
	var row store.PlugnmeetAdmissionRow
	if authorize == nil {
		return a, row, fault.Forbidden
	}
	v, err := authorize(ctx)
	if err != nil {
		return a, row, err
	}
	o := v.Occurrence
	o.ExpiresAt = o.ExpiresAt.UTC().Truncate(time.Microsecond)
	if len(o.RoomID) != 32 || o.ConnectionID != s.connection || o.OwnerID <= 0 ||
		v.UserID < 0 || v.GuestID < 0 || (v.UserID == 0) == (v.GuestID == 0) ||
		!o.ExpiresAt.After(time.Now()) {
		return a, row, fault.Forbidden
	}
	if _, err := hex.DecodeString(o.RoomID); err != nil {
		return a, row, fault.Forbidden
	}
	if err := checkRoom(o.RoomID, o.Title, o.Preset, o.Limit, o.Recorder); err != nil {
		return a, row, err
	}
	row, err = s.q.PlugnmeetAdmission(ctx, store.PlugnmeetAdmissionParams{
		RoomID: o.RoomID, OwnerID: o.OwnerID, Visitor: v.UserID, ConnectionID: s.connection,
		ExpiresAt: o.ExpiresAt, Policy: o.policy(),
	})
	if db.NotFound(err) {
		return a, row, fault.Forbidden
	}
	if err != nil {
		return a, row, err
	}
	a.occurrence = o
	a.name = row.AccountName
	if v.GuestID != 0 {
		a.name = strings.Join(strings.Fields(v.GuestName), " ")
		if a.name != "" {
			a.name += " (guest)" // they chose it, and may have chosen somebody's
		}
	}
	if strings.TrimSpace(a.name) == "" || utf8.RuneCountInString(a.name) > 128 {
		return a, row, fault.Forbidden
	}
	a.host = v.UserID != 0 && row.Member && (o.OwnerID == v.UserID || slices.Contains(v.DelegatedHosts, v.UserID))
	mac := hmac.New(sha256.New, []byte(s.client.secret))
	fmt.Fprintf(mac, "participant/%s/%d/%d", o.RoomID, v.UserID, v.GuestID)
	a.user = hex.EncodeToString(mac.Sum(nil)[:16])
	return a, row, nil
}

// Join opens one session on demand. A signed callback can close only
// the sid read from getActiveRoomInfo. Neither a room_created callback
// nor a supplied id can create a binding. Only room preparation is
// shared, never the invitation check or a participant's private URL.
func (s *Service) Join(ctx context.Context, authorize Authorize) (url string, err error) {
	// Shorter than the reservation's two-minute lease, including all
	// provider calls, retries and authorisation checks.
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	first, prior, err := s.admit(ctx, authorize)
	if err != nil {
		return "", err
	}
	o := first.occurrence
	r, err := s.reserve(ctx, o, prior)
	if err != nil {
		return "", err
	}
	defer func() {
		if url == "" {
			if cleanupErr := s.aborted(ctx, r); cleanupErr != nil {
				err = errors.Join(err, cleanupErr)
			}
		}
	}()
	if err := s.prepare(ctx, o, prior, r); err != nil {
		return "", err
	}
	open, err := s.q.PlugnmeetStillOpening(ctx, store.PlugnmeetStillOpeningParams{
		RoomID: o.RoomID, ConnectionID: s.connection, Generation: r.generation,
	})
	if err != nil {
		return "", err
	}
	if !open {
		return "", errChanged
	}
	sid, err := s.client.sessionID(ctx, o.RoomID)
	if err != nil {
		return "", err
	}
	r.sid = sid
	if prior.PreviousSid != sid {
		_, err = s.q.PlugnmeetBind(ctx, store.PlugnmeetBindParams{
			ConnectionID: s.connection, OwnerID: o.OwnerID, RoomID: o.RoomID, ExpiresAt: o.ExpiresAt,
			Policy: o.policy(), PreviousSid: prior.PreviousSid, Sid: sid, MeetingID: meetingRef(o.MeetingID),
		})
		if db.NotFound(err) {
			return "", errChanged
		}
		if err != nil {
			return "", err
		}
	}

	// Do not issue a token if access changed during room setup. Discard
	// it if anything changed while the provider was issuing it.
	check := func() error {
		now, row, err := s.admit(ctx, authorize)
		if err != nil {
			return err
		}
		if now != first || row.PreviousSid != sid || row.Ended {
			return errChanged
		}
		return nil
	}
	if err := check(); err != nil {
		return "", err
	}
	link, err := s.client.joinURL(ctx, o.RoomID, first.user, first.name, first.host)
	if err != nil {
		return "", err
	}
	// getJoinToken addresses a room, not a sid. A session could have
	// ended and a new one started while the token was being minted.
	current, err := s.client.sessionID(ctx, o.RoomID)
	if err != nil {
		return "", err
	}
	if current != sid {
		return "", errChanged
	}
	if err := check(); err != nil {
		return "", err
	}
	if err := s.issued(ctx, r); err != nil {
		return "", err
	}
	return link, nil
}

// TellHost shows the moderators in an occurrence's room a notice. Without
// a session known to be open there is nobody to tell, and the provider is
// not asked.
func (s *Service) TellHost(ctx context.Context, o Occurrence, text string) error {
	row, err := s.q.PlugnmeetAdmission(ctx, store.PlugnmeetAdmissionParams{
		RoomID: o.RoomID, OwnerID: o.OwnerID, ConnectionID: s.connection,
		ExpiresAt: o.ExpiresAt.UTC().Truncate(time.Microsecond), Policy: o.policy(),
	})
	if err != nil || row.PreviousSid == "" || row.Ended {
		if db.NotFound(err) {
			return nil
		}
		return err
	}
	return s.client.tellModerators(ctx, o.RoomID, text)
}

// Ping is the client's connection test (Client.Ping).
func (s *Service) Ping(ctx context.Context) error { return s.client.Ping(ctx) }

// Origin is the configured server's HTTPS origin, for Administration.
func (s *Service) Origin() string { return s.client.Origin() }

// meetingRef is a meeting id for the room's row (nil: none given).
func meetingRef(id int64) *int64 {
	if id <= 0 {
		return nil
	}
	return &id
}
