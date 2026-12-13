package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
)

// How a call ends (internal/talk calls.go, "How a call ends"): each way
// leaves the call over at once, for the members' tabs (the event), the
// list (no call going on), the history line (endedAt, answered or not)
// and LiveKit (its room closed), never a LiveKit timeout later. Maintainer,
// 2026-12-03: "ended a call, still showing join".

// callSetup is a chat with a call just started in it by a.
type callSetup struct {
	a, b, c *talker
	room    int64
	call    int64
	seq     int64
}

// startCall starts a call in a new chat (direct: a and b; group: a, b,
// c), between people named with tag.
func startCall(t *testing.T, e *env, kind, tag string) callSetup {
	t.Helper()
	a := newTalker(t, e, "alice"+tag)
	b := newTalker(t, e, "bob"+tag)
	s := callSetup{a: a, b: b}
	members := map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}
	if kind == "group" {
		s.c = newTalker(t, e, "carl"+tag)
		members[s.c.p.User] = s.c.p.Fingerprint()
		s.room = createRoom(t, a, "group", "Standup", b.p.User, s.c.p.User)
	} else {
		s.room = createRoom(t, a, "direct", "", b.p.User)
	}
	must(t, a.send(t, s.room, 1, "hello", members), 200)
	s.seq = a.notice(t, s.room, 1, 0, `{"v":1,"notice":"call","video":false,"key":"x"}`)
	j := must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/calls", s.room), map[string]any{"seq": s.seq, "video": false}), 200).body
	s.call = int64(j["call"].(map[string]any)["id"].(float64))
	return s
}

// joined says LiveKit let these people in (the webhooks it sends).
func (s callSetup) joined(t *testing.T, e *env, users ...int64) {
	t.Helper()
	for _, u := range users {
		if st := hookAs(t, e.client(), lkSecret, "participant_joined", s.call, u); st != 204 && st != 200 {
			t.Fatalf("webhook: %d", st)
		}
	}
}

