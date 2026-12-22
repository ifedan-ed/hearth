package plugnmeet

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Event identifies one provider notification. Consumers must deduplicate
// by ID and match both the room and session before changing meeting state.
// Only session_ended ends the session; room_finished is a media event.
type Event struct {
	ID   string `json:"id"`
	Kind string `json:"event"`
	Room struct {
		ID  string `json:"room_id"`
		SID string `json:"sid"`
	} `json:"room"`
	// Recording names a finished recording (recording_proceeded only).
	Recording struct {
		ID string `json:"record_id"`
	} `json:"recording_info"`
}

var errWebhook = fault.New(http.StatusUnauthorized, "plugnmeet_invalid_notification", "Invalid meeting notification")

// validID bounds identifiers before they can become database keys. The
// provider sends both UUIDs and prefixed media ids.
func validID(s string) bool {
	return len(s) > 0 && len(s) <= 256 && utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.IsSpace(r)
	}) < 0
}

// clockSkew is how far the provider's clock may be from this server's. A
// notification reaches us within a millisecond or two, so with none allowed
// a clock that little ahead gets some refused, and the provider does not
// send them again.
const clockSkew = 30 * time.Second

// VerifyEvent checks the JWT and its digest against the exact POST body.
// The provider sends the same raw token in both headers; proxies may
// forward only one. Never log the token or the unfiltered payload.
func (c *Client) VerifyEvent(headers http.Header, body []byte) (Event, error) {
	for _, name := range []string{"Authorization", "Hash-Token"} {
		values := headers.Values(name)
		if len(values) > 1 || (len(values) == 1 && (values[0] == "" || len(values[0]) > 8192)) {
			return Event{}, errWebhook
		}
	}
	token, alternate := headers.Get("Authorization"), headers.Get("Hash-Token")
	if token == "" {
		token = alternate
	}
	if token == "" || (alternate != "" && alternate != token) || len(body) > 1<<20 || !utf8.Valid(body) {
		return Event{}, errWebhook
	}
	var claims struct {
		jwt.RegisteredClaims
		Digest string `json:"sha256"`
	}
	t, err := jwt.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) {
		return []byte(c.secret), nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(c.key), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithLeeway(clockSkew))
	if err != nil || !t.Valid {
		return Event{}, errWebhook
	}
	sum := sha256.Sum256(body)
	got, err := base64.StdEncoding.DecodeString(claims.Digest)
	if err != nil || subtle.ConstantTimeCompare(got, sum[:]) != 1 {
		return Event{}, errWebhook
	}
	var event Event
	if json.Unmarshal(body, &event) != nil || !validID(event.ID) || !validID(event.Kind) || !validID(event.Room.ID) || !validID(event.Room.SID) {
		return Event{}, errWebhook
	}
	return event, nil
}

// Notify applies a verified session end once, and notes a finished
// recording for the recordings job (recording.go). Signed media,
// participant and artifact events are acknowledged without importing or
// storing them. A retry, an unknown room and a late end all disclose the
// same result.
func (s *Service) Notify(ctx context.Context, headers http.Header, body []byte) error {
	event, err := s.client.VerifyEvent(headers, body)
	if err != nil {
		return err
	}
	if event.Kind == "recording_proceeded" {
		return s.found(ctx, event.Room.ID, event.Recording.ID, time.Now())
	}
	if event.Kind != "session_ended" {
		return nil
	}
	_, err = s.q.PlugnmeetEnd(ctx, store.PlugnmeetEndParams{
		ConnectionID: s.connection, EventID: event.ID, RoomID: event.Room.ID, Sid: event.Room.SID,
	})
	return err
}
