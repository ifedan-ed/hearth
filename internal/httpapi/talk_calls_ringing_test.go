package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// A call that started while a browser's stream was down rings when the
// stream opens again, for whoever it still rings for and nobody else:
// not its starter, not who was in it or said no, not an app (push rings
// those), and never a meeting's call.
func TestTalkCallsRingOnReconnect(t *testing.T) {
	e, _ := callsEnv(t)
	a, b, c := newTalker(t, e, "alice"), newTalker(t, e, "bob"), newTalker(t, e, "carl")
	outsider := newTalker(t, e, "olga")
	room := createRoom(t, a, "group", "Standup", b.p.User, c.p.User)
	members := map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint(), c.p.User: c.p.Fingerprint()}
	must(t, a.send(t, room, 1, "hello", members), 200)

	// opened gives what a new stream says of calls in its first moment.
	opened := func(who *talker) string {
		t.Helper()
		lines, stop := openStream(t, who.client)
		defer stop()
		var got []string
		quiet := time.After(700 * time.Millisecond)
		for {
			select {
			case l := <-lines:
				if strings.Contains(l, `"t":"call"`) {
					got = append(got, l)
				}
			case <-quiet:
				return strings.Join(got, "\n")
			}
		}
	}
	silent := func(who *talker, why string) {
		t.Helper()
		if got := opened(who); got != "" {
			t.Errorf("%s: %s", why, got)
		}
	}
	silent(b, "no call yet")

	seq := a.notice(t, room, 1, 0, `{"v":1,"notice":"call","video":true,"key":"x"}`)
	start := fmt.Sprintf("/api/v1/talk/rooms/%d/calls", room)
	id := int64(must(t, a.do("POST", start, map[string]any{"seq": seq, "video": true}), 200).body["call"].(map[string]any)["id"].(float64))
	for _, who := range []*talker{b, c} {
		if got := opened(who); strings.Count(got, "\n") != 0 || !strings.Contains(got, `"ring":true`) || !strings.Contains(got, fmt.Sprintf(`"id":%d,`, id)) {
			t.Fatalf("a stream opened while the call rings: %q", got)
		}
	}
	app := e.appClient()
	must(t, app.signin("bob", pw), 200)
	silent(&talker{client: app}, "an app")
	silent(a, "the starter")
	silent(outsider, "not in the chat")

	// Bob declines: a page loaded again does not ring for it. Carl's does.
	must(t, b.do("POST", fmt.Sprintf("%s/%d/decline", start, id), nil), 204)
	silent(b, "declined")
	if got := opened(c); !strings.Contains(got, `"ring":true`) {
		t.Fatalf("one person's no stopped another's ring: %q", got)
	}
	// Carl was in it and left.
	for _, what := range []string{"participant_joined", "participant_left"} {
		if st := hookAs(t, e.client(), lkSecret, what, id, c.p.User); st != 204 && st != 200 {
			t.Fatalf("webhook: %d", st)
		}
		silent(c, what)
	}

	// Long after its start a call rings nobody, though it goes on.
	d := newTalker(t, e, "dora")
	late := createRoom(t, a, "group", "Later", d.p.User)
	must(t, a.send(t, late, 1, "hello", map[int64]string{a.p.User: a.p.Fingerprint(), d.p.User: d.p.Fingerprint()}), 200)
	seq = a.notice(t, late, 1, 0, `{"v":1,"notice":"call","key":"x"}`)
	must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/calls", late), map[string]any{"seq": seq, "video": false}), 200)
	if got := opened(d); !strings.Contains(got, `"ring":true`) {
		t.Fatalf("not ringing: %q", got)
	}
	if _, err := e.app.Pool.Exec(t.Context(), `UPDATE talk_calls SET started_at = now() - interval '61 seconds' WHERE room_id = $1`, late); err != nil {
		t.Fatal(err)
	}
	silent(d, "a minute after its start")

	// A meeting's call, which has no starter, rings nobody.
	if _, err := e.app.Pool.Exec(t.Context(), `UPDATE talk_calls SET started_at = now(), started_by = NULL WHERE room_id = $1`, late); err != nil {
		t.Fatal(err)
	}
	silent(d, "a meeting's call")
}
