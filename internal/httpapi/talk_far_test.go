package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/talk"
)

// Talk between servers (internal/talk far.go, servers.go), with two whole
// Hearths that reach each other over http.

// farRoom is a chat in the person's list, by its number; 0: the only one.
func farRoom(t *testing.T, c *client, id int64) map[string]any {
	t.Helper()
	rooms := must(t, c.do("GET", "/api/v1/talk/rooms", nil), 200).body["rooms"].([]any)
	for _, r := range rooms {
		if m := r.(map[string]any); id == 0 && len(rooms) == 1 || int64(m["id"].(float64)) == id {
			return m
		}
	}
	return nil
}

func peerOf(room map[string]any) map[string]any { p, _ := room["peer"].(map[string]any); return p }

// startFar starts a chat with an address.
func startFar(t *testing.T, c *client, address string) int64 {
	t.Helper()
	return int64(must(t, c.do("POST", "/api/v1/talk/far", map[string]any{"address": address}), 200).body["id"].(float64))
}

// asking is who asks the person to chat: their ids, by address.
func asking(t *testing.T, c *client) map[string]int64 {
	t.Helper()
	out := map[string]int64{}
	for _, a := range must(t, c.do("GET", "/api/v1/talk/rooms", nil), 200).body["asking"].([]any) {
		m := a.(map[string]any)
		out[m["address"].(string)] = int64(m["id"].(float64))
	}
	return out
}

func acceptFar(t *testing.T, c *client, address string) int64 {
	t.Helper()
	id := asking(t, c)[address]
	return int64(must(t, c.do("POST", "/api/v1/talk/far/"+itoa(id)+"/accept", nil), 200).body["id"].(float64))
}

// soon waits for something another server is told in the background.
func soon(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not within 20 seconds: %s", what)
		}
	}
}

// chatOf is a whole chat as its reader has it, each message with the
// writer's address, for comparing two servers' copies.
func chatOf(t *testing.T, e *env, room int64) string {
	t.Helper()
	rows, err := e.app.Pool.Query(context.Background(), `SELECT m.seq, m.num, m.kind, m.ref, m.body, m.created_at, coalesce(u.username, '')
		FROM talk_messages m LEFT JOIN users u ON u.id = m.sender_id WHERE m.room_id = $1 ORDER BY m.seq`, room)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out strings.Builder
	for rows.Next() {
		var seq, num, ref int64
		var kind int16
		var body []byte
		var at time.Time
		var from string
		if err := rows.Scan(&seq, &num, &kind, &ref, &body, &at, &from); err != nil {
			t.Fatal(err)
		}
		pl, ok := talk.ParsePlain(body)
		if !ok || pl.Head.Room != room {
			t.Fatalf("message %d is not one of chat %d", seq, room)
		}
		from, _, _ = strings.Cut(strings.TrimPrefix(from, "@"), "@")
		fmt.Fprintf(&out, "%d %d %d %d %s %s %s\n", seq, num, kind, ref, from, at.UTC().Format(time.RFC3339Nano), pl.Payload)
	}
	return out.String()
}

// same waits until both copies of a chat are the same, and gives it.
func same(t *testing.T, a *env, roomA int64, b *env, roomB int64) string {
	t.Helper()
	var one, two string
	defer func() {
		if one != two {
			t.Logf("one copy:\n%s\nthe other:\n%s", one, two)
		}
	}()
	soon(t, "two copies of a chat are the same", func() bool {
		one, two = chatOf(t, a, roomA), chatOf(t, b, roomB)
		return one == two
	})
	return one
}

// stop takes a server off the network, as one that is being restarted;
// the function given back starts it again at the same address.
func (e *env) stop(t *testing.T) (start func()) {
	t.Helper()
	at := e.srv.Listener.Addr().String()
	h := e.srv.Config.Handler
	e.srv.CloseClientConnections()
	e.srv.Close()
	return func() {
		t.Helper()
		var l net.Listener
		soon(t, "the address is free again", func() (ok bool) { var err error; l, err = net.Listen("tcp", at); return err == nil })
		srv := httptest.NewUnstartedServer(h)
		_ = srv.Listener.Close()
		srv.Listener = l
		srv.Start()
		e.srv = srv
		t.Cleanup(srv.Close)
	}
}

// post is a message to a Standard room, sent (again) as the device made it.
func (tk *talker) post(room int64, body []byte) resp {
	return tk.do("POST", roomPath(room, "/messages"), map[string]any{"body": body})
}

