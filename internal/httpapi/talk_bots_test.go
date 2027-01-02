package httpapi_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/talk"
	"hearth/internal/talkbots"
)

// Talk's bots through the API (internal/talkbots): webhooks (made by an
// admin or a room's owner, secret addresses, wrong or removed tokens
// answering as not found, limits), outgoing bots (signed deliveries to a
// stand-in bot, its answer posted back, private addresses refused unless
// allowed), slash commands, Encrypted rooms refused everywhere, every
// new route's permissions and the audit log, which never holds a secret.

// botAdmin is a signed-in admin whose password was just confirmed.
func botAdmin(t *testing.T, e *env) *client {
	t.Helper()
	e.user("root", true, "user")
	admin := e.client()
	must(t, admin.signin("root", pw), 200)
	must(t, admin.do("POST", "/api/v1/auth/confirm", map[string]any{"password": pw}), 200)
	return admin
}

// botRoom makes a group of the given kind with the members.
func botRoom(t *testing.T, c *talker, standard bool, members ...int64) int64 {
	t.Helper()
	r := must(t, c.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": "Ops", "members": members, "standard": standard}), 200)
	return int64(r.body["id"].(float64))
}

// botSay writes text into a Standard room as tk (a message in the clear).
func botSay(t *testing.T, tk *talker, room int64, text string) int64 {
	t.Helper()
	client := make([]byte, 16)
	_, _ = rand.Read(client)
	body := talk.PlainMessage(talk.Head{Kind: talk.KindMessage, Room: room, Sender: tk.p.User, Client: client}, []byte(`{"v":1,"text":`+jsonString(text)+`}`))
	r := must(t, tk.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), map[string]any{"body": body}), 200)
	return int64(r.body["seq"].(float64))
}

