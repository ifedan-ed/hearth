package plugnmeet

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