// leave is someone pressing Hang up; it gives the call as answered.
func (s callSetup) leave(t *testing.T, who *talker) map[string]any {
	t.Helper()
	return must(t, who.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/leave", s.room, s.call), nil), 200).body
}

// over checks the call is over everywhere a device looks: the history
// line's call (ended, answered or not), the room list (no call going
// on), joining refused; and LiveKit's room closed when closed is true.
func (s callSetup) over(t *testing.T, lk *liveKitStandIn, answered, closed bool) {
	t.Helper()
	got := must(t, s.b.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/calls?seqs=%d", s.room, s.seq), nil), 200).body["calls"].([]any)
	if len(got) != 1 {
		t.Fatalf("calls at: %v", got)
	}
	c := got[0].(map[string]any)
	if c["endedAt"] == nil || len(c["people"].([]any)) != 0 || (c["answeredAt"] != nil) != answered {
		t.Fatalf("the call's line: %v", c)
	}
	for _, who := range []*talker{s.a, s.b} {
		for _, r := range must(t, who.do("GET", "/api/v1/talk/rooms", nil), 200).body["rooms"].([]any) {
			if r := r.(map[string]any); int64(r["id"].(float64)) == s.room && r["call"] != nil {
				t.Fatalf("the list still has the call going on: %v", r["call"])
			}
		}
	}
	must(t, s.b.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/join", s.room, s.call), nil), 404)
	if want := fmt.Sprintf("hearth-call-%d", s.call); closed && !strings.Contains(lk.closed(), want) {
		t.Fatalf("LiveKit's room not closed: %s", lk.closed())
	}
}

func TestTalkCallEndings(t *testing.T) {
	e, lk := callsEnv(t)

	t.Run("the caller hangs up before an answer", func(t *testing.T) {
		s := startCall(t, e, "direct", "a")
		lines, stop := openStream(t, s.b.client)
		defer stop()
		s.joined(t, e, s.a.p.User)
		c := s.leave(t, s.a)
		if c["endedAt"] == nil {
			t.Fatalf("hanging up left it going on: %v", c)
		}
		waitFor(t, lines, `"endedAt"`)
		s.over(t, lk, false, true)
	})

	t.Run("in a direct chat, either hanging up ends it for both", func(t *testing.T) {
		s := startCall(t, e, "direct", "b")
		lines, stop := openStream(t, s.a.client)
		defer stop()
		s.joined(t, e, s.a.p.User, s.b.p.User)
		if c := s.leave(t, s.b); c["endedAt"] == nil {
			t.Fatalf("the one called hung up; the call goes on: %v", c)
		}
		waitFor(t, lines, `"endedAt"`)
		s.over(t, lk, true, true)
		// LiveKit's own word afterwards changes nothing.
		hookAs(t, e.client(), lkSecret, "participant_left", s.call, s.a.p.User)
		hookAs(t, e.client(), lkSecret, "room_finished", s.call, 0)
		s.over(t, lk, true, true)
		// Hanging up again (the other device's page going away) answers the
		// call as it is.
		if c := s.leave(t, s.a); c["endedAt"] == nil {
			t.Fatalf("leave on an ended call: %v", c)
		}
	})

	t.Run("declined in a direct chat", func(t *testing.T) {
		s := startCall(t, e, "direct", "c")
		lines, stop := openStream(t, s.a.client)
		defer stop()
		s.joined(t, e, s.a.p.User)
		must(t, s.b.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/decline", s.room, s.call), nil), 204)
		waitFor(t, lines, fmt.Sprintf(`"declined":%d`, s.b.p.User))
		s.over(t, lk, false, true)
	})

	t.Run("a tab closed or the network gone: the last one out ends it", func(t *testing.T) {
		s := startCall(t, e, "direct", "d")
		s.joined(t, e, s.a.p.User, s.b.p.User)
		// Bob's tab closes: LiveKit says he left. Alice is still in it.
		hookAs(t, e.client(), lkSecret, "participant_left", s.call, s.b.p.User)
		live := must(t, s.a.do("GET", "/api/v1/talk/rooms", nil), 200).body["rooms"].([]any)[0].(map[string]any)["call"].(map[string]any)
		if fmt.Sprint(live["people"]) != fmt.Sprintf("[%d]", s.a.p.User) {
			t.Fatalf("after bob left: %v", live)
		}
		// Alice's network goes: LiveKit says she left too. Over now, not
		// when LiveKit closes the room twenty seconds later.
		hookAs(t, e.client(), lkSecret, "participant_left", s.call, s.a.p.User)
		s.over(t, lk, true, false)
	})

	t.Run("joining from a second device is not leaving", func(t *testing.T) {
		// Alice waits alone in a group's call and joins from her phone
		// too: LiveKit puts her first device out and says she left, while
		// it still has her (the phone). The call goes on with her in it.
		s := startCall(t, e, "group", "second")
		s.joined(t, e, s.a.p.User)
		lk.inRoom(s.call, s.a.p.User)
		hookAs(t, e.client(), lkSecret, "participant_left", s.call, s.a.p.User)
		got := must(t, s.a.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/calls?seqs=%d", s.room, s.seq), nil), 200).body["calls"].([]any)[0].(map[string]any)
		if got["endedAt"] != nil || fmt.Sprint(got["people"]) != fmt.Sprintf("[%d]", s.a.p.User) {
			t.Fatalf("the call after its only person changed device: %v", got)
		}
		// Gone from LiveKit as well, the same word is a leave: over.
		lk.inRoom(s.call)
		hookAs(t, e.client(), lkSecret, "participant_left", s.call, s.a.p.User)
		s.over(t, lk, false, false)
	})

	t.Run("a group call ends with the last one out", func(t *testing.T) {
		s := startCall(t, e, "group", "e")
		lines, stop := openStream(t, s.b.client)
		defer stop()
		s.joined(t, e, s.a.p.User, s.b.p.User, s.c.p.User)
		if c := s.leave(t, s.a); c["endedAt"] != nil || len(c["people"].([]any)) != 2 {
			t.Fatalf("one of three hung up: %v", c)
		}
		hookAs(t, e.client(), lkSecret, "participant_left", s.call, s.b.p.User)
		if c := s.leave(t, s.c); c["endedAt"] == nil {
			t.Fatalf("the last one hung up: %v", c)
		}
		waitFor(t, lines, `"endedAt"`)
		s.over(t, lk, true, true)
	})

	t.Run("End for everyone: a host of a group's call, either one of a direct call", func(t *testing.T) {
		s := startCall(t, e, "group", "m")
		lines, stop := openStream(t, s.c.client)
		defer stop()
		s.joined(t, e, s.a.p.User, s.b.p.User, s.c.p.User)
		end := fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/end", s.room, s.call)
		// Bob neither started the call nor owns the chat: refused, and the
		// call goes on.
		must(t, s.b.do("POST", end, nil), 403)
		if c := must(t, s.a.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/calls?seqs=%d", s.room, s.seq), nil), 200).body["calls"].([]any)[0].(map[string]any); c["endedAt"] != nil {
			t.Fatalf("a refused end ended it: %v", c)
		}
		// Alice started it: over for the three at once, LiveKit's room
		// (every device in it) closed, Carl's tabs told.
		if c := must(t, s.a.do("POST", end, nil), 200).body; c["endedAt"] == nil || len(c["people"].([]any)) != 0 {
			t.Fatalf("ended for everyone: %v", c)
		}
		waitFor(t, lines, `"endedAt"`)
		s.over(t, lk, true, true)
		// Over already: ending it again finds no call going on.
		must(t, s.a.do("POST", end, nil), 404)

		d := startCall(t, e, "direct", "n")
		d.joined(t, e, d.a.p.User, d.b.p.User)
		if c := must(t, d.b.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/end", d.room, d.call), nil), 200).body; c["endedAt"] == nil {
			t.Fatalf("the one called ended a direct call: %v", c)
		}
		d.over(t, lk, true, true)
	})

	t.Run("the sweep ends calls LiveKit has nobody in", func(t *testing.T) {
		// A caller whose page went before it connected: no room at all.
		never := startCall(t, e, "direct", "f")
		// A call whose last webhook was lost: Hearth thinks one is in it.
		lost := startCall(t, e, "direct", "g")
		lost.joined(t, e, lost.a.p.User)
		// A call going on (answered), whose people are put right from
		// LiveKit's.
		going := startCall(t, e, "direct", "h")
		going.joined(t, e, going.a.p.User, going.b.p.User)
		hookAs(t, e.client(), lkSecret, "participant_left", going.call, going.b.p.User)
		lk.inRoom(going.call, going.a.p.User, going.b.p.User)
		// A call just started is left alone: LiveKit may not have it yet.
		fresh := startCall(t, e, "direct", "i")
		if _, err := e.app.Pool.Exec(t.Context(), `UPDATE talk_calls SET started_at = now() - interval '2 minutes' WHERE id = ANY($1)`,
			[]int64{never.call, lost.call, going.call}); err != nil {
			t.Fatal(err)
		}
		n, err := e.app.Talk.SweepCalls(t.Context())
		if err != nil || n != 2 {
			t.Fatalf("swept %d, %v", n, err)
		}
		never.over(t, lk, false, true)
		lost.over(t, lk, false, true)
		live := must(t, going.a.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/calls?seqs=%d", going.room, going.seq), nil), 200).body["calls"].([]any)[0].(map[string]any)
		if live["endedAt"] != nil || len(live["people"].([]any)) != 2 {
			t.Fatalf("the call going on: %v", live)
		}
		must(t, fresh.b.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/join", fresh.room, fresh.call), nil), 200)
	})

	t.Run("a direct call nobody answers stops ringing on the server", func(t *testing.T) {
		// The caller sits in LiveKit's room, but their page sleeps and
		// never hangs up: the sweep ends it past talk.RingTimeout.
		s := startCall(t, e, "direct", "j")
		lines, stop := openStream(t, s.b.client)
		defer stop()
		s.joined(t, e, s.a.p.User)
		lk.inRoom(s.call, s.a.p.User)
		if _, err := e.app.Pool.Exec(t.Context(), `UPDATE talk_calls SET started_at = now() - interval '61 seconds' WHERE id = $1`, s.call); err != nil {
			t.Fatal(err)
		}
		if n, err := e.app.Talk.SweepCalls(t.Context()); err != nil || n != 1 {
			t.Fatalf("swept %d, %v", n, err)
		}
		waitFor(t, lines, `"endedAt"`)
		s.over(t, lk, false, true)
		// A group call ringing that long goes on: anyone may still join.
		g := startCall(t, e, "group", "k")
		g.joined(t, e, g.a.p.User)
		lk.inRoom(g.call, g.a.p.User)
		if _, err := e.app.Pool.Exec(t.Context(), `UPDATE talk_calls SET started_at = now() - interval '5 minutes' WHERE id = $1`, g.call); err != nil {
			t.Fatal(err)
		}
		if n, err := e.app.Talk.SweepCalls(t.Context()); err != nil || n != 0 {
			t.Fatalf("swept a group call: %d, %v", n, err)
		}
	})

	t.Run("a page going away in a direct call leaves it to the other", func(t *testing.T) {
		// A reload or a closed tab is not a hang-up: Alice stays in the
		// call, and Bob's page, back in a moment, joins it again.
		s := startCall(t, e, "direct", "l")
		s.joined(t, e, s.a.p.User, s.b.p.User)
		c := must(t, s.b.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/leave?page=true", s.room, s.call), nil), 200).body
		if c["endedAt"] != nil || fmt.Sprint(c["people"]) != fmt.Sprintf("[%d]", s.a.p.User) {
			t.Fatalf("after bob's page went: %v", c)
		}
		must(t, s.b.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/join", s.room, s.call), nil), 200)
		// Hanging up is still the end for both.
		if c := s.leave(t, s.a); c["endedAt"] == nil {
			t.Fatalf("alice hung up: %v", c)
		}
	})
}
