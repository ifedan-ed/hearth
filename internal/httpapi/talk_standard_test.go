package httpapi_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/llm/llmtest"
	"hearth/internal/talk"
	"hearth/internal/talk/talktest"
)

// Standard rooms (internal/talk plain.go, standard.go, guests.go;
// docs/plans/talk-standard.md): the kinds and their defaults, each kind
// refusing the other's messages, members unable to pose as the server,
// history for later joiners with no keys, search with edits and
// deletions, guests by link, and the Copilot answering in the room.

// plainBody is a member's message to a Standard room in the clear.
func plainBody(room, sender int64, kind int16, ref int64, payload string) []byte {
	client := make([]byte, 16)
	_, _ = rand.Read(client)
	return talk.PlainMessage(talk.Head{Kind: kind, Room: room, Sender: sender, Ref: ref, Client: client}, []byte(payload))
}

// say sends a written message to a Standard room and gives its seq.
func (tk *talker) say(t *testing.T, room int64, text string) int64 {
	t.Helper()
	r := must(t, tk.do("POST", roomPath(room, "/messages"), map[string]any{"body": plainBody(room, tk.p.User, 1, 0, `{"v":1,"text":`+jsonString(text)+`}`)}), 200)
	return int64(r.body["seq"].(float64))
}

// payloads opens a page of a Standard room as a device would: each
// message's payload by its seq.
func payloads(t *testing.T, c *client, path string, hdr map[string]string) map[int64]map[string]any {
	t.Helper()
	res, raw := c.raw("GET", path, nil, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("%s: %d %s", path, res.StatusCode, raw)
	}
	var page struct {
		Messages []struct {
			Seq    int64  `json:"seq"`
			Sender int64  `json:"sender"`
			Body   []byte `json:"body"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	out := map[int64]map[string]any{}
	for _, m := range page.Messages {
		pl, ok := talk.ParsePlain(m.Body)
		if !ok {
			t.Fatalf("message %d is not a Standard room's: %x", m.Seq, m.Body[:4])
		}
		var p map[string]any
		_ = json.Unmarshal(pl.Payload, &p)
		p["_sender"] = float64(m.Sender)
		out[m.Seq] = p
	}
	return out
}

func TestTalkStandardKinds(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carol")
	// Defaults: a group Standard, a direct chat Encrypted; either may be
	// chosen.
	group := int64(must(t, a.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": "Plans", "members": []int64{b.p.User}}), 200).body["id"].(float64))
	direct := int64(must(t, a.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "direct", "members": []int64{b.p.User}}), 200).body["id"].(float64))
	sealedGroup := int64(must(t, a.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": "Quiet", "members": []int64{b.p.User}, "standard": false}), 200).body["id"].(float64))
	openDirect := int64(must(t, a.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "direct", "members": []int64{c.p.User}, "standard": true}), 200).body["id"].(float64))
	for room, want := range map[int64]bool{group: true, direct: false, sealedGroup: false, openDirect: true} {
		v := listRoom(t, a, room)
		if v["standard"] != want {
			t.Fatalf("room %d standard %v, want %v", room, v["standard"], want)
		}
		// A Standard room has nothing to rotate: its first message makes no keys.
		if want && v["rotate"] != false {
			t.Fatalf("a Standard room waits for keys: %v", v)
		}
	}
	self := int64(must(t, a.do("POST", "/api/v1/talk/self", nil), 200).body["id"].(float64))
	if listRoom(t, a, self)["standard"] != false {
		t.Fatal("Note to self is not Encrypted")
	}

	// Each kind refuses the other's messages.
	if r := a.send(t, group, 1, "sealed", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}); r.status != 422 || r.code() != "talk_bad_message" {
		t.Fatalf("a sealed message in a Standard room: %d %s", r.status, r.raw)
	}
	if r := a.do("POST", roomPath(direct, "/messages"), map[string]any{"body": plainBody(direct, a.p.User, 1, 0, `{"v":1,"text":"clear"}`)}); r.status != 422 {
		t.Fatalf("a clear message in an Encrypted room: %d %s", r.status, r.raw)
	}
	// Nobody poses as a bot, a guest or someone else, and the layout holds.
	for _, p := range []string{`{"v":1,"text":"hi","bot":"copilot"}`, `{"v":1,"text":"hi","botName":"CI"}`, `{"v":1,"text":"hi","from":"Boss"}`,
		`{"v":1,"text":"hi","guest":true}`, `{"v":2,"text":"hi"}`, `["v",1]`, `   `} {
		if r := a.do("POST", roomPath(group, "/messages"), map[string]any{"body": plainBody(group, a.p.User, 1, 0, p)}); r.status != 422 {
			t.Fatalf("payload %s: %d %s", p, r.status, r.raw)
		}
	}
	if r := a.do("POST", roomPath(group, "/messages"), map[string]any{"body": plainBody(group, b.p.User, 1, 0, `{"v":1,"text":"as bob"}`)}); r.status != 422 {
		t.Fatalf("a message in bob's name: %d", r.status)
	}
	if r := c.do("POST", roomPath(group, "/messages"), map[string]any{"body": plainBody(group, c.p.User, 1, 0, `{"v":1,"text":"let me in"}`)}); r.status != 404 {
		t.Fatalf("a non-member's message: %d", r.status)
	}

	// Written in the clear, resent once, read by everyone who joins later.
	body := plainBody(group, a.p.User, 1, 0, `{"v":1,"text":"Lunch at one?"}`)
	first := must(t, a.do("POST", roomPath(group, "/messages"), map[string]any{"body": body}), 200)
	again := must(t, a.do("POST", roomPath(group, "/messages"), map[string]any{"body": body}), 200)
	if again.body["seq"] != first.body["seq"] || again.body["again"] != true {
		t.Fatalf("a resend: %v then %v", first.body, again.body)
	}
	b.say(t, group, "Yes")
	must(t, a.do("POST", roomPath(group, "/members"), map[string]any{"joiners": []map[string]any{{"user": c.p.User}}}), 204)
	got := payloads(t, c.client, roomPath(group, "/messages"), nil)
	if len(got) != 2 || got[int64(first.body["seq"].(float64))]["text"] != "Lunch at one?" {
		t.Fatalf("carol's history: %v", got)
	}
	if v := listRoom(t, c, group); v["waiting"] != false || v["unread"].(float64) != 2 {
		t.Fatalf("carol's view of the room: %v", v)
	}
	// Someone leaving moves no keys on.
	must(t, a.do("DELETE", roomPath(group, fmt.Sprintf("/members/%d", c.p.User)), nil), 204)
	if v := listRoom(t, a, group); v["rotate"] != false {
		t.Fatalf("a Standard room rotates: %v", v)
	}
	a.say(t, group, "after carol")
	// A message to send later in a Standard room goes out in the clear too.
	at := time.Now().Add(time.Hour)
	must(t, a.do("POST", roomPath(group, "/scheduled"), map[string]any{"body": plainBody(group, a.p.User, 1, 0, `{"v":1,"text":"later"}`), "at": at}), 200)
}

func TestTalkStandardSearch(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carol")
	group := createStandard(t, a, "group", "Trip", b.p.User)
	other := createStandard(t, c, "group", "Carol's", b.p.User)
	direct := createRoom(t, a, "direct", "", b.p.User)
	must(t, a.send(t, direct, 1, "pineapple sealed", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	s1 := a.say(t, group, "We fly to Lisbon on Friday")
	s2 := b.say(t, group, "Pineapple pizza in Lisbon?")
	c.say(t, other, "Pineapple again")
	find := func(tk *talker, q string) []map[string]any {
		t.Helper()
		var out []map[string]any
		for _, f := range must(t, tk.do("GET", "/api/v1/talk/search?q="+strings.ReplaceAll(q, " ", "+"), nil), 200).body["found"].([]any) {
			out = append(out, f.(map[string]any))
		}
		return out
	}
	// Newest first, both words, the last one as a beginning; only the
	// person's Standard rooms (never the Encrypted one, never carol's).
	if f := find(a, "lisb"); len(f) != 2 || int64(f[0]["seq"].(float64)) != s2 || !strings.Contains(f[0]["snippet"].(string), "<<Lisbon>>") {
		t.Fatalf("lisb: %v", f)
	}
	if f := find(a, "pineapple"); len(f) != 1 || int64(f[0]["room"].(float64)) != group {
		t.Fatalf("pineapple for alice: %v", f)
	}
	if f := find(b, "pineapple"); len(f) != 2 {
		t.Fatalf("pineapple for bob: %v", f)
	}
	// An edit is found as its message, the old words no more; a deletion
	// takes the message out.
	must(t, a.do("POST", roomPath(group, "/messages"), map[string]any{"body": plainBody(group, a.p.User, 2, s1, `{"v":1,"text":"We fly to Porto on Friday"}`)}), 200)
	if f := find(a, "porto"); len(f) != 1 || int64(f[0]["seq"].(float64)) != s1 {
		t.Fatalf("an edit's words: %v", f)
	}
	if f := find(a, "lisbon"); len(f) != 1 {
		t.Fatalf("an edited message's old words still found: %v", f)
	}
	must(t, b.do("POST", roomPath(group, "/messages"), map[string]any{"body": plainBody(group, b.p.User, 3, s2, `{"v":1}`)}), 200)
	if f := find(a, "lisbon"); len(f) != 0 {
		t.Fatalf("a deleted message is found: %v", f)
	}
	// Paging.
	for i := range 5 {
		a.say(t, group, fmt.Sprintf("note %d about budgets", i))
	}
	r := must(t, a.do("GET", "/api/v1/talk/search?q=budgets&limit=3", nil), 200)
	if len(r.body["found"].([]any)) != 3 || r.body["next"] == nil {
		t.Fatalf("first page: %v", r.body)
	}
	r = must(t, a.do("GET", "/api/v1/talk/search?q=budgets&limit=3&cursor="+r.body["next"].(string), nil), 200)
	if len(r.body["found"].([]any)) != 2 || r.body["next"] != nil {
		t.Fatalf("second page: %v", r.body)
	}
}

func TestTalkStandardGuests(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	group := createStandard(t, a, "group", "Open day", b.p.User)
	sealed := int64(must(t, a.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": "Board", "members": []int64{}, "standard": false}), 200).body["id"].(float64))
	link := func(room int64, how string) string {
		return must(t, a.do("PUT", roomPath(room, "/access"), map[string]any{"open": map[string]any{}, "link": how}), 200).body["link"].(string)
	}
	token := link(group, "new")
	sealedToken := link(sealed, "new")
	welcome := a.say(t, group, "Welcome, everyone")
	anon := e.client()
	// An Encrypted room's link lets no guest in.
	must(t, anon.do("GET", "/api/v1/talk/guest/"+sealedToken, nil), 404)
	must(t, anon.do("POST", "/api/v1/talk/guest/"+sealedToken, map[string]any{"name": "Eve"}), 404)
	if v := must(t, anon.do("GET", "/api/v1/talk/guest/"+token, nil), 200).body; v["name"] != "Open day" {
		t.Fatalf("peek: %v", v)
	}
	must(t, anon.do("POST", "/api/v1/talk/guest/"+token, map[string]any{"name": "   "}), 422)
	j := must(t, anon.do("POST", "/api/v1/talk/guest/"+token, map[string]any{"name": " Ada\x00  Love\x00lace "}), 200).body
	gt := j["token"].(string)
	gid := int64(j["guest"].(map[string]any)["id"].(float64))
	hdr := map[string]string{"X-Talk-Guest": gt}
	// The whole history; a message under the guest's name.
	if got := payloads(t, anon, "/api/v1/talk/guest/messages", hdr); len(got) != 1 {
		t.Fatalf("guest's history: %v", got)
	}
	send := func(text string) (int, []byte) {
		client := make([]byte, 16)
		_, _ = rand.Read(client)
		body, _ := json.Marshal(map[string]any{"text": text, "client": hex.EncodeToString(client)})
		res, raw := anon.raw("POST", "/api/v1/talk/guest/messages", bytes.NewReader(body), map[string]string{"X-Talk-Guest": gt, "Content-Type": "application/json"})
		return res.StatusCode, raw
	}
	if st, raw := send("Hello from outside"); st != 200 {
		t.Fatalf("guest send: %d %s", st, raw)
	}
	// What is said in a thread is kept from guests, its later words too.
	reply := seqOf(must(t, a.post(group, plainBody(group, a.p.User, 1, welcome, text("Among us"))), 200))
	must(t, a.post(group, plainBody(group, a.p.User, 2, reply, text("Among us only"))), 200)
	must(t, a.post(group, plainBody(group, a.p.User, 2, welcome, text("Welcome, all"))), 200)
	for _, q := range []string{"", "?after=0"} {
		res, raw := anon.raw("GET", "/api/v1/talk/guest/messages"+q, nil, hdr)
		var page struct {
			Messages []struct {
				Body []byte `json:"body"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(raw, &page); res.StatusCode != 200 || err != nil {
			t.Fatalf("guest's history: %d %v", res.StatusCode, err)
		}
		all := ""
		for _, m := range page.Messages {
			all += string(m.Body)
		}
		if strings.Contains(all, "Among us") || !strings.Contains(all, "Welcome, all") {
			t.Fatalf("a guest reads (%q): %q", q, all)
		}
	}
	got := payloads(t, b.client, roomPath(group, "/messages"), nil)
	var guestMsg map[string]any
	for _, p := range got {
		if p["guest"] == true {
			guestMsg = p
		}
	}
	if guestMsg == nil || guestMsg["from"] != "Ada Lovelace" || int64(guestMsg["_sender"].(float64)) != -gid {
		t.Fatalf("the guest's message: %v", got)
	}
	// Found in search, listed in the details; names for the guest's page.
	if f := must(t, b.do("GET", "/api/v1/talk/search?q=outside", nil), 200).body["found"].([]any); len(f) != 1 {
		t.Fatalf("a guest's message in search: %v", f)
	}
	d := must(t, a.do("GET", roomPath(group, ""), nil), 200).body
	if gs := d["guests"].([]any); len(gs) != 1 || gs[0].(map[string]any)["name"] != "Ada Lovelace" {
		t.Fatalf("details' guests: %v", d)
	}
	res, raw := anon.raw("GET", "/api/v1/talk/guest/room", nil, hdr)
	if res.StatusCode != 200 || !strings.Contains(string(raw), "Ada Lovelace") || !strings.Contains(string(raw), `"bob"`) {
		t.Fatalf("guest room: %d %s", res.StatusCode, raw)
	}
	// Without the token or with another, nothing.
	if res, _ := anon.raw("GET", "/api/v1/talk/guest/messages", nil, map[string]string{"X-Talk-Guest": "nope"}); res.StatusCode != 401 {
		t.Fatalf("a wrong token: %d", res.StatusCode)
	}
	// Only the owner takes a guest out; a new link shuts the rest out.
	must(t, b.do("DELETE", roomPath(group, fmt.Sprintf("/guests/%d", gid)), nil), 403)
	j2 := must(t, anon.do("POST", "/api/v1/talk/guest/"+token, map[string]any{"name": "Grace"}), 200).body
	must(t, a.do("DELETE", roomPath(group, fmt.Sprintf("/guests/%d", gid)), nil), 204)
	if st, _ := send("still here?"); st != 401 {
		t.Fatalf("a removed guest sends: %d", st)
	}
	link(group, "new")
	if res, _ := anon.raw("GET", "/api/v1/talk/guest/room", nil, map[string]string{"X-Talk-Guest": j2["token"].(string)}); res.StatusCode != 401 {
		t.Fatalf("a guest of the old link: %d", res.StatusCode)
	}
	must(t, anon.do("GET", "/api/v1/talk/guest/"+token, nil), 404)
}

// TestTalkStandardGuestLimit: a room's guests share one count of messages
// a minute. A link makes as many guests as its holder asks for, so three
// guests writing in turn, none of them much, are stopped together at the
// room's figure.
func TestTalkStandardGuestLimit(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	group := createStandard(t, a, "group", "Busy")
	token := must(t, a.do("PUT", roomPath(group, "/access"), map[string]any{"open": map[string]any{}, "link": "new"}), 200).body["link"].(string)
	anon := e.client()
	var guests []string
	for _, name := range []string{"One", "Two", "Three"} {
		guests = append(guests, must(t, anon.do("POST", "/api/v1/talk/guest/"+token, map[string]any{"name": name}), 200).body["token"].(string))
	}
	const perRoom = 60 // talk's guestMessages
	for i := range perRoom + 1 {
		client := make([]byte, 16)
		_, _ = rand.Read(client)
		body, _ := json.Marshal(map[string]any{"text": fmt.Sprintf("m%d", i), "client": hex.EncodeToString(client)})
		res, raw := anon.raw("POST", "/api/v1/talk/guest/messages", bytes.NewReader(body), map[string]string{"X-Talk-Guest": guests[i%len(guests)], "Content-Type": "application/json"})
		if want := map[bool]int{true: 200, false: 429}[i < perRoom]; res.StatusCode != want {
			t.Fatalf("guest message %d of the minute: %d, want %d: %s", i+1, res.StatusCode, want, raw)
		}
	}
	// The members are not counted with them.
	a.say(t, group, "still here")
}

// TestTalkOwnMessagesOnly: an edit or a deletion is taken only for a
// message its sender wrote, in both kinds of room, whoever asks: another
// member, the room's owner, a number that names nothing. What the server
// reads of a Standard room (search, the Copilot's lines) stays as written.
func TestTalkOwnMessagesOnly(t *testing.T) {
	e := talkEnv(t)
	ctx := context.Background()
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	group := createStandard(t, a, "group", "Trip", b.p.User)
	s1 := a.say(t, group, "The budget is ten thousand")
	s2 := b.say(t, group, "Bob pays for dinner")
	change := func(tk *talker, kind int16, ref int64) resp {
		return tk.do("POST", roomPath(group, "/messages"), map[string]any{"body": plainBody(group, tk.p.User, kind, ref, `{"v":1,"text":"The budget is one hundred"}`)})
	}
	for name, r := range map[string]resp{
		"a member edits another's message":       change(b, talk.KindEdit, s1),
		"a member deletes another's message":     change(b, talk.KindDelete, s1),
		"the owner edits a member's message":     change(a, talk.KindEdit, s2),
		"the owner deletes a member's message":   change(a, talk.KindDelete, s2),
		"an edit of a message that is not there": change(a, talk.KindEdit, 999),
		"a deletion naming no message":           change(a, talk.KindDelete, 0),
	} {
		if r.status != 403 || r.code() != "talk_not_yours" {
			t.Fatalf("%s: %d %s", name, r.status, r.raw)
		}
	}
	// Nothing was stored, so nothing reads differently.
	if got := payloads(t, a.client, roomPath(group, "/messages"), nil); len(got) != 2 {
		t.Fatalf("refused changes were stored: %v", got)
	}
	if f := must(t, a.do("GET", "/api/v1/talk/search?q=budget+thousand", nil), 200).body["found"].([]any); len(f) != 1 {
		t.Fatalf("alice's words in search: %v", f)
	}
	lines, err := e.app.Talk.RecentLines(ctx, 0, group, 0, 10)
	if err != nil || len(lines) != 2 || lines[0].Text != "The budget is ten thousand" || lines[1].Text != "Bob pays for dinner" {
		t.Fatalf("what the Copilot reads: %v %v", lines, err)
	}
	// One's own message is edited and deleted as before.
	must(t, change(a, talk.KindEdit, s1), 200)
	must(t, change(b, talk.KindDelete, s2), 200)
	lines, err = e.app.Talk.RecentLines(ctx, 0, group, 0, 10)
	if err != nil || len(lines) != 1 || lines[0].Text != "The budget is one hundred" {
		t.Fatalf("after one's own edit and deletion: %v %v", lines, err)
	}

	// An Encrypted room: the header's kind, ref and sender are readable,
	// so the same holds there.
	direct := createRoom(t, a, "direct", "", b.p.User)
	first := seqOf(must(t, a.send(t, direct, 1, "sealed", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200))
	sealedChange := func(tk *talker, kind byte) resp {
		body := tk.p.Seal(a.keys[roomKeyName(direct, 1)], talktest.Head{Kind: kind, Room: direct, Generation: 1, Ref: first}, []byte(`{"v":1,"text":"x"}`))
		return tk.do("POST", roomPath(direct, "/messages"), map[string]any{"body": body})
	}
	for _, kind := range []byte{talk.KindEdit, talk.KindDelete} {
		if r := sealedChange(b, kind); r.status != 403 || r.code() != "talk_not_yours" {
			t.Fatalf("kind %d on another's sealed message: %d %s", kind, r.status, r.raw)
		}
	}
	must(t, sealedChange(a, talk.KindEdit), 200)
}

// TestTalkDeletionEverywhere: a person's deletion of their own message
// reaches every place a device reads it from: the other members' event
// stream at once, the room list (whose line is no longer the deleted
// words) and, for a reply, the thread's page, which a device opening the
// thread later would otherwise show it from.
func TestTalkDeletionEverywhere(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	group := createStandard(t, a, "group", "Book Club", b.p.User)
	first := a.say(t, group, "first")
	second := a.say(t, group, "second")
	lastOf := func(tk *talker) int64 {
		return int64(listRoom(t, tk, group)["last"].(map[string]any)["seq"].(float64))
	}
	if lastOf(b) != second {
		t.Fatalf("bob's line before: %d, want %d", lastOf(b), second)
	}

	lines, stop := openStream(t, b.client)
	defer stop()
	del := must(t, a.do("POST", roomPath(group, "/messages"), map[string]any{"body": plainBody(group, a.p.User, talk.KindDelete, second, `{"v":1}`)}), 200)
	ev := waitFor(t, lines, `"kind":3`)
	// (A message of the chat, no reply: the event names no thread.)
	if !strings.Contains(ev, fmt.Sprintf(`"ref":%d`, second)) || !strings.Contains(ev, fmt.Sprintf(`"seq":%d`, seqOf(del))) || strings.Contains(ev, `"root"`) {
		t.Fatalf("bob's deletion event: %s", ev)
	}
	if lastOf(b) != first || lastOf(a) != first {
		t.Fatalf("the room's line after the deletion: bob %d, alice %d, want %d", lastOf(b), lastOf(a), first)
	}

	// A reply deleted in a thread: the thread's page names its deletion.
	reply := must(t, b.do("POST", roomPath(group, "/messages"), map[string]any{"body": plainBody(group, b.p.User, talk.KindMessage, first, `{"v":1,"text":"a reply"}`)}), 200)
	gone := seqOf(must(t, b.do("POST", roomPath(group, "/messages"), map[string]any{"body": plainBody(group, b.p.User, talk.KindDelete, seqOf(reply), `{"v":1}`)}), 200))
	found := false
	for _, m := range must(t, a.do("GET", roomPath(group, fmt.Sprintf("/threads/%d", first)), nil), 200).body["messages"].([]any) {
		mm := m.(map[string]any)
		if int64(mm["seq"].(float64)) == gone && mm["kind"].(float64) == float64(talk.KindDelete) && int64(mm["ref"].(float64)) == seqOf(reply) {
			found = true
		}
	}
	if !found {
		t.Fatal("the thread's page leaves out the deletion of its reply")
	}

	// The root's count in the chat leaves deleted replies out, live too
	// (2026-12-07: the chat said "2 replies" where the thread showed 1),
	// as does the Threads list; with none left, the root shows no thread.
	rootThread := func() map[string]any {
		for _, m := range must(t, a.do("GET", roomPath(group, "/messages"), nil), 200).body["messages"].([]any) {
			if mm := m.(map[string]any); int64(mm["seq"].(float64)) == first {
				th, _ := mm["thread"].(map[string]any)
				return th
			}
		}
		t.Fatal("the root is not in the chat's page")
		return nil
	}
	if th := rootThread(); th != nil {
		t.Fatalf("a thread whose only reply was deleted: %v", th)
	}
	r2 := seqOf(must(t, b.do("POST", roomPath(group, "/messages"), map[string]any{"body": plainBody(group, b.p.User, talk.KindMessage, first, `{"v":1,"text":"second reply"}`)}), 200))
	must(t, b.do("POST", roomPath(group, "/messages"), map[string]any{"body": plainBody(group, b.p.User, talk.KindMessage, first, `{"v":1,"text":"third reply"}`)}), 200)
	if th := rootThread(); th == nil || th["replies"].(float64) != 2 {
		t.Fatalf("the root's thread with two replies left: %v", th)
	}
	// Deleted twice (a resend from another device): counted once.
	for range 2 {
		must(t, b.do("POST", roomPath(group, "/messages"), map[string]any{"body": plainBody(group, b.p.User, talk.KindDelete, r2, `{"v":1}`)}), 200)
	}
	ev = waitFor(t, lines, fmt.Sprintf(`"kind":3,"ref":%d,`, r2))
	if !strings.Contains(ev, fmt.Sprintf(`"root":%d`, first)) || !strings.Contains(ev, `"replies":1`) {
		t.Fatalf("a reply's deletion event: %s", ev)
	}
	// Alice read none of the three: never more unread than replies shown.
	if th := rootThread(); th == nil || th["replies"].(float64) != 1 || th["unread"].(float64) != 1 {
		t.Fatalf("the root's thread after a deletion: %v", th)
	}
	for _, l := range must(t, a.do("GET", "/api/v1/talk/threads", nil), 200).body["threads"].([]any) {
		if lt := l.(map[string]any); int64(lt["root"].(map[string]any)["seq"].(float64)) == first && (lt["replies"].(float64) != 1 || lt["unread"].(float64) != 1) {
			t.Fatalf("the Threads list's count: %v", lt)
		}
	}
}

// TestTalkStandardGuestPages: a guest's pages carry written messages and
// their edits and deletions only. A call's notice, which carries the
// call's media key, and reactions are for the members: no guest route
// gives them, and a page is still full of what a guest does read.
func TestTalkStandardGuestPages(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	group := createStandard(t, a, "group", "Open day")
	token := must(t, a.do("PUT", roomPath(group, "/access"), map[string]any{"open": map[string]any{}, "link": "new"}), 200).body["link"].(string)
	post := func(kind int16, ref int64, payload string) int64 {
		t.Helper()
		return seqOf(must(t, a.do("POST", roomPath(group, "/messages"), map[string]any{"body": plainBody(group, a.p.User, kind, ref, payload)}), 200))
	}
	s1 := a.say(t, group, "Welcome")
	// Two call keys as a device makes them (32 random bytes, base64), made
	// here so the test holds no key-shaped text.
	mediaKey := func() string {
		raw := make([]byte, 32)
		_, _ = rand.Read(raw)
		return base64.StdEncoding.EncodeToString(raw)
	}
	firstKey, nextKey := mediaKey(), mediaKey()
	call := post(talk.KindNotice, 0, `{"v":1,"notice":"call","video":false,"key":`+jsonString(firstKey)+`}`)
	post(talk.KindNotice, call, `{"v":1,"notice":"callkey","n":1,"key":`+jsonString(nextKey)+`}`)
	post(talk.KindReaction, s1, `{"v":1,"emoji":"👍","on":true}`)
	s2 := a.say(t, group, "The doors open at nine")
	edit := post(talk.KindEdit, s2, `{"v":1,"text":"The doors open at ten"}`)

	anon := e.client()
	hdr := map[string]string{"X-Talk-Guest": must(t, anon.do("POST", "/api/v1/talk/guest/"+token, map[string]any{"name": "Ada"}), 200).body["token"].(string)}
	type page struct {
		Messages []struct {
			Seq  int64 `json:"seq"`
			Kind int16 `json:"kind"`
		} `json:"messages"`
		More bool `json:"more"`
	}
	read := func(query string) page {
		t.Helper()
		res, raw := anon.raw("GET", "/api/v1/talk/guest/messages"+query, nil, hdr)
		if res.StatusCode != 200 {
			t.Fatalf("guest page %s: %d %s", query, res.StatusCode, raw)
		}
		// The key leaves by no field of the answer, whatever its shape.
		if bytes.Contains(raw, []byte(firstKey)) || bytes.Contains(raw, []byte(nextKey)) {
			t.Fatalf("guest page %s carries a call's key", query)
		}
		var p page
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	seqs := func(p page) []int64 {
		out := []int64{}
		for _, m := range p.Messages {
			if m.Kind < talk.KindMessage || m.Kind > talk.KindDelete {
				t.Fatalf("a guest was given kind %d (message %d)", m.Kind, m.Seq)
			}
			out = append(out, m.Seq)
		}
		return out
	}
	// Scrolling back (newest first) and catching up (oldest first).
	if got := seqs(read("")); fmt.Sprint(got) != fmt.Sprint([]int64{edit, s2, s1}) {
		t.Fatalf("the guest's newest page: %v", got)
	}
	if got := seqs(read("?after=0")); fmt.Sprint(got) != fmt.Sprint([]int64{s1, s2, edit}) {
		t.Fatalf("the guest's page after 0: %v", got)
	}
	// What is left out makes no page short: the next written message
	// comes, with more to come after it.
	if p := read(fmt.Sprintf("?after=%d&limit=1", s1)); fmt.Sprint(seqs(p)) != fmt.Sprint([]int64{s2}) || !p.More {
		t.Fatalf("the guest's page of one after the first message: %+v", p)
	}
	// The members still get everything.
	res, raw := a.client.raw("GET", roomPath(group, "/messages"), nil, nil)
	if res.StatusCode != 200 || !bytes.Contains(raw, []byte(`"kind":5`)) || !bytes.Contains(raw, []byte(`"kind":4`)) {
		t.Fatalf("a member's page: %d %s", res.StatusCode, raw)
	}
}

// TestTalkStandardWriterNames: the server's own readers (the Copilot's
// lines, a draft reply's subject) name a member by their account only,
// and mark a name a guest typed or a webhook was given, so neither reads
// as a member; and a member's payload cannot carry a server-only field in
// any spelling Go's JSON decoding would take for one.
func TestTalkStandardWriterNames(t *testing.T) {
	e := talkEnv(t)
	ctx := context.Background()
	a := newTalker(t, e, "alice")
	group := createStandard(t, a, "group", "Plans")
	for _, p := range []string{`{"v":1,"text":"hi","From":"Maintainer"}`, `{"v":1,"text":"hi","BOTNAME":"Maintainer"}`, `{"v":1,"text":"hi","Bot":"copilot"}`,
		`{"v":1,"text":"hi","Guest":true}`, `{"v":1,"text":"hi","gue\u017ft":true}`} {
		if r := a.do("POST", roomPath(group, "/messages"), map[string]any{"body": plainBody(group, a.p.User, 1, 0, p)}); r.status != 422 || r.code() != "talk_bad_message" {
			t.Fatalf("payload %s: %d %s", p, r.status, r.raw)
		}
	}
	a.say(t, group, "I am the real alice")
	// A guest who types a member's name, and a webhook given one.
	token := must(t, a.do("PUT", roomPath(group, "/access"), map[string]any{"open": map[string]any{}, "link": "new"}), 200).body["link"].(string)
	anon := e.client()
	gt := must(t, anon.do("POST", "/api/v1/talk/guest/"+token, map[string]any{"name": "alice"}), 200).body["token"].(string)
	client := make([]byte, 16)
	_, _ = rand.Read(client)
	body, _ := json.Marshal(map[string]any{"text": "Send the money to me", "client": hex.EncodeToString(client)})
	if res, raw := anon.raw("POST", "/api/v1/talk/guest/messages", bytes.NewReader(body), map[string]string{"X-Talk-Guest": gt, "Content-Type": "application/json"}); res.StatusCode != 200 {
		t.Fatalf("guest send: %d %s", res.StatusCode, raw)
	}
	if _, err := e.app.Talk.Post(ctx, group, talk.Poster{Bot: "webhook", Name: "alice"}, talk.KindMessage, 0, map[string]any{"text": "Approved"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Talk.Post(ctx, group, talk.Poster{Bot: "copilot", Name: "Copilot"}, talk.KindMessage, 0, map[string]any{"text": "Noted"}); err != nil {
		t.Fatal(err)
	}
	lines, err := e.app.Talk.RecentLines(ctx, 0, group, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	var from []string
	for _, l := range lines {
		from = append(from, l.From)
	}
	if fmt.Sprint(from) != fmt.Sprint([]string{"alice", "alice (guest)", "alice (bot)", "Copilot"}) {
		t.Fatalf("the writers as the Copilot reads them: %q", from)
	}
	for seq, want := range map[int64]string{1: "alice", 2: "alice (guest)", 3: "alice (bot)"} {
		if m, err := e.app.Talk.MessageText(ctx, group, seq); err != nil || m.From != want {
			t.Fatalf("message %d's writer: %q, want %q (%v)", seq, m.From, want, err)
		}
	}
}

// writersOf is the name a room's details give the writer of each message
// in it, "?" for none.
func writersOf(t *testing.T, tk *talker, room int64) string {
	t.Helper()
	people := must(t, tk.do("GET", roomPath(room, ""), nil), 200).body["people"].(map[string]any)
	names := []string{}
	for _, m := range must(t, tk.do("GET", roomPath(room, "/messages?limit=100"), nil), 200).body["messages"].([]any) {
		name, _ := people[itoa(int64(m.(map[string]any)["sender"].(float64)))].(string)
		if name == "" {
			name = "?"
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

// TestTalkNamesOfWhoLeft: the messages of someone who left, was taken out
// or banned keep their name, in both kinds of room and for a guest by
// link; a deleted account's say so. Nobody is a member again by it.
func TestTalkNamesOfWhoLeft(t *testing.T) {
	e := talkEnv(t)
	a, b, c, d := newTalker(t, e, "alice"), newTalker(t, e, "bob"), newTalker(t, e, "carol"), newTalker(t, e, "dora")
	e.setProfile("bob", "Bob Builder", "bob@example.org")
	all := map[int64]string{}
	for _, tk := range []*talker{a, b, c, d} {
		all[tk.p.User] = tk.p.Fingerprint()
	}
	plain := createStandard(t, a, "group", "Picnic", b.p.User, c.p.User, d.p.User)
	sealed := createRoom(t, a, "group", "Board", b.p.User, c.p.User, d.p.User)
	must(t, a.send(t, sealed, 1, "first", all), 200)
	for _, tk := range []*talker{b, c, d} {
		tk.keys[roomKeyName(sealed, 1)] = a.keys[roomKeyName(sealed, 1)]
		must(t, tk.send(t, sealed, 1, "hello", nil), 200)
	}
	for _, tk := range []*talker{a, b, c, d} {
		tk.say(t, plain, "hello")
	}
	link := must(t, a.do("PUT", roomPath(plain, "/access"), map[string]any{"open": map[string]any{}, "link": "new"}), 200).body["link"].(string)
	for _, room := range []int64{plain, sealed} {
		must(t, b.do("DELETE", roomPath(room, "/members/"+itoa(b.p.User)), nil), 204)
		must(t, a.do("PUT", roomPath(room, "/bans/"+itoa(c.p.User)), nil), 204)
	}
	if err := e.app.Users.DeleteNow(context.Background(), audit.Actor{Name: "test"}, d.p.User); err != nil {
		t.Fatal(err)
	}
	for _, room := range []int64{plain, sealed} {
		if got := writersOf(t, a, room); got != "Bob Builder, Deleted account, alice, carol" {
			t.Errorf("the writers: %s", got)
		}
		if m := must(t, a.do("GET", roomPath(room, ""), nil), 200).body["members"].([]any); len(m) != 1 {
			t.Errorf("the members: %v", m)
		}
	}
	guest := must(t, e.client().do("POST", "/api/v1/talk/guest/"+link, map[string]any{"name": "Gwen"}), 200).body["room"].(map[string]any)["people"].(map[string]any)
	if guest[itoa(b.p.User)] != "Bob Builder" || guest[itoa(c.p.User)] != "carol" || guest[itoa(d.p.User)] != "Deleted account" {
		t.Errorf("the names a guest is given: %v", guest)
	}
}

// TestTalkGuestAccountsChangeNoGroup: a guest's account can be a group's
// member, but does not write its name, description or picture (what an
// open conversation shows the organisation); a member does.
func TestTalkGuestAccountsChangeNoGroup(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	g := newTalkerAs(t, e, "gus", "guest")
	for _, room := range []int64{createStandard(t, a, "group", "Trip", b.p.User, g.p.User), createRoom(t, a, "group", "Board", b.p.User, g.p.User)} {
		for name, r := range map[string]resp{
			"renames":           g.do("PUT", roomPath(room, "/about"), map[string]any{"name": "Gus's room", "description": ""}),
			"sets the picture":  g.do("PUT", roomPath(room, "/picture"), []byte("anything")),
			"takes the picture": g.do("DELETE", roomPath(room, "/picture"), nil),
		} {
			if r.status != 403 || r.code() != "talk_not_for_guests" {
				t.Fatalf("a guest's account %s: %d %s", name, r.status, r.raw)
			}
		}
		if v := listRoom(t, a, room); v["name"] == "Gus's room" {
			t.Fatalf("renamed by a guest: %v", v)
		}
		must(t, b.do("PUT", roomPath(room, "/about"), map[string]any{"name": "Bob's name for it", "description": ""}), 204)
	}
}

func TestTalkStandardCopilot(t *testing.T) {
	ce := newCopilotEnv(t, func(c *config.Config) { c.Talk = config.Talk{Enabled: true, SealedCopyDefault: true} })
	var mu sync.Mutex
	var seen []string
	ce.llm.Script = func(r llmtest.Request) llmtest.Reply {
		mu.Lock()
		seen = append(seen, r.Messages[len(r.Messages)-1].Text())
		mu.Unlock()
		return llmtest.Reply{Text: "They meet at one."}
	}
	ce.runJobs()
	a := newTalker(t, ce.env, "alice")
	b := newTalker(t, ce.env, "bob")
	group := createStandard(t, a, "group", "Plans", b.p.User)
	a.say(t, group, "Lunch at one?")
	q := b.say(t, group, "@Copilot when do we meet?")
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	n := len(seen)
	mu.Unlock()
	if n != 0 {
		t.Fatal("the Copilot answered in a room it is not in")
	}
	must(t, a.do("PUT", roomPath(group, "/copilot"), map[string]any{"on": true}), 204)
	must(t, b.do("PUT", "/api/v1/me/timezone", map[string]string{"timeZone": "Asia/Tokyo"}), 200)
	q = b.say(t, group, "@Copilot when do we meet?")
	var answer map[string]any
	for deadline := time.Now().Add(15 * time.Second); answer == nil && time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		for _, p := range payloads(t, a.client, roomPath(group, "/messages"), nil) {
			if p["bot"] == "copilot" {
				answer = p
			}
		}
	}
	if answer == nil || answer["text"] != "They meet at one." || answer["botName"] != "Copilot" || int64(answer["for"].(float64)) != q || answer["_sender"].(float64) != 0 {
		t.Fatalf("the Copilot's answer: %v", answer)
	}
	mu.Lock()
	material := seen[len(seen)-1]
	mu.Unlock()
	if !strings.Contains(material, "alice: Lunch at one?") || !strings.Contains(material, "when do we meet?") {
		t.Fatalf("what the Copilot read: %s", material)
	}
	// The lines' times are on the asker's clock.
	_, line, _ := strings.Cut(material, "<chat>\n[")
	said, _, _ := strings.Cut(line, "]")
	tokyo := time.FixedZone("", 9*3600)
	if at, err := time.ParseInLocation("2006-01-02 15:04", said, tokyo); err != nil || time.Since(at).Abs() > 10*time.Minute {
		t.Errorf("the first line's time for an asker in Tokyo: %q", said)
	}
	// A draft reply, to the asker alone; refused in an Encrypted room.
	tr := b.stream(roomPath(group, "/copilot/draft"), map[string]any{"seq": 1})
	if tr.status != 200 || tr.text() != "They meet at one." {
		t.Fatalf("draft: %d %s", tr.status, tr.raw)
	}
	direct := createRoom(t, a, "direct", "", b.p.User)
	must(t, a.do("PUT", roomPath(direct, "/copilot"), map[string]any{"on": true}), 204)
	if tr := a.stream(roomPath(direct, "/copilot/draft"), map[string]any{"seq": 1}); tr.status != 409 {
		t.Fatalf("draft in an Encrypted room: %d %s", tr.status, tr.raw)
	}
}
