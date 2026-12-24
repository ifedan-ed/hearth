package httpapi_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/talk/talktest"
)

// Deleting a chat (internal/talk deletechat.go; docs/decisions.md) and
// marking one unread.

// seqs are the numbers of the messages a page of the chat gives someone.
func seqs(t *testing.T, tk *talker, room int64, query string) []int64 {
	t.Helper()
	var out []int64
	for _, m := range must(t, tk.do("GET", roomPath(room, "/messages"+query), nil), 200).body["messages"].([]any) {
		out = append(out, pnum(m.(map[string]any)["seq"]))
	}
	return out
}

func count(t *testing.T, e *env, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := e.app.Pool.QueryRow(t.Context(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestTalkDeleteChatForMe: a direct Encrypted chat deleted by Bob is gone
// from his list and his history on every device, whole for Alice, who is
// not told and sees nothing read; her next message brings it back with
// that message alone. Deleted by both, nothing of it is left on the
// server, and it still goes on.
func TestTalkDeleteChatForMe(t *testing.T) {
	e := talkEnv(t)
	a, b, c := newTalker(t, e, "alice"), newTalker(t, e, "bob"), newTalker(t, e, "carol")
	room := createRoom(t, a, "direct", "", b.p.User)
	must(t, a.send(t, room, 1, "Lunch?", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	b.keys[roomKeyName(room, 1)] = a.keys[roomKeyName(room, 1)]
	must(t, a.send(t, room, 1, "At one", nil), 200)
	must(t, b.reply(t, room, 1, 1, "Yes"), 200)
	must(t, b.do("PUT", roomPath(room, "/pins/2"), nil), 204)
	must(t, b.do("PUT", roomPath(room, "/favourite"), map[string]any{"on": true}), 204)
	must(t, b.do("PUT", roomPath(room, "/mute"), map[string]any{"on": true}), 204)
	must(t, b.do("POST", roomPath(room, "/scheduled"), map[string]any{"body": b.sealed(room, 1, 0, "Later"), "at": time.Now().Add(time.Hour)}), 200)
	read := listRoom(t, a, room)["peerRead"]

	// Only a member, and only with who it is for named.
	must(t, c.do("DELETE", roomPath(room, "?for=me"), nil), 404)
	must(t, b.do("DELETE", roomPath(room, ""), nil), 422)
	must(t, b.do("DELETE", roomPath(room, "?for=everyone"), nil), 403)

	lines, stop := openStream(t, b.client)
	defer stop()
	must(t, b.do("DELETE", roomPath(room, "?for=me"), nil), 204)
	waitFor(t, lines, fmt.Sprintf(`"room":%d`, room))
	if listRoom(t, b, room) != nil {
		t.Fatal("still in Bob's list")
	}
	for _, q := range []string{"", "?after=0", "?before=3"} {
		if got := seqs(t, b, room, q); len(got) != 0 {
			t.Fatalf("Bob still reads %v (%s)", got, q)
		}
	}
	must(t, b.do("GET", roomPath(room, "/threads/1"), nil), 404)
	if n := len(must(t, b.do("GET", roomPath(room, "/pins"), nil), 200).body["pins"].([]any)); n != 0 {
		t.Fatalf("%d pins left for Bob", n)
	}
	if n := count(t, e, `SELECT count(*) FROM talk_scheduled WHERE room_id = $1`, room); n != 0 {
		t.Fatal("Bob's message to send later is still to be sent")
	}
	// Alice has everything, and no read mark she did not have.
	if got := seqs(t, a, room, ""); len(got) != 2 {
		t.Fatalf("Alice reads %v", got)
	}
	if r := listRoom(t, a, room); r["peerRead"] != read || r["pinned"] != true {
		t.Fatalf("Alice's chat changed: %v", r)
	}

	// Her next message: the chat is back, with it alone, still muted, out
	// of the favourites.
	must(t, a.send(t, room, 1, "Tomorrow then", nil), 200)
	r := listRoom(t, b, room)
	if r == nil || r["unread"].(float64) != 1 || r["muted"] != true || r["favourite"] != false || r["pinned"] == true || pnum(r["cleared"]) != 3 {
		t.Fatalf("Bob's chat back: %v", r)
	}
	if got := seqs(t, b, room, ""); len(got) != 1 || got[0] != 4 {
		t.Fatalf("Bob reads %v, want the new message alone", got)
	}
	// A reply in the old thread, whose first message was Alice's, does not
	// concern Bob; one to a message of his own would not either.
	must(t, a.reply(t, room, 1, 1, "Hm"), 200)
	if n := count(t, e, `SELECT count(*) FROM talk_thread_members WHERE room_id = $1 AND user_id = $2`, room, b.p.User); n != 0 {
		t.Fatal("Bob is back in a thread he deleted")
	}

	// Deleted, and started again by himself: the same chat, empty.
	must(t, b.do("DELETE", roomPath(room, "?for=me"), nil), 204)
	if again := createRoom(t, b, "direct", "", a.p.User); again != room {
		t.Fatalf("started again in room %d, not %d", again, room)
	}
	if r := listRoom(t, b, room); r == nil || r["last"] != nil || len(seqs(t, b, room, "")) != 0 {
		t.Fatalf("started again: %v", r)
	}
	// Alice deletes hers too: nothing is left to anyone, nor on the server.
	must(t, a.do("DELETE", roomPath(room, "?for=me"), nil), 204)
	for _, tbl := range []string{"talk_messages", "talk_threads", "talk_pins", "talk_attachments", "talk_media"} {
		if n := count(t, e, `SELECT count(*) FROM `+tbl+` WHERE room_id = $1`, room); n != 0 {
			t.Errorf("%d rows of %s left", n, tbl)
		}
	}
	// It goes on in the same keys.
	must(t, b.send(t, room, 1, "New page", nil), 200)
	if r := listRoom(t, a, room); r == nil || r["unread"].(float64) != 1 || r["waiting"] == true {
		t.Fatalf("after both deleted: %v", r)
	}
}

// TestTalkDeleteChatStandard: in a Standard group one's own deletion takes
// the history out of one's search and what the Copilot reads for one; one
// stays a member and the next message brings it back.
func TestTalkDeleteChatStandard(t *testing.T) {
	e := talkEnv(t)
	a, b := newTalker(t, e, "alice"), newTalker(t, e, "bob")
	room := makeRoom(t, a, "group", "Plans", true, []int64{b.p.User})
	a.say(t, room, "the heron stands by the river")
	must(t, b.do("DELETE", roomPath(room, "?for=me"), nil), 204)
	if listRoom(t, b, room) != nil {
		t.Fatal("still listed")
	}
	found := func(tk *talker) bool {
		return strings.Contains(string(must(t, tk.do("GET", "/api/v1/talk/search?q=heron", nil), 200).raw), "heron")
	}
	if found(b) || !found(a) {
		t.Fatalf("search: Bob %v, Alice %v", found(b), found(a))
	}
	for uid, want := range map[int64]int{a.p.User: 1, b.p.User: 0} {
		if lines, err := e.app.Talk.RecentLines(t.Context(), uid, room, 0, 10); err != nil || len(lines) != want {
			t.Fatalf("the Copilot reads %d lines for %d, want %d (%v)", len(lines), uid, want, err)
		}
	}
	a.say(t, room, "and flies")
	if r := listRoom(t, b, room); r == nil || r["unread"].(float64) != 1 {
		t.Fatalf("back with the next message: %v", r)
	}
	// A group's messages stay for whoever joins later, even when all
	// members deleted theirs.
	must(t, a.do("DELETE", roomPath(room, "?for=me"), nil), 204)
	must(t, b.do("DELETE", roomPath(room, "?for=me"), nil), 204)
	if n := count(t, e, `SELECT count(*) FROM talk_messages WHERE room_id = $1`, room); n != 2 {
		t.Fatalf("%d messages of the group left, want 2", n)
	}
}

// TestTalkDeleteChatForEveryone: a group's owner alone deletes it, for
// all; nobody under a legal hold loses what they wrote.
func TestTalkDeleteChatForEveryone(t *testing.T) {
	e := talkEnv(t)
	a, b := newTalker(t, e, "alice"), newTalker(t, e, "bob")
	room := makeRoom(t, a, "group", "Plans", true, []int64{b.p.User})
	a.say(t, room, "one")
	b.say(t, room, "two")
	if _, err := e.app.Pool.Exec(t.Context(), `INSERT INTO notifications (user_id, kind, subject, link) VALUES
		($1, 'talk', 'New replies in a thread in Plans', $2), ($1, 'talk', 'Elsewhere', $3)`,
		b.p.User, fmt.Sprintf("/talk/r/%d?thread=1", room), fmt.Sprintf("/talk/r/%d1", room)); err != nil {
		t.Fatal(err)
	}
	must(t, b.do("DELETE", roomPath(room, "?for=everyone"), nil), 403)
	if _, err := e.app.Pool.Exec(t.Context(), `INSERT INTO legal_holds (user_id) VALUES ($1)`, b.p.User); err != nil {
		t.Fatal(err)
	}
	if r := must(t, a.do("DELETE", roomPath(room, "?for=everyone"), nil), 403); r.code() != "legal_hold" {
		t.Fatalf("code %s", r.code())
	}
	if _, err := e.app.Pool.Exec(t.Context(), `DELETE FROM legal_holds`); err != nil {
		t.Fatal(err)
	}
	lines, stop := openStream(t, b.client)
	defer stop()
	must(t, a.do("DELETE", roomPath(room, "?for=everyone"), nil), 204)
	waitFor(t, lines, fmt.Sprintf(`"room":%d`, room))
	if listRoom(t, a, room) != nil || listRoom(t, b, room) != nil {
		t.Fatal("still listed")
	}
	must(t, b.do("GET", roomPath(room, "/messages"), nil), 404)
	if n := count(t, e, `SELECT count(*) FROM talk_messages WHERE room_id = $1`, room); n != 0 {
		t.Fatalf("%d messages left", n)
	}
	if n := count(t, e, `SELECT count(*) FROM notifications WHERE user_id = $1 AND kind = 'talk'`, b.p.User); n != 1 {
		t.Fatalf("Bob has %d Talk notices, want the other chat's alone", n)
	}
	// A direct chat is nobody's to delete for the other.
	direct := createRoom(t, a, "direct", "", b.p.User)
	must(t, a.do("DELETE", roomPath(direct, "?for=everyone"), nil), 403)
}

// TestTalkDeleteChatHeldAndSelf: a Note to self goes from the server with
// its deletion, unless its writer is under a legal hold.
func TestTalkDeleteChatHeldAndSelf(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	self := pnum(must(t, a.do("POST", "/api/v1/talk/self", nil), 200).body["id"])
	must(t, a.send(t, self, 1, "Milk", map[int64]string{a.p.User: a.p.Fingerprint()}), 200)
	if _, err := e.app.Pool.Exec(t.Context(), `INSERT INTO legal_holds (user_id) VALUES ($1)`, a.p.User); err != nil {
		t.Fatal(err)
	}
	left := func() int { return count(t, e, `SELECT count(*) FROM talk_messages WHERE room_id = $1`, self) }
	must(t, a.do("DELETE", roomPath(self, "?for=me"), nil), 204)
	if left() != 1 || listRoom(t, a, self) != nil {
		t.Fatal("held: the messages must stay on the server, and leave the list")
	}
	if _, err := e.app.Pool.Exec(t.Context(), `DELETE FROM legal_holds`); err != nil {
		t.Fatal(err)
	}
	must(t, a.do("DELETE", roomPath(self, "?for=me"), nil), 204)
	if left() != 0 {
		t.Fatal("the notes are still on the server")
	}
	if id := pnum(must(t, a.do("POST", "/api/v1/talk/self", nil), 200).body["id"]); id != self || listRoom(t, a, self) == nil {
		t.Fatal("Note to self does not come back")
	}
}

// TestTalkDeleteChatUnderCall: refused while a call goes on.
func TestTalkDeleteChatUnderCall(t *testing.T) {
	e, _ := callsEnv(t)
	a, b := newTalker(t, e, "alice"), newTalker(t, e, "bob")
	room := createRoom(t, a, "direct", "", b.p.User)
	must(t, a.send(t, room, 1, "hello", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	seq := a.notice(t, room, 1, 0, `{"v":1,"notice":"call","video":false,"key":"x"}`)
	must(t, a.do("POST", roomPath(room, "/calls"), map[string]any{"seq": seq, "video": false}), 200)
	if r := must(t, b.do("DELETE", roomPath(room, "?for=me"), nil), 409); r.code() != "talk_call_going" {
		t.Fatalf("code %s", r.code())
	}
	if len(seqs(t, b, room, "")) == 0 {
		t.Fatal("refused, and yet cleared")
	}
}

// TestTalkMarkUnread: counts one until read or written in, on the
// person's side only.
func TestTalkMarkUnread(t *testing.T) {
	e := talkEnv(t)
	a, b := newTalker(t, e, "alice"), newTalker(t, e, "bob")
	room := createRoom(t, a, "direct", "", b.p.User)
	must(t, a.send(t, room, 1, "Hi", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	b.keys[roomKeyName(room, 1)] = a.keys[roomKeyName(room, 1)]
	unread := func(want float64, why string) {
		t.Helper()
		if r := listRoom(t, b, room); r["unread"].(float64) != want {
			t.Fatalf("%s: unread %v, want %v", why, r["unread"], want)
		}
	}
	must(t, b.do("PUT", roomPath(room, "/read"), map[string]any{"seq": 1}), 200)
	unread(0, "read")
	must(t, b.do("PUT", roomPath(room, "/unread"), nil), 204)
	unread(1, "marked")
	if r := listRoom(t, a, room); pnum(r["peerRead"]) != 1 || r["unreadMark"] == true {
		t.Fatalf("Alice sees it: %v", r)
	}
	must(t, b.do("PUT", roomPath(room, "/read"), map[string]any{"seq": 1}), 200)
	unread(0, "read again")
	must(t, b.do("PUT", roomPath(room, "/unread"), nil), 204)
	must(t, b.send(t, room, 1, "Hello", nil), 200)
	unread(0, "written in")
}

// about sends what refers to a message (an edit, kind 2; a deletion, 3)
// in an Encrypted room.
func (tk *talker) about(t *testing.T, room int64, kind byte, ref int64, payload string) resp {
	t.Helper()
	body := tk.p.Seal(tk.keys[roomKeyName(room, 1)], talktest.Head{Kind: kind, Room: room, Generation: 1, Ref: ref}, []byte(payload))
	return tk.do("POST", roomPath(room, "/messages"), map[string]any{"body": body})
}

// TestTalkDeleteChatByBothReacted: a reaction, an edit or a reply to an
// old message between the two deletions of a direct chat keeps nothing of
// it on the server; a message written to the one who deleted first does,
// until they delete that too.
func TestTalkDeleteChatByBothReacted(t *testing.T) {
	e := talkEnv(t)
	a, b := newTalker(t, e, "alice"), newTalker(t, e, "bob")
	room := createRoom(t, a, "direct", "", b.p.User)
	must(t, a.send(t, room, 1, "Lunch?", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	left := func() int { return count(t, e, `SELECT count(*) FROM talk_messages WHERE room_id = $1`, room) }
	clear := func(tk *talker) {
		t.Helper()
		must(t, tk.do("DELETE", roomPath(room, "?for=me"), nil), 204)
	}
	clear(b)
	must(t, a.react(t, room, 1, 1, "👍", true), 200)
	must(t, a.about(t, room, 2, 1, `{"v":1,"text":"Lunch at one?"}`), 200)
	must(t, a.reply(t, room, 1, 1, "Hm"), 200)
	clear(a)
	if n := left(); n != 0 {
		t.Fatalf("%d messages left on the server after both deleted the chat", n)
	}

	// Something Bob can still read is kept for him.
	must(t, a.send(t, room, 1, "New page", nil), 200)
	clear(a)
	if n := left(); n != 1 || len(seqs(t, b, room, "")) != 1 {
		t.Fatalf("%d messages left, want the one Bob can read", n)
	}
	clear(b)
	if n := left(); n != 0 {
		t.Fatalf("%d messages left after Bob deleted it too", n)
	}
}

// TestTalkDeleteChatThenEdited: what is said of an old message after
// someone deleted the chat (its new words above all) is not given to them:
// not in pages, not live, not in the search or to the Copilot.
func TestTalkDeleteChatThenEdited(t *testing.T) {
	e := talkEnv(t)
	a, b := newTalker(t, e, "alice"), newTalker(t, e, "bob")
	room := createRoom(t, a, "direct", "", b.p.User)
	must(t, a.send(t, room, 1, "Lunch?", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	plain := makeRoom(t, a, "group", "Plans", true, []int64{b.p.User})
	old := a.say(t, plain, "the heron stands")
	for _, r := range []int64{room, plain} {
		must(t, b.do("DELETE", roomPath(r, "?for=me"), nil), 204)
	}
	lines, stop := openStream(t, b.client)
	defer stop()

	must(t, a.about(t, room, 2, 1, `{"v":1,"text":"Lunch at one?"}`), 200)
	must(t, a.react(t, room, 1, 1, "👍", true), 200)
	must(t, a.do("POST", roomPath(plain, "/messages"), map[string]any{"body": plainBody(plain, a.p.User, 2, old, `{"v":1,"text":"the heron flies"}`)}), 200)
	for _, r := range []int64{room, plain} {
		for _, q := range []string{"", "?after=0"} {
			if got := seqs(t, b, r, q); len(got) != 0 {
				t.Errorf("room %d%s: Bob is given %v", r, q, got)
			}
		}
		if listRoom(t, b, r) != nil {
			t.Errorf("room %d is back in Bob's list", r)
		}
	}
	if strings.Contains(string(must(t, b.do("GET", "/api/v1/talk/search?q=heron", nil), 200).raw), "heron") {
		t.Error("the search finds the edit for Bob")
	}
	if got, err := e.app.Talk.RecentLines(t.Context(), b.p.User, plain, 0, 10); err != nil || len(got) != 0 {
		t.Errorf("the Copilot reads %d lines for Bob (%v)", len(got), err)
	}
	if n := len(seqs(t, a, room, "")); n != 3 {
		t.Errorf("Alice has %d of her chat's 3", n)
	}

	// A new message, and an edit of that one, are Bob's; the stream gave
	// him nothing before them.
	must(t, a.send(t, room, 1, "Tomorrow then", nil), 200)
	must(t, a.about(t, room, 2, 4, `{"v":1,"text":"Tomorrow at one"}`), 200)
	for {
		select {
		case l := <-lines:
			if !strings.Contains(l, `"t":"message"`) {
				continue
			}
			if !strings.Contains(l, `"seq":4`) {
				t.Fatalf("Bob's stream gave him %s", l)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("the new message did not reach Bob")
		}
		break
	}
	if got := seqs(t, b, room, "?after=0"); len(got) != 2 || got[0] != 4 || got[1] != 5 {
		t.Fatalf("Bob has %v, want the new message and its edit", got)
	}
}
