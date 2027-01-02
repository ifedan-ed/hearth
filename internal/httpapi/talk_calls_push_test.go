package httpapi_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"hearth/internal/push"
)

// rang records what Talk asked push to ring (talk.Phones).
type rang struct {
	mu    sync.Mutex
	got   []string
	chats []string
	// reads: "user room" for each chat read (ChatRead).
	reads []string
}

// ChatMessages records a chat's new message for browsers (who, sorted,
// and the message), apart from the calls.
func (r *rang) ChatMessages(users []int64, m push.ChatMessage) {
	users = slices.Sorted(slices.Values(users))
	raw, _ := json.Marshal(m)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.chats = append(r.chats, fmt.Sprintf("%v %s", users, raw))
}

// ChatRead records a chat read by a person.
func (r *rang) ChatRead(userID, room, _ int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reads = append(r.reads, fmt.Sprintf("%d %d", userID, room))
}

func (r *rang) chatsTold() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.chats...)
}

// Call records one push with its people sorted: they are a set (Talk
// reads a room's members with no order, TalkMemberIDs, and push queues
// one job per person, push.Service.Call), so the order they come in
// says nothing and must not decide the test.
func (r *rang) Call(users []int64, c push.Call) {
	users = slices.Sorted(slices.Values(users))
	raw, _ := json.Marshal(c)
	line := fmt.Sprintf("%v %s", users, raw)
	if c.But != "" {
		line += " but this device"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, line)
}

func (r *rang) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.got...)
}

// A call rings the others' Talk apps (closed or not): the chat's name (in
// a chat of two the caller's), which room and call, never a key; answering or declining on one device stops
// the person's others and tells that device nothing; the call's end stops
// the phones of those who never joined. The caller's own phones get nothing at all: not when they
// join their own call, not at its end (iOS shows a call for every VoIP
// push, and the caller's phone flashed an incoming call).
func TestTalkCallsRingPhones(t *testing.T) {
	e, _ := callsEnv(t)
	phones := &rang{}
	e.app.Talk.SetPhones(phones)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carl")
	room := createRoom(t, a, "group", "Standup", b.p.User, c.p.User)
	members := map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint(), c.p.User: c.p.Fingerprint()}
	must(t, a.send(t, room, 1, "hello", members), 200)

	seq := a.notice(t, room, 1, 0, `{"v":1,"notice":"call","video":true,"key":"c2VjcmV0"}`)
	j := must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/calls", room), map[string]any{"seq": seq, "video": true}), 200).body
	id := int64(j["call"].(map[string]any)["id"].(float64))
	got := phones.all()
	want := fmt.Sprintf(`[%d %d] {"room":%d,"call":%d,"caller":"Standup","video":true,"state":"ring"}`, b.p.User, c.p.User, room, id)
	if len(got) != 1 || got[0] != want {
		t.Fatalf("rang %q, want %q", got, want)
	}
	if strings.Contains(got[0], "key") || strings.Contains(got[0], "c2VjcmV0") {
		t.Fatalf("a key in a call push: %s", got[0])
	}

	// Alice joins her own call (LiveKit's hook): nothing to her phones.
	if st := hookAs(t, e.client(), lkSecret, "participant_joined", id, a.p.User); st != 204 && st != 200 {
		t.Fatalf("webhook: %d", st)
	}
	// Bob answers on one device: his others stop ringing. His arriving in
	// LiveKit's room and joining again (a page loaded again) say nothing
	// more: each would show a call on the phone he is talking on.
	join := fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/join", room, id)
	must(t, b.do("POST", join, nil), 200)
	if st := hookAs(t, e.client(), lkSecret, "participant_joined", id, b.p.User); st != 204 && st != 200 {
		t.Fatalf("webhook: %d", st)
	}
	must(t, b.do("POST", join, nil), 200)
	// Carl declines: his other devices stop ringing.
	must(t, c.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/decline", room, id), nil), 204)
	// The call ends: the phones of whoever never joined stop, not Bob's.
	if st := hookAs(t, e.client(), lkSecret, "room_finished", id, 0); st != 204 && st != 200 {
		t.Fatalf("webhook: %d", st)
	}
	got = phones.all()
	wantAll := []string{
		want,
		fmt.Sprintf(`[%d] {"room":%d,"call":%d,"caller":"Standup","state":"answered"} but this device`, b.p.User, room, id),
		fmt.Sprintf(`[%d] {"room":%d,"call":%d,"caller":"Standup","state":"answered"} but this device`, c.p.User, room, id),
		fmt.Sprintf(`[%d] {"room":%d,"call":%d,"caller":"Standup","state":"end"}`, c.p.User, room, id),
	}
	if fmt.Sprint(got) != fmt.Sprint(wantAll) {
		t.Fatalf("rang\n%q\nwant\n%q", got, wantAll)
	}
}

// In a chat of two every push of a call says the caller's name: when it
// rings and when it ends.
func TestTalkCallOfTwoNamesTheCaller(t *testing.T) {
	e, _ := callsEnv(t)
	phones := &rang{}
	e.app.Talk.SetPhones(phones)
	a, b := newTalker(t, e, "alice"), newTalker(t, e, "bob")
	room := createRoom(t, a, "direct", "", b.p.User)
	must(t, a.send(t, room, 1, "hello", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	seq := a.notice(t, room, 1, 0, `{"v":1,"notice":"call","video":false,"key":"c2VjcmV0"}`)
	j := must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/calls", room), map[string]any{"seq": seq, "video": false}), 200).body
	id := int64(j["call"].(map[string]any)["id"].(float64))
	if st := hookAs(t, e.client(), lkSecret, "room_finished", id, 0); st != 204 && st != 200 {
		t.Fatalf("webhook: %d", st)
	}
	want := []string{
		fmt.Sprintf(`[%d] {"room":%d,"call":%d,"caller":"alice","state":"ring"}`, b.p.User, room, id),
		fmt.Sprintf(`[%d] {"room":%d,"call":%d,"caller":"alice","state":"end"}`, b.p.User, room, id),
	}
	if got := phones.all(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("rang\n%q\nwant\n%q", got, want)
	}
}
