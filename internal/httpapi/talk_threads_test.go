package httpapi_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/app"
	"hearth/internal/talk"
	"hearth/internal/talk/talktest"
)

// Threads and messages sent later (internal/talk threads.go,
// scheduled.go) through the API.

// sealed seals a written message (kind 1) with ref (a thread's root, or
// 0) in the key of gen, with a fresh client id.
func (tk *talker) sealed(room int64, gen int32, ref int64, text string) []byte {
	return tk.p.Seal(tk.keys[roomKeyName(room, gen)], talktest.Head{Kind: 1, Room: room, Generation: gen, Ref: ref},
		[]byte(`{"v":1,"text":`+jsonString(text)+`}`))
}

func (tk *talker) reply(t *testing.T, room int64, gen int32, root int64, text string) resp {
	t.Helper()
	return tk.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), map[string]any{"body": tk.sealed(room, gen, root, text)})
}

func seqOf(r resp) int64 { return int64(r.body["seq"].(float64)) }

func roomIn(t *testing.T, tk *talker, room int64) map[string]any {
	t.Helper()
	for _, r := range must(t, tk.do("GET", "/api/v1/talk/rooms", nil), 200).body["rooms"].([]any) {
		if m := r.(map[string]any); int64(m["id"].(float64)) == room {
			return m
		}
	}
	t.Fatalf("room %d not in the list", room)
	return nil
}

