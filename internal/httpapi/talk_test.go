package httpapi_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/talk"
	"hearth/internal/talk/talktest"
)

// Talk's server through the API (internal/talk; docs/talk-format.md): keys
// and the sealed copy, rooms and members, sending in one order, catching
// up, read points across devices, presence, and that the server never
// holds a readable message. Messages are made by talktest, the tests' Go
// writer held to the Rust core's bytes by TestTalkVectors.

func talkEnv(t *testing.T) *env {
	return newEnv(t, talkOn)
}

func talkOn(c *config.Config) { c.Talk = config.Talk{Enabled: true, SealedCopyDefault: true} }

// talker is one signed-in person with Talk keys and the room keys they
// hold.
type talker struct {
	*client
	p      talktest.Person
	unlock []byte
	keys   map[string][]byte
}

func newTalker(t *testing.T, e *env, name string) *talker {
	t.Helper()
	return newTalkerAs(t, e, name, "user")
}

// newTalkerAs is newTalker for an account of a kind ("user", "guest").
func newTalkerAs(t *testing.T, e *env, name, kind string) *talker {
	t.Helper()
	u := e.user(name, false, kind)
	c := e.client()
	must(t, c.signin(name, pw), 200)
	tk := &talker{client: c, p: talktest.NewPerson(u.ID), keys: map[string][]byte{}}
	tk.unlock = make([]byte, 32)
	_, _ = rand.Read(tk.unlock)
	must(t, c.do("POST", "/api/v1/talk/keys", map[string]any{"public": tk.p.Public, "sealed": talktest.SealedIdentity(1), "unlock": tk.unlock}), 200)
	return tk
}

func roomKeyName(room int64, gen int32) string { return fmt.Sprintf("%d/%d", room, gen) }

// send seals text into the room with the key of gen; with fps it first
// makes that generation, wrapped for each of the given members.
func (tk *talker) send(t *testing.T, room int64, gen int32, text string, members map[int64]string) resp {
	t.Helper()
	key := tk.keys[roomKeyName(room, gen)]
	body := map[string]any{}
	if members != nil {
		key = make([]byte, 32)
		_, _ = rand.Read(key)
		// The real commitment of the key, so a room's sealed copy of it is
		// taken (talk_conversations_test.go).
		commit := talk.Commitment(key, room, gen)
		sig := tk.p.SignGeneration(room, gen, commit)
		wraps := []map[string]any{}
		for uid, fp := range members {
			wraps = append(wraps, map[string]any{"user": uid, "wrap": talktest.Wrap(fp)})
		}
		body["generation"] = map[string]any{"gen": gen, "commitment": commit, "signature": sig, "wraps": wraps}
	}
	tk.keys[roomKeyName(room, gen)] = key
	body["body"] = tk.p.Seal(key, talktest.Head{Kind: 1, Room: room, Generation: gen}, []byte(`{"v":1,"text":`+jsonString(text)+`}`))
	return tk.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), body)
}

// react seals a reaction (kind 4) to the message seq with the key of gen.
func (tk *talker) react(t *testing.T, room int64, gen int32, seq int64, emoji string, on bool) resp {
	t.Helper()
	payload := fmt.Sprintf(`{"v":1,"emoji":%s,"on":%v}`, jsonString(emoji), on)
	body := tk.p.Seal(tk.keys[roomKeyName(room, gen)], talktest.Head{Kind: 4, Room: room, Generation: gen, Ref: seq}, []byte(payload))
	return tk.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), map[string]any{"body": body})
}

func jsonString(s string) string { b, _ := json.Marshal(s); return string(b) }

// createRoom makes an Encrypted room (sealed messages, as these tests
// send); createStandard a Standard one.
func createRoom(t *testing.T, c *talker, kind, name string, members ...int64) int64 {
	t.Helper()
	return makeRoom(t, c, kind, name, false, members)
}

func createStandard(t *testing.T, c *talker, kind, name string, members ...int64) int64 {
	t.Helper()
	return makeRoom(t, c, kind, name, true, members)
}

