package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/talk"
)

// What a server takes for the word that a chat is gone, and what it goes on
// sending (internal/talk far.go, groups.go and servers.go).

// instead has h answer at a server's address, as a proxy or a changed
// server would, until the function given back puts the server there again.
func (e *env) instead(t *testing.T, h http.Handler) (back func()) {
	t.Helper()
	at := e.srv.Listener.Addr().String()
	start := e.stop(t)
	var l net.Listener
	soon(t, "the address is free", func() (ok bool) { var err error; l, err = net.Listen("tcp", at); return err == nil })
	srv := httptest.NewUnstartedServer(h)
	_ = srv.Listener.Close()
	srv.Listener = l
	srv.Start()
	return func() {
		t.Helper()
		srv.CloseClientConnections()
		srv.Close()
		start()
	}
}

// followers is how many servers follow a chat, and how often the first was
// tried in vain.
func followers(t *testing.T, e *env, room int64) (n, tries int) {
	t.Helper()
	if err := e.app.Pool.QueryRow(t.Context(), "SELECT count(*), coalesce(max(tries), 0) FROM talk_followers WHERE room_id = $1", room).Scan(&n, &tries); err != nil {
		t.Fatal(err)
	}
	return n, tries
}

// TestTalkFarProxyAnswers: while a Hearth is being restarted its proxy
// answers 404 to everything. That ends no chat: neither one written in
// meanwhile, nor one accepted meanwhile.
func TestTalkFarProxyAnswers(t *testing.T) {
	here, there, _ := twoServers(t, talkOn)
	dan, ana := newTalker(t, here, "dan"), newTalker(t, there, "ana")
	danAt := "dan@" + here.base
	var asked atomic.Int32
	proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		http.Error(w, "404 page not found", 404)
	})

	at := startFar(t, dan.client, "ana@"+there.base)
	back := here.instead(t, proxy)
	in := acceptFar(t, ana.client, danAt)
	soon(t, "the proxy was told", func() bool { return asked.Load() > 0 })
	back()
	soon(t, "accepted", func() bool { sweepFar(t, there); return peerOf(farRoom(t, dan.client, at))["state"] == nil })
	if s := peerOf(farRoom(t, ana.client, in))["state"]; s != nil {
		t.Fatalf("the chat Ana accepted: %v", s)
	}
	dan.say(t, at, "Good morning")
	same(t, here, at, there, in)

	back = there.instead(t, proxy)
	dan.say(t, at, "While you were out")
	soon(t, "it was tried in vain", func() bool { _, tries := followers(t, here, at); return tries > 0 })
	back()
	soon(t, "it arrives", func() bool { sweepFar(t, here); return chatOf(t, here, at) == chatOf(t, there, in) })
	ana.say(t, in, "Back again")
	same(t, here, at, there, in)
}

