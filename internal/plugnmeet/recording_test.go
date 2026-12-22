package plugnmeet

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// keeperStub records what the job hands to Files.
type keeperStub struct{ saved, lost atomic.Int64 }

func (k *keeperStub) Save(_ context.Context, _ Kept, body io.Reader, _ int64) (int64, string, error) {
	io.Copy(io.Discard, body)
	k.saved.Add(1)
	return 1, "saved.mp4", nil
}

func (k *keeperStub) Lost(context.Context, Kept) { k.lost.Add(1) }

// TestPlugNmeetRecordingFound takes a recording only from a room this
// connection bound with recording allowed; a notification for any other
// room, or a repeat, adds nothing. A recording the provider keeps
// refusing is given up after its attempts and its owner told once.
func TestPlugNmeetRecordingFound(t *testing.T) {
	ctx := t.Context()
	pool := testenv.Postgres(t)
	var tokens atomic.Int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/recording/fetch":
			io.WriteString(w, `{"status":false,"msg":"no recording found","status_code":3}`)
		case "/auth/recording/getDownloadToken":
			tokens.Add(1)
			io.WriteString(w, `{"status":false,"msg":"file missing","status_code":"INTERNAL_SERVER_ERROR"}`)
		default:
			t.Error("unexpected provider endpoint", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "account", "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = srv.Client().Transport
	s := Connect(c, pool)
	var owner int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle)
		VALUES ('organiser','x',sha256('organiser')) RETURNING id`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	recorded, plain := NewRoomID(), NewRoomID()
	for room, policy := range map[string]string{recorded: "meeting/100/true", plain: "meeting/100/false"} {
		if _, err := s.q.PlugnmeetBind(ctx, store.PlugnmeetBindParams{ConnectionID: s.connection, RoomID: room, OwnerID: owner,
			Sid: "session", Policy: policy, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	for _, room := range []string{recorded, recorded, plain, NewRoomID()} {
		if err := s.found(ctx, room, "rec-"+room[:4], time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.found(ctx, recorded, "bad id", time.Now()); err == nil {
		t.Fatal("accepted an invalid recording id")
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM plugnmeet_recordings`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("%d recordings noted, want 1 (%v)", rows, err)
	}

	keep := &keeperStub{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for attempt := 1; attempt <= recordingAttempts; attempt++ {
		// A refusal is the provider's: logged and tried later, not a
		// failure of the job.
		if err := s.Recordings(ctx, keep, log); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE plugnmeet_recordings SET due_at = now() WHERE due_at IS NOT NULL`); err != nil {
			t.Fatal(err)
		}
	}
	var state string
	var due *time.Time
	if err := pool.QueryRow(ctx, `SELECT state, due_at FROM plugnmeet_recordings`).Scan(&state, &due); err != nil {
		t.Fatal(err)
	}
	if state != "failed" || due != nil || keep.lost.Load() != 1 || keep.saved.Load() != 0 || tokens.Load() != recordingAttempts {
		t.Fatalf("state %s, due %v, lost %d, saved %d, %d tries", state, due, keep.lost.Load(), keep.saved.Load(), tokens.Load())
	}
	if err := s.Recordings(ctx, keep, log); err != nil || tokens.Load() != recordingAttempts {
		t.Fatal("a recording given up was tried again", err)
	}
}

// TestRecordingList reads the provider's list as it sends it (its 64-bit
// numbers are JSON strings), and when each recording started.
func TestRecordingList(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"status":true,"msg":"success","status_code":"SUCCESS","result":{"total_recordings":"1","from":0,"limit":100,"order_by":"DESC",
			"recordings_list":[{"record_id":"86dd8387-8716-4eec-aea6-096a12320aef-1797966854465","room_id":"room","room_sid":"s","file_path":"node/x.mp4",
			"file_size":3.98,"creation_time":"1797966878","room_creation_time":"1797966836","metadata":{"title":"Review"}}]}}`)
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "account", "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = srv.Client().Transport
	list, err := c.recordings(t.Context(), []string{"room"})
	if err != nil || len(list) != 1 || list[0].Room != "room" || list[0].Created != 1797966878 {
		t.Fatal("the provider's list was not read", err, list)
	}
	ready := time.Unix(int64(list[0].Created), 0)
	if at := startedAt(list[0].ID, ready); at.UnixMilli() != 1797966854465 {
		t.Fatal("not the recording's start", at)
	}
	for _, id := range []string{"rec-1", "record", "rec-", "s-1597966854465", "s-1897966854465"} {
		if !startedAt(id, ready).Equal(ready) {
			t.Fatal("a start read from", id)
		}
	}
}

// TestRecordedTitle keeps the notice on screen in a room that allows
// recording, and only there.
func TestRecordedTitle(t *testing.T) {
	var title string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Metadata struct {
				Title string `json:"room_title"`
			} `json:"metadata"`
		}
		json.NewDecoder(r.Body).Decode(&b)
		title = b.Metadata.Title
		io.WriteString(w, `{"status":true}`)
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "account", "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = srv.Client().Transport
	for recorder, want := range map[bool]string{false: "Review", true: "May be recorded: Review"} {
		if err := c.Create(t.Context(), "room", "Review", Meeting, 10, recorder); err != nil || title != want {
			t.Fatalf("title %q, want %q (%v)", title, want, err)
		}
	}
}

// TestRecordingEvent reads the recording a signed notification names.
func TestRecordingEvent(t *testing.T) {
	c, err := New("https://meet.example.org", "key", "secret")
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"id":"ev","event":"recording_proceeded","room":{"room_id":"room","sid":"s"},"recording_info":{"record_id":"rec-1","file_path":"node/x.mp4","file_size":1.5}}`)
	e, err := c.VerifyEvent(http.Header{"Authorization": {signature(t, body, "key", "secret", time.Minute)}}, body)
	if err != nil || e.Kind != "recording_proceeded" || e.Recording.ID != "rec-1" || strings.Contains(e.Room.ID, "node") {
		t.Fatal("recording notification not read", err, e)
	}
}

// TestEventClock takes a notification from a provider whose clock is a
// little ahead, and refuses one well ahead or long expired.
func TestEventClock(t *testing.T) {
	c, err := New("https://meet.example.org", "key", "secret")
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"id":"ev","event":"session_ended","room":{"room_id":"room","sid":"s"}}`)
	sum := sha256.Sum256(body)
	for ahead, ok := range map[time.Duration]bool{0: true, 2 * time.Second: true, 5 * time.Minute: false, -5 * time.Minute: false} {
		at := time.Now().Add(ahead)
		raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"iss": "key", "iat": at.Unix(), "nbf": at.Unix(), "exp": at.Add(time.Minute).Unix(),
			"sha256": base64.StdEncoding.EncodeToString(sum[:]),
		}).SignedString([]byte("secret"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.VerifyEvent(http.Header{"Authorization": {raw}}, body); (err == nil) != ok {
			t.Errorf("clock ahead by %s: %v", ahead, err)
		}
	}
}

// TestCappedRecording fails a body that runs past its limit and passes
// one that ends on it.
func TestCappedRecording(t *testing.T) {
	read := func(body string) error {
		_, err := io.ReadAll(&capped{ReadCloser: io.NopCloser(strings.NewReader(body)), left: 4})
		return err
	}
	if err := read("four"); err != nil {
		t.Fatal(err)
	}
	if err := read("fives"); !errors.Is(err, errTooLarge) {
		t.Fatal("an oversized recording was accepted", err)
	}
}
