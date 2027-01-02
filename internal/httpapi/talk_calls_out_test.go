package httpapi_test

import (
	"fmt"
	"testing"

	"hearth/internal/audit"
)

// TestTalkCallTicketOutlivesMembership: a ticket to a call is good for
// minutes. Whoever comes in with it after they were taken out of the chat,
// or after their account was disabled, is put out again.
func TestTalkCallTicketOutlivesMembership(t *testing.T) {
	e, lk := callsEnv(t)
	s := startCall(t, e, "group", "")
	s.joined(t, e, s.a.p.User)
	join := fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/join", s.room, s.call)
	main := fmt.Sprintf("hearth-call-%d", s.call)
	must(t, s.b.do("POST", join, nil), 200)
	must(t, s.c.do("POST", join, nil), 200)

	must(t, s.a.do("DELETE", roomPath(s.room, "/members/"+itoa(s.b.p.User)), nil), 204)
	if err := e.app.Users.SetDisabled(t.Context(), audit.Actor{Name: "test"}, s.c.p.User, true); err != nil {
		t.Fatal(err)
	}
	lk.removedNow()
	for _, u := range []int64{s.b.p.User, s.c.p.User} {
		s.joined(t, e, u)
		if got, want := lk.removedNow(), fmt.Sprintf("%s/%d", main, u); got != want {
			t.Errorf("put out of LiveKit: %q, want %q", got, want)
		}
	}
	if n := callPeople(t, s); n != 1 {
		t.Errorf("%d people in the call, want Alice alone", n)
	}
}

// TestTalkCallOfDisabled: disabling an account takes its person out of the
// call they are in.
func TestTalkCallOfDisabled(t *testing.T) {
	e, lk := callsEnv(t)
	s := startCall(t, e, "group", "")
	s.joined(t, e, s.a.p.User, s.b.p.User)
	lk.removedNow()
	if err := e.app.Users.SetDisabled(t.Context(), audit.Actor{Name: "test"}, s.b.p.User, true); err != nil {
		t.Fatal(err)
	}
	if got, want := lk.removedNow(), fmt.Sprintf("hearth-call-%d/%d", s.call, s.b.p.User); got != want {
		t.Errorf("taken out of LiveKit: %q, want %q", got, want)
	}
}
