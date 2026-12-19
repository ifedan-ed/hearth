package plugnmeet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/testenv"
)

// Keep the remote room independent of the database. A provider request
// may finish while another instance changes or deletes the invitation.
type cleanupWorld struct {
	pool     *pgxpool.Pool
	s        *Service
	meeting  int64
	token    string
	o        Occurrence
	rooms    sync.Map
	requests atomic.Int64
	creates  atomic.Int64
	tokens   atomic.Int64
	ends     atomic.Int64
	refuse   atomic.Bool
}

func newCleanupWorld(t *testing.T, before func(string)) *cleanupWorld {
	t.Helper()
	ctx := t.Context()
	w := &cleanupWorld{pool: testenv.Postgres(t)}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		w.requests.Add(1)
		var body struct {
			Room string `json:"room_id"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || len(body.Room) != 32 || req.Header.Get("API-KEY") != "account" {
			t.Error("unexpected provider account or room")
			out.WriteHeader(http.StatusBadRequest)
			return
		}
		action := strings.TrimPrefix(req.URL.Path, "/auth/room/")
		if before != nil {
			before(action)
		}
		sid, active := w.rooms.Load(body.Room)
		switch action {
		case "isRoomActive":
			fmt.Fprintf(out, `{"status":true,"is_active":%t}`, active)
		case "create":
			w.rooms.Store(body.Room, fmt.Sprintf("session-%d", w.creates.Add(1)))
			io.WriteString(out, `{"status":true}`)
		case "getActiveRoomInfo":
			fmt.Fprintf(out, `{"status":true,"room":{"room_info":{"room_id":%q,"sid":%q,"is_running":1}}}`, body.Room, sid)
		case "getJoinToken":
			w.tokens.Add(1)
			io.WriteString(out, `{"status":true,"token":"single-use"}`)
		case "endRoom":
			if w.refuse.Load() {
				out.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.ends.Add(1)
			w.rooms.Delete(body.Room)
			io.WriteString(out, `{"status":true}`)
		default:
			t.Error("unexpected provider action")
			out.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "account", "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = srv.Client().Transport
	w.s = Connect(c, w.pool)
	w.o = Occurrence{ConnectionID: w.s.ConnectionID(), RoomID: NewRoomID(), Title: "Consultation",
		Preset: Meeting, Limit: 5, ExpiresAt: time.Now().Add(2 * time.Hour).Truncate(time.Microsecond)}
	if err := w.pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle)
		VALUES ('organiser','x',sha256('organiser')) RETURNING id`).Scan(&w.o.OwnerID); err != nil {
		t.Fatal(err)
	}
	room, err := w.s.q.TalkCreateMeetingRoom(ctx, store.TalkCreateMeetingRoomParams{Name: w.o.Title, CreatedBy: &w.o.OwnerID})
	if err != nil {
		t.Fatal(err)
	}
	end := w.o.ExpiresAt.Add(-time.Hour)
	meeting, err := w.s.q.TalkCreateMeeting(ctx, store.TalkCreateMeetingParams{
		Token: NewRoomID()[:22], RoomID: &room, OwnerID: w.o.OwnerID, Title: w.o.Title,
		StartsAt: time.Now(), EndsAt: &end, ExpiresAt: &w.o.ExpiresAt,
		PlugnmeetConnectionID: &w.o.ConnectionID, PlugnmeetRoomID: &w.o.RoomID,
	})
	if err != nil {
		t.Fatal(err)
	}
	w.meeting, w.token = meeting.ID, meeting.Token
	return w
}

func grantOccurrence(o Occurrence) Authorize {
	return func(context.Context) (Visit, error) { return Visit{Occurrence: o, UserID: o.OwnerID}, nil }
}

func (w *cleanupWorld) join(t *testing.T, o Occurrence) {
	t.Helper()
	if link, err := w.s.Join(t.Context(), grantOccurrence(o)); err != nil || link == "" {
		t.Fatal("join failed", err)
	}
}

func (w *cleanupWorld) active(id string) bool {
	_, ok := w.rooms.Load(id)
	return ok
}

