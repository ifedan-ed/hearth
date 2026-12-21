package httpapi_test

import (
	"encoding/json"
	"strings"
	"testing"

	"hearth/internal/talk"
)

// Both the sender's other tabs and the reader need the written count
// carried by this exact message, including after a gap in the stream.
func TestTalkMessageEventCounts(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	plain := createStandard(t, a, "direct", "", b.p.User)
	sealed := createRoom(t, a, "group", "Plans", b.p.User)
	mine, stopMine := openStream(t, a.client)
	defer stopMine()
	peer, stopPeer := openStream(t, b.client)
	defer stopPeer()
	waitFor(t, mine, "hello")
	waitFor(t, peer, "hello")

	check := func(room, seq, n int64) {
		t.Helper()
		for _, lines := range []<-chan string{mine, peer} {
			data := strings.TrimPrefix(waitFor(t, lines, `"t":"message"`), "data: ")
			var event struct {
				Room    int64        `json:"room"`
				N       int64        `json:"n"`
				Message talk.Message `json:"message"`
			}
			if err := json.Unmarshal([]byte(data), &event); err != nil {
				t.Fatal(err)
			}
			if event.Room != room || event.Message.Seq != seq || event.N != n {
				t.Errorf("room %d, sequence %d, written %d, want %d, %d, %d", event.Room, event.Message.Seq, event.N, room, seq, n)
			}
		}
	}

	first := a.say(t, plain, "First")
	check(plain, first, 1)
	post := func(kind int16, payload string) int64 {
		t.Helper()
		body := plainBody(plain, a.p.User, kind, first, payload)
		return seqOf(must(t, a.do("POST", roomPath(plain, "/messages"), map[string]any{"body": body}), 200))
	}
	check(plain, post(talk.KindReaction, `{"v":1,"emoji":"👍","on":true}`), 1)
	check(plain, post(talk.KindEdit, `{"v":1,"text":"First, corrected"}`), 1)
	check(plain, post(talk.KindMessage, `{"v":1,"text":"In the thread"}`), 1)
	check(plain, a.say(t, plain, "Second"), 2)
	check(plain, post(talk.KindDelete, `{"v":1}`), 2)

	members := map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}
	root := seqOf(must(t, a.send(t, sealed, 1, "First", members), 200))
	check(sealed, root, 1)
	check(sealed, seqOf(must(t, a.react(t, sealed, 1, root, "👍", true), 200)), 1)
	check(sealed, seqOf(must(t, a.reply(t, sealed, 1, root, "In the thread"), 200)), 1)
	check(sealed, seqOf(must(t, a.send(t, sealed, 1, "Second", nil), 200)), 2)
}