// TestTalkFarOfferedAgain: the server that numbers a chat thinks the other
// has it no more, which is not so. Started again there, it goes on.
func TestTalkFarOfferedAgain(t *testing.T) {
	here, there, _ := twoServers(t, talkOn)
	dan, ana := newTalker(t, here, "dan"), newTalker(t, there, "ana")
	at := startFar(t, dan.client, "ana@"+there.base)
	in := acceptFar(t, ana.client, "dan@"+here.base)
	soon(t, "accepted", func() bool { return peerOf(farRoom(t, dan.client, at))["state"] == nil })
	dan.say(t, at, "Before")
	same(t, here, at, there, in)
	for _, q := range []string{"DELETE FROM talk_followers", "UPDATE talk_contacts SET state = 'refused'"} {
		if _, err := here.app.Pool.Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	if again := startFar(t, dan.client, "ana@"+there.base); again != at {
		t.Fatalf("another chat: %d, was %d", again, at)
	}
	soon(t, "accepted again", func() bool { return peerOf(farRoom(t, dan.client, at))["state"] == nil })
	dan.say(t, at, "After")
	ana.say(t, in, "An answer")
	if got := same(t, here, at, there, in); strings.Count(got, "\n") != 3 {
		t.Errorf("the chat:\n%s", got)
	}
}

// TestTalkFarHostLost: the server that numbered a chat was put back from a
// backup older than it. The person there starts another, and the two chat in
// that one; the other's copy of the lost one stays to be read.
func TestTalkFarHostLost(t *testing.T) {
	here, there, _ := twoServers(t, talkOn)
	dan, ana := newTalker(t, here, "dan"), newTalker(t, there, "ana")
	at := startFar(t, dan.client, "ana@"+there.base)
	old := acceptFar(t, ana.client, "dan@"+here.base)
	soon(t, "accepted", func() bool { return peerOf(farRoom(t, dan.client, at))["state"] == nil })
	dan.say(t, at, "Lost here")
	ana.say(t, old, "And this")
	before := same(t, here, at, there, old)
	for _, q := range []string{"DELETE FROM talk_rooms", "DELETE FROM talk_contacts"} {
		if _, err := here.app.Pool.Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}

	at = startFar(t, dan.client, "ana@"+there.base)
	soon(t, "accepted", func() bool { return peerOf(farRoom(t, dan.client, at))["state"] == nil })
	in := there.dbCount("SELECT id FROM talk_rooms WHERE host_room = $1", at)
	dan.say(t, at, "Anew")
	ana.say(t, in, "Good to see you")
	if got := same(t, here, at, there, in); strings.Count(got, "\n") != 2 {
		t.Errorf("the new chat:\n%s", got)
	}
	if got := chatOf(t, there, old); got != before {
		t.Errorf("the old chat:\n%s\nwas:\n%s", got, before)
	}
	if s := peerOf(farRoom(t, ana.client, old))["state"]; s != "refused" {
		t.Errorf("the old chat takes messages: %v", s)
	}
	if s := peerOf(farRoom(t, ana.client, in))["state"]; s != nil {
		t.Errorf("the new chat does not: %v", s)
	}
	if again := startFar(t, ana.client, "dan@"+here.base); again != in {
		t.Errorf("Ana starting it gives %d, not %d", again, in)
	}
}

// TestTalkFarGroupLastOut: once nobody of a server is in a group, that
// server is given no more of it, whatever it answers.
func TestTalkFarGroupLastOut(t *testing.T) {
	ctx := context.Background()
	here, there, _ := twoServers(t, talkOn)
	dan, ana := newTalker(t, here, "dan"), newTalker(t, there, "ana")
	chat := startFar(t, dan.client, "ana@"+there.base)
	acceptFar(t, ana.client, "dan@"+here.base)
	soon(t, "accepted", func() bool { return peerOf(farRoom(t, dan.client, chat))["state"] == nil })
	her := int64(peerOf(farRoom(t, dan.client, chat))["user"].(float64))
	at := int64(must(t, dan.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": "Garden", "members": []int64{}, "standard": true}), 200).body["id"].(float64))
	must(t, dan.do("POST", roomPath(at, "/members"), map[string]any{"joiners": []map[string]any{{"user": her}}}), 204)
	dan.say(t, at, "Seeds")
	same(t, here, at, there, farGroupOf(t, ana, "Garden"))
	_, raw := dan.raw("POST", roomPath(at, "/attachments"), bytes.NewReader(sealed(t, []byte("the plan"))), map[string]string{"Content-Type": "application/octet-stream"})
	var put struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(raw, &put); err != nil || put.ID == 0 {
		t.Fatalf("an attachment: %s", raw)
	}
	file := func(want int) {
		t.Helper()
		if status, _, err := there.app.OCM.Post(ctx, here.base, "/talk/file", map[string]any{"server": there.base, "room": at, "file": put.ID}); err != nil || status != want {
			t.Errorf("the file for the other server: %d %v, want %d", status, err, want)
		}
	}
	file(200)

	// A changed Hearth: it first fails, then says that it has all.
	var has atomic.Bool
	var got atomic.Value
	got.Store("")
	whole := there.srv.Config.Handler
	back := there.instead(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ocm/talk/update" {
			whole.ServeHTTP(w, r)
			return
		}
		var u struct {
			After    int64             `json:"after"`
			Messages []json.RawMessage `json:"messages"`
			Group    struct {
				Rev int64 `json:"rev"`
			} `json:"group"`
		}
		_ = json.NewDecoder(r.Body).Decode(&u)
		if len(u.Messages) > 0 {
			got.Store("messages")
		}
		if !has.Load() {
			w.WriteHeader(500)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]int64{"seq": u.After, "rev": u.Group.Rev})
	}))
	defer back()
	must(t, dan.do("DELETE", roomPath(at, "/members/"+itoa(her)), nil), 204)
	soon(t, "the other server was told", func() bool { _, tries := followers(t, here, at); return tries > 0 })
	file(404)
	has.Store(true)
	soon(t, "no server follows a group of Dan's alone", func() bool { sweepFar(t, here); n, _ := followers(t, here, at); return n == 0 })
	dan.say(t, at, "Among ourselves")
	sweepFar(t, here)
	if got.Load() != "" {
		t.Error("the other server was sent what was written afterwards")
	}
}

// TestTalkLaterOfDisabled: a message to send later waits while its writer's
// account is disabled.
func TestTalkLaterOfDisabled(t *testing.T) {
	e := talkEnv(t)
	a, b := newTalker(t, e, "alice"), newTalker(t, e, "bob")
	room := createStandard(t, a, "group", "Plans", b.p.User)
	id := int64(must(t, a.do("POST", roomPath(room, "/scheduled"), map[string]any{"body": plainBody(room, a.p.User, 1, 0, text("Sent later")), "at": time.Now().Add(time.Hour)}), 200).body["id"].(float64))
	set := func(q string) {
		t.Helper()
		if _, err := e.app.Pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	set("UPDATE users SET disabled_at = now() WHERE username = 'alice'")
	set("UPDATE talk_scheduled SET send_at = now() - interval '1 minute'")
	if got, err := e.app.Talk.Release(t.Context(), id); err != nil || got.Outcome != talk.ReleasedNone {
		t.Fatalf("released while disabled: %+v %v", got, err)
	}
	if n, err := e.app.Talk.ReleaseDue(t.Context()); err != nil || n != 0 {
		t.Fatalf("the sweep released %d (%v)", n, err)
	}
	set("UPDATE users SET disabled_at = NULL WHERE username = 'alice'")
	if n, err := e.app.Talk.ReleaseDue(t.Context()); err != nil || n != 1 {
		t.Fatalf("enabled again: released %d (%v)", n, err)
	}
}