func text(s string) string { return `{"v":1,"text":` + jsonString(s) + `}` }

// TestTalkBetweenServers: a chat with somebody of another server, asked
// for, accepted, written in from both sides, the same on both, through a
// time when either server is away.
func TestTalkBetweenServers(t *testing.T) {
	ctx := context.Background()
	here, there, _ := twoServers(t, talkOn)
	dan, ana := newTalker(t, here, "dan"), newTalker(t, there, "ana")
	there.setProfile("ana", "Ana Sousa", "ana@example.org")
	here.setProfile("dan", "Dan Reyes", "dan@example.org")
	anaAt, danAt := "ana@"+there.base, "dan@"+here.base

	// Who cannot be asked.
	for address, want := range map[string]int{"bo": 422, "boss@" + here.base: 422, "ana@http://localhost:1": 409} {
		if r := dan.do("POST", "/api/v1/talk/far", map[string]any{"address": address}); r.status != want {
			t.Errorf("a chat with %s: %d %s", address, r.status, r.raw)
		}
	}
	if farRoom(t, dan.client, 0) != nil {
		t.Fatal("a chat that could not be offered is there")
	}

	// Asked for: here already, and written in before the answer.
	at := startFar(t, dan.client, strings.ToUpper(anaAt[:3])+anaAt[3:])
	if again := startFar(t, dan.client, "@"+anaAt); again != at {
		t.Fatalf("started twice: %d and %d", at, again)
	}
	v := farRoom(t, dan.client, at)
	if p := peerOf(v); v["far"] != true || v["standard"] != true || !strings.EqualFold(p["address"].(string), anaAt) || p["state"] != "asked" {
		t.Fatalf("the chat asked for: %v", v)
	}
	dan.say(t, at, "Are you coming on Thursday?")
	if got := asking(t, ana.client); len(got) != 1 || got[danAt] == 0 {
		t.Fatalf("who asks: %v", got)
	}
	bell := func() int {
		return strings.Count(string(must(t, ana.do("GET", "/api/v1/notifications", nil), 200).raw), "Dan Reyes ("+danAt+") wants to chat")
	}
	if bell() != 1 {
		t.Fatalf("%d notices of one question", bell())
	}
	if farRoom(t, ana.client, 0) != nil {
		t.Fatal("a chat not accepted is in the list")
	}

	// Accepted: with what was written, the names, and nothing pending.
	in := acceptFar(t, ana.client, danAt)
	same(t, here, at, there, in)
	soon(t, "the question is unread", func() bool { return farRoom(t, ana.client, in)["unread"] == 1.0 })
	if p := peerOf(farRoom(t, ana.client, in)); p["displayName"] != "Dan Reyes" || p["address"] != danAt || p["state"] != nil {
		t.Fatalf("Dan at Ana's: %v", p)
	}
	if p := peerOf(farRoom(t, dan.client, at)); p["displayName"] != "Ana Sousa" || p["state"] != nil {
		t.Fatalf("Ana at Dan's: %v", p)
	}
	if len(asking(t, ana.client)) != 0 {
		t.Fatal("still asking")
	}

	// Written from both sides: replies, threads, reactions, edits, deletions.
	second := ana.say(t, in, "Yes, by train")
	if second != 2 {
		t.Fatalf("the second message is number %d", second)
	}
	send := func(tk *talker, room int64, kind int16, ref int64, payload string) int64 {
		t.Helper()
		return int64(must(t, tk.post(room, plainBody(room, tk.p.User, kind, ref, payload)), 200).body["seq"].(float64))
	}
	send(dan, at, talk.KindReaction, second, `{"v":1,"emoji":"👍","on":true}`)
	send(ana, in, talk.KindMessage, 1, text("In a thread <b>&</b>"))
	send(dan, at, talk.KindMessage, 1, text("And its answer"))
	send(ana, in, talk.KindEdit, second, text("Yes, by the early train"))
	wrong := send(ana, in, talk.KindMessage, 0, text("Wrong chat"))
	send(ana, in, talk.KindDelete, wrong, `{"v":1}`)
	if got := same(t, here, at, there, in); strings.Count(got, "\n") != 8 {
		t.Fatalf("the chat:\n%s", got)
	}
	if r := dan.post(at, plainBody(at, dan.p.User, talk.KindEdit, second, text("No"))); r.status != 403 {
		t.Errorf("another's message edited here: %d", r.status)
	}
	if r := ana.post(in, plainBody(in, ana.p.User, talk.KindDelete, 1, `{"v":1}`)); r.status != 403 || r.code() != "talk_not_yours" {
		t.Errorf("another's message deleted there: %d %s", r.status, r.raw)
	}
	for _, tk := range []struct {
		*talker
		room int64
	}{{dan, at}, {ana, in}} {
		got := must(t, tk.do("GET", "/api/v1/talk/search?q=early", nil), 200)
		if !strings.Contains(string(got.raw), "early") {
			t.Errorf("not found by its words: %s", got.raw)
		}
		th := must(t, tk.do("GET", roomPath(tk.room, "/threads/1"), nil), 200).body
		if th["replies"] != 2.0 || th["in"] != true {
			t.Errorf("the thread: %v", th)
		}
	}

	// Read there, seen here; and the other way round.
	must(t, ana.do("PUT", roomPath(in, "/read"), map[string]any{"seq": 8}), 200)
	must(t, dan.do("PUT", roomPath(at, "/read"), map[string]any{"seq": 8}), 200)
	soon(t, "both read points", func() bool {
		return farRoom(t, dan.client, at)["peerRead"] == 8.0 && farRoom(t, ana.client, in)["peerRead"] == 8.0
	})
	must(t, ana.do("POST", roomPath(in, "/typing"), nil), 204)

	// What works between people of one server only.
	for what, r := range map[string]resp{
		"a file":            dan.do("POST", roomPath(at, "/attachments"), []byte("x")),
		"a pin":             dan.do("PUT", roomPath(at, "/pins/1"), nil),
		"a call":            dan.do("POST", roomPath(at, "/calls"), map[string]any{"seq": 1}),
		"the Copilot":       dan.do("PUT", roomPath(at, "/copilot"), map[string]any{"on": true}),
		"a card":            dan.post(at, plainBody(at, dan.p.User, 1, 0, `{"v":1,"card":{"kind":"file","title":"Report.txt"}}`)),
		"a card from there": ana.post(in, plainBody(in, ana.p.User, 1, 0, `{"v":1,"card":{"kind":"file","title":"Report.txt"}}`)),
		"a call's notice":   ana.post(in, plainBody(in, ana.p.User, talk.KindNotice, 0, `{"v":1,"notice":"call"}`)),
	} {
		if r.status != 409 || r.code() != "talk_only_here" {
			t.Errorf("%s: %d %s", what, r.status, r.raw)
		}
	}

	// The other server away: what is written here waits, and arrives.
	start := there.stop(t)
	dan.say(t, at, "Written while you were away")
	dan.say(t, at, "And another")
	start()
	soon(t, "it arrives", func() bool {
		if _, err := here.app.Pool.Exec(ctx, "UPDATE talk_followers SET next_at = now()"); err != nil {
			t.Fatal(err)
		}
		if err := here.app.Talk.FarSweep(ctx); err != nil {
			t.Fatal(err)
		}
		return strings.Contains(chatOf(t, there, in), "And another")
	})

	// The chat's own server away: read as ever, written not at all, sent
	// again once.
	start = here.stop(t)
	before := chatOf(t, there, in)
	body := plainBody(in, ana.p.User, 1, 0, text("Which platform?"))
	if r := ana.post(in, body); r.status != 409 || r.code() != "talk_server_away" {
		t.Fatalf("sent to a server that is away: %d %s", r.status, r.raw)
	}
	later := plainBody(in, ana.p.User, 1, 0, text("Sent later"))
	must(t, ana.do("POST", roomPath(in, "/scheduled"), map[string]any{"body": later, "at": time.Now()}), 200)
	if n, err := there.app.Talk.ReleaseDue(ctx); n != 0 || err != nil {
		t.Fatalf("released to a server that is away: %d %v", n, err)
	}
	if chatOf(t, there, in) != before {
		t.Fatal("something was kept that was not sent")
	}
	if got := payloads(t, ana.client, roomPath(in, "/messages"), nil); len(got) == 0 {
		t.Fatal("the chat cannot be read while its server is away")
	}
	start()
	first := must(t, ana.post(in, body), 200).body
	again := must(t, ana.post(in, body), 200).body
	if first["seq"] != again["seq"] || again["again"] != true {
		t.Fatalf("sent twice: %v and %v", first, again)
	}
	if n, err := there.app.Talk.ReleaseDue(ctx); n != 1 || err != nil {
		t.Fatalf("released: %d %v", n, err)
	}
	got := same(t, here, at, there, in)
	for _, words := range []string{"Which platform?", "Sent later"} {
		if strings.Count(got, words) != 1 {
			t.Errorf("%q is there %d times", words, strings.Count(got, words))
		}
	}

	// Another server's word counts for its own people and chats only.
	for path, body := range map[string]any{
		"/talk/say":    map[string]any{"room": at + 1000, "from": anaAt},
		"/talk/update": map[string]any{"server": there.base, "room": in},
	} {
		if status, raw, err := there.app.OCM.Post(ctx, here.base, path, body); err != nil || status != 404 {
			t.Errorf("%s about a chat that is not theirs: %d %s %v", path, status, raw, err)
		}
	}
	for path, body := range map[string]any{
		"/talk/say":    map[string]any{"room": at, "from": "ana@" + here.base},
		"/talk/update": map[string]any{"server": here.base, "room": at},
	} {
		if status, raw, err := there.app.OCM.Post(ctx, here.base, path, body); err != nil || status != 401 {
			t.Errorf("%s in another server's name: %d %s %v", path, status, raw, err)
		}
		if r := e0(here).do("POST", "/ocm"+path, body); r.status != 401 {
			t.Errorf("%s unsigned: %d", path, r.status)
		}
	}

	// Deleted by Ana for herself: gone at hers, there at his, and it goes on.
	must(t, ana.do("DELETE", roomPath(in, "?for=me"), nil), 204)
	send(dan, at, talk.KindReaction, second, `{"v":1,"emoji":"🎉","on":true}`)
	last := dan.say(t, at, "Still there?")
	soon(t, "a chat deleted for oneself goes on", func() bool { return strings.Contains(chatOf(t, there, in), "Still there?") })
	if got := payloads(t, ana.client, roomPath(in, "/messages"), nil); len(got) != 1 || got[last] == nil {
		t.Errorf("a chat deleted for oneself: %v", got)
	}
	if !strings.Contains(chatOf(t, here, at), "Which platform?") {
		t.Error("deleted for the other person too")
	}
}