// TestTalkScheduledLeavesUnread: a message goes at its time while its sender
// is away; what the others wrote meanwhile is still unread to them.
func TestTalkScheduledLeavesUnread(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	room := createRoom(t, a, "group", "Later", b.p.User)
	must(t, a.send(t, room, 1, "now", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	b.keys[roomKeyName(room, 1)] = a.keys[roomKeyName(room, 1)]
	later := func(text string) {
		t.Helper()
		r := must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/scheduled", room), map[string]any{"body": a.sealed(room, 1, 0, text), "at": time.Now()}), 200)
		if got, err := e.app.Talk.Release(t.Context(), int64(r.body["id"].(float64))); err != nil || got.Outcome != talk.ReleasedSent {
			t.Fatalf("release: %+v %v", got, err)
		}
	}
	unread := func(want float64) {
		t.Helper()
		if got := roomIn(t, a, room)["unread"]; got != want {
			t.Errorf("alice has %v unread, want %v", got, want)
		}
	}
	later("good morning")
	unread(0)
	must(t, b.send(t, room, 1, "are you there?", nil), 200)
	must(t, b.send(t, room, 1, "hello?", nil), 200)
	unread(2)
	later("good evening")
	unread(2)
	must(t, a.send(t, room, 1, "I am", nil), 200)
	unread(0)
}

// TestTalkThreads: replies are the thread's, not the chat's (paged
// apart, never the room's unread), the root shows its count, the people
// in it see their unread there and in the Threads list, and are told
// once per burst; only a written message of the chat can be a root, and
// only members reach a thread.
func TestTalkThreads(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carol")
	room := createRoom(t, a, "group", "Plans", b.p.User)
	members := map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}
	root := seqOf(must(t, a.send(t, room, 1, "Shall we meet?", members), 200))
	b.keys[roomKeyName(room, 1)] = a.keys[roomKeyName(room, 1)]
	must(t, b.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/read", room), map[string]any{"seq": root}), 200)
	before := roomIn(t, a, room)

	lines, stop := openStream(t, a.client)
	defer stop()
	r1 := seqOf(must(t, b.reply(t, room, 1, root, "Tuesday?"), 200))
	ev := waitFor(t, lines, `"t":"message"`)
	if !strings.Contains(ev, `"replies":1`) || !strings.Contains(ev, fmt.Sprintf(`"ref":%d`, root)) {
		t.Fatalf("reply event: %s", ev)
	}
	// A reply to a reply, or to a reaction, is refused: one level.
	must(t, a.reply(t, room, 1, r1, "nested"), 404)
	must(t, b.react(t, room, 1, root, "👍", true), 200)
	react := seqOf(must(t, b.react(t, room, 1, r1, "🎉", true), 200))
	must(t, a.reply(t, room, 1, react, "on a reaction"), 404)

	// The chat: the root with its thread, never the reply; the room's
	// unread and line as they were.
	page := must(t, a.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), nil), 200).body["messages"].([]any)
	for _, m := range page {
		mm := m.(map[string]any)
		if int64(mm["seq"].(float64)) == r1 {
			t.Fatal("a reply is in the chat's page")
		}
		if int64(mm["seq"].(float64)) == root {
			th, _ := mm["thread"].(map[string]any)
			if th == nil || th["replies"].(float64) != 1 || th["unread"].(float64) != 1 {
				t.Fatalf("root's thread: %v", mm)
			}
		}
	}
	after := roomIn(t, a, room)
	if after["unread"] != before["unread"] || after["msgs"] != before["msgs"] || after["lastAt"] != before["lastAt"] ||
		int64(after["last"].(map[string]any)["seq"].(float64)) != root {
		t.Fatalf("a reply changed the room: before %v after %v", before, after)
	}
	if after["threadUnread"].(float64) != 1 {
		t.Fatalf("alice's thread unread: %v", after["threadUnread"])
	}
	// Bob replied: he is in it and has read it.
	if b0 := roomIn(t, b, room); b0["threadUnread"].(float64) != 0 || b0["unread"].(float64) != 0 {
		t.Fatalf("bob's counts: %v", b0)
	}

	// The thread: root, reply and the reactions on both, oldest first.
	tp := must(t, a.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/threads/%d", room, root), nil), 200).body
	seqs := []int64{}
	for _, m := range tp["messages"].([]any) {
		seqs = append(seqs, int64(m.(map[string]any)["seq"].(float64)))
	}
	if len(seqs) != 4 || seqs[0] != root || seqs[1] != r1 || seqs[3] != react || tp["replies"].(float64) != 1 || tp["unread"].(float64) != 1 || tp["in"] != true {
		t.Fatalf("thread page: %v (%v)", tp, seqs)
	}
	raw := decode64(t, tp["messages"].([]any)[1].(map[string]any)["body"].(string))
	if text, ok := talktest.Open(a.keys[roomKeyName(room, 1)], raw); !ok || !strings.Contains(string(text), "Tuesday?") {
		t.Fatal("the reply does not open with the room key")
	}
	// A message that is a reply is no thread.
	must(t, a.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/threads/%d", room, r1), nil), 404)

	// Alice's Threads list, then told once for the burst.
	list := must(t, a.do("GET", "/api/v1/talk/threads", nil), 200).body["threads"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["unread"].(float64) != 1 || int64(list[0].(map[string]any)["root"].(map[string]any)["seq"].(float64)) != root {
		t.Fatalf("threads: %v", list)
	}
	must(t, b.reply(t, room, 1, root, "or Wednesday"), 200)
	key := fmt.Sprintf("%d:%d", room, root)
	if err := e.app.Talk.NotifyThread(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Talk.NotifyThread(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	notes := func(user int64) int {
		var n int
		_ = e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM notifications WHERE user_id = $1 AND link LIKE '/talk/r/%?thread=%'`, user).Scan(&n)
		return n
	}
	if notes(a.p.User) != 1 || notes(b.p.User) != 0 {
		t.Fatalf("notified alice %d times, bob %d", notes(a.p.User), notes(b.p.User))
	}
	// The job is queued by the reply, keyed by the thread (one for a burst).
	var jobs int
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM jobs WHERE kind = $1 AND key = $2 AND state = 'pending'`, talk.ThreadNotifyKind, key).Scan(&jobs)
	if jobs != 1 {
		t.Fatalf("thread notice jobs: %d", jobs)
	}

	// Read: no unread there or in the list; the other devices hear it, and
	// its notice in the bell is read.
	unreadNotes := func() int64 {
		return e.dbCount(`SELECT count(*) FROM notifications WHERE user_id = $1 AND link LIKE '%?thread=%' AND read_at IS NULL`, a.p.User)
	}
	if n := unreadNotes(); n != 1 {
		t.Fatalf("%d unread thread notices before reading", n)
	}
	must(t, a.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/threads/%d/read", room, root), nil), 204)
	waitFor(t, lines, `"t":"thread_read"`)
	if n := unreadNotes(); n != 0 {
		t.Fatalf("%d thread notices unread in the bell after reading the thread", n)
	}
	if r := roomIn(t, a, room); r["threadUnread"].(float64) != 0 {
		t.Fatalf("after reading: %v", r["threadUnread"])
	}
	// Not a member: nothing of the room's threads.
	must(t, c.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/threads/%d", room, root), nil), 404)
	must(t, c.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/threads/%d/read", room, root), nil), 404)
	if l := must(t, c.do("GET", "/api/v1/talk/threads", nil), 200).body["threads"].([]any); len(l) != 0 {
		t.Fatalf("carol's threads: %v", l)
	}
	// Bob leaves: the thread is no longer in his list.
	must(t, b.do("DELETE", fmt.Sprintf("/api/v1/talk/rooms/%d/members/%d", room, b.p.User), nil), 204)
	if l := must(t, b.do("GET", "/api/v1/talk/threads", nil), 200).body["threads"].([]any); len(l) != 0 {
		t.Fatalf("bob's threads after leaving: %v", l)
	}
}

// TestTalkThreadEdits: a thread opened by itself has the new words of its
// root and of its replies.
func TestTalkThreadEdits(t *testing.T) {
	e := talkEnv(t)
	a, b := newTalker(t, e, "alice"), newTalker(t, e, "bob")
	room := createStandard(t, a, "group", "Rota", b.p.User)
	root := a.say(t, room, "Monday?")
	reply := seqOf(must(t, b.post(room, plainBody(room, b.p.User, 1, root, text("Tuesday"))), 200))
	must(t, a.post(room, plainBody(room, a.p.User, 2, root, text("Thursday?"))), 200)
	must(t, b.post(room, plainBody(room, b.p.User, 2, reply, text("Friday"))), 200)
	got := map[int64]string{}
	for _, m := range must(t, b.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/threads/%d", room, root), nil), 200).body["messages"].([]any) {
		pl, ok := talk.ParsePlain(decode64(t, m.(map[string]any)["body"].(string)))
		if ok && pl.Head.Kind == talk.KindEdit {
			got[pl.Head.Ref] = talk.ReadBody(pl.Payload).Text
		}
	}
	if len(got) != 2 || got[root] != "Thursday?" || got[reply] != "Friday" {
		t.Errorf("the thread's edits: %v", got)
	}
}

// TestTalkScheduled: a message sent later is kept sealed, is the
// sender's alone to list, change, send now or delete, and arrives at its
// time from the jobs process, also across a restart; keys that moved on
// meanwhile make it wait for the device to seal it again.
func TestTalkScheduled(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carol")
	room := createRoom(t, a, "group", "Later", b.p.User, c.p.User)
	members := map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint(), c.p.User: c.p.Fingerprint()}
	must(t, a.send(t, room, 1, "now", members), 200)
	path := fmt.Sprintf("/api/v1/talk/rooms/%d/scheduled", room)
	schedule := func(text string, at time.Time) int64 {
		t.Helper()
		r := must(t, a.do("POST", path, map[string]any{"body": a.sealed(room, 1, 0, text), "at": at}), 200)
		return int64(r.body["id"].(float64))
	}
	inRoom := func(text string) bool {
		page := must(t, b.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), nil), 200).body["messages"].([]any)
		for _, m := range page {
			raw := decode64(t, m.(map[string]any)["body"].(string))
			if got, ok := talktest.Open(a.keys[roomKeyName(room, 1)], raw); ok && strings.Contains(string(got), jsonString(text)) {
				return true
			}
		}
		return false
	}

	far := time.Now().Add(48 * time.Hour)
	later := schedule("tomorrow", far)
	// The same bytes again (a lost answer) are kept once.
	body := a.sealed(room, 1, 0, "once")
	x1 := must(t, a.do("POST", path, map[string]any{"body": body, "at": far}), 200).body["id"]
	x2 := must(t, a.do("POST", path, map[string]any{"body": body, "at": far}), 200).body["id"]
	if x1 != x2 {
		t.Fatalf("a resend kept twice: %v %v", x1, x2)
	}
	// Times: within a year; a reaction is no message to send later.
	must(t, a.do("POST", path, map[string]any{"body": a.sealed(room, 1, 0, "x"), "at": time.Now().Add(400 * 24 * time.Hour)}), 422)
	must(t, a.do("POST", path, map[string]any{"body": a.p.Seal(a.keys[roomKeyName(room, 1)], talktest.Head{Kind: 4, Room: room, Generation: 1, Ref: 1},
		[]byte(`{"v":1,"emoji":"👍","on":true}`)), "at": far}), 422)

	// Listed for Alice, sealed; Bob's list is his own and empty; he can
	// do nothing to hers; Dave, not in the room, reaches nothing.
	got := must(t, a.do("GET", path, nil), 200).body["scheduled"].([]any)
	if len(got) != 2 || roomIn(t, a, room)["scheduled"].(float64) != 2 {
		t.Fatalf("alice's scheduled: %v", got)
	}
	if l := must(t, b.do("GET", path, nil), 200).body["scheduled"].([]any); len(l) != 0 {
		t.Fatalf("bob sees %v", l)
	}
	one := fmt.Sprintf("%s/%d", path, later)
	must(t, b.do("PUT", one, map[string]any{"at": far.Add(time.Hour)}), 404)
	must(t, b.do("POST", one+"/send", nil), 404)
	must(t, b.do("DELETE", one, nil), 404)
	d := newTalker(t, e, "dave")
	must(t, d.do("GET", path, nil), 404)
	must(t, d.do("DELETE", one, nil), 404)

	// Edit: a new text (sealed again) and time; then send now.
	edited := must(t, a.do("PUT", one, map[string]any{"body": a.sealed(room, 1, 0, "tomorrow, edited"), "at": far.Add(time.Hour)}), 200).body
	if at, _ := time.Parse(time.RFC3339Nano, edited["at"].(string)); at.Sub(far.Add(time.Hour)).Abs() > time.Second {
		t.Fatalf("edited time %v", edited["at"])
	}
	must(t, a.do("POST", one+"/send", nil), 200)
	if !inRoom("tomorrow, edited") || inRoom("tomorrow") && !inRoom("tomorrow, edited") {
		t.Fatal("sent now: not in the room")
	}
	must(t, a.do("POST", one+"/send", nil), 404)
	// Delete.
	must(t, a.do("DELETE", fmt.Sprintf("%s/%v", path, x1), nil), 204)
	if l := must(t, a.do("GET", path, nil), 200).body["scheduled"].([]any); len(l) != 0 {
		t.Fatalf("left: %v", l)
	}
	var waiting int
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM jobs WHERE kind = $1 AND key = $2 AND state = 'pending'`, talk.ReleaseKind, fmt.Sprint(x1)).Scan(&waiting)
	if waiting != 0 {
		t.Fatal("a deleted message's release is still waiting")
	}

	// At its time, from the jobs process.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = e.app.Jobs.Run(ctx); close(done) }()
	lines, stop := openStream(t, b.client)
	defer stop()
	schedule("on time", time.Now().Add(1500*time.Millisecond))
	if inRoom("on time") {
		t.Fatal("sent before its time")
	}
	waitFor(t, lines, `"t":"message"`)
	if !inRoom("on time") {
		t.Fatal("not sent at its time")
	}

	// Across a restart: the runner stops, another instance on the same
	// database takes the job when it is due.
	cancel()
	<-done
	schedule("after a restart", time.Now().Add(1500*time.Millisecond))
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	a2, err := app.Open(ctx2, e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a2.Close()
	go a2.Hub.Run(ctx2)
	go func() { _ = a2.Jobs.Run(ctx2) }()
	deadline := time.Now().Add(20 * time.Second)
	for !inRoom("after a restart") {
		if time.Now().After(deadline) {
			t.Fatal("not sent after the restart")
		}
		time.Sleep(200 * time.Millisecond)
	}

	// The sweep sends one whose job was lost.
	lost := schedule("lost job", time.Now().Add(-time.Second))
	_, _ = e.app.Pool.Exec(t.Context(), `DELETE FROM jobs WHERE kind = $1 AND key = $2`, talk.ReleaseKind, fmt.Sprint(lost))
	cancel2()
	for !inRoom("lost job") {
		if n, err := e.app.Talk.ReleaseDue(t.Context()); err != nil {
			t.Fatal(err)
		} else if n == 0 && time.Now().After(deadline.Add(10*time.Second)) {
			t.Fatal("the sweep did not send it")
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Keys move on (Carol is taken out) before the time: it is not sent in
	// keys she holds; it waits, stale, until Alice's device seals it again
	// in the next generation, then goes.
	stale := schedule("after carol", time.Now().Add(-time.Second))
	must(t, a.do("DELETE", fmt.Sprintf("/api/v1/talk/rooms/%d/members/%d", room, c.p.User), nil), 204)
	if r, err := e.app.Talk.Release(t.Context(), stale); err != nil || r.Outcome != talk.ReleasedStale {
		t.Fatalf("release after the keys moved: %+v %v", r, err)
	}
	if r := roomIn(t, a, room); r["scheduledStale"].(float64) != 1 {
		t.Fatalf("stale count: %v", r)
	}
	must(t, a.do("POST", fmt.Sprintf("%s/%d/send", path, stale), nil), 409)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	commit := talk.Commitment(key, room, 2)
	a.keys[roomKeyName(room, 2)] = key
	gen := map[string]any{"gen": 2, "commitment": commit, "signature": a.p.SignGeneration(room, 2, commit), "wraps": []map[string]any{
		{"user": a.p.User, "wrap": talktest.Wrap(a.p.Fingerprint())}, {"user": b.p.User, "wrap": talktest.Wrap(b.p.Fingerprint())}}}
	must(t, a.do("PUT", fmt.Sprintf("%s/%d", path, stale), map[string]any{"body": a.sealed(room, 2, 0, "after carol"), "generation": gen}), 200)
	must(t, a.do("POST", fmt.Sprintf("%s/%d/send", path, stale), nil), 200)
	var sentGen int32
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT gen FROM talk_messages WHERE room_id = $1 ORDER BY seq DESC LIMIT 1`, room).Scan(&sentGen)
	if sentGen != 2 {
		t.Fatalf("sent in generation %d", sentGen)
	}
	// Taken out of the room: she reaches none of it.
	must(t, c.do("GET", path, nil), 404)
}

func decode64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
