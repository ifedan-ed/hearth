package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
)

// A chat muted on the server (internal/talk rooms.go SetMuted): listed as
// muted for the person on every device, their other tabs told; another
// member's list unchanged; a muted chat's thread replies bring the person
// no notification (no push, nothing on the bell), while the thread still
// counts them; unmuted, they are told again; a non-member is refused.
func TestTalkMute(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carol")
	room := createRoom(t, a, "group", "Plans", b.p.User)
	members := map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}
	root := seqOf(must(t, a.send(t, room, 1, "Shall we meet?", members), 200))
	b.keys[roomKeyName(room, 1)] = a.keys[roomKeyName(room, 1)]
	if listRoom(t, a, room)["muted"] != false {
		t.Fatal("a new chat is muted")
	}

	lines, stop := openStream(t, a.client)
	defer stop()
	must(t, a.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/mute", room), map[string]any{"on": true}), 204)
	if ev := waitFor(t, lines, `"t":"room"`); !strings.Contains(ev, fmt.Sprintf(`"room":%d`, room)) {
		t.Fatalf("alice's other tabs not told: %s", ev)
	}
	if listRoom(t, a, room)["muted"] != true || listRoom(t, b, room)["muted"] != false {
		t.Fatal("muted for alice alone")
	}
	must(t, c.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/mute", room), map[string]any{"on": true}), 404)

	notes := func(user int64) int {
		var n int
		_ = e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM notifications WHERE user_id = $1 AND link LIKE '/talk/r/%?thread=%'`, user).Scan(&n)
		return n
	}
	key := fmt.Sprintf("%d:%d", room, root)
	must(t, b.reply(t, room, 1, root, "Tuesday?"), 200)
	if err := e.app.Talk.NotifyThread(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if notes(a.p.User) != 0 {
		t.Fatalf("muted, alice notified %d times", notes(a.p.User))
	}
	threads := must(t, a.do("GET", "/api/v1/talk/threads", nil), 200).body["threads"].([]any)
	if len(threads) != 1 || threads[0].(map[string]any)["unread"].(float64) != 1 {
		t.Fatalf("the muted chat's thread still counts its reply: %v", threads)
	}

	// Unmuted: the next reply is told.
	must(t, a.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/mute", room), map[string]any{"on": false}), 204)
	must(t, b.reply(t, room, 1, root, "or Wednesday"), 200)
	if err := e.app.Talk.NotifyThread(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if notes(a.p.User) != 1 || listRoom(t, a, room)["muted"] != false {
		t.Fatalf("unmuted, alice notified %d times", notes(a.p.User))
	}
}
