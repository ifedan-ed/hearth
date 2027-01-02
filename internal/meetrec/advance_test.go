package meetrec

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// stuck is a meeting server whose recording is there to take and not to
// remove.
type stuck struct{}

func (stuck) Look(context.Context) error { return nil }
func (stuck) Open(context.Context, string, string) (io.ReadCloser, int64, error) {
	return io.NopCloser(strings.NewReader("video")), 5, nil
}
func (stuck) Delete(context.Context, string, string) error { return errors.New("away") }

// kept is a person's Files: how often a recording was saved, or lost.
type kept struct{ saved, lost int }

func (k *kept) Save(context.Context, Kept, io.Reader, int64) (int64, string, error) {
	k.saved++
	return 1, "a.mp4", nil
}
func (k *kept) Lost(context.Context, Kept) { k.lost++ }

// A recording saved on the last try, which its server then does not
// remove, is not lost: its removal is tried again.
func TestSavedOnTheLastTry(t *testing.T) {
	pool := testenv.Postgres(t)
	if _, err := pool.Exec(t.Context(), `WITH u AS (INSERT INTO users (username, display_name, password_hash, webauthn_handle) VALUES ('ada', 'Ada', 'x', sha256('ada')) RETURNING id)
		INSERT INTO plugnmeet_recordings (connection_id, record_id, room_id, owner_id, title, recorded_at, attempts) SELECT 'c', 'r', 'room', id, 'Team', now(), $1 FROM u`, Attempts-1); err != nil {
		t.Fatal(err)
	}
	k := &kept{}
	if err := (Job{Q: store.New(pool), Connection: "c", Name: "test", Source: stuck{}, Keep: k, Log: slog.New(slog.DiscardHandler)}).Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	var state string
	var again bool
	if err := pool.QueryRow(t.Context(), `SELECT state, due_at IS NOT NULL FROM plugnmeet_recordings`).Scan(&state, &again); err != nil {
		t.Fatal(err)
	}
	if k.saved != 1 || k.lost != 0 || state != "saved" || !again {
		t.Fatalf("saved %d times, told lost %d times, %s, tried again %v", k.saved, k.lost, state, again)
	}
}