// botLines is the room's messages the server wrote (sender 0), newest
// first, as their payloads.
func botLines(t *testing.T, c *talker, room int64) []map[string]any {
	t.Helper()
	page := must(t, c.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/messages?limit=100", room), nil), 200).body["messages"].([]any)
	var out []map[string]any
	for _, m := range page {
		m := m.(map[string]any)
		if m["sender"].(float64) != 0 {
			continue
		}
		raw, _ := base64.StdEncoding.DecodeString(m["body"].(string))
		pl, ok := talk.ParsePlain(raw)
		if !ok {
			t.Fatalf("a server's message that is not a Standard one: %x", raw)
		}
		var p map[string]any
		_ = json.Unmarshal(pl.Payload, &p)
		out = append(out, p)
	}
	return out
}

// hookPost posts to a webhook address as an outside server would: no
// cookie, no Origin.
func hookPost(t *testing.T, e *env, path string, body any) int {
	t.Helper()
	b, _ := json.Marshal(body)
	res, err := http.Post(e.base+path, "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// auditCount counts the audit log's lines of an action.
func auditCount(e *env, action string) int64 {
	return e.dbCount(`SELECT count(*) FROM audit_log WHERE action = $1`, action)
}

func TestTalkBotsWebhooks(t *testing.T) {
	e := talkEnv(t)
	admin := botAdmin(t, e)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carol")
	room := botRoom(t, a, true, b.p.User)
	sealed := botRoom(t, a, false, b.p.User)

	// An admin's webhook: the address shown once, never in the list.
	made := must(t, admin.do("POST", "/api/v1/admin/talk/bots", map[string]any{"kind": "webhook", "name": "CI", "room": room, "perMinute": 3}), 200).body
	hook := made["hook"].(string)
	bot := made["bot"].(map[string]any)
	id := int64(bot["id"].(float64))
	if !strings.HasPrefix(hook, "/api/v1/talk/hooks/") || bot["room"].(map[string]any)["name"] != "Ops" {
		t.Fatalf("made: %v", made)
	}
	token := strings.TrimPrefix(hook, "/api/v1/talk/hooks/")
	list := must(t, admin.do("GET", "/api/v1/admin/talk/bots", nil), 200)
	if strings.Contains(string(list.raw), token) || list.body["perMinute"] != float64(talkbots.DefaultPerMinute) {
		t.Fatalf("the list: %s", list.raw)
	}

	// It posts as the hook, or under the name sent.
	if st := hookPost(t, e, hook, map[string]any{"text": "Build **412** passed"}); st != 200 {
		t.Fatalf("post: %d", st)
	}
	if st := hookPost(t, e, hook, map[string]any{"text": "Deployed", "name": "Deployer"}); st != 200 {
		t.Fatalf("post with a name: %d", st)
	}
	lines := botLines(t, b, room)
	if len(lines) != 2 || lines[1]["text"] != "Build **412** passed" || lines[1]["bot"] != "webhook" || lines[1]["botName"] != "CI" ||
		lines[0]["botName"] != "Deployer" {
		t.Fatalf("lines: %v", lines)
	}
	// Its limit a minute: the third post here is one too many.
	if st := hookPost(t, e, hook, map[string]any{"text": "again"}); st != 200 {
		t.Fatalf("third: %d", st)
	}
	if st := hookPost(t, e, hook, map[string]any{"text": "flood"}); st != 429 {
		t.Fatalf("over the limit: %d", st)
	}
	if auditCount(e, "talk.bot_post_failed") != 1 {
		t.Fatal("the refusal is not in the audit log once")
	}
	if st := hookPost(t, e, hook, map[string]any{"text": "flood"}); st != 429 || auditCount(e, "talk.bot_post_failed") != 1 {
		t.Fatalf("a second refusal: %d, audited again", st)
	}

	// Wrong, odd and empty tokens answer as an address that is not there.
	for _, p := range []string{"/api/v1/talk/hooks/" + strings.Repeat("A", 43), "/api/v1/talk/hooks/x", "/api/v1/talk/hooks/" + token + "x"} {
		if st := hookPost(t, e, p, map[string]any{"text": "hi"}); st != 404 {
			t.Fatalf("%s: %d", p, st)
		}
	}
	if st := hookPost(t, e, "/api/v1/talk/hooks/"+token, map[string]any{"text": "   "}); st != 422 {
		t.Fatalf("empty text: %d", st)
	}

	// A new address: the old one stops.
	// A new minute, as far as the limit is concerned.
	kv := e.app.KV
	keys, _ := kv.Do(t.Context(), kv.B().Keys().Pattern("*talkbot:rl:*").Build()).AsStrSlice()
	for _, k := range keys {
		kv.Do(t.Context(), kv.B().Del().Key(k).Build())
	}
	again := must(t, admin.do("POST", fmt.Sprintf("/api/v1/admin/talk/bots/%d/secret", id), nil), 200).body["hook"].(string)
	if st := hookPost(t, e, hook, map[string]any{"text": "old"}); st != 404 {
		t.Fatalf("the old address: %d", st)
	}
	if st := hookPost(t, e, again, map[string]any{"text": "new"}); st != 200 {
		t.Fatalf("the new address: %d", st)
	}
	// Off: as if it were not there; on again, it posts.
	must(t, admin.do("PATCH", fmt.Sprintf("/api/v1/admin/talk/bots/%d", id), map[string]any{"enabled": false}), 200)
	if st := hookPost(t, e, again, map[string]any{"text": "off"}); st != 404 {
		t.Fatalf("off: %d", st)
	}
	must(t, admin.do("PATCH", fmt.Sprintf("/api/v1/admin/talk/bots/%d", id), map[string]any{"enabled": true}), 200)
	if st := hookPost(t, e, again, map[string]any{"text": "on"}); st != 200 {
		t.Fatalf("on again: %d", st)
	}
	// A webhook has no address of its own to change.
	must(t, admin.do("PATCH", fmt.Sprintf("/api/v1/admin/talk/bots/%d", id), map[string]any{"url": "https://example.com/"}), 422)

	// The room's owner makes one from the room; a member cannot, nor
	// can someone outside the room learn of the room's bots.
	own := must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/hooks", room), map[string]any{"name": "Monitor"}), 200).body
	ownID := int64(own["bot"].(map[string]any)["id"].(float64))
	if st := hookPost(t, e, own["hook"].(string), map[string]any{"text": "disk 91%"}); st != 200 {
		t.Fatalf("the owner's hook: %d", st)
	}
	must(t, b.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/hooks", room), map[string]any{"name": "Mine"}), 403)
	must(t, c.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/hooks", room), map[string]any{"name": "Mine"}), 404)
	must(t, c.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/bots", room), nil), 404)
	rb := must(t, b.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/bots", room), nil), 200).body
	if rb["manage"] != false || len(rb["bots"].([]any)) != 2 {
		t.Fatalf("a member's view: %v", rb)
	}
	must(t, b.do("DELETE", fmt.Sprintf("/api/v1/talk/rooms/%d/hooks/%d", room, ownID), nil), 403)
	must(t, a.do("DELETE", fmt.Sprintf("/api/v1/talk/rooms/%d/hooks/%d", sealed, ownID), nil), 404)
	must(t, a.do("DELETE", fmt.Sprintf("/api/v1/talk/rooms/%d/hooks/%d", room, ownID), nil), 204)
	if st := hookPost(t, e, own["hook"].(string), map[string]any{"text": "gone"}); st != 404 {
		t.Fatalf("a deleted hook: %d", st)
	}

	// Encrypted rooms have no bots.
	must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/hooks", sealed), map[string]any{"name": "x"}), 409)
	must(t, a.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/bots", sealed), nil), 409)
	must(t, admin.do("POST", "/api/v1/admin/talk/bots", map[string]any{"kind": "webhook", "name": "x", "room": sealed}), 422)

	// Deleted by the admin: gone, the audit log says so, and no line of
	// it holds a secret.
	must(t, admin.do("DELETE", fmt.Sprintf("/api/v1/admin/talk/bots/%d", id), nil), 204)
	if st := hookPost(t, e, again, map[string]any{"text": "deleted"}); st != 404 {
		t.Fatalf("deleted: %d", st)
	}
	for action, n := range map[string]int64{"talk.bot_created": 2, "talk.bot_changed": 2, "talk.bot_secret_new": 1, "talk.bot_deleted": 2} {
		if got := auditCount(e, action); got != n {
			t.Errorf("%s: %d lines, want %d", action, got, n)
		}
	}
	againToken := strings.TrimPrefix(again, "/api/v1/talk/hooks/")
	if n := e.dbCount(`SELECT count(*) FROM audit_log WHERE details::text LIKE '%' || $1 || '%' OR details::text LIKE '%' || $2 || '%'`, token, againToken); n != 0 {
		t.Fatal("the audit log holds a webhook's token")
	}
}

// TestTalkBotsAdminOnly: every admin route refuses a member.
func TestTalkBotsAdminOnly(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	for _, r := range []struct{ method, path string }{
		{"GET", "/api/v1/admin/talk/bots"}, {"GET", "/api/v1/admin/talk/bot-rooms"}, {"POST", "/api/v1/admin/talk/bots"},
		{"PATCH", "/api/v1/admin/talk/bots/1"}, {"POST", "/api/v1/admin/talk/bots/1/secret"}, {"DELETE", "/api/v1/admin/talk/bots/1"},
	} {
		if st := a.do(r.method, r.path, map[string]any{"kind": "webhook", "name": "x", "room": 1}).status; st != 403 {
			t.Errorf("a member %s %s: %d", r.method, r.path, st)
		}
	}
}

// standinBot is an outgoing bot's server: it checks each delivery's
// signature and answers "pong: <text>".
type standinBot struct {
	srv    *httptest.Server
	mu     sync.Mutex
	secret []byte
	got    []talkbots.Outgoing
	bad    int
}

func newStandinBot(t *testing.T) *standinBot {
	sb := &standinBot{}
	sb.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ts := r.Header.Get("X-Hearth-Timestamp")
		sb.mu.Lock()
		defer sb.mu.Unlock()
		n, _ := strconv.ParseInt(ts, 10, 64)
		if r.Header.Get("X-Hearth-Signature") != talkbots.Sign(sb.secret, ts, body) || time.Since(time.Unix(n, 0)) > 5*time.Minute {
			sb.bad++
			w.WriteHeader(401)
			return
		}
		var o talkbots.Outgoing
		_ = json.Unmarshal(body, &o)
		sb.got = append(sb.got, o)
		_ = json.NewEncoder(w).Encode(map[string]string{"text": "pong: " + o.Text})
	}))
	t.Cleanup(sb.srv.Close)
	return sb
}

func TestTalkBotsOutgoing(t *testing.T) {
	e := talkEnv(t)
	admin := botAdmin(t, e)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	room := botRoom(t, a, true, b.p.User)
	other := botRoom(t, b, true, a.p.User)
	sealed := botRoom(t, a, false, b.p.User)
	sb := newStandinBot(t)

	// The admin sets it up in one room; the address is on this machine,
	// so it needs the private switch. Without it the address is refused.
	must(t, admin.do("POST", "/api/v1/admin/talk/bots", map[string]any{"kind": "outgoing", "name": "Echo", "url": "ftp://example.com/"}), 422)
	must(t, admin.do("POST", "/api/v1/admin/talk/bots", map[string]any{"kind": "outgoing", "name": "Echo", "url": sb.srv.URL, "allowPrivate": true, "rooms": []int64{sealed}}), 422)
	must(t, admin.do("POST", "/api/v1/admin/talk/bots", map[string]any{"kind": "outgoing", "name": "Echo", "url": sb.srv.URL}), 422)
	made := must(t, admin.do("POST", "/api/v1/admin/talk/bots", map[string]any{"kind": "outgoing", "name": "Echo", "url": sb.srv.URL + "/hook",
		"allowPrivate": true, "rooms": []int64{room}}), 200).body
	sb.secret = []byte(made["secret"].(string))
	id := int64(made["bot"].(map[string]any)["id"].(float64))
	if len(sb.secret) != 64 || strings.Contains(string(must(t, admin.do("GET", "/api/v1/admin/talk/bots", nil), 200).raw), string(sb.secret)) {
		t.Fatal("the secret is not shown once, or is listed")
	}

	// The jobs process delivers; the answer comes back into the room.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = e.app.Jobs.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	seq := botSay(t, a, room, "ping")
	botSay(t, a, other, "not for the bot")
	waitLine := func(room int64, text string) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			for _, l := range botLines(t, b, room) {
				if l["text"] == text {
					if l["bot"] != "bot" || l["botName"] != "Echo" {
						t.Fatalf("the answer: %v", l)
					}
					return
				}
			}
		}
		t.Fatalf("no %q in the room", text)
	}
	waitLine(room, "pong: ping")
	sb.mu.Lock()
	if sb.bad != 0 || len(sb.got) != 1 || sb.got[0].Seq != seq || sb.got[0].Room != room || sb.got[0].Sender.ID != a.p.User ||
		sb.got[0].Sender.Name != "alice" || sb.got[0].Bot != id {
		t.Fatalf("the bot got %+v (%d bad)", sb.got, sb.bad)
	}
	sb.mu.Unlock()

	// Owners add only bots that may go in any room.
	must(t, b.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/bots/%d", other, id), nil), 403)
	must(t, admin.do("PATCH", fmt.Sprintf("/api/v1/admin/talk/bots/%d", id), map[string]any{"anyRoom": true}), 200)
	must(t, a.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/bots/%d", other, id), nil), 403)  // not its owner
	must(t, b.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/bots/%d", sealed, id), nil), 403) // a member, not its owner
	must(t, a.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/bots/%d", sealed, id), nil), 409)
	must(t, b.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/bots/%d", other, id), nil), 204)
	botSay(t, a, other, "second")
	waitLine(other, "pong: second")
	// Taken out by the owner: nothing more is sent.
	must(t, b.do("DELETE", fmt.Sprintf("/api/v1/talk/rooms/%d/bots/%d", other, id), nil), 204)
	if auditCount(e, "talk.bot_room_added") != 1 || auditCount(e, "talk.bot_room_removed") != 1 {
		t.Fatal("the owner's changes are not in the audit log")
	}

	// A bot whose address is private without the switch: refused, once,
	// and in the audit log without the address.
	must(t, admin.do("PATCH", fmt.Sprintf("/api/v1/admin/talk/bots/%d", id), map[string]any{"allowPrivate": false}), 422)
	must(t, admin.do("POST", "/api/v1/admin/talk/bots", map[string]any{"kind": "outgoing", "name": "Inside",
		"url": "http://localhost:9/s3cr3t-path", "rooms": []int64{room}}), 200)
	botSay(t, a, room, "to both")
	waitLine(room, "pong: to both")
	for end := time.Now().Add(10 * time.Second); auditCount(e, "talk.bot_post_failed") == 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the refused delivery is not in the audit log")
		}
	}
	if n := e.dbCount(`SELECT count(*) FROM audit_log WHERE details::text LIKE '%s3cr3t%' OR details::text LIKE '%' || $1 || '%'`, string(sb.secret)); n != 0 {
		t.Fatal("the audit log holds an address or a secret")
	}
	if n := e.dbCount(`SELECT count(*) FROM jobs WHERE kind = $1 AND (payload::text LIKE '%ping%' OR last_error LIKE '%s3cr3t%')`, talkbots.DeliverKind); n != 0 {
		t.Fatal("a delivery's job holds the message or the address")
	}

	// One sent later is given to the bot as it goes.
	must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/scheduled", room), map[string]any{
		"body": plainBody(room, a.p.User, 1, 0, text("sent later")), "at": time.Now()}), 200)
	waitLine(room, "pong: sent later")

	// Turned off: nothing is sent.
	must(t, admin.do("PATCH", fmt.Sprintf("/api/v1/admin/talk/bots/%d", id), map[string]any{"enabled": false}), 200)
	sb.mu.Lock()
	before := len(sb.got)
	sb.mu.Unlock()
	botSay(t, a, room, "while off")
	time.Sleep(time.Second)
	sb.mu.Lock()
	if len(sb.got) != before {
		t.Fatal("a bot that is off was sent a message")
	}
	sb.mu.Unlock()
}

func TestTalkCommands(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carol")
	room := botRoom(t, a, true, b.p.User)
	sealed := botRoom(t, a, false, b.p.User)
	cmd := func(tk *talker, room int64, text string, status int) map[string]any {
		t.Helper()
		return must(t, tk.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/commands", room), map[string]any{"text": text, "zone": "Europe/Berlin"}), status).body
	}

	// A poll, posted by the server; the command stays out of the chat.
	said := cmd(b, room, "/poll Lunch? | Pizza | Sushi", 200)
	lines := botLines(t, a, room)
	if said["seq"] == nil || len(lines) != 1 || lines[0]["bot"] != "command" || lines[0]["botName"] != "Poll" || lines[0]["by"] != float64(b.p.User) {
		t.Fatalf("poll: %v %v", said, lines)
	}
	poll := lines[0]["poll"].(map[string]any)
	if poll["question"] != "Lunch?" || len(poll["options"].([]any)) != 2 {
		t.Fatalf("poll: %v", poll)
	}
	if n := e.dbCount(`SELECT count(*) FROM talk_messages WHERE room_id = $1 AND sender_id <> 0`, room); n != 0 {
		t.Fatal("the command was kept as a member's message")
	}
	cmd(b, room, "/poll Lunch?", 422)
	cmd(b, room, "/dance", 422)
	cmd(b, sealed, "/poll Lunch? | A | B", 409)
	cmd(c, room, "/poll Lunch? | A | B", 404)

	// Reminders: one to the room and one to the person, at their time.
	here := cmd(b, room, "/remind here in 5m stand-up", 200)
	me := cmd(b, room, "/remind me in 10 minutes stretch", 200)
	if !strings.HasPrefix(here["said"].(string), "Reminder for this chat set for ") || me["at"] == nil {
		t.Fatalf("said: %v %v", here, me)
	}
	cmd(b, room, "/remind me whenever", 422)
	if n := e.dbCount(`SELECT count(*) FROM jobs WHERE kind = $1 AND state = 'pending'`, talkbots.RemindKind); n != 2 {
		t.Fatalf("%d reminders waiting", n)
	}
	// Due now: the jobs process says them.
	if _, err := e.app.Pool.Exec(t.Context(), `UPDATE jobs SET run_at = now() WHERE kind = $1`, talkbots.RemindKind); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = e.app.Jobs.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		lines := botLines(t, a, room)
		notes := e.dbCount(`SELECT count(*) FROM notifications WHERE user_id = $1 AND subject = 'Reminder: stretch'`, b.p.User)
		if len(lines) == 2 && lines[0]["text"] == "stand-up" && lines[0]["botName"] == "Reminder" && notes == 1 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("reminders not said: %v, %d notifications", lines, notes)
		}
	}

	// A disabled account's reminder goes with it.
	cmd(b, room, "/remind here in 5m too late", 200)
	for _, q := range []string{`UPDATE users SET disabled_at = now() WHERE username = 'bob'`, `UPDATE jobs SET run_at = now() WHERE kind = 'talk.remind' AND state = 'pending'`} {
		if _, err := e.app.Pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	for end := time.Now().Add(10 * time.Second); e.dbCount(`SELECT count(*) FROM jobs WHERE kind = 'talk.remind' AND state IN ('pending', 'running')`) > 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the last reminder's job did not end")
		}
	}
	if lines := botLines(t, a, room); len(lines) != 2 {
		t.Fatalf("a disabled account's reminder was said: %v", lines)
	}
}
