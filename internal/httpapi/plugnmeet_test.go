package httpapi_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/config"
	"hearth/internal/db/store"
	"hearth/internal/plugnmeet"
)

const plugNmeetPath = "/api/v1/meetings/plugnmeet/hook"

func TestPlugNmeetOff(t *testing.T) {
	e := newEnv(t)
	if e.app.PlugNmeet != nil {
		t.Fatal("unconfigured provider is present")
	}
	c := e.client()
	c.extra = http.Header{"Hash-Token": {"not-configured"}}
	must(t, c.do("POST", plugNmeetPath, map[string]string{"event": "session_ended"}), http.StatusUnauthorized)
}

// TestPlugNmeetHook passes exact signed bytes through the real HTTP stack.
// The client never needs a Hearth session or an enabled Talk installation.
func TestPlugNmeetHook(t *testing.T) {
	cfg := config.PlugNmeet{URL: "https://meet.example.org", Key: "example", Secret: strings.Repeat("x", 32)}
	e := newEnv(t, func(c *config.Config) { c.PlugNmeet = cfg })
	if e.app.PlugNmeet == nil || e.app.Talk != nil {
		t.Fatal("wrong meeting service")
	}
	ctx := t.Context()
	owner := e.user("owner", false, "user")
	q := store.New(e.app.Pool)
	connection := e.app.PlugNmeet.ConnectionID()
	room, other := plugnmeet.NewRoomID(), plugnmeet.NewRoomID()
	for _, r := range []string{room, other} {
		if _, err := q.PlugnmeetBind(ctx, store.PlugnmeetBindParams{
			ConnectionID: connection, RoomID: r, OwnerID: owner.ID, Sid: "one", Policy: "meeting/20/false", ExpiresAt: time.Now().Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}
	sign := func(body []byte) string {
		sum := sha256.Sum256(body)
		token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"iss": cfg.Key, "exp": time.Now().Add(time.Minute).Unix(), "sha256": base64.StdEncoding.EncodeToString(sum[:]),
		})
		signed, err := token.SignedString([]byte(cfg.Secret))
		if err != nil {
			t.Fatal(err)
		}
		return signed
	}
	c := e.client()
	c.origin = ""
	send := func(status int, body []byte, headers http.Header) {
		t.Helper()
		c.extra = headers
		res := c.do(http.MethodPost, plugNmeetPath, body)
		if res.status != status || bytes.Contains(res.raw, []byte("sample-person")) || bytes.Contains(res.raw, []byte(cfg.Secret)) {
			t.Fatalf("notification status %d, want %d, or sensitive response", res.status, status)
		}
	}
	event := func(id, kind, r, sid string) []byte {
		return []byte(fmt.Sprintf(`{"id":%q, "event":%q, "room":{"room_id":%q,"sid":%q},"participant":{"name":"sample-person"}}`, id, kind, r, sid) + "\n")
	}
	end := event("end", "session_ended", room, "one")
	signed := sign(end)
	send(401, end, nil)
	send(401, end, http.Header{"Hash-Token": {signed, signed}})
	send(401, end, http.Header{"Hash-Token": {signed}, "Authorization": {"other"}})
	send(401, bytes.TrimSpace(end), http.Header{"Authorization": {signed}})
	send(413, bytes.Repeat([]byte(" "), 1<<20+1), http.Header{"Hash-Token": {signed}})
	send(415, end, http.Header{"Hash-Token": {signed}, "Content-Type": {"text/plain"}})
	for _, body := range [][]byte{
		event("media", "room_finished", room, "one"),
		event("create", "room_created", room, "new"),
		event("unknown", "session_ended", plugnmeet.NewRoomID(), "one"),
		event("late", "session_ended", room, "old"),
	} {
		send(204, body, http.Header{"Hash-Token": {sign(body)}})
	}
	count := func(want int) {
		t.Helper()
		var n int
		if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM plugnmeet_ends`).Scan(&n); err != nil || n != want {
			t.Fatalf("stored %d session ends, want %d: %v", n, want, err)
		}
	}
	count(0)
	send(204, end, http.Header{"Hash-Token": {signed}, "Authorization": {signed}, "Content-Type": {"application/webhook+json"}})
	count(1)
	for _, body := range [][]byte{
		end,
		event("end", "session_ended", other, "one"),
		event("another-id", "session_ended", room, "one"),
	} {
		send(204, body, http.Header{"Authorization": {sign(body)}, "Content-Type": {"application/json; charset=utf-8"}})
	}
	count(1)
	if _, err := e.app.Pool.Exec(ctx, `UPDATE plugnmeet_rooms SET expires_at = now() - interval '31 days' WHERE room_id=$1`, room); err != nil {
		t.Fatal(err)
	}
	if err := q.PlugnmeetForget(ctx); err != nil {
		t.Fatal(err)
	}
	count(0)
	// A redelivery cannot bring back a forgotten room.
	send(204, end, http.Header{"Hash-Token": {signed}})
	count(0)
}