// Advance only an outstanding lease. A forgotten task must fail the test.
func (w *cleanupWorld) due(t *testing.T, room string) {
	t.Helper()
	tag, err := w.pool.Exec(t.Context(), `UPDATE plugnmeet_cleanup SET due_at = now(), verify_after = now()
		WHERE room_id = $1 AND due_at IS NOT NULL`, room)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatal("cleanup not scheduled", err)
	}
}

func TestPlugNmeetCleanupRescheduleAndRetry(t *testing.T) {
	ctx := t.Context()
	w := newCleanupWorld(t, nil)
	w.join(t, w.o)
	current, err := w.s.q.TalkMeetingByToken(ctx, w.token)
	if err != nil {
		t.Fatal(err)
	}
	unchanged := store.TalkScheduleMeetingParams{
		Title: current.Title, StartsAt: current.StartsAt, EndsAt: current.EndsAt, Invitees: current.Invitees,
		NextRoomID: NewRoomID(), Grace: time.Hour.Seconds(), Token: current.Token, OwnerID: current.OwnerID,
	}
	next := w.o
	next.RoomID = NewRoomID()
	next.ExpiresAt = next.ExpiresAt.Add(time.Hour)
	move := unchanged
	end := next.ExpiresAt.Add(-time.Hour)
	move.StartsAt, move.EndsAt, move.NextRoomID = current.StartsAt.Add(time.Hour), &end, next.RoomID
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := store.New(tx).TalkScheduleMeeting(ctx, move); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	before := w.requests.Load()
	if _, err := w.s.q.TalkScheduleMeeting(ctx, unchanged); err != nil {
		t.Fatal(err)
	}
	if err := w.s.Cleanup(ctx); err != nil || w.requests.Load() != before {
		t.Fatal("rollback or unchanged room retired a live invitation", err)
	}
	moved, err := w.s.q.TalkScheduleMeeting(ctx, move)
	if err != nil || moved.PlugnmeetRoomID == nil || *moved.PlugnmeetRoomID != next.RoomID ||
		moved.ExpiresAt == nil || !moved.ExpiresAt.Equal(next.ExpiresAt) {
		t.Fatal("reschedule did not rotate the provider room", err)
	}
	if link, err := w.s.Join(ctx, grantOccurrence(w.o)); link != "" || !errors.Is(err, errChanged) || w.requests.Load() != before {
		t.Fatal("old occurrence reached the provider after reschedule", err)
	}
	w.join(t, next)
	foreign, err := New(w.s.client.origin, "another-account", "another-secret")
	if err != nil {
		t.Fatal(err)
	}
	foreign.http.Transport = w.s.client.http.Transport
	before = w.requests.Load()
	if err := Connect(foreign, w.pool).Cleanup(ctx); err != nil || w.requests.Load() != before {
		t.Fatal("sent a room to a different account", err)
	}
	w.refuse.Store(true)
	if err := w.s.Cleanup(ctx); err == nil || !w.active(w.o.RoomID) {
		t.Fatal("lost the provider failure")
	}
	before = w.requests.Load()
	if err := w.s.Cleanup(ctx); err != nil || w.requests.Load() != before {
		t.Fatal("retried a failed room before the lease expired", err)
	}
	w.refuse.Store(false)
	w.due(t, w.o.RoomID)
	// Another process can recover a failed worker's lease. Racing
	// workers should send just one end, for the previous revision only.
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if err := Connect(w.s.client, w.pool).Cleanup(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if w.ends.Load() != 1 || w.active(w.o.RoomID) || !w.active(next.RoomID) {
		t.Fatal("wrong room closed or duplicate end")
	}
	last := next
	last.RoomID, last.ExpiresAt = NewRoomID(), next.ExpiresAt.Add(-30*time.Minute)
	until, err := w.s.q.TalkMeetingUntil(ctx, store.TalkMeetingUntilParams{
		UntilAt: &last.ExpiresAt, NextRoomID: last.RoomID, Grace: time.Hour.Seconds(), Token: w.token, OwnerID: w.o.OwnerID,
	})
	if err != nil || until.PlugnmeetRoomID == nil || *until.PlugnmeetRoomID != last.RoomID {
		t.Fatal("changing the explicit expiry reused the provider room", err)
	}
	w.join(t, last)
	if err := w.s.Cleanup(ctx); err != nil || w.active(next.RoomID) || !w.active(last.RoomID) {
		t.Fatal("expiry change did not isolate the new room", err)
	}
	if _, err := w.s.q.TalkEndMeeting(ctx, w.meeting); err != nil {
		t.Fatal(err)
	}
	if err := w.s.Cleanup(ctx); err != nil || w.ends.Load() != 3 || w.active(last.RoomID) {
		t.Fatal("ending the meeting did not close the new revision", err)
	}
}

func TestPlugNmeetCleanupDuringJoin(t *testing.T) {
	for _, tc := range []struct {
		name, block string
		disconnect  bool
	}{
		{"late creation", "create", false},
		{"interrupted creation", "create", true},
		{"late token", "getJoinToken", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			started, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			w := newCleanupWorld(t, func(action string) {
				if action == tc.block {
					close(started)
					<-resume
				}
			})
			defer release()
			request, disconnect := context.WithCancel(ctx)
			defer disconnect()
			finished := make(chan error, 1)
			go func() {
				link, err := w.s.Join(request, grantOccurrence(w.o))
				if link != "" {
					t.Error("redirected after cancellation")
				}
				finished <- err
			}()
			select {
			case <-started:
			case err := <-finished:
				t.Fatalf("join did not reach %s: %v", tc.block, err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			// Neither the Talk row nor the reservation may be held across
			// the network call. The provider has not replied yet.
			if tc.block == "create" {
				if _, err := w.pool.Exec(ctx, "DELETE FROM talk_meetings WHERE id=$1", w.meeting); err != nil {
					t.Fatal(err)
				}
				if tc.disconnect {
					disconnect()
					if err := <-finished; !errors.Is(err, context.Canceled) {
						t.Fatalf("interrupted join: %v", err)
					}
				}
				if err := w.s.Cleanup(ctx); err != nil || w.ends.Load() != 0 {
					t.Fatal("expected an inactive room", err)
				}
			} else if _, err := w.s.q.TalkEndMeeting(ctx, w.meeting); err != nil {
				t.Fatal(err)
			}
			release()
			if tc.disconnect {
				// The provider still finishes creation after the HTTP client
				// has gone. Only the durable verification can catch this.
				for !w.active(w.o.RoomID) {
					select {
					case <-ctx.Done():
						t.Fatal("provider did not finish creating the room")
					case <-time.After(5 * time.Millisecond):
					}
				}
				w.due(t, w.o.RoomID)
			} else if err := <-finished; !errors.Is(err, errChanged) {
				t.Fatal("cancelled join completed", err)
			}
			if !w.active(w.o.RoomID) || (tc.block == "create" && w.tokens.Load() != 0) || (tc.block == "getJoinToken" && w.tokens.Load() != 1) {
				t.Fatal("unexpected provider state after cancellation")
			}
			if err := Connect(w.s.client, w.pool).Cleanup(ctx); err != nil || w.active(w.o.RoomID) || w.ends.Load() != 1 {
				t.Fatal("late provider room survived cancellation", err)
			}
		})
	}
}

func TestPlugNmeetCleanupAbandonedJoin(t *testing.T) {
	ctx := t.Context()
	w := newCleanupWorld(t, nil)
	denyAfterSetup := func() {
		t.Helper()
		checks := 0
		link, err := w.s.Join(ctx, func(ctx context.Context) (Visit, error) {
			checks++
			if checks > 1 {
				return Visit{}, fault.Forbidden
			}
			return grantOccurrence(w.o)(ctx)
		})
		if link != "" || !errors.Is(err, fault.Forbidden) || checks != 2 {
			t.Fatal("revocation not respected", err)
		}
	}
	denyAfterSetup()
	if !w.active(w.o.RoomID) || w.tokens.Load() != 0 {
		t.Fatal("expected an unclaimed room")
	}
	w.due(t, w.o.RoomID)
	restarted := Connect(w.s.client, w.pool)
	if err := restarted.Cleanup(ctx); err != nil || w.active(w.o.RoomID) {
		t.Fatal("abandoned room survived restart", err)
	}
	// The invitation is still valid. A different failed visitor cannot
	// bring a successful participant's session to an early end.
	w.join(t, w.o)
	denyAfterSetup()
	var due time.Time
	if err := w.pool.QueryRow(ctx, "SELECT due_at FROM plugnmeet_cleanup WHERE room_id=$1", w.o.RoomID).Scan(&due); err != nil || !due.Equal(w.o.ExpiresAt) {
		t.Fatal("failed visitor shortened an existing session", err)
	}
	w.due(t, w.o.RoomID)
	if err := restarted.Cleanup(ctx); err != nil || w.active(w.o.RoomID) {
		t.Fatal("expired session left running", err)
	}
}

func TestPlugNmeetCleanupInterruptedReopen(t *testing.T) {
	ctx := t.Context()
	w := newCleanupWorld(t, nil)
	w.join(t, w.o)
	// No webhook after a remote restart. Simulate a process crash after
	// the next create, before the binding or any deferred cleanup.
	w.rooms.Delete(w.o.RoomID)
	a, prior, err := w.s.admit(ctx, grantOccurrence(w.o))
	if err != nil {
		t.Fatal(err)
	}
	r, err := w.s.reserve(ctx, a.occurrence, prior)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.s.prepare(ctx, a.occurrence, prior, r); err != nil {
		t.Fatal(err)
	}
	var covered bool
	if err := w.pool.QueryRow(ctx, `SELECT due_at <= now() + interval '2 minutes' AND issued_sid IS NULL
		FROM plugnmeet_cleanup WHERE room_id=$1`, w.o.RoomID).Scan(&covered); err != nil || !covered || !w.active(w.o.RoomID) {
		t.Fatal("interrupted creation missing its short lease", err)
	}
	w.due(t, w.o.RoomID)
	claim := func() int64 {
		t.Helper()
		rows, err := w.s.q.PlugnmeetClaimCleanup(ctx, w.s.ConnectionID())
		if err != nil || len(rows) != 1 || rows[0].RoomID != w.o.RoomID {
			t.Fatal("could not claim the interrupted join", err)
		}
		return rows[0].Generation
	}
	old := claim()
	if link, err := w.s.Join(ctx, grantOccurrence(w.o)); link != "" || !errors.Is(err, errChanged) {
		t.Fatal("joined during teardown", err)
	}
	w.due(t, w.o.RoomID)
	if claim() == old {
		t.Fatal("reused a worker lease")
	}
	if err := w.s.q.PlugnmeetCleanupDone(ctx, store.PlugnmeetCleanupDoneParams{
		RoomID: w.o.RoomID, ConnectionID: w.o.ConnectionID, Generation: old,
	}); err != nil {
		t.Fatal(err)
	}
	// A stale acknowledgement cannot delete the replacement worker's job.
	w.due(t, w.o.RoomID)
	if err := Connect(w.s.client, w.pool).Cleanup(ctx); err != nil || w.active(w.o.RoomID) {
		t.Fatal("lost an outstanding end after a worker crash", err)
	}
}

func TestPlugNmeetCleanupCancelledBeforeOpening(t *testing.T) {
	ctx := t.Context()
	w := newCleanupWorld(t, nil)
	if _, err := w.s.q.TalkEndMeeting(ctx, w.meeting); err != nil {
		t.Fatal(err)
	}
	if link, err := w.s.Join(ctx, grantOccurrence(w.o)); link != "" || !errors.Is(err, errChanged) {
		t.Fatal("stale authorisation opened a cancelled invitation", err)
	}
	if err := w.s.Cleanup(ctx); err != nil || w.requests.Load() != 0 {
		t.Fatal("contacted the provider for an unopened room", err)
	}
}
