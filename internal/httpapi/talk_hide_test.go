package httpapi_test

import (
	"fmt"
	"testing"
)

// Hiding a chat (internal/talk rooms.go Hide): a direct chat leaves the
// person's list (every device), not the other person's; a new message
// brings it back; starting the chat again does too; Note to self the
// same; a group or a file's chat cannot be hidden (it is left), and a
// non-member learns nothing.
func TestTalkHide(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carol")
	room := createRoom(t, a, "direct", "", b.p.User)
	members := map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}
	must(t, a.send(t, room, 1, "Lunch?", members), 200)
	hide := fmt.Sprintf("/api/v1/talk/rooms/%d/hide", room)

	lines, stop := openStream(t, b.client)
	defer stop()
	must(t, b.do("PUT", hide, nil), 204)
	waitFor(t, lines, fmt.Sprintf(`"room":%d`, room))
	if listRoom(t, b, room) != nil || listRoom(t, a, room) == nil {
		t.Fatal("hidden for Bob alone")
	}
	must(t, c.do("PUT", hide, nil), 404)

	// A new message: back in Bob's list, unread.
	must(t, a.send(t, room, 1, "Tomorrow then", nil), 200)
	if r := listRoom(t, b, room); r == nil || r["unread"].(float64) != 2 {
		t.Fatalf("after a new message, Bob's chat: %v", r)
	}

	// Hidden again, then started again from New chat: the same chat, back.
	must(t, b.do("PUT", hide, nil), 204)
	again := createRoom(t, b, "direct", "", a.p.User)
	if again != room || listRoom(t, b, room) == nil {
		t.Fatalf("started again: room %d (was %d), listed %v", again, room, listRoom(t, b, room) != nil)
	}

	// Note to self: hidden, then opened again from New.
	self := int64(must(t, a.do("POST", "/api/v1/talk/self", nil), 200).body["id"].(float64))
	must(t, a.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/hide", self), nil), 204)
	if listRoom(t, a, self) != nil {
		t.Fatal("Note to self still listed")
	}
	if id := int64(must(t, a.do("POST", "/api/v1/talk/self", nil), 200).body["id"].(float64)); id != self || listRoom(t, a, self) == nil {
		t.Fatalf("Note to self opened again: %d (was %d)", id, self)
	}

	// A group is left, not hidden.
	group := createRoom(t, a, "group", "Plans", b.p.User)
	must(t, a.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/hide", group), nil), 422)
	if listRoom(t, a, group) == nil {
		t.Fatal("a group hidden")
	}
}

// A call in a chat someone hid rings for them: the chat is back in their
// list.
func TestTalkHiddenChatRings(t *testing.T) {
	e, _ := callsEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	room := createRoom(t, a, "direct", "", b.p.User)
	must(t, a.send(t, room, 1, "hello", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	must(t, b.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/hide", room), nil), 204)
	seq := a.notice(t, room, 1, 0, `{"v":1,"notice":"call","video":false,"key":"x"}`)
	must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/calls", room), map[string]any{"seq": seq, "video": false}), 200)
	if listRoom(t, b, room) == nil {
		t.Fatal("the call's chat is still hidden for Bob")
	}
}
