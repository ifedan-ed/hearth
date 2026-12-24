package httpapi_test

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// TestTalkFileChatsBecomeGroups: migration 00276 turns a file's chat with
// messages into an ordinary private group, its members, keys and history
// as they were, and it goes on as one; an empty one is deleted; no other
// room is touched. Run twice (the next release repeats it) it changes
// nothing more.
func TestTalkFileChatsBecomeGroups(t *testing.T) {
	e := talkEnv(t)
	a, b, c := newTalker(t, e, "alice"), newTalker(t, e, "bob"), newTalker(t, e, "carol")
	fps := map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := e.app.Pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Rooms as the release before made them.
	fileRoom := func(name string, file int64) int64 {
		room := createRoom(t, a, "group", name, b.p.User)
		exec(`UPDATE talk_rooms SET kind = 'file', file_id = $2 WHERE id = $1`, room, file)
		return room
	}
	wrote, later, empty := fileRoom("Plan.txt", 71), fileRoom("Later.txt", 72), fileRoom("Empty.txt", 73)
	must(t, a.send(t, wrote, 1, "Section 2 needs numbers", fps), 200)
	exec(`INSERT INTO talk_scheduled (room_id, sender_id, client_id, gen, body, send_at)
		VALUES ($1, $2, '\x00112233445566778899aabbccddeeff', 1, '\x00', now() + interval '1 day')`, later, a.p.User)
	other := createRoom(t, a, "group", "Empty group", b.p.User)

	raw, err := os.ReadFile("../db/migrations/00276_talk_no_file_chats.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- +goose Down")
	for range 2 {
		exec(up)
	}

	if listRoom(t, a, empty) != nil {
		t.Error("the empty file chat is still there")
	}
	if listRoom(t, a, other) == nil || listRoom(t, a, later) == nil {
		t.Error("a group, or a chat with a message to send later, went")
	}
	for _, tk := range []*talker{a, b} {
		r := listRoom(t, tk, wrote)
		if r == nil || r["kind"] != "group" || r["name"] != "Plan.txt" || r["standard"] == true || r["link"] != nil || r["members"].(float64) != 2 || r["waiting"] == true {
			t.Fatalf("the chat for %d: %v", tk.p.User, r)
		}
		if n := len(must(t, tk.do("GET", roomPath(wrote, "/messages"), nil), 200).body["messages"].([]any)); n != 1 {
			t.Fatalf("%d messages, want 1", n)
		}
	}
	// It goes on in the same keys, is nobody else's, and can be left.
	b.keys[roomKeyName(wrote, 1)] = a.keys[roomKeyName(wrote, 1)]
	must(t, b.send(t, wrote, 1, "On it", nil), 200)
	must(t, c.do("GET", roomPath(wrote, "/messages"), nil), 404)
	must(t, b.do("DELETE", roomPath(wrote, fmt.Sprintf("/members/%d", b.p.User)), nil), 204)
	// The route that made them is gone.
	must(t, a.do("POST", "/api/v1/talk/files/71/room", nil), 404)
}
