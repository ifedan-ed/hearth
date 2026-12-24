package jitsi

import (
	"context"
	"crypto/hmac"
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

// Service admits people to the configured server's rooms, for current
// Hearth invitations only.
type Service struct {
	client *Client
	q      *store.Queries
	now    func() time.Time
}

// Connect pairs the configured server with the invitations.
func Connect(c *Client, pool *pgxpool.Pool) *Service {
	return &Service{client: c, q: store.New(pool), now: time.Now}
}

// ConnectionID pins the server on an invitation (Client.ConnectionID).
func (s *Service) ConnectionID() string { return s.client.ConnectionID() }

// Origin is the server's HTTPS origin, for Administration.
func (s *Service) Origin() string { return s.client.Origin() }

// Public says whether the server is meet.jit.si (Client.Public).
func (s *Service) Public() bool { return s.client.Public() }

// Ping is the client's connection test (Client.Ping).
func (s *Service) Ping(ctx context.Context) error { return s.client.Ping(ctx) }

// Occurrence is the scheduler's current choice. Editing the schedule
// rotates RoomID while the public invitation keeps its address.
type Occurrence struct {
	RoomID, ConnectionID string
	OwnerID              int64
	ExpiresAt            time.Time
	Title                string
}

// Visit comes from the invitation and a verified account or guest
// session. An anonymous guest may share the organiser's name.
type Visit struct {
	Occurrence      Occurrence
	UserID, GuestID int64
	GuestName       string
}

// Authorize re-reads the live invitation, session and lobby decision.
type Authorize func(context.Context) (Visit, error)

// Join returns this visitor's way into the room: its address and, with
// token authentication, their own short-lived token, moderator only for
// the meeting's owner. Never persist or log the returned URL.
func (s *Service) Join(ctx context.Context, authorize Authorize) (string, error) {
	if authorize == nil {
		return "", fault.Forbidden
	}
	v, err := authorize(ctx)
	if err != nil {
		return "", err
	}
	o := v.Occurrence
	o.ExpiresAt = o.ExpiresAt.UTC().Truncate(time.Microsecond)
	if !validRoom(o.RoomID) || o.ConnectionID != s.ConnectionID() || o.OwnerID <= 0 ||
		!o.ExpiresAt.After(s.now()) || v.UserID < 0 || v.GuestID < 0 || (v.UserID == 0) == (v.GuestID == 0) {
		return "", fault.Forbidden
	}
	name, err := s.q.JitsiAdmission(ctx, store.JitsiAdmissionParams{
		RoomID: o.RoomID, ConnectionID: o.ConnectionID, OwnerID: o.OwnerID, Title: o.Title,
		ExpiresAt: o.ExpiresAt, Visitor: v.UserID, Guest: v.GuestID,
	})
	if db.NotFound(err) {
		return "", fault.Forbidden
	}
	if err != nil {
		return "", err
	}
	if v.GuestID != 0 && name != v.GuestName {
		return "", fault.Forbidden
	}
	name = strings.Join(strings.Fields(name), " ")
	if v.GuestID != 0 {
		name += " (guest)" // they chose it, and may have chosen somebody's
	}
	// Scope each participant id to the room and keep account numbers and
	// guest numbers apart. A server without tokens gets no id at all.
	user := "x"
	if s.client.Tokens() {
		mac := hmac.New(sha256.New, []byte(s.client.secret))
		fmt.Fprintf(mac, "participant/%s/%d/%d", o.RoomID, v.UserID, v.GuestID)
		user = hex.EncodeToString(mac.Sum(nil)[:16])
	}
	return s.client.JoinURL(o.RoomID, user, name, v.UserID == o.OwnerID, s.now())
}
