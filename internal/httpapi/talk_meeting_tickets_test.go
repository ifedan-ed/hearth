package httpapi_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"hearth/internal/kv"
	"hearth/internal/talk"
)

// A signed-in organiser is a participant too. Cancelling their first
// join must not end the meeting for another tab or an admitted guest.
func TestTalkMeetingPendingJoins(t *testing.T) {
	e, lk := callsEnv(t)
	ctx, svc := t.Context(), e.app.Talk
	account := newTalker(t, e, "organiser")
	owner := account.p.User
	m, err := svc.CreateMeeting(ctx, owner, "Planning", time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetMeetingDoor(ctx, owner, m.Token, true); err != nil {
		t.Fatal(err)
	}
	session, err := svc.MeetingGuestJoin(ctx, m.Token, "Ada")
	if err != nil {
		t.Fatal(err)
	}
	guest, err := svc.MeetingGuest(ctx, m.Token, session.Token)
	if err != nil {
		t.Fatal(err)
	}
	first := talk.Visitor{User: owner, Name: "Host", Attempt: "one"}
	second := talk.Visitor{User: owner, Name: "Host", Attempt: "two"}
	guest.Attempt = first.Attempt // separate identities, even for the same attempt id
	join := func(v talk.Visitor) int64 {
		t.Helper()
		j, err := svc.MeetingCall(ctx, m.Token, v, false)
		if err != nil || j.Call.StartedBy != owner || len(j.Call.People) != 0 || len(j.Call.Joined) != 0 {
			t.Fatalf("pending host call: %+v, %v", j.Call, err)
		}
		return j.Call.ID
	}
	cancel := func(id int64, v talk.Visitor, ended bool) {
		t.Helper()
		v.CancelJoin = true
		c, err := svc.MeetingLeave(ctx, m.Token, v, id)
		if err != nil || (c.EndedAt != nil) != ended {
			t.Fatalf("after cancelling, want ended %t: %+v, %v", ended, c, err)
		}
	}
	hook := func(id int64, event string) {
		t.Helper()
		if st := hookAs(t, e.client(), lkSecret, event, id, owner); st != 204 {
			t.Fatalf("%s: %d", event, st)
		}
	}

	// Older clients send neither header. A sole owner can still cancel
	// immediately, and leaving first preserves someone else's ticket.
	base := "/api/v1/talk/meet/" + m.Token
	legacyLeave := func(id int64, ended bool) {
		t.Helper()
		c := must(t, account.do("POST", fmt.Sprintf("%s/calls/%d/leave", base, id), nil), 200).body
		if (c["endedAt"] != nil) != ended {
			t.Fatalf("legacy leave, want ended %t: %v", ended, c)
		}
	}
	for _, withGuest := range []bool{false, true} {
		j := must(t, account.do("POST", base+"/call", map[string]any{"video": false}), 200).body
		id := int64(j["call"].(map[string]any)["id"].(float64))
		if withGuest && join(guest) != id {
			t.Fatal("guest did not join the older client's meeting")
		}
		legacyLeave(id, !withGuest)
		if withGuest {
			cancel(id, guest, true)
		}
	}

	// With just the host in two tabs, neither an old request without
	// an attempt nor a double cancellation may release the other tab.
	id := join(first)
	if join(second) != id {
		t.Fatal("the second host tab did not join the same call")
	}
	legacyLeave(id, false)
	cancel(id, first, false)
	cancel(id, first, false)
	cancel(id, second, true)

	// Two more admissions race for the same pending room.
	id = join(first)
	type result struct {
		call talk.Call
		err  error
	}
	start, done := make(chan struct{}), make(chan result, 2)
	for _, v := range []talk.Visitor{second, guest} {
		go func() {
			<-start
			j, err := svc.MeetingCall(ctx, m.Token, v, false)
			done <- result{j.Call, err}
		}()
	}
	close(start)
	for range 2 {
		r := <-done
		if r.err != nil || r.call.ID != id || len(r.call.People) != 0 || len(r.call.Joined) != 0 {
			t.Errorf("concurrent admission: %+v, %v", r.call, r.err)
		}
	}
	closed := lk.closed()
	cancel(id, first, false)
	hook(id, "participant_left")
	cancel(id, second, false)
	if lk.closed() != closed {
		t.Fatal("the host's cancellation closed the pending guest's room")
	}
	cancel(id, guest, true)

	// The first tab's cancellation arrived after the second connected.
	id = join(first)
	if join(second) != id {
		t.Fatal("another host tab split the call")
	}
	hook(id, "participant_joined")
	cancel(id, first, false)
	view, err := svc.MeetingFor(ctx, m.Token, second)
	if err != nil || view.Call == nil || !slices.Equal(view.Call.People, []int64{owner}) {
		t.Fatalf("connected host lost after delayed cancellation: %+v, %v", view.Call, err)
	}
	if c, err := svc.MeetingLeave(ctx, m.Token, second, id); err != nil || c.EndedAt == nil {
		t.Fatalf("connected host leave: %+v, %v", c, err)
	}

	// Simulate lost temporary state. A later guest must not rebuild a
	// partial list and close the host's call. The sweep still retires it.
	id = join(first)
	key := fmt.Sprintf("%stalk:meeting:pending:%d", kv.Prefix, id)
	if removed, err := e.app.KV.Do(ctx, e.app.KV.B().Del().Key(key).Build()).AsInt64(); err != nil || removed != 1 {
		t.Fatalf("forgetting pending tickets: %d, %v", removed, err)
	}
	if join(guest) != id {
		t.Fatal("guest did not join the host after temporary state was lost")
	}
	cancel(id, guest, false)
	cancel(id, first, false)
	if _, err := e.app.Pool.Exec(ctx, `UPDATE talk_calls SET started_at = now() - interval '2 minutes' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.SweepCalls(ctx); err != nil || n != 1 {
		t.Fatalf("sweep after lost tickets: %d, %v", n, err)
	}
}