func makeRoom(t *testing.T, c *talker, kind, name string, standard bool, members []int64) int64 {
	t.Helper()
	if members == nil {
		members = []int64{}
	}
	r := must(t, c.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": kind, "name": name, "members": members, "standard": standard}), 200)
	return int64(r.body["id"].(float64))
}

func TestTalkKeysAndUnlock(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	// A second device: a new sign-in, nothing on it. One request gives the
	// unlock key and the sealed identities, and it is audited.
	d2 := e.client()
	must(t, d2.signin("alice", pw), 200)
	l := must(t, d2.do("GET", "/api/v1/talk/rooms", nil), 200).body
	me := l["me"].(map[string]any)
	if me["ready"] != true || me["sealedCopy"] != true || me["tag"] == "" {
		t.Fatalf("me: %v", me)
	}
	u := must(t, d2.do("POST", "/api/v1/talk/unlock", nil), 200).body
	got, _ := base64.StdEncoding.DecodeString(u["unlock"].(string))
	if string(got) != string(a.unlock) || len(u["identities"].([]any)) != 1 {
		t.Fatalf("unlock: %v", u)
	}
	var n int
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = 'security.talk_unlock'`).Scan(&n)
	if n != 1 {
		t.Fatalf("talk.unlock audited %d times", n)
	}
	// Another session gets another tag: a browser signed in again drops
	// the keys it kept and opens them afresh.
	if must(t, a.do("GET", "/api/v1/talk/rooms", nil), 200).body["me"].(map[string]any)["tag"] == me["tag"] {
		t.Fatal("two sessions share a device tag")
	}
	// Keys are made once.
	must(t, a.do("POST", "/api/v1/talk/keys", map[string]any{"public": a.p.Public, "sealed": talktest.SealedIdentity(1), "unlock": a.unlock}), 409)
	// "Require two-factor": refused to an account without one.
	must(t, a.do("PUT", "/api/v1/talk/settings", map[string]any{"online": true, "lastSeen": true, "typing": true, "requireTwoFactor": true}), 403)
	// With the sealed copy on, new keys must carry the unlock key.
	e.user("bob", false, "user")
	b := e.client()
	must(t, b.signin("bob", pw), 200)
	must(t, b.do("POST", "/api/v1/talk/keys", map[string]any{"public": talktest.NewPerson(2).Public, "sealed": talktest.SealedIdentity(1)}), 422)
	must(t, b.do("POST", "/api/v1/talk/unlock", nil), 404)
	// The stored sealed copy is not the key in the clear.
	var sealed []byte
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT unlock_sealed FROM talk_accounts`).Scan(&sealed)
	if strings.Contains(string(sealed), string(a.unlock)) {
		t.Fatal("the unlock key is stored in the clear")
	}
}

// TestTalkAfterAdminReset: an admin resets a password, every session ends,
// and the person signs in again and opens their messages with nothing
// asked (the sealed copy).
func TestTalkAfterAdminReset(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	e.user("root", true, "user")
	admin := e.client()
	must(t, admin.signin("root", pw), 200)
	uid := a.p.User
	must(t, admin.do("POST", "/api/v1/auth/confirm", map[string]any{"password": pw}), 200)
	must(t, admin.do("POST", fmt.Sprintf("/api/v1/admin/users/%d/password", uid), map[string]any{"password": "a brand new password"}), 204)
	must(t, a.do("GET", "/api/v1/talk/rooms", nil), 401)
	c := e.client()
	must(t, c.signin("alice", "a brand new password"), 200)
	u := must(t, c.do("POST", "/api/v1/talk/unlock", nil), 200).body
	if got, _ := base64.StdEncoding.DecodeString(u["unlock"].(string)); string(got) != string(a.unlock) {
		t.Fatal("after an admin reset the unlock key did not come back")
	}
}

