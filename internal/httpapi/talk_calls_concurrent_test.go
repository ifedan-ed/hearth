package httpapi_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/talk"
)

// A second writer has already seen the old call when it reaches the
// row lock. Wait for that lock before letting the first change commit.
// The later update must use the new people and never reopen the call.
func TestTalkCallConcurrentUpdates(t *testing.T) {
	e, lk := callsEnv(t)
	for _, tc := range []struct {
		name, tag                          string
		end, join, sweep, empty, reconnect bool
	}{
		{name: "two people leave", tag: "twoleave"},
		{name: "host ends before a page closes", tag: "endhide", end: true},
		{name: "join before a page closes", tag: "joinhide", join: true},
		{name: "join while the sweep sees an empty room", tag: "joinsweep", join: true, sweep: true, empty: true},
		{name: "join while the sweep sees fewer people", tag: "joinrepair", join: true, sweep: true},
		{name: "move rooms under the same identity", tag: "rejoin", reconnect: true, sweep: true, empty: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			closed := lk.closed()
			s := startCall(t, e, "group", tc.tag)
			a, b, c := s.a.p.User, s.b.p.User, s.c.p.User
			s.joined(t, e, a, b)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			if tc.sweep {
				if _, err := e.app.Pool.Exec(ctx, `UPDATE talk_calls SET started_at = now() - interval '2 minutes' WHERE id = $1`, s.call); err != nil {
					t.Fatal(err)
				}
				if !tc.empty {
					lk.inRoom(s.call, a)
				}
			}
			first, err := e.app.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = first.Rollback(context.Background()) }()
			q := store.New(first)
			switch {
			case tc.end:
				_, err = q.TalkCallEnded(ctx, s.call)
			case tc.reconnect:
				_, err = q.TalkCallJoined(ctx, store.TalkCallJoinedParams{ID: s.call, UserID: b})
			case tc.join:
				_, err = q.TalkCallJoined(ctx, store.TalkCallJoinedParams{ID: s.call, UserID: c})
			default:
				_, err = q.TalkCallLeft(ctx, store.TalkCallLeftParams{ID: s.call, UserID: a})
			}
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				if tc.sweep {
					_, err := e.app.Talk.SweepCalls(ctx)
					done <- err
					return
				}
				_, err := e.app.Talk.LeaveCall(ctx, talk.Person{ID: b}, s.room, s.call, false)
				done <- err
			}()
			for {
				var waiting bool
				if err := first.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting); err != nil {
					t.Fatalf("waiting for the concurrent call change: %v", err)
				}
				if waiting {
					break
				}
				select {
				case err := <-done:
					t.Fatalf("second writer returned without encountering the lock: %v", err)
				case <-time.After(5 * time.Millisecond):
				}
			}
			if err := first.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if tc.end && lk.closed() != closed {
				t.Fatal("late departure closed the host's room a second time")
			}
			calls := store.New(e.app.Pool)
			got, err := calls.TalkCallByID(ctx, store.TalkCallByIDParams{ID: s.call, RoomID: s.room})
			if err != nil {
				t.Fatal(err)
			}
			var want []int64
			if tc.reconnect {
				want = []int64{a, b}
			} else if tc.sweep {
				want = []int64{a, b, c}
			} else if tc.join {
				want = []int64{a, c}
			}
			if !slices.Equal(got.People, want) || (got.EndedAt != nil) != (len(want) == 0) {
				t.Fatalf("got people %v, ended %v, want people %v, ended %v", got.People, got.EndedAt != nil, want, len(want) == 0)
			}
			if got.EndedAt == nil {
				if _, err := calls.TalkCallEnded(ctx, s.call); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// Cancelling an incoming group join while the caller still waits for
// media cannot cancel that caller's start for everyone else.
func TestTalkCallEarlyCancellation(t *testing.T) {
	e, lk := callsEnv(t)
	s := startCall(t, e, "group", "pending")
	if c := s.leave(t, s.b); c["endedAt"] != nil {
		t.Fatal("a cancelled join stopped the caller before media connected")
	}
	if got := lk.closed(); got != "[]" {
		t.Fatalf("rooms closed before the caller left: %s", got)
	}
	if c := s.leave(t, s.a); c["endedAt"] == nil {
		t.Fatal("the starter could not end a pending call")
	}
	s.over(t, lk, false, true)
}
