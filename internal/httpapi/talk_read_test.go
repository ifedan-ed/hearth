package httpapi_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/talk"
)

// Hold the newer receipt open until a second device has seen the old
// member and is waiting to update it. Its reply, the peers' event and
// both room lists must agree after the first transaction commits.
func TestTalkReadBehindNewerReceipt(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	room := createStandard(t, a, "direct", "", b.p.User)
	one := a.say(t, room, "First")
	two := a.say(t, room, "Second")
	reaction := plainBody(room, a.p.User, talk.KindReaction, two, `{"v":1,"emoji":"👍","on":true}`)
	latest := seqOf(must(t, a.do("POST", roomPath(room, "/messages"), map[string]any{"body": reaction}), 200))
	a.say(t, room, "Still unread")

	lines, stop := openStream(t, a.client)
	defer stop()
	waitFor(t, lines, "hello")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	first, err := e.app.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Rollback(context.Background()) }()
	newer, err := store.New(first).TalkMarkRead(ctx, store.TalkMarkReadParams{RoomID: room, UserID: b.p.User, Seq: latest})
	if err != nil || newer.ReadSeq != latest || newer.ReadMsgs != 2 {
		t.Fatalf("newer receipt %+v, %v", newer, err)
	}
	type result struct {
		seq int64
		err error
	}
	done := make(chan result, 1)
	go func() {
		seq, err := e.app.Talk.MarkRead(ctx, talk.Person{ID: b.p.User}, room, one)
		done <- result{seq, err}
	}()
	for {
		var waiting bool
		err := first.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting)
		if err != nil {
			t.Fatalf("waiting for the older receipt: %v", err)
		}
		if waiting {
			break
		}
		select {
		case got := <-done:
			t.Fatalf("older receipt returned before the lock: %+v", got)
		case <-time.After(5 * time.Millisecond):
		}
	}
	if err := first.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil || got.seq != latest {
		t.Errorf("older receipt returned %d, %v, want %d", got.seq, got.err, latest)
	}
	if r := roomIn(t, b, room); r["readSeq"] != float64(latest) || r["unread"] != float64(1) {
		t.Errorf("reader sees seq %v and %v unread", r["readSeq"], r["unread"])
	}
	if r := roomIn(t, a, room); r["peerRead"] != float64(latest) {
		t.Errorf("peer sees seq %v, want %d", r["peerRead"], latest)
	}
	event := waitFor(t, lines, `"t":"read"`)
	if !strings.Contains(event, fmt.Sprintf(`"room":%d,"user":%d,"seq":%d,"n":2`, room, b.p.User, latest)) {
		t.Errorf("peer saw a different receipt: %s", event)
	}
}

// A historical read point without its written count must recover the
// count at that point even if a device acknowledges an older message.
func TestTalkReadRestoresWrittenCount(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	room := createStandard(t, a, "direct", "", b.p.User)
	root := a.say(t, room, "First")
	post := func(kind int16, payload string) int64 {
		t.Helper()
		body := plainBody(room, a.p.User, kind, root, payload)
		return seqOf(must(t, a.do("POST", roomPath(room, "/messages"), map[string]any{"body": body}), 200))
	}
	reaction := post(talk.KindReaction, `{"v":1,"emoji":"👍","on":true}`)
	a.say(t, room, "Second")
	edit := post(talk.KindEdit, `{"v":1,"text":"First, corrected"}`)
	reply := post(talk.KindMessage, `{"v":1,"text":"In the thread"}`)
	a.say(t, room, "Third")

	for _, tc := range []struct {
		at, unread int64
	}{{reaction, 2}, {edit, 1}, {reply, 1}} {
		if _, err := e.app.Pool.Exec(t.Context(), `UPDATE talk_members SET read_seq = $3, read_msgs = 0 WHERE room_id = $1 AND user_id = $2`, room, b.p.User, tc.at); err != nil {
			t.Fatal(err)
		}
		r := must(t, b.do("PUT", roomPath(room, "/read"), map[string]any{"seq": root}), 200)
		if got := seqOf(r); got != tc.at {
			t.Fatalf("receipt returned %d, want %d", got, tc.at)
		}
		list := roomIn(t, b, room)
		if list["readSeq"] != float64(tc.at) || list["msgs"] != float64(3) || list["unread"] != float64(tc.unread) {
			t.Fatalf("at %d: seq %v, messages %v, unread %v, want %d unread", tc.at, list["readSeq"], list["msgs"], list["unread"], tc.unread)
		}
	}
}
