package httpapi_test

import (
	"fmt"
	"testing"

	"hearth/internal/audit"
)

// Administration > Talk > Chats (internal/talk admin.go): an admin makes a
// group chat owned by someone else with the members chosen (Standard by
// default, Encrypted when asked), is not in it, and it works as any group
// (its owner writes the first message); a guest cannot own one; the
// admin's list finds group chats by name with their owner; ownership goes
// to a member (the old owner stays, as a member), also in a chat whose
// owner left, never to someone outside the chat or in a direct chat;
// every change is in the audit log, and people who are not admins are
// refused every route.
func TestTalkAdminRooms(t *testing.T) {
	e := talkEnv(t)
	admin := botAdmin(t, e)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carol")
	g := newTalkerAs(t, e, "gina", "guest")

	// Made for Alice, with Bob: Standard, Alice its owner, the admin not
	// in it.
	made := must(t, admin.do("POST", "/api/v1/admin/talk/rooms", map[string]any{"owner": a.p.User, "name": "Server alerts", "members": []int64{b.p.User, a.p.User}}), 200)
	room := int64(made.body["id"].(float64))
	ra, rb := listRoom(t, a, room), listRoom(t, b, room)
	if ra == nil || rb == nil || ra["role"] != "owner" || rb["role"] != "member" || ra["standard"] != true || ra["members"].(float64) != 2 {
		t.Fatalf("the chat as Alice and Bob see it: %v / %v", ra, rb)
	}
	if n := e.dbCount(`SELECT count(*) FROM talk_members WHERE room_id = $1`, room); n != 2 {
		t.Fatalf("%d members, want Alice and Bob alone", n)
	}
	// It works: Alice writes, Bob reads.
	botSay(t, a, room, "Disk at 91%")
	if rb := listRoom(t, b, room); rb["unread"].(float64) != 1 {
		t.Fatalf("Bob's unread: %v", rb["unread"])
	}
	if n := e.dbCount(`SELECT count(*) FROM audit_log WHERE action = $1 AND target_id = $2 AND details->>'owner' = $3`, audit.TalkRoomMadeFor, fmt.Sprint(room), fmt.Sprint(a.p.User)); n != 1 {
		t.Fatalf("%d audit rows for the chat made", n)
	}

	// Encrypted when asked: the owner's first message makes generation 1.
	enc := int64(must(t, admin.do("POST", "/api/v1/admin/talk/rooms", map[string]any{"owner": a.p.User, "name": "Board", "members": []int64{b.p.User}, "standard": false}), 200).body["id"].(float64))
	if r := listRoom(t, a, enc); r["standard"] != false {
		t.Fatalf("an Encrypted chat made Standard: %v", r)
	}
	must(t, a.send(t, enc, 1, "Minutes attached", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)

	// A guest owns nothing; nobody but an admin makes one.
	must(t, admin.do("POST", "/api/v1/admin/talk/rooms", map[string]any{"owner": g.p.User, "name": "Guests", "members": []int64{}}), 422)
	must(t, a.do("POST", "/api/v1/admin/talk/rooms", map[string]any{"owner": a.p.User, "name": "Mine", "members": []int64{}}), 403)

	// The admin's list: by name, with the owner.
	found := must(t, admin.do("GET", "/api/v1/admin/talk/rooms?q=alert", nil), 200).body["rooms"].([]any)
	if len(found) != 1 || found[0].(map[string]any)["owner"].(map[string]any)["username"] != "alice" {
		t.Fatalf("found: %v", found)
	}
	if recent := must(t, admin.do("GET", "/api/v1/admin/talk/rooms", nil), 200).body["rooms"].([]any); len(recent) != 2 {
		t.Fatalf("recent: %v", recent)
	}
	if ms := must(t, admin.do("GET", fmt.Sprintf("/api/v1/admin/talk/rooms/%d/members", room), nil), 200).body["members"].([]any); len(ms) != 2 {
		t.Fatalf("members: %v", ms)
	}
	must(t, b.do("GET", "/api/v1/admin/talk/rooms", nil), 403)

	// Ownership to Bob: Alice stays, as a member.
	owner := fmt.Sprintf("/api/v1/admin/talk/rooms/%d/owner", room)
	must(t, a.do("PUT", owner, map[string]any{"user": a.p.User}), 403)
	must(t, admin.do("PUT", owner, map[string]any{"user": b.p.User}), 204)
	if ra, rb := listRoom(t, a, room), listRoom(t, b, room); ra["role"] != "member" || rb["role"] != "owner" {
		t.Fatalf("after the change: Alice %v, Bob %v", ra["role"], rb["role"])
	}
	if n := e.dbCount(`SELECT count(*) FROM audit_log WHERE action = $1 AND target_id = $2 AND details->>'to' = $3`, audit.TalkOwnerChanged, fmt.Sprint(room), fmt.Sprint(b.p.User)); n != 1 {
		t.Fatalf("%d audit rows for the owner changed", n)
	}
	// Never to someone outside the chat, a guest, or in a direct chat.
	must(t, admin.do("PUT", owner, map[string]any{"user": c.p.User}), 422)
	must(t, admin.do("PUT", owner, map[string]any{"user": g.p.User}), 422)
	direct := createRoom(t, a, "direct", "", b.p.User)
	must(t, admin.do("PUT", fmt.Sprintf("/api/v1/admin/talk/rooms/%d/owner", direct), map[string]any{"user": b.p.User}), 422)
	must(t, admin.do("PUT", "/api/v1/admin/talk/rooms/999999/owner", map[string]any{"user": b.p.User}), 404)

	// Its owner left: the list says so, and a member takes it over.
	must(t, b.do("DELETE", fmt.Sprintf("/api/v1/talk/rooms/%d/members/%d", room, b.p.User), nil), 204)
	found = must(t, admin.do("GET", "/api/v1/admin/talk/rooms?q=alert", nil), 200).body["rooms"].([]any)
	if _, has := found[0].(map[string]any)["owner"]; has {
		t.Fatalf("an owner for a chat its owner left: %v", found)
	}
	must(t, admin.do("PUT", owner, map[string]any{"user": a.p.User}), 204)
	if ra := listRoom(t, a, room); ra["role"] != "owner" {
		t.Fatalf("Alice's role: %v", ra["role"])
	}
}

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