// e0 is nobody: a caller from outside.
func e0(e *env) *client { c := e.client(); c.origin = ""; return c }

// TestTalkFarAnswers: declined, started by both at once, kept off by a
// policy, and an address given to somebody else.
func TestTalkFarAnswers(t *testing.T) {
	ctx := context.Background()
	here, there, admins := twoServers(t, talkOn)
	dan, ana := newTalker(t, here, "dan"), newTalker(t, there, "ana")
	anaAt, danAt := "ana@"+there.base, "dan@"+here.base

	// Nobody there is told, and who asks hears nothing of it.
	startFar(t, dan.client, "nobody@"+there.base)

	// Declined: said to the one who asked; asked again, nothing comes up.
	at := startFar(t, dan.client, anaAt)
	dan.say(t, at, "Hello")
	must(t, ana.do("POST", "/api/v1/talk/far/"+itoa(asking(t, ana.client)[danAt])+"/decline", nil), 204)
	soon(t, "declined", func() bool { return peerOf(farRoom(t, dan.client, at))["state"] == "refused" })
	if r := dan.post(at, plainBody(at, dan.p.User, 1, 0, text("Hello?"))); r.status != 403 || r.code() != "talk_declined" {
		t.Errorf("written to somebody who declined: %d %s", r.status, r.raw)
	}
	startFar(t, dan.client, anaAt)
	if len(asking(t, ana.client)) != 0 {
		t.Error("asked again after a no")
	}
	// Ana starts it herself: the same chat, with what he wrote.
	in := startFar(t, ana.client, danAt)
	if got := same(t, here, at, there, in); !strings.Contains(got, "Hello") {
		t.Errorf("the chat: %s", got)
	}
	ana.say(t, in, "Now I have time")
	same(t, here, at, there, in)

	// Both at once, each with a first message: one chat, both messages.
	for i := range 6 {
		a, b := newTalker(t, here, fmt.Sprintf("a%d", i)), newTalker(t, there, fmt.Sprintf("b%d", i))
		names := []string{fmt.Sprintf("a%d@%s", i, here.base), fmt.Sprintf("b%d@%s", i, there.base)}
		var rooms [2]int64
		var wg sync.WaitGroup
		for j, tk := range []*talker{a, b} {
			wg.Go(func() {
				r := tk.do("POST", "/api/v1/talk/far", map[string]any{"address": names[1-j]})
				if r.status != 200 {
					t.Errorf("started by both: %d %s", r.status, r.raw)
					return
				}
				rooms[j] = int64(r.body["id"].(float64))
				tk.post(rooms[j], plainBody(rooms[j], tk.p.User, 1, 0, text(fmt.Sprintf("from %d", j))))
			})
		}
		wg.Wait()
		soon(t, "one chat of two", func() bool {
			ra, rb := farRoom(t, a.client, 0), farRoom(t, b.client, 0)
			return ra != nil && rb != nil && peerOf(ra)["state"] == nil && peerOf(rb)["state"] == nil
		})
		ra, rb := int64(farRoom(t, a.client, 0)["id"].(float64)), int64(farRoom(t, b.client, 0)["id"].(float64))
		a.say(t, ra, "after a")
		b.say(t, rb, "after b")
		if got := same(t, here, ra, there, rb); strings.Count(got, "after") != 2 {
			t.Errorf("both at once: %s", got)
		}
		if len(asking(t, a.client))+len(asking(t, b.client)) != 0 {
			t.Error("somebody still asks")
		}
	}

	// A policy that keeps Ana from other servers: nothing goes out or comes in.
	ward := groupID(t, there, "Ward")
	set := func(groups ...int64) {
		t.Helper()
		if err := there.app.Users.SetGroups(ctx, audit.Actor{Name: "test"}, ana.p.User, groups); err != nil {
			t.Fatal(err)
		}
	}
	setPolicy(t, admins[1], ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "noFederation": true})
	set(ward)
	if r := ana.post(in, plainBody(in, ana.p.User, 1, 0, text("Secret"))); r.status != 403 || r.code() != "federation_off" {
		t.Errorf("sent against the policy: %d %s", r.status, r.raw)
	}
	if r := ana.do("POST", "/api/v1/talk/far", map[string]any{"address": danAt}); r.status != 403 {
		t.Errorf("started against the policy: %d", r.status)
	}
	dan.say(t, at, "Kept until you may")
	time.Sleep(300 * time.Millisecond)
	if strings.Contains(chatOf(t, there, in), "Kept until") {
		t.Error("taken in against the policy")
	}
	set()
	soon(t, "it comes once the policy allows it", func() bool {
		if _, err := here.app.Pool.Exec(ctx, "UPDATE talk_followers SET next_at = now()"); err != nil {
			t.Fatal(err)
		}
		_ = here.app.Talk.FarSweep(ctx)
		return strings.Contains(chatOf(t, there, in), "Kept until")
	})

	// Ana's account is deleted, and the name given to somebody else: they
	// are a stranger, and see nothing of her chat.
	must(t, admins[1].do("DELETE", "/api/v1/admin/users/"+itoa(ana.p.User), nil), 204)
	var left int
	if err := there.app.Pool.QueryRow(ctx, "SELECT count(*) FROM talk_rooms WHERE id = $1", in).Scan(&left); err != nil || left != 0 {
		t.Errorf("a deleted person's chat with another server is kept: %d %v", left, err)
	}
	other := newTalker(t, there, "ana")
	startFar(t, other.client, danAt)
	if got := asking(t, dan.client); got[anaAt] == 0 {
		t.Fatalf("somebody new at an old address: %v", got)
	}
	fresh := acceptFar(t, dan.client, anaAt)
	if fresh == at {
		t.Fatal("somebody new has the old chat")
	}
	if got := chatOf(t, here, fresh); got != "" {
		t.Errorf("somebody new sees: %s", got)
	}
	if v := farRoom(t, dan.client, at); peerOf(v)["state"] != "refused" || strings.EqualFold(peerOf(v)["address"].(string), anaAt) {
		t.Errorf("the old chat: %v", v)
	}
	if !strings.Contains(chatOf(t, here, at), "Now I have time") {
		t.Error("the old chat lost its words")
	}

	// Nobody of another server is anybody outside Talk.
	raw, _ := json.Marshal(must(t, admins[0].do("GET", "/api/v1/admin/users", nil), 200).body)
	if strings.Contains(string(raw), there.base) || !slices.Contains([]bool{strings.Contains(string(raw), "dan")}, true) {
		t.Error("the accounts list names somebody of another server")
	}
}
