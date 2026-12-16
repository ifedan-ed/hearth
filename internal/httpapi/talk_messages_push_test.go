package httpapi_test

import (
	"fmt"
	"testing"
	"time"
)

// A written message outside a thread is told to the chat's other members'
// browsers (push.Service.ChatMessages): not to the sender, not to someone
// who muted the chat; with the group's name and who wrote, never the
// words. A thread's reply (told by threads.go as a bell notification), a
// reaction and an edit tell nothing here. Reading the chat is told too, so
// what the reader's phones show of it goes.
func TestTalkMessagesToldToBrowsers(t *testing.T) {
	e, _ := callsEnv(t)
	phones := &rang{}
	e.app.Talk.SetPhones(phones)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carl")
	room := createRoom(t, a, "group", "Standup", b.p.User, c.p.User)
	must(t, c.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/mute", room), map[string]any{"on": true}), 204)
	members := map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint(), c.p.User: c.p.Fingerprint()}
	root := seqOf(must(t, a.send(t, room, 1, "the secret plan", members), 200))

	want := fmt.Sprintf(`[%d] {"Room":%d,"Name":"Standup","From":"alice"}`, b.p.User, room)
	told := func() []string {
		deadline := time.Now().Add(5 * time.Second)
		for len(phones.chatsTold()) == 0 && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		return phones.chatsTold()
	}
	if got := told(); len(got) != 1 || got[0] != want {
		t.Fatalf("told %q, want %q", got, want)
	}
	// A reply in a thread and a reaction: nothing more here.
	must(t, a.reply(t, room, 1, root, "in a thread"), 200)
	must(t, a.react(t, room, 1, root, "👍", true), 200)
	time.Sleep(500 * time.Millisecond)
	if got := phones.chatsTold(); len(got) != 1 {
		t.Fatalf("a reply or reaction was told as a new message: %q", got)
	}
	must(t, b.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/read", room), map[string]any{"seq": root}), 200)
	phones.mu.Lock()
	reads := append([]string(nil), phones.reads...)
	phones.mu.Unlock()
	if want := fmt.Sprintf("%d %d", b.p.User, room); len(reads) != 1 || reads[0] != want {
		t.Fatalf("reads told %q, want %q", reads, want)
	}
}
