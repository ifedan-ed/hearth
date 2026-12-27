package httpapi_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"hearth/internal/db/store"
	"hearth/internal/talk/talktest"
)

// "Delete for me" (internal/talk remove.go; docs/decisions.md).

// remove removes messages of a room for the person.
func (tk *talker) remove(room int64, seqs ...int64) resp {
	return tk.do("POST", roomPath(room, "/removed"), map[string]any{"seqs": seqs})
}

// removedOf is the whole set the server gives a device catching up.
func removedOf(t *testing.T, tk *talker, room int64) []int64 {
	t.Helper()
	var out []int64
	for _, s := range must(t, tk.do("GET", roomPath(room, "/removed"), nil), 200).body["seqs"].([]any) {
		out = append(out, pnum(s))
	}
	return out
}

// TestTalkRemoveMessages: in a chat of either kind, Bob removes messages
// for himself, his own and Alice's: gone from all he reads, on every
// device, live and on catching up; Alice keeps them and is told nothing.
func TestTalkRemoveMessages(t *testing.T) {
	for _, standard := range []bool{false, true} {
		t.Run(map[bool]string{false: "Encrypted", true: "Standard"}[standard], func(t *testing.T) {
			e := talkEnv(t)
			a, b, c := newTalker(t, e, "alice"), newTalker(t, e, "bob"), newTalker(t, e, "carol")
			var room int64
			// write sends a message of a kind about another (ref) in the
			// room, as the room keeps it, and gives its number.
			write := func(tk *talker, kind int16, ref int64, payload string) int64 {
				t.Helper()
				body := plainBody(room, tk.p.User, kind, ref, payload)
				if !standard {
					body = tk.p.Seal(tk.keys[roomKeyName(room, 1)], talktest.Head{Kind: byte(kind), Room: room, Generation: 1, Ref: ref}, []byte(payload))
				}
				m := map[string]any{"body": body}
				if kind == 1 && ref == 0 {
					m["media"] = "file"
				}
				return pnum(must(t, tk.do("POST", roomPath(room, "/messages"), m), 200).body["seq"])
			}
			text := func(s string) string { return fmt.Sprintf(`{"v":1,"text":%q}`, s) }
			if standard {
				room = makeRoom(t, a, "group", "Plans", true, []int64{b.p.User})
				a.say(t, room, "first")
			} else {
				room = createRoom(t, a, "direct", "", b.p.User)
				must(t, a.send(t, room, 1, "first", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
				b.keys[roomKeyName(room, 1)] = a.keys[roomKeyName(room, 1)]
			}
			root := write(a, 1, 0, text("the heron stands")) // 2
			own := write(b, 1, 0, text("mine"))              // 3
			r1 := write(a, 1, root, text("a reply"))         // 4
			r2 := write(b, 1, root, text("another"))         // 5
			last := write(a, 1, 0, text("the last heron"))   // 6
			must(t, b.do("PUT", roomPath(room, fmt.Sprintf("/pins/%d", last)), nil), 204)

			// Nobody else's room, and never an empty or endless list.
			must(t, c.remove(room, 1), 404)
			must(t, c.do("GET", roomPath(room, "/removed"), nil), 404)
			must(t, b.remove(room), 422)
			must(t, b.remove(room, make([]int64, 501)...), 422)

			// Bob's other device hears of it; Alice's does not.
			d2 := e.client()
			must(t, d2.signin("bob", pw), 200)
			lines, stop := openStream(t, d2)
			defer stop()
			hers, stopHers := openStream(t, a.client)
			defer stopHers()

			// Unread before: the last message. Removed unread, it does not
			// count; the line is the message before it; no pin is left.
			if r := listRoom(t, b, room); r["unread"].(float64) != 1 || r["pinned"] != true || r["removed"] != nil {
				t.Fatalf("before: %v", r)
			}
			// A few hundred numbers in one call, most of which are nothing.
			many := []int64{last, own}
			for i := int64(1000); i < 1400; i++ {
				many = append(many, i)
			}
			if n := pnum(must(t, b.remove(room, many...), 200).body["removed"]); n != 2 {
				t.Fatalf("%d removed, want 2", n)
			}
			waitFor(t, lines, fmt.Sprintf(`"seqs":[%d,%d]`, own, last))
			r := listRoom(t, b, room)
			if r["unread"].(float64) != 0 || r["pinned"] == true || pnum(r["removed"]) != 2 || pnum(r["last"].(map[string]any)["seq"]) != root {
				t.Fatalf("Bob's room: %v", r)
			}
			if n, err := store.New(e.app.Pool).TalkUnreadTotal(t.Context(), store.TalkUnreadTotalParams{UserID: b.p.User, Between: true}); err != nil || n != 0 {
				t.Fatalf("the phone's badge: %d (%v)", n, err)
			}
			// Said again, after being offline: nothing changes.
			if n := pnum(must(t, b.remove(room, last, own), 200).body["removed"]); n != 2 {
				t.Fatalf("again: %d", n)
			}
			// What is said of it later is not Bob's either.
			write(a, 2, last, text("the last heron flies"))
			for _, q := range []string{"", "?after=0"} {
				got := seqs(t, b, room, q)
				slices.Sort(got)
				if !slices.Equal(got, []int64{1, root}) {
					t.Fatalf("Bob reads %v (%s)", got, q)
				}
			}
			if n := len(must(t, b.do("GET", roomPath(room, "/pins"), nil), 200).body["pins"].([]any)); n != 0 {
				t.Fatalf("%d pins", n)
			}
			files := func(tk *talker) int {
				t.Helper()
				return len(must(t, tk.do("GET", roomPath(room, "/media?kind=file"), nil), 200).body["messages"].([]any))
			}
			if files(b) != files(a)-2 {
				t.Fatalf("files: Bob %d, Alice %d", files(b), files(a))
			}
			// A device that was offline, and a new one, take the set.
			if got := removedOf(t, b, room); !slices.Equal(got, []int64{own, last}) {
				t.Fatalf("the set: %v", got)
			}

			// A reply: gone from the thread and its counts, the thread stays.
			replies := func() float64 {
				t.Helper()
				for _, m := range must(t, b.do("GET", roomPath(room, "/messages"), nil), 200).body["messages"].([]any) {
					if m := m.(map[string]any); pnum(m["seq"]) == root && m["thread"] != nil {
						return m["thread"].(map[string]any)["replies"].(float64)
					}
				}
				return 0
			}
			r3 := write(a, 1, root, text("unread reply"))
			if got := listRoom(t, b, room)["threadUnread"].(float64); got != 1 {
				t.Fatalf("thread unread %v", got)
			}
			must(t, b.remove(room, r1, r3), 200)
			waitFor(t, lines, fmt.Sprintf(`"root":%d,"seqs":[%d,%d]`, root, r1, r3))
			th := must(t, b.do("GET", roomPath(room, fmt.Sprintf("/threads/%d", root)), nil), 200).body["messages"].([]any)
			if len(th) != 2 || pnum(th[1].(map[string]any)["seq"]) != r2 || replies() != 1 {
				t.Fatalf("the thread: %v, %v replies", th, replies())
			}
			if got := listRoom(t, b, room)["threadUnread"].(float64); got != 0 {
				t.Fatalf("thread unread after %v", got)
			}

			// The thread's first message: the thread goes with it, and new
			// replies do not concern Bob.
			must(t, b.remove(room, root), 200)
			must(t, b.do("GET", roomPath(room, fmt.Sprintf("/threads/%d", root)), nil), 404)
			write(a, 1, root, text("hm"))
			if n := len(must(t, b.do("GET", "/api/v1/talk/threads", nil), 200).body["threads"].([]any)); n != 0 {
				t.Fatalf("%d threads", n)
			}
			if got := listRoom(t, b, room)["threadUnread"].(float64); got != 0 {
				t.Fatalf("unread in a thread that is gone: %v", got)
			}

			// Alice has it all, and heard nothing.
			if got := seqs(t, a, room, ""); !slices.Contains(got, last) || !slices.Contains(got, own) || !slices.Contains(got, root) {
				t.Fatalf("Alice reads %v", got)
			}
			if r := listRoom(t, a, room); r["pinned"] != true || r["removed"] != nil {
				t.Fatalf("Alice's room: %v", r)
			}
			write(b, 4, 1, `{"v":1,"emoji":"👍","on":true}`)
			for heard := false; !heard; {
				l := <-hers
				if strings.Contains(l, `"t":"removed"`) {
					t.Fatal("Alice is told")
				}
				heard = strings.Contains(l, `"kind":4`)
			}

			if standard {
				hits := func(tk *talker) bool {
					return strings.Contains(string(must(t, tk.do("GET", "/api/v1/talk/search?q=heron", nil), 200).raw), "<<heron")
				}
				if hits(b) || !hits(a) {
					t.Fatalf("search: Bob %v, Alice %v", hits(b), hits(a))
				}
				if got, err := e.app.Talk.RecentLines(t.Context(), b.p.User, room, 0, 10); err != nil || len(got) != 1 {
					t.Fatalf("the Copilot reads %v (%v)", got, err)
				}
			}
			// A person under a legal hold may: nothing leaves the server.
			if _, err := e.app.Pool.Exec(t.Context(), `INSERT INTO legal_holds (user_id) VALUES ($1)`, b.p.User); err != nil {
				t.Fatal(err)
			}
			must(t, b.remove(room, 1), 200)
			if got := listRoom(t, b, room); got["last"] != nil {
				t.Fatalf("a line of an empty chat: %v", got)
			}
			// The rows go with the room.
			if _, err := e.app.Pool.Exec(t.Context(), `DELETE FROM talk_rooms WHERE id = $1`, room); err != nil {
				t.Fatal(err)
			}
			if n := count(t, e, `SELECT count(*) FROM talk_removed`); n != 0 {
				t.Fatalf("%d rows left", n)
			}
		})
	}
}