func TestTalkConversation(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	lines, stop := openStream(t, b.client)
	defer stop()
	room := createRoom(t, a, "direct", "", b.p.User)
	// The same pair's direct room is one room, whoever starts it.
	if again := createRoom(t, b, "direct", "", a.p.User); again != room {
		t.Fatalf("a second direct room %d for the pair (first %d)", again, room)
	}
	members := map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}
	// The first message makes generation 1; a send at another generation,
	// or without it, is told the keys moved.
	must(t, a.send(t, room, 1, "too early", nil), 409)
	first := must(t, a.send(t, room, 1, "Hello Bob", members), 200).body
	if first["seq"].(float64) != 1 {
		t.Fatalf("first seq %v", first["seq"])
	}
	waitFor(t, lines, `"t":"message"`)
	// Bob's list: the room, one unread, his wrap, Alice's signing key.
	l := must(t, b.do("GET", "/api/v1/talk/rooms", nil), 200).body
	rooms := l["rooms"].([]any)
	r0 := rooms[0].(map[string]any)
	if len(rooms) != 1 || r0["unread"].(float64) != 1 || r0["peer"].(map[string]any)["username"] != "alice" || r0["last"] == nil {
		t.Fatalf("bob's rooms: %v", rooms)
	}
	if len(l["keys"].([]any)) != 1 || len(l["signers"].([]any)) != 1 {
		t.Fatalf("keys %v signers %v", l["keys"], l["signers"])
	}
	keysTo := l["keysTo"].(float64)
	// Asked again with what the device holds: no keys come twice.
	if again := must(t, b.do("GET", fmt.Sprintf("/api/v1/talk/rooms?keysAfter=%d", int64(keysTo)), nil), 200).body; len(again["keys"].([]any)) != 0 {
		t.Fatal("keys sent again")
	}
	// Bob answers; the order is one.
	b.keys[roomKeyName(room, 1)] = a.keys[roomKeyName(room, 1)]
	must(t, b.send(t, room, 1, "Hi Alice", nil), 200)
	// A resend (same bytes, same client id) is stored once.
	body := a.p.Seal(a.keys[roomKeyName(room, 1)], talktest.Head{Kind: 1, Room: room, Generation: 1}, []byte(`{"v":1,"text":"once"}`))
	s1 := must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), map[string]any{"body": body}), 200).body
	s2 := must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), map[string]any{"body": body}), 200).body
	if s1["seq"] != s2["seq"] || s2["again"] != true {
		t.Fatalf("resend: %v then %v", s1, s2)
	}
	// Tampering: a message signed by Alice but sent by Bob, one changed by
	// a byte, one aimed at another room: all refused.
	must(t, b.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), map[string]any{"body": body}), 422)
	bad := append([]byte{}, body...)
	bad[70] ^= 1
	must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), map[string]any{"body": bad}), 422)
	other := createRoom(t, a, "group", "Other", b.p.User)
	must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", other), map[string]any{"body": body}), 422)
	// The page, newest first, and catching up after seq 1.
	page := must(t, b.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/messages?limit=2", room), nil), 200).body
	msgs := page["messages"].([]any)
	if len(msgs) != 2 || msgs[0].(map[string]any)["seq"].(float64) != 3 || page["more"] != true {
		t.Fatalf("page: %v", page)
	}
	after := must(t, b.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/messages?after=1", room), nil), 200).body["messages"].([]any)
	if len(after) != 2 || after[0].(map[string]any)["seq"].(float64) != 2 {
		t.Fatalf("after 1: %v", after)
	}
	raw, _ := base64.StdEncoding.DecodeString(after[0].(map[string]any)["body"].(string))
	if text, ok := talktest.Open(b.keys[roomKeyName(room, 1)], raw); !ok || !strings.Contains(string(text), "Hi Alice") {
		t.Fatal("Bob's message does not open with the room key")
	}
	// Read points: never back, never past the end, heard by the person's
	// other device.
	b2 := e.client()
	must(t, b2.signin("bob", pw), 200)
	lines2, stop2 := openStream(t, b2)
	defer stop2()
	waitFor(t, lines2, "hello")
	if got := must(t, b.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/read", room), map[string]any{"seq": 99}), 200).body["seq"].(float64); got != 3 {
		t.Fatalf("read point %v", got)
	}
	waitFor(t, lines2, `"t":"read"`)
	if got := must(t, b.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/read", room), map[string]any{"seq": 1}), 200).body["seq"].(float64); got != 3 {
		t.Fatalf("read point went back to %v", got)
	}
	// Not a member: nothing, not even that the room exists.
	c := newTalker(t, e, "carol")
	must(t, c.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), nil), 404)
	must(t, c.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/read", room), map[string]any{"seq": 1}), 404)
}

