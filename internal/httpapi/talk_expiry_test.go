package httpapi_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db/store"
	"hearth/internal/talk"
	"hearth/internal/talk/talktest"
)

// Messages that expire (internal/talk expiry.go; docs/decisions.md).

// expiry sets how long a chat's messages stay.
func (tk *talker) expiry(room int64, seconds int) resp {
	return tk.do("PUT", roomPath(room, "/expiry"), map[string]any{"seconds": seconds})
}

// upload puts a small sealed file into a chat and gives its id.
func (tk *talker) upload(t *testing.T, room int64) int64 {
	t.Helper()
	res, raw := tk.raw("POST", roomPath(room, "/attachments"), bytes.NewReader(sealed(t, []byte("a file"))), map[string]string{"Content-Type": "application/octet-stream"})
	if res.StatusCode != 200 {
		t.Fatalf("upload: %d %s", res.StatusCode, raw)
	}
	var id int64
	if _, err := fmt.Sscanf(string(raw[bytes.Index(raw, []byte(`"id":`)):]), `"id":%d`, &id); err != nil {
		t.Fatal(err)
	}
	return id
}

// moveOn moves a chat's clock on: what expires within d is due now.
func moveOn(t *testing.T, e *env, d time.Duration) {
	t.Helper()
	for _, table := range []string{"talk_messages", "talk_attachments"} {
		if _, err := e.app.Pool.Exec(t.Context(), `UPDATE `+table+` SET expires_at = expires_at - make_interval(secs => $1) WHERE expires_at IS NOT NULL`, d.Seconds()); err != nil {
			t.Fatal(err)
		}
	}
}

