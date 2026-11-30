package httpapi_test

import (
	"fmt"
	"testing"
)

// TestTalkFileRoom: a file's own chat is made by the first person who
// opens it, joined by anyone who can read the file (and nobody else),
// named after the file as it is now, listed in Talk, and a member who
// joined after its first message is given the keys by a member's device
// (a key request), as a pending member of a group is.
func TestTalkFileRoom(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carol")
	file := upload(t, a.client, "/Plan.docx", "plan")
	open := func(cl *talker) resp { return cl.do("POST", fmt.Sprintf("/api/v1/talk/files/%d/room", file), nil) }
	room := int64(must(t, open(a), 200).body["id"].(float64))
	if again := int64(must(t, open(a), 200).body["id"].(float64)); again != room {
		t.Fatalf("a second room %d for the file (first %d)", again, room)
	}
	// Carol cannot read the file: no chat for her, and nothing said of it.
	must(t, open(c), 404)
	must(t, c.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), nil), 404)

	// Alice writes the first message (generation 1, for herself).
	must(t, a.send(t, room, 1, "Section 2 needs numbers", map[int64]string{a.p.User: a.p.Fingerprint()}), 200)

	// Shared with Bob: he opens the chat, joins it and waits for keys.
	shareTo(t, a.client, map[string]any{"path": "/Plan.docx", "type": "user", "withId": b.p.User, "permissions": 1})
	if got := int64(must(t, open(b), 200).body["id"].(float64)); got != room {
		t.Fatalf("bob got room %d, not %d", got, room)
	}
	var list map[string]any
	for _, r := range must(t, b.do("GET", "/api/v1/talk/rooms", nil), 200).body["rooms"].([]any) {
		if m := r.(map[string]any); int64(m["id"].(float64)) == room {
			list = m
		}
	}
	if list == nil || list["kind"] != "file" || list["name"] != "Plan.docx" || int64(list["file"].(float64)) != file || list["waiting"] != true {
		t.Fatalf("bob's list entry: %v", list)
	}
	// Alice's list asks her device to give Bob the keys.
	reqs := must(t, a.do("GET", "/api/v1/talk/rooms", nil), 200).body["requests"].([]any)
	if len(reqs) != 1 || int64(reqs[0].(map[string]any)["user"].(float64)) != b.p.User {
		t.Fatalf("alice's requests: %v", reqs)
	}
	// Renamed, the chat follows the next time it is opened.
	must(t, a.do("POST", "/api/v1/files/move", map[string]any{"from": "/Plan.docx", "to": "/Plan v2.docx"}), 200)
	open(a)
	for _, r := range must(t, a.do("GET", "/api/v1/talk/rooms", nil), 200).body["rooms"].([]any) {
		if m := r.(map[string]any); int64(m["id"].(float64)) == room && m["name"] != "Plan v2.docx" {
			t.Fatalf("name %v", m["name"])
		}
	}
	// Anyone may leave a file's chat.
	must(t, b.do("DELETE", fmt.Sprintf("/api/v1/talk/rooms/%d/members/%d", room, b.p.User), nil), 204)
}