// TestTalkReactions: a reaction is a message like any other (it is
// numbered, delivered and paged), but it is not unread and does not move
// its room up the list; the read event says how many written messages
// were read.
func TestTalkReactions(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	members := map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}
	r1 := createRoom(t, a, "group", "One", b.p.User)
	r2 := createRoom(t, a, "group", "Two", b.p.User)
	must(t, a.send(t, r1, 1, "first", members), 200)
	must(t, a.send(t, r2, 1, "second", members), 200)
	b.keys[roomKeyName(r1, 1)] = a.keys[roomKeyName(r1, 1)]
	lines, stop := openStream(t, a.client)
	defer stop()
	waitFor(t, lines, "hello")
	if got := must(t, b.react(t, r1, 1, 1, "👍", true), 200).body["seq"].(float64); got != 2 {
		t.Fatalf("the reaction's seq %v", got)
	}
	waitFor(t, lines, `"kind":4`)
	rooms := func(c *talker) []map[string]any {
		var out []map[string]any
		for _, r := range must(t, c.do("GET", "/api/v1/talk/rooms", nil), 200).body["rooms"].([]any) {
			out = append(out, r.(map[string]any))
		}
		return out
	}
	l := rooms(a)
	if l[0]["id"].(float64) != float64(r2) || l[1]["unread"].(float64) != 0 || l[1]["msgs"].(float64) != 1 || l[1]["lastSeq"].(float64) != 2 {
		t.Fatalf("after a reaction: %v", l)
	}
	// The list's last line is still the written message.
	if l[1]["last"].(map[string]any)["seq"].(float64) != 1 {
		t.Fatalf("last line %v", l[1]["last"])
	}
	// Bob writes: one unread for Alice, and the room comes first.
	must(t, b.send(t, r1, 1, "and a word", nil), 200)
	l = rooms(a)
	if l[0]["id"].(float64) != float64(r1) || l[0]["unread"].(float64) != 1 || l[0]["msgs"].(float64) != 2 {
		t.Fatalf("after a message: %v", l)
	}
	// A reaction after it, then Alice reads to the end: none unread, and
	// the event carries the two written messages read.
	must(t, b.react(t, r1, 1, 3, "🎉", true), 200)
	if got := rooms(a)[0]["unread"].(float64); got != 1 {
		t.Fatalf("unread %v", got)
	}
	must(t, a.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/read", r1), map[string]any{"seq": 4}), 200)
	waitFor(t, lines, `"t":"read","room":`+fmt.Sprint(r1)+`,"user":`+fmt.Sprint(a.p.User)+`,"seq":4,"n":2`)
	if got := rooms(a)[0]["unread"].(float64); got != 0 {
		t.Fatalf("unread after reading %v", got)
	}
	// Taking a reaction back is another reaction message, paged with the rest.
	must(t, b.react(t, r1, 1, 1, "👍", false), 200)
	page := must(t, a.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", r1), nil), 200).body["messages"].([]any)
	if len(page) != 5 || page[0].(map[string]any)["kind"].(float64) != 4 || page[0].(map[string]any)["ref"].(float64) != 1 {
		t.Fatalf("page %v", page)
	}
}

// TestTalkOneOrder: two devices sending at once get one order with no gap
// and no number twice.
func TestTalkOneOrder(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	room := createRoom(t, a, "direct", "", b.p.User)
	must(t, a.send(t, room, 1, "first", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	b.keys[roomKeyName(room, 1)] = a.keys[roomKeyName(room, 1)]
	const each = 25
	var wg sync.WaitGroup
	seqs := make(chan float64, 2*each)
	for _, tk := range []*talker{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			key := tk.keys[roomKeyName(room, 1)]
			for i := range each {
				body := tk.p.Seal(key, talktest.Head{Kind: 1, Room: room, Generation: 1}, []byte(fmt.Sprintf(`{"v":1,"text":"%d"}`, i)))
				r := tk.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), map[string]any{"body": body})
				if r.status != 200 {
					t.Errorf("send: %d %s", r.status, r.raw)
					return
				}
				seqs <- r.body["seq"].(float64)
			}
		}()
	}
	wg.Wait()
	close(seqs)
	seen := map[float64]bool{}
	for s := range seqs {
		if seen[s] {
			t.Fatalf("seq %v given twice", s)
		}
		seen[s] = true
	}
	for s := 2; s <= 2*each+1; s++ {
		if !seen[float64(s)] {
			t.Fatalf("seq %d missing", s)
		}
	}
}