func expireNow(t *testing.T, e *env) int {
	t.Helper()
	n, err := e.app.Talk.Expire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestTalkExpiry: in a chat of either kind, what is sent after the setting
// goes by itself with all that hangs on it, for everyone, on a device that
// listens and on one that was away; what was there before stays.
func TestTalkExpiry(t *testing.T) {
	for _, standard := range []bool{false, true} {
		t.Run(map[bool]string{false: "Encrypted", true: "Standard"}[standard], func(t *testing.T) {
			e := talkEnv(t)
			a, b, c := newTalker(t, e, "alice"), newTalker(t, e, "bob"), newTalker(t, e, "carol")
			room := makeRoom(t, a, "direct", "", standard, []int64{b.p.User})
			var files []int64
			write := func(tk *talker, kind int16, ref int64, payload string) resp {
				t.Helper()
				body := plainBody(room, tk.p.User, kind, ref, payload)
				if !standard {
					body = tk.p.Seal(tk.keys[roomKeyName(room, 1)], talktest.Head{Kind: byte(kind), Room: room, Generation: 1, Ref: ref}, []byte(payload))
				}
				m := map[string]any{"body": body}
				if files != nil {
					m["files"], m["media"] = files, "file"
				}
				return tk.do("POST", roomPath(room, "/messages"), m)
			}
			said := func(tk *talker, kind int16, ref int64, payload string) int64 {
				t.Helper()
				return pnum(must(t, write(tk, kind, ref, payload), 200).body["seq"])
			}
			if standard {
				a.say(t, room, "kept") // 1
			} else {
				must(t, a.send(t, room, 1, "kept", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
				b.keys[roomKeyName(room, 1)] = a.keys[roomKeyName(room, 1)]
			}
			keptFile := a.upload(t, room)
			files = []int64{keptFile}
			said(a, 1, 0, text("kept, with a file")) // 2
			files = nil

			// Either person of a direct chat, nobody else, only the times offered.
			must(t, c.expiry(room, 3600), 404)
			must(t, b.expiry(room, 60), 422)
			lines, stop := openStream(t, b.client)
			defer stop()
			must(t, b.expiry(room, 3600), 204)
			waitFor(t, lines, `"t":"room"`)
			for _, tk := range []*talker{a, b} {
				if r := listRoom(t, tk, room); pnum(r["expire"]) != 3600 {
					t.Fatalf("the list: %v", r)
				}
			}

			gone, loose := a.upload(t, room), a.upload(t, room) // loose: an app that names no file
			files = []int64{gone}
			root := said(a, 1, 0, text("the heron stands")) // 3
			files = nil
			said(a, 2, root, text("the heron flies"))              // 4
			said(b, 4, root, `{"v":1,"emoji":"👍","on":true}`)      // 5
			reply := said(b, 1, root, text("where"))               // 6
			said(a, 5, 0, `{"v":1,"notice":"expiry","seconds":0}`) // 7
			short := said(a, 1, 0, text("another heron"))          // 8, Bob has not read it
			must(t, a.expiry(room, 86400), 204)
			long := said(a, 1, 0, text("stays a day")) // 9
			// A reply goes no later than what it answers.
			reply2 := said(a, 1, root, text("over there")) // 10
			must(t, b.expiry(room, 0), 204)
			never := said(a, 1, 0, text("for good")) // 11
			must(t, a.do("PUT", roomPath(room, fmt.Sprintf("/pins/%d", root)), nil), 204)
			// Alice removed the reply for herself: it counts once for her.
			must(t, a.remove(room, reply), 200)
			if n := expireNow(t, e); n != 0 {
				t.Fatalf("%d went before their time", n)
			}
			if r := listRoom(t, b, room); r["unread"].(float64) != 3 || r["pinned"] != true {
				t.Fatalf("before: %v", r)
			}

			moveOn(t, e, 61*time.Minute)
			if n := expireNow(t, e); n != 4 {
				t.Fatalf("%d went, want 4", n)
			}
			// The listening device: the message, and the replies by thread.
			waitFor(t, lines, fmt.Sprintf(`"seqs":[%d,%d]`, root, short))
			waitFor(t, lines, fmt.Sprintf(`"seqs":[%d,%d]`, reply, reply2))
			// The device that was away: the count, then the set.
			for _, tk := range []*talker{a, b} {
				r := listRoom(t, tk, room)
				if pnum(r["removed"]) != 4 || r["pinned"] == true || r["threadUnread"].(float64) != 0 || pnum(r["last"].(map[string]any)["seq"]) != never {
					t.Fatalf("after: %v", r)
				}
				// Of the messages replies quote: these are gone, the others not.
				of := must(t, tk.do("GET", roomPath(room, fmt.Sprintf("/removed?of=1,%d,%d,%d", root, short, never)), nil), 200).body["seqs"].([]any)
				if len(of) != 2 || pnum(of[0]) != root || pnum(of[1]) != short {
					t.Fatalf("gone of those asked: %v", of)
				}
				if got := removedOf(t, tk, room); !slices.Equal(got, []int64{root, reply, short, reply2}) {
					t.Fatalf("the set: %v", got)
				}
				for _, q := range []string{"", "?after=0"} {
					got := seqs(t, tk, room, q)
					slices.Sort(got)
					if !slices.Equal(got, []int64{1, 2, 7, long, never}) {
						t.Fatalf("read: %v (%s)", got, q)
					}
				}
				must(t, tk.do("GET", roomPath(room, fmt.Sprintf("/threads/%d", root)), nil), 404)
				if n := len(must(t, tk.do("GET", roomPath(room, "/pins"), nil), 200).body["pins"].([]any)); n != 0 {
					t.Fatalf("%d pins", n)
				}
				if n := len(must(t, tk.do("GET", roomPath(room, "/media?kind=file"), nil), 200).body["messages"].([]any)); n != 1 {
					t.Fatalf("%d files listed", n)
				}
			}
			if r := listRoom(t, b, room); r["unread"].(float64) != 2 {
				t.Fatalf("Bob's unread: %v", r["unread"])
			}
			if n, err := store.New(e.app.Pool).TalkUnreadTotal(t.Context(), store.TalkUnreadTotalParams{UserID: b.p.User, Between: true}); err != nil || n != 2 {
				t.Fatalf("the phone's badge: %d (%v)", n, err)
			}
			// Nothing of them is left on the server.
			if n := count(t, e, `SELECT count(*) FROM talk_messages WHERE room_id = $1 AND (seq IN (4, 5) OR (seq = ANY($2) AND (length(body) > 0 OR words IS NOT NULL)))`, room, []int64{root, reply, short, reply2}); n != 0 {
				t.Fatalf("%d rows left", n)
			}
			if standard {
				if got := must(t, b.do("GET", "/api/v1/talk/search?q=heron", nil), 200).body["found"].([]any); len(got) != 0 {
					t.Fatalf("found: %v", got)
				}
			}
			file := func(id int64) int {
				res, _ := b.raw("GET", roomPath(room, fmt.Sprintf("/attachments/%d", id)), nil, nil)
				return res.StatusCode
			}
			if file(gone) != 404 || file(keptFile) != 200 || file(loose) != 200 {
				t.Fatalf("files: %d %d %d", file(gone), file(keptFile), file(loose))
			}
			// Nothing more can be said of them.
			for _, kind := range []int16{1, 2, 3, 4} {
				if r := write(a, kind, root, text("late")); r.status != 404 {
					t.Fatalf("kind %d about an expired message: %d %s", kind, r.status, r.raw)
				}
			}
			// Read to the end, nothing is unread.
			must(t, b.do("PUT", roomPath(room, "/read"), map[string]any{"seq": never}), 200)
			if r := listRoom(t, b, room); r["unread"].(float64) != 0 {
				t.Fatalf("read: %v", r["unread"])
			}

			moveOn(t, e, 24*time.Hour)
			if n := expireNow(t, e); n != 1 || file(loose) != 404 || file(keptFile) != 200 {
				t.Fatalf("a day later: %d went, files %d %d", n, file(loose), file(keptFile))
			}
			// Deleted by both, nothing is left to tell of.
			must(t, a.do("DELETE", roomPath(room, "?for=me"), nil), 204)
			must(t, b.do("DELETE", roomPath(room, "?for=me"), nil), 204)
			if n := count(t, e, `SELECT (SELECT count(*) FROM talk_messages WHERE room_id = $1) + (SELECT expired FROM talk_rooms WHERE id = $1)`, room); n != 0 {
				t.Fatalf("%d left", n)
			}
		})
	}
}

// TestTalkExpiryGroup: a group's owner alone sets it; a message to send
// later starts its time when it is sent; what somebody under a legal hold
// wrote stays until they are released; more than one batch goes at once.
func TestTalkExpiryGroup(t *testing.T) {
	e := talkEnv(t)
	a, b := newTalker(t, e, "alice"), newTalker(t, e, "bob")
	room := createStandard(t, a, "group", "Plans", b.p.User)
	must(t, b.expiry(room, 3600), 403)
	must(t, a.expiry(room, 3600), 204)

	at := time.Now().Add(3 * time.Hour)
	r := must(t, a.do("POST", roomPath(room, "/scheduled"), map[string]any{"body": plainBody(room, a.p.User, 1, 0, text("in the evening")), "at": at}), 200)
	id := pnum(r.body["id"])
	if n := count(t, e, `SELECT count(*) FROM talk_messages WHERE room_id = $1`, room); n != 0 {
		t.Fatalf("%d messages before its time", n)
	}
	must(t, a.do("POST", roomPath(room, fmt.Sprintf("/scheduled/%d/send", id)), nil), 200)
	if n := count(t, e, `SELECT count(*) FROM talk_messages WHERE room_id = $1 AND expires_at = created_at + interval '1 hour'`, room); n != 1 {
		t.Fatal("a message sent later does not count from its sending")
	}

	b.say(t, room, "kept for the case")
	if err := e.app.Policies.PutHold(t.Context(), audit.Actor{Name: "test"}, b.p.User, "Case 9"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Pool.Exec(t.Context(), `INSERT INTO talk_messages (room_id, seq, sender_id, client_id, kind, gen, body, num, expires_at)
		SELECT $1, n, $2, decode(lpad(to_hex(n), 32, '0'), 'hex'), 1, 0, 'x', n, now() FROM generate_series(10, 459) n`, room, a.p.User); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Pool.Exec(t.Context(), `UPDATE talk_rooms SET last_seq = 459, msgs = 459 WHERE id = $1`, room); err != nil {
		t.Fatal(err)
	}
	moveOn(t, e, 2*time.Hour)
	if n := expireNow(t, e); n != 451 {
		t.Fatalf("%d went, want 451", n)
	}
	if got := seqs(t, a, room, ""); !slices.Equal(got, []int64{2}) {
		t.Fatalf("left under a hold: %v", got)
	}
	if err := e.app.Policies.ReleaseHold(t.Context(), audit.Actor{Name: "test"}, b.p.User); err != nil {
		t.Fatal(err)
	}
	if n := expireNow(t, e); n != 1 {
		t.Fatalf("%d went after the release", n)
	}

	// A guest by the link asks for what is new and hears of nothing: each
	// message says when it goes.
	link := must(t, a.do("PUT", roomPath(room, "/access"), map[string]any{"open": map[string]any{"org": false}, "link": "new"}), 200).body["link"].(string)
	anon := e.client()
	g := must(t, anon.do("POST", "/api/v1/talk/guest/"+link, map[string]any{"name": "Gail"}), 200).body["token"].(string)
	a.say(t, room, "for an hour")
	res, raw := anon.raw("GET", "/api/v1/talk/guest/messages", nil, map[string]string{"X-Talk-Guest": g})
	if res.StatusCode != 200 || !bytes.Contains(raw, []byte(`"expires":"`)) {
		t.Fatalf("a guest's page: %d %s", res.StatusCode, raw)
	}

	// Nor does a guest read the words of one that is gone in the replies
	// that quote it: expired, or deleted by its writer.
	must(t, a.expiry(room, 0), 204)
	all := seqs(t, a, room, "?limit=1")
	expired, taken, stays := all[0], a.say(t, room, "taken back"), a.say(t, room, "stays")
	for i, q := range []int64{expired, taken, stays} {
		payload := fmt.Sprintf(`{"v":1,"text":"answer %d","reply":{"seq":%d,"from":"Alice","text":"quoted %d"}}`, i, q, i)
		must(t, b.do("POST", roomPath(room, "/messages"), map[string]any{"body": plainBody(room, b.p.User, 1, 0, payload)}), 200)
	}
	quoted := func() string {
		t.Helper()
		_, raw := anon.raw("GET", "/api/v1/talk/guest/messages", nil, map[string]string{"X-Talk-Guest": g})
		var page struct {
			Messages []struct{ Body []byte }
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, m := range page.Messages {
			if pl, ok := talk.ParsePlain(m.Body); ok && bytes.Contains(pl.Payload, []byte("answer")) {
				out = append(out, string(regexp.MustCompile(`quoted \d|$`).Find(pl.Payload)))
			}
		}
		slices.Sort(out)
		return strings.Join(out, ",")
	}
	if got := quoted(); got != "quoted 0,quoted 1,quoted 2" {
		t.Fatalf("a guest reads the quotes: %q", got)
	}
	must(t, a.do("POST", roomPath(room, "/messages"), map[string]any{"body": plainBody(room, a.p.User, 3, taken, `{"v":1}`)}), 200)
	moveOn(t, e, 2*time.Hour)
	expireNow(t, e)
	if got := quoted(); got != ",,quoted 2" {
		t.Fatalf("a guest reads the quotes of messages gone: %q", got)
	}
}

// TestTalkBan: a group's owner bans a member, who is out and cannot come
// back in any way until unbanned.
func TestTalkBan(t *testing.T) {
	e := talkEnv(t)
	a, b, c := newTalker(t, e, "alice"), newTalker(t, e, "bob"), newTalker(t, e, "carol")
	g := newTalkerAs(t, e, "gail", "guest")
	room := createStandard(t, a, "group", "Open day", b.p.User, c.p.User, g.p.User)
	link := must(t, a.do("PUT", roomPath(room, "/access"), map[string]any{"open": map[string]any{"org": true}, "link": "new"}), 200).body["link"].(string)
	ban := func(tk *talker, who int64) resp {
		return tk.do("PUT", roomPath(room, fmt.Sprintf("/bans/%d", who)), nil)
	}
	add := func(tk *talker, who int64) resp {
		return tk.do("POST", roomPath(room, "/members"), map[string]any{"joiners": []map[string]any{{"user": who}}})
	}
	refused := func(what string, r resp, status int, code string) {
		t.Helper()
		if r.status != status || r.code() != code {
			t.Fatalf("%s: %d %s", what, r.status, r.raw)
		}
	}
	browse := func(tk *talker) int {
		t.Helper()
		return len(must(t, tk.do("GET", "/api/v1/talk/open", nil), 200).body["rooms"].([]any))
	}

	// The owner alone, a member, not themselves; the list is the owner's.
	must(t, ban(c, b.p.User), 403)
	must(t, ban(a, a.p.User), 403)
	must(t, c.do("GET", roomPath(room, "/bans"), nil), 403)
	lines, stop := openStream(t, b.client)
	defer stop()
	must(t, ban(a, b.p.User), 204)
	waitFor(t, lines, `"t":"room"`)
	must(t, ban(a, b.p.User), 404) // not in it any more
	must(t, ban(a, g.p.User), 204)

	if listRoom(t, b, room) != nil {
		t.Fatal("still in Bob's list")
	}
	must(t, b.do("GET", roomPath(room, "/messages"), nil), 404)
	refused("the link's page", b.do("GET", "/api/v1/talk/links/"+link, nil), 403, "talk_banned")
	refused("the link", b.do("POST", "/api/v1/talk/links/"+link+"/join", nil), 403, "talk_banned")
	refused("Browse", b.do("POST", fmt.Sprintf("/api/v1/talk/open/%d/join", room), nil), 403, "talk_banned")
	if n := browse(b); n != 0 {
		t.Fatalf("Browse shows %d", n)
	}
	refused("added by a member", add(c, b.p.User), 409, "talk_banned_person")
	refused("added by the owner", add(a, b.p.User), 409, "talk_banned_person")
	for _, tk := range []*talker{b, g} {
		refused("as a guest, signed in", tk.do("POST", "/api/v1/talk/guest/"+link, map[string]any{"name": "Someone"}), 403, "talk_banned")
	}
	// Others come in as before.
	must(t, e.client().do("POST", "/api/v1/talk/guest/"+link, map[string]any{"name": "Hank"}), 200)

	l := must(t, a.do("GET", roomPath(room, "/bans"), nil), 200).body
	if people := l["people"].([]any); len(people) != 2 || l["total"].(float64) != 2 || pnum(people[0].(map[string]any)["user"]) != b.p.User {
		t.Fatalf("the list: %v", l)
	}
	must(t, c.do("DELETE", roomPath(room, fmt.Sprintf("/bans/%d", b.p.User)), nil), 403)
	must(t, a.do("DELETE", roomPath(room, fmt.Sprintf("/bans/%d", b.p.User)), nil), 204)
	if n := browse(b); n != 1 {
		t.Fatalf("unbanned, Browse shows %d", n)
	}
	must(t, b.do("POST", "/api/v1/talk/links/"+link+"/join", nil), 200)
	must(t, a.do("DELETE", roomPath(room, fmt.Sprintf("/bans/%d", g.p.User)), nil), 204)
	must(t, add(c, g.p.User), 204)

	// Removed without a ban, one may come back; a direct chat has no bans.
	must(t, a.do("DELETE", roomPath(room, fmt.Sprintf("/members/%d", b.p.User)), nil), 204)
	must(t, b.do("POST", "/api/v1/talk/links/"+link+"/join", nil), 200)
	direct := createStandard(t, a, "direct", "", b.p.User)
	must(t, a.do("PUT", roomPath(direct, fmt.Sprintf("/bans/%d", b.p.User)), nil), 403)
}

// An Encrypted group moves to new keys when somebody is banned, as when
// they are removed.
func TestTalkBanRotates(t *testing.T) {
	e := talkEnv(t)
	a, b := newTalker(t, e, "alice"), newTalker(t, e, "bob")
	room := createRoom(t, a, "group", "Plans", b.p.User)
	must(t, a.send(t, room, 1, "first", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	must(t, a.do("PUT", roomPath(room, fmt.Sprintf("/bans/%d", b.p.User)), nil), 204)
	if r := listRoom(t, a, room); r["rotate"] != true {
		t.Fatalf("the keys stay: %v", r)
	}
	if r := a.do("POST", roomPath(room, "/members"), map[string]any{"joiners": []map[string]any{{"user": b.p.User, "wraps": []any{}}}}); r.code() != talk.ErrBannedPerson.Code {
		t.Fatalf("added again: %d %s", r.status, r.raw)
	}
}
