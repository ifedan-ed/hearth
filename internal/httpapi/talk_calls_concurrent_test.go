package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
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

// The last device disconnects. LiveKit reads an empty room, but a phone
// has taken the same seat by the time the reply reaches the server.
// A names-only comparison cannot distinguish this from a genuine leave.
func TestTalkCallDelayedMediaReply(t *testing.T) {
	e, lk := callsEnv(t)
	for _, event := range []string{"participant_left", "room_finished"} {
		t.Run(event, func(t *testing.T) {
			s := startCall(t, e, "group", "late"+strconv.Itoa(len(event)))
			uid := s.a.p.User
			s.joined(t, e, uid)
			closed := lk.closed()
			read, release := make(chan struct{}), make(chan struct{})
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			lk.mu.Lock()
			lk.listed = func() {
				close(read)
				select {
				case <-release:
				case <-ctx.Done():
				}
			}
			lk.mu.Unlock()
			done := make(chan int, 1)
			client := e.client()
			go func() { done <- hookAs(t, client, lkSecret, event, s.call, uid) }()
			select {
			case <-read:
			case st := <-done:
				t.Fatalf("ended without checking live participants: %d", st)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			lk.inRoom(s.call, uid)
			s.joined(t, e, uid)
			close(release)
			if st := <-done; st != 204 && st != 200 {
				t.Fatalf("stale event: HTTP %d", st)
			}
			// A later replay starts after the join and sees the new device.
			if st := hookAs(t, e.client(), lkSecret, event, s.call, uid); st != 204 && st != 200 {
				t.Fatalf("replayed event: HTTP %d", st)
			}
			q := store.New(e.app.Pool)
			row, err := q.TalkLiveCall(ctx, s.room)
			if err != nil || row.ID != s.call || !slices.Equal(row.People, []int64{uid}) || lk.closed() != closed {
				t.Fatalf("lost the phone: id %d, people %v, err %v", row.ID, row.People, err)
			}
			lk.inRoom(s.call)
			if st := hookAs(t, e.client(), lkSecret, event, s.call, uid); st != 204 && st != 200 {
				t.Fatalf("actual end: HTTP %d", st)
			}
			s.over(t, lk, false, true)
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

// A guest starts a meeting with no account in started_by. A ticket is
// enough to keep it open while connecting, but never counts as media.
func TestTalkGuestCallEarlyCancellation(t *testing.T) {
	e, lk := callsEnv(t)
	ctx, svc := t.Context(), e.app.Talk
	owner := newTalker(t, e, "organiser").p.User
	m, err := svc.CreateMeeting(ctx, owner, "Planning", time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	door := func(open bool) {
		t.Helper()
		if err := svc.SetMeetingDoor(ctx, owner, m.Token, open); err != nil {
			t.Fatal(err)
		}
	}
	guest := func(name string) talk.Visitor {
		t.Helper()
		session, err := svc.MeetingGuestJoin(ctx, m.Token, name)
		if err != nil {
			t.Fatal(err)
		}
		v, err := svc.MeetingGuest(ctx, m.Token, session.Token)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	a, b, waiting := guest("Ada"), guest("Ben"), guest("Cara")
	join := func(v talk.Visitor) int64 {
		t.Helper()
		j, err := svc.MeetingCall(ctx, m.Token, v, false)
		if err != nil || j.Call.StartedBy != 0 || len(j.Call.People) != 0 || len(j.Call.Joined) != 0 {
			t.Fatalf("pending guest call: %+v, %v", j.Call, err)
		}
		return j.Call.ID
	}
	leave := func(id int64, v talk.Visitor, ended bool) {
		t.Helper()
		c, err := svc.MeetingLeave(ctx, m.Token, v, id)
		if err != nil || (c.EndedAt != nil) != ended {
			t.Fatalf("after %s left, want ended %t: %+v, %v", v.Name, ended, c, err)
		}
	}
	hook := func(id int64, event string, v talk.Visitor) {
		t.Helper()
		if st := hookAs(t, e.client(), lkSecret, event, id, -v.Guest); st != 204 && st != 200 {
			t.Fatalf("%s: %d", event, st)
		}
	}
	door(true)
	id := join(a)
	if join(a) != id || join(b) != id {
		t.Fatal("duplicate or simultaneous join split the meeting")
	}
	door(false)
	if _, err := svc.MeetingCall(ctx, m.Token, waiting, false); !errors.Is(err, talk.ErrLobby) {
		t.Fatalf("expected the lobby: %v", err)
	}
	leave(id, waiting, false)
	leave(id, a, false)
	leave(id, a, false)
	hook(id, "participant_left", a)
	if got := lk.closed(); got != "[]" {
		t.Fatalf("the other guest was still joining: %s", got)
	}
	leave(id, b, true)
	closed := lk.closed()
	leave(id, b, true)
	if closed == "[]" || lk.closed() != closed {
		t.Fatalf("last cancellation should close the room once: %s then %s", closed, lk.closed())
	}
	door(true)
	id = join(a)
	if join(b) != id {
		t.Fatal("second guest did not get the same call")
	}
	leave(id, b, false)
	hook(id, "participant_joined", a)
	hook(id, "participant_joined", a)
	lk.inRoom(id, -a.Guest)
	hook(id, "participant_left", a)
	view, err := svc.MeetingFor(ctx, m.Token, a)
	want := []int64{-a.Guest}
	if err != nil || view.Call == nil || !slices.Equal(view.Call.People, want) || !slices.Equal(view.Call.Joined, want) {
		t.Fatalf("after switching devices: %+v, %v", view.Call, err)
	}
	lk.inRoom(id)
	hook(id, "participant_left", a)
	if view, err := svc.MeetingFor(ctx, m.Token, a); err != nil || view.Call != nil {
		t.Fatalf("after leaving on the last device: %+v, %v", view.Call, err)
	}
	leave(join(a), a, true)
}

// Two tabs in one browser share the guest session. A retry in one tab
// holds one place. A cancellation only releases that tab's place, even
// if the other tab got into the call before the cancellation arrived.
func TestTalkGuestCallAttempts(t *testing.T) {
	e, lk := callsEnv(t)
	ctx, svc := t.Context(), e.app.Talk
	owner := newTalker(t, e, "organiser").p.User
	m, err := svc.CreateMeeting(ctx, owner, "Planning", time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetMeetingDoor(ctx, owner, m.Token, true); err != nil {
		t.Fatal(err)
	}
	guest, err := svc.MeetingGuestJoin(ctx, m.Token, "Ada")
	if err != nil {
		t.Fatal(err)
	}
	v, err := svc.MeetingGuest(ctx, m.Token, guest.Token)
	if err != nil {
		t.Fatal(err)
	}
	anon := e.client()
	base := "/api/v1/talk/meet/" + m.Token
	const first, second = "tab-one-joining", "tab-two-joining"
	headers := func(attempt string) map[string]string {
		h := map[string]string{"X-Talk-Guest": guest.Token, "Content-Type": "application/json"}
		if attempt != "" {
			h["X-Talk-Attempt"] = attempt
		}
		return h
	}
	private := func(body []byte) {
		t.Helper()
		for _, value := range []string{first, second, guest.Token} {
			if bytes.Contains(body, []byte(value)) {
				t.Fatal("a response disclosed a guest session or join attempt")
			}
		}
	}
	join := func(attempt string) int64 {
		t.Helper()
		res, body := anon.raw("POST", base+"/call", bytes.NewBufferString(`{"video":false}`), headers(attempt))
		private(body)
		var j talk.Joining
		if res.StatusCode != 200 || json.Unmarshal(body, &j) != nil || j.Call.ID == 0 || len(j.Call.People) != 0 || len(j.Call.Joined) != 0 {
			t.Fatalf("pending guest join: HTTP %d, call %+v", res.StatusCode, j.Call)
		}
		return j.Call.ID
	}
	leave := func(id int64, attempt string, cancel, ended bool) {
		t.Helper()
		h := headers(attempt)
		h["X-Talk-Cancel"] = strconv.FormatBool(cancel)
		res, body := anon.raw("POST", fmt.Sprintf("%s/calls/%d/leave", base, id), nil, h)
		private(body)
		var c talk.Call
		if res.StatusCode != 200 || json.Unmarshal(body, &c) != nil || c.ID != id || (c.EndedAt != nil) != ended {
			t.Fatalf("guest leave, want ended %t: HTTP %d, call %+v", ended, res.StatusCode, c)
		}
	}
	hook := func(id int64, event string) {
		t.Helper()
		if st := hookAs(t, anon, lkSecret, event, id, -v.Guest); st != 204 {
			t.Fatalf("%s: %d", event, st)
		}
	}
	old := join(first)
	if join(first) != old || join(second) != old || join(second) != old {
		t.Fatal("joining in another tab split the call")
	}
	leave(old, first, true, false)
	leave(old, first, true, false)
	leave(old, "", false, false)
	leave(old, "not-admitted", true, false)
	if lk.closed() != "[]" {
		t.Fatal("a cancellation closed the other tab's pending call")
	}
	leave(old, second, true, true)
	closed := lk.closed()
	id := join(first)
	if id == old || join(second) != id {
		t.Fatal("expected a new call shared by both tabs")
	}
	hook(id, "participant_joined")
	// Delayed page and LiveKit events from the same guest in the previous
	// call must never close this one, even with repeated attempt ids.
	leave(old, first, true, true)
	hook(old, "participant_left")
	hook(old, "room_finished")
	leave(id, second, true, false)
	res, body := anon.raw("GET", base, nil, headers(""))
	private(body)
	var view talk.MeetingView
	if res.StatusCode != 200 || json.Unmarshal(body, &view) != nil || view.Call == nil || view.Call.ID != id ||
		!slices.Equal(view.Call.People, []int64{-v.Guest}) || lk.closed() != closed {
		t.Fatalf("delayed cancellation disturbed the active guest: HTTP %d, call %+v", res.StatusCode, view.Call)
	}
	leave(id, first, false, true)
}
