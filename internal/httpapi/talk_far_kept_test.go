package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"hearth/internal/talk"
)

// What stays of a chat between servers when one of two chats goes
// (internal/talk far.go, joinFar and Offered).

// TestTalkFarStartedAgain: the other server lost the chat, and the person
// there starts one anew. They get the one they had, with all of it, whoever's
// address sorts first.
func TestTalkFarStartedAgain(t *testing.T) {
	for _, names := range [][2]string{{"dan", "zoe"}, {"zoe", "dan"}} {
		t.Run(names[0]+" keeps it", func(t *testing.T) {
			ctx := context.Background()
			here, there, _ := twoServers(t, talkOn)
			a, b := newTalker(t, here, names[0]), newTalker(t, there, names[1])
			aAt, bAt := names[0]+"@"+here.base, names[1]+"@"+there.base
			at := startFar(t, a.client, bAt)
			in := acceptFar(t, b.client, aAt)
			soon(t, "accepted", func() bool { return peerOf(farRoom(t, a.client, at))["state"] == nil })
			a.say(t, at, "A question")
			same(t, here, at, there, in)
			b.say(t, in, "Her answer")
			same(t, here, at, there, in)

			for _, q := range []string{"DELETE FROM talk_rooms", "DELETE FROM talk_contacts"} {
				if _, err := there.app.Pool.Exec(ctx, q); err != nil {
					t.Fatal(err)
				}
			}
			a.say(t, at, "Are you there?")
			soon(t, "the chat is known to be gone there", func() bool { return peerOf(farRoom(t, a.client, at))["state"] == "refused" })

			startFar(t, b.client, aAt)
			var back int64
			soon(t, "they have their chat again", func() bool {
				r := farRoom(t, b.client, 0)
				if r == nil {
					return false
				}
				back = int64(r["id"].(float64))
				return chatOf(t, there, back) == chatOf(t, here, at)
			})
			b.say(t, back, "Here again")
			got := same(t, here, at, there, back)
			for _, s := range []string{"A question", "Her answer", "Are you there?", "Here again"} {
				if strings.Count(got, s) != 1 {
					t.Errorf("%q is there %d times:\n%s", s, strings.Count(got, s), got)
				}
			}
			if farRoom(t, a.client, 0) == nil {
				t.Error("the two have more than one chat")
			}
		})
	}
}

// TestTalkFarBothWithFile: both ask at once. What was sent in the chat that
// goes is sent in the one that stays, as last edited and with its file.
func TestTalkFarBothWithFile(t *testing.T) {
	here, there, _ := twoServers(t, talkOn)
	zed, ana := newTalker(t, here, "zed"), newTalker(t, there, "ana")
	at := startFar(t, zed.client, "ana@"+there.base)
	data := sealed(t, []byte("the plan"))
	res, raw := zed.raw("POST", roomPath(at, "/attachments"), bytes.NewReader(data), map[string]string{"Content-Type": "application/octet-stream"})
	var put struct {
		ID int64 `json:"id"`
	}
	if res.StatusCode != 200 || json.Unmarshal(raw, &put) != nil || put.ID == 0 {
		t.Fatalf("an attachment: %d %s", res.StatusCode, raw)
	}
	seq := seqOf(must(t, zed.post(at, plainBody(at, zed.p.User, 1, 0,
		`{"v":1,"text":"First words","file":{"id":`+itoa(put.ID)+`,"name":"plan.txt","mime":"text/plain","size":450}}`)), 200))
	must(t, zed.post(at, plainBody(at, zed.p.User, 2, seq, text("Last words"))), 200)
	zed.say(t, at, "And another")
	must(t, zed.post(at, plainBody(at, zed.p.User, 1, seq, text("In a thread"))), 200)

	// As if the offers had crossed: Ana has not heard of his. Her address
	// sorts first, so her chat stays.
	if _, err := there.app.Pool.Exec(context.Background(), "DELETE FROM talk_contacts"); err != nil {
		t.Fatal(err)
	}
	in := startFar(t, ana.client, "zed@"+here.base)
	soon(t, "all he wrote is in her chat", func() bool { return strings.Contains(chatOf(t, there, in), "In a thread") })
	if got := chatOf(t, there, in); !strings.Contains(got, "And another") || strings.Contains(got, "First words") || strings.Count(got, "Last words") != 1 {
		t.Errorf("her chat:\n%s", got)
	}
	for _, s := range []struct {
		*talker
		room int64
	}{{ana, in}, {zed, int64(farRoom(t, zed.client, 0)["id"].(float64))}} {
		var id int64
		soon(t, "the file's message", func() bool {
			for _, p := range payloads(t, s.client, roomPath(s.room, "/messages"), nil) {
				if f, ok := p["file"].(map[string]any); ok {
					id = int64(f["id"].(float64))
				}
			}
			return id != 0
		})
		if res, got := s.raw("GET", roomPath(s.room, "/attachments/"+itoa(id)), nil, nil); res.StatusCode != 200 || !bytes.Equal(got, data) {
			t.Errorf("the file for %d: %d", s.p.User, res.StatusCode)
		}
	}
}

// TestTalkFarLaterLeavesUnread: TestTalkScheduledLeavesUnread for a chat
// between servers, on the one that numbers it and on the other.
func TestTalkFarLaterLeavesUnread(t *testing.T) {
	here, there, _ := twoServers(t, talkOn)
	dan, ana := newTalker(t, here, "dan"), newTalker(t, there, "ana")
	at := startFar(t, dan.client, "ana@"+there.base)
	in := acceptFar(t, ana.client, "dan@"+here.base)
	soon(t, "accepted", func() bool { return peerOf(farRoom(t, dan.client, at))["state"] == nil })
	later := func(e *env, tk, other *talker, room, otherRoom int64) {
		t.Helper()
		other.say(t, otherRoom, "Are you there?")
		same(t, here, at, there, in)
		before := roomIn(t, tk, room)["unread"]
		if before != 1.0 {
			t.Fatalf("%v unread before", before)
		}
		r := must(t, tk.do("POST", roomPath(room, "/scheduled"), map[string]any{"body": plainBody(room, tk.p.User, 1, 0, text("Sent later")), "at": time.Now()}), 200)
		if got, err := e.app.Talk.Release(t.Context(), int64(r.body["id"].(float64))); err != nil || got.Outcome != talk.ReleasedSent {
			t.Fatalf("release: %+v %v", got, err)
		}
		if after := roomIn(t, tk, room)["unread"]; after != before {
			t.Errorf("%v unread after a message sent later, want %v", after, before)
		}
	}
	later(here, dan, ana, at, in)
	ana.say(t, in, "Read all")
	same(t, here, at, there, in)
	later(there, ana, dan, in, at)
}