// TestTalkMembersAndGenerations: someone added reads the history (every
// generation wrapped for them); someone removed makes the room take a new
// generation, wrapped only for those who stay; someone added before they
// had keys is pending until a member's device answers.
func TestTalkMembersAndGenerations(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carol")
	room := createRoom(t, a, "group", "Planning", b.p.User)
	must(t, a.send(t, room, 1, "before carol", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	// Adding Carol needs generation 1 wrapped for her.
	must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/members", room), map[string]any{"joiners": []map[string]any{{"user": c.p.User}}}), 409)
	must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/members", room), map[string]any{"joiners": []map[string]any{{"user": c.p.User,
		"wraps": []map[string]any{{"gen": 1, "wrap": talktest.Wrap(b.p.Fingerprint())}}}}}), 422)
	must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/members", room), map[string]any{"joiners": []map[string]any{{"user": c.p.User,
		"wraps": []map[string]any{{"gen": 1, "wrap": talktest.Wrap(c.p.Fingerprint())}}}}}), 204)
	l := must(t, c.do("GET", "/api/v1/talk/rooms", nil), 200).body
	if len(l["keys"].([]any)) != 1 || l["rooms"].([]any)[0].(map[string]any)["waiting"] != false {
		t.Fatalf("carol's keys: %v", l)
	}
	// Bob may not take Carol out (only the owner), but may leave.
	must(t, b.do("DELETE", fmt.Sprintf("/api/v1/talk/rooms/%d/members/%d", room, c.p.User), nil), 403)
	must(t, b.do("DELETE", fmt.Sprintf("/api/v1/talk/rooms/%d/members/%d", room, b.p.User), nil), 204)
	must(t, b.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), nil), 404)
	// Generation 1 is closed: the next sender makes 2, for Alice and Carol
	// only (a wrap for Bob is refused).
	c.keys[roomKeyName(room, 1)] = a.keys[roomKeyName(room, 1)]
	must(t, c.send(t, room, 1, "old key", nil), 409)
	must(t, a.send(t, room, 2, "after bob", map[int64]string{a.p.User: a.p.Fingerprint(), c.p.User: c.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 409)
	must(t, a.send(t, room, 2, "after bob", map[int64]string{a.p.User: a.p.Fingerprint(), c.p.User: c.p.Fingerprint()}), 200)
	var bobWraps int
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM talk_room_keys WHERE room_id = $1 AND user_id = $2 AND gen = 2`, room, b.p.User).Scan(&bobWraps)
	if bobWraps != 0 {
		t.Fatal("a removed member got the new generation")
	}
	// Dan is added before he has keys: pending, and when he makes them a
	// member's device is asked and answers.
	dan := e.user("dan", false, "user")
	must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/members", room), map[string]any{"joiners": []map[string]any{{"user": dan.ID}}}), 204)
	det := must(t, a.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d", room), nil), 200).body["members"].([]any)
	pending := 0
	for _, m := range det {
		if m.(map[string]any)["pending"] == true {
			pending++
		}
	}
	if pending != 1 {
		t.Fatalf("pending members: %v", det)
	}
	lines, stop := openStream(t, a.client)
	defer stop()
	dc := e.client()
	must(t, dc.signin("dan", pw), 200)
	dp := talktest.NewPerson(dan.ID)
	must(t, dc.do("POST", "/api/v1/talk/keys", map[string]any{"public": dp.Public, "sealed": talktest.SealedIdentity(1), "unlock": make([]byte, 32)}), 200)
	waitFor(t, lines, `"t":"keys"`)
	if l := must(t, dc.do("GET", "/api/v1/talk/rooms", nil), 200).body; l["rooms"].([]any)[0].(map[string]any)["waiting"] != true {
		t.Fatalf("dan is not waiting: %v", l["rooms"])
	}
	reqs := must(t, a.do("GET", "/api/v1/talk/rooms", nil), 200).body["requests"].([]any)
	if len(reqs) != 1 {
		t.Fatalf("requests: %v", reqs)
	}
	must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/keys/%d", room, dan.ID), map[string]any{"wraps": []map[string]any{
		{"gen": 1, "wrap": talktest.Wrap(dp.Fingerprint())}, {"gen": 2, "wrap": talktest.Wrap(dp.Fingerprint())}}}), 204)
	l = must(t, dc.do("GET", "/api/v1/talk/rooms", nil), 200).body
	if l["rooms"].([]any)[0].(map[string]any)["waiting"] != false || len(l["keys"].([]any)) != 2 {
		t.Fatalf("dan after the answer: %v", l)
	}
	if reqs := must(t, a.do("GET", "/api/v1/talk/rooms", nil), 200).body["requests"].([]any); len(reqs) != 0 {
		t.Fatalf("request still open: %v", reqs)
	}
}

// TestTalkPresence: online while a stream is open, offline with a last
// seen after; each switch hides its part.
func TestTalkPresence(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	createRoom(t, a, "direct", "", b.p.User)
	peer := func() map[string]any {
		l := must(t, b.do("GET", "/api/v1/talk/rooms", nil), 200).body
		return l["rooms"].([]any)[0].(map[string]any)["peer"].(map[string]any)["presence"].(map[string]any)
	}
	if p := peer(); p["state"] != "offline" || p["lastSeen"] != nil {
		t.Fatalf("before: %v", p)
	}
	bl, stopB := openStream(t, b.client)
	defer stopB()
	waitFor(t, bl, "hello")
	_, stopA := openStream(t, a.client)
	waitFor(t, bl, `"state":"online"`)
	if p := peer(); p["state"] != "online" {
		t.Fatalf("with a stream: %v", p)
	}
	must(t, a.do("PUT", "/api/v1/talk/presence", map[string]any{"away": true}), 204)
	waitFor(t, bl, `"state":"away"`)
	stopA()
	waitFor(t, bl, `"state":"offline"`)
	if p := peer(); p["state"] != "offline" || p["lastSeen"] == nil {
		t.Fatalf("after: %v", p)
	}
	must(t, a.do("PUT", "/api/v1/talk/settings", map[string]any{"online": true, "lastSeen": false, "typing": true, "requireTwoFactor": false}), 200)
	if p := peer(); p["lastSeen"] != nil {
		t.Fatalf("last seen shown: %v", p)
	}
	must(t, a.do("PUT", "/api/v1/talk/settings", map[string]any{"online": false, "lastSeen": false, "typing": false, "requireTwoFactor": false}), 200)
	if p := peer(); p["state"] != "" {
		t.Fatalf("online status shown: %v", p)
	}
	// Typing is told to the room, unless switched off.
	room := createRoom(t, b, "direct", "", a.p.User)
	must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/typing", room), nil), 204)
	must(t, b.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/typing", room), nil), 204)
}

// TestTalkServerHoldsNothingReadable: after a conversation, the text
// written is nowhere in the database (every column of every table, as
// text and as hex), in Valkey (every key and value) or on the event
// stream; only sealed bytes are.
func TestTalkServerHoldsNothingReadable(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	lines, stop := openStream(t, b.client)
	defer stop()
	secret := "the treasure is under the old oak tree"
	room := createRoom(t, a, "direct", "", b.p.User)
	must(t, a.send(t, room, 1, secret, map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	b.keys[roomKeyName(room, 1)] = a.keys[roomKeyName(room, 1)]
	must(t, b.send(t, room, 1, "Reply: "+secret, nil), 200)
	needles := []string{secret, hex.EncodeToString([]byte(secret)), base64.StdEncoding.EncodeToString([]byte(secret))[:40], "treasure"}
	ctx := t.Context()
	// The database: every row of every table, as JSON (bytea shows as hex).
	rows, err := e.app.Pool.Query(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		tables = append(tables, n)
	}
	rows.Close()
	scanned := 0
	for _, tbl := range tables {
		var dump *string
		if err := e.app.Pool.QueryRow(ctx, fmt.Sprintf(`SELECT string_agg(row_to_json(scanned_row)::text, E'\n') FROM %q scanned_row`, tbl)).Scan(&dump); err != nil {
			t.Fatalf("%s: %v", tbl, err)
		}
		if dump == nil {
			continue
		}
		scanned++
		for _, n := range needles {
			if strings.Contains(strings.ToLower(*dump), strings.ToLower(n)) {
				t.Errorf("table %s holds the text (%q)", tbl, n)
			}
		}
	}
	if scanned < 5 {
		t.Fatalf("only %d tables had rows", scanned)
	}
	// Valkey: every key and every string or set it holds.
	kv := e.app.KV
	keys, err := kv.Do(ctx, kv.B().Keys().Pattern("*").Build()).AsStrSlice()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		var v string
		if typ, _ := kv.Do(ctx, kv.B().Type().Key(k).Build()).ToString(); typ == "string" {
			v, _ = kv.Do(ctx, kv.B().Get().Key(k).Build()).ToString()
		} else if typ == "zset" {
			s, _ := kv.Do(ctx, kv.B().Zrange().Key(k).Min("0").Max("-1").Build()).AsStrSlice()
			v = strings.Join(s, " ")
		}
		for _, n := range needles {
			if strings.Contains(k+v, n) {
				t.Errorf("valkey %s holds the text", k)
			}
		}
	}
	// The event stream Bob's tab received.
	deadline := time.After(2 * time.Second)
	got := 0
read:
	for {
		select {
		case l := <-lines:
			if strings.Contains(l, `"t":"message"`) {
				got++
			}
			for _, n := range needles {
				if strings.Contains(l, n) {
					t.Errorf("the event stream carried the text: %s", l)
				}
			}
			if got == 2 {
				break read
			}
		case <-deadline:
			t.Fatalf("%d of 2 messages on the stream", got)
		}
	}
	// And yet each side opens it with the room key.
	page := must(t, b.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), nil), 200).body["messages"].([]any)
	raw, _ := base64.StdEncoding.DecodeString(page[1].(map[string]any)["body"].(string))
	if text, ok := talktest.Open(b.keys[roomKeyName(room, 1)], raw); !ok || !strings.Contains(string(text), secret) {
		t.Fatal("the sealed message does not open")
	}
	_ = context.Background
}

// TestTalkPrfWraps: a passkey's PRF wrap is kept only for one of the
// person's own passkeys and in the right layout, is given back with the
// sealed identities (and nothing that opens without the passkey), and
// goes when the passkey does.
func TestTalkPrfWraps(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	ctx := t.Context()
	cred := []byte("alice's credential id")
	var pkID int64
	if err := e.app.Pool.QueryRow(ctx, `INSERT INTO passkeys (user_id, credential_id, name, data) VALUES ($1, $2, 'Key', '{}') RETURNING id`,
		a.p.User, cred).Scan(&pkID); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(cred)
	hash := hex.EncodeToString(h[:])
	wrap := make([]byte, 98)
	_, _ = rand.Read(wrap)
	copy(wrap, "HRTU\x01\x01")
	copy(wrap[6:38], h[:])
	// Bob cannot put a wrap on Alice's passkey; a bad layout is refused.
	must(t, b.do("POST", "/api/v1/talk/unlock-wraps", map[string]any{"credHash": hash, "wrap": wrap}), 422)
	must(t, a.do("POST", "/api/v1/talk/unlock-wraps", map[string]any{"credHash": hash, "wrap": wrap[:97]}), 422)
	must(t, a.do("POST", "/api/v1/talk/unlock-wraps", map[string]any{"credHash": hash, "wrap": wrap}), 204)
	k := must(t, a.do("GET", "/api/v1/talk/identities", nil), 200).body
	ws := k["wraps"].([]any)
	if len(ws) != 1 || ws[0].(map[string]any)["credHash"] != hash || len(k["identities"].([]any)) != 1 {
		t.Fatalf("keys: %v", k)
	}
	if _, ok := k["unlock"]; ok {
		t.Fatal("the identities route gave the unlock key")
	}
	if _, err := e.app.Pool.Exec(ctx, `DELETE FROM passkeys WHERE id = $1`, pkID); err != nil {
		t.Fatal(err)
	}
	if ws := must(t, a.do("GET", "/api/v1/talk/identities", nil), 200).body["wraps"].([]any); len(ws) != 0 {
		t.Fatal("a removed passkey's wrap stayed")
	}
}
