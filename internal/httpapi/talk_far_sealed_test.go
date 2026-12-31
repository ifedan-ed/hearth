package httpapi_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/talk"
	"hearth/internal/talk/talktest"
)

// Encrypted chats between servers (internal/talk farkeys.go). The test
// stands for the devices: it seals, and checks what a device checks.

// farDevice is a chat as one of its people's devices has it.
type farDevice struct {
	*talker
	room, number, me int64
	view             map[string]any
}

// sealedAt reads what a device needs of an Encrypted chat between servers.
func sealedAt(t *testing.T, tk *talker, room int64) *farDevice {
	t.Helper()
	s := &farDevice{talker: tk, room: room}
	soon(t, "the person's number is known", func() bool {
		s.view = listRoom(t, tk, room)
		is, _ := s.view["sealing"].(map[string]any)
		if is == nil {
			t.Fatalf("no sealing: %v", s.view)
		}
		s.number, s.me = talk.SealingNumber(is["host"].(string), int64(is["room"].(float64))), int64(is["me"].(float64))
		return s.me != 0
	})
	return s
}

// as is the person as their messages in the chat name them.
func (s *farDevice) as() talktest.Person { p := s.p; p.User = s.me; return p }

// next makes the chat's next generation, wrapped for everybody in it whose
// keys the server knows.
func (s *farDevice) next(t *testing.T, keys map[int32][]byte) (int32, map[string]any) {
	t.Helper()
	gen := int32(listRoom(t, s.talker, s.room)["gen"].(float64)) + 1
	var ids []string
	for _, m := range must(t, s.do("GET", roomPath(s.room, ""), nil), 200).body["members"].([]any) {
		ids = append(ids, itoa(int64(m.(map[string]any)["user"].(float64))))
	}
	wraps := []map[string]any{}
	for _, k := range must(t, s.do("GET", "/api/v1/talk/people/keys?ids="+strings.Join(ids, ","), nil), 200).body["keys"].([]any) {
		k := k.(map[string]any)
		wraps = append(wraps, map[string]any{"user": k["user"], "wrap": talktest.Wrap(k["fingerprint"].(string))})
	}
	keys[gen] = make([]byte, 32)
	_, _ = rand.Read(keys[gen])
	commit := talk.Commitment(keys[gen], s.number, gen)
	return gen, map[string]any{"gen": gen, "commitment": commit, "signature": s.as().SignGeneration(s.number, gen, commit), "wraps": wraps}
}

// write seals a message and sends it, with a new generation if renew.
func (s *farDevice) write(t *testing.T, keys map[int32][]byte, words string, renew bool) resp {
	t.Helper()
	body := map[string]any{}
	gen := int32(listRoom(t, s.talker, s.room)["gen"].(float64))
	if renew {
		gen, body["generation"] = s.next(t, keys)
	}
	body["body"] = s.as().Seal(keys[gen], talktest.Head{Kind: 1, Room: s.number, Generation: gen}, []byte(text(words)))
	return s.do("POST", roomPath(s.room, "/messages"), body)
}

// read opens the chat as a device does: each message's signer by the
// number in it, the signature, and the key. "writer: words" by line.
func (s *farDevice) read(t *testing.T, keys map[int32][]byte) string {
	t.Helper()
	return s.readWith(t, func() map[int32][]byte { return keys })
}

// readWith asks for the keys once it has the messages, so a message that
// comes meanwhile is not met without its key.
func (s *farDevice) readWith(t *testing.T, has func() map[int32][]byte) string {
	t.Helper()
	_, raw := s.raw("GET", roomPath(s.room, "/messages"), nil, nil)
	keys := has()
	var page struct {
		Messages []talk.Message
		Signers  []talk.Signer
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range page.Messages {
		h, ok := talk.ParseMessage(m.Body)
		if !ok || h.Room != s.number {
			t.Fatalf("message %d names chat %d, not %d", m.Seq, h.Room, s.number)
		}
		i := slices.IndexFunc(page.Signers, func(k talk.Signer) bool { return k.User == m.Sender && k.Pgen == h.SenderPgen })
		if i < 0 {
			out = append(out, "nobody known")
			continue
		}
		if k := page.Signers[i]; k.Room != s.room || k.Number != h.Sender {
			t.Fatalf("message %d is by number %d, and its signer has %d in chat %d", m.Seq, h.Sender, k.Number, k.Room)
		}
		signed := append([]byte("hearth talk message v1\x00"), m.Body[:len(m.Body)-64]...)
		if !ed25519.Verify(page.Signers[i].Key, signed, m.Body[len(m.Body)-64:]) {
			t.Fatalf("message %d is not signed by %d", m.Seq, m.Sender)
		}
		words, ok := talktest.Open(keys[h.Generation], m.Body)
		if !ok {
			t.Fatalf("message %d does not open", m.Seq)
		}
		out = append(out, string(talk.ReadBody(words).Text))
	}
	slices.Reverse(out)
	return strings.Join(out, " | ")
}

// holds is how many of the chat's generations the person has the key of.
func (s *farDevice) holds(t *testing.T) int {
	t.Helper()
	n := 0
	for _, k := range must(t, s.do("GET", "/api/v1/talk/rooms", nil), 200).body["keys"].([]any) {
		if int64(k.(map[string]any)["room"].(float64)) == s.room {
			n++
		}
	}
	return n
}

func startSealed(t *testing.T, c *client, address string) int64 {
	t.Helper()
	return int64(must(t, c.do("POST", "/api/v1/talk/far", map[string]any{"address": address, "encrypted": true}), 200).body["id"].(float64))
}

// sameSealed waits until two servers have the same messages of a chat, byte
// for byte.
func sameSealed(t *testing.T, a *env, roomA int64, b *env, roomB int64) {
	t.Helper()
	all := func(e *env, room int64) string {
		rows, err := e.app.Pool.Query(context.Background(), "SELECT seq, num, kind, ref, gen, client_id, body, created_at FROM talk_messages WHERE room_id = $1 ORDER BY seq", room)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out strings.Builder
		for rows.Next() {
			v, err := rows.Values()
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintln(&out, v[:7], v[7].(time.Time).UTC())
		}
		return out.String()
	}
	soon(t, "two copies of an Encrypted chat are the same", func() bool { return all(a, roomA) == all(b, roomB) })
}

// TestEncryptedBetweenServers: an Encrypted chat of two people on two
// servers, beside the Standard one they have, and beside chats inside each
// server, which it leaves as they were.
func TestEncryptedBetweenServers(t *testing.T) {
	here, there, _ := twoServers(t, talkOn)
	dan, eve := newTalker(t, here, "dan"), newTalker(t, here, "eve")
	ana := newTalker(t, there, "ana")
	danAt, anaAt := "dan@"+here.base, "ana@"+there.base

	// A chat inside one server first: its bytes and numbers.
	local := createRoom(t, dan, "direct", "", eve.p.User)
	must(t, dan.send(t, local, 1, "Only here", map[int64]string{dan.p.User: dan.p.Fingerprint(), eve.p.User: eve.p.Fingerprint()}), 200)
	page := func(tk *talker, room int64) string {
		_, raw := tk.raw("GET", roomPath(room, "/messages"), nil, nil)
		return string(raw)
	}
	before := page(eve, local)
	if v := listRoom(t, eve, local); v["sealing"] != nil || strings.Contains(before, `"number"`) || strings.Contains(before, `"room":0`) {
		t.Fatalf("a chat inside one server: %v %s", v, before)
	}

	// Asked for: nothing is written before the answer.
	at := startSealed(t, dan.client, anaAt)
	if again := startSealed(t, dan.client, anaAt); again != at {
		t.Fatalf("started twice: %d and %d", at, again)
	}
	keys := map[int32][]byte{}
	d := sealedAt(t, dan, at)
	if d.view["standard"] != false || d.view["far"] != true || d.me != dan.p.User || d.number < 1<<52 {
		t.Fatalf("the chat asked for: %v", d.view)
	}
	if r := d.write(t, keys, "Too early", true); r.status != 409 || r.code() != "talk_not_answered" {
		t.Fatalf("written before the answer: %d %s", r.status, r.raw)
	}
	if a := must(t, ana.do("GET", "/api/v1/talk/rooms", nil), 200).body["asking"].([]any)[0].(map[string]any); a["encrypted"] != true {
		t.Fatalf("who asks: %v", a)
	}
	in := acceptFar(t, ana.client, danAt)
	soon(t, "accepted", func() bool { return peerOf(listRoom(t, dan, at))["state"] == nil })
	a := sealedAt(t, ana, in)
	if a.number != d.number || a.me != peerIn(t, dan, at) {
		t.Fatalf("Ana's device: %d as %d; Dan's: %d, Ana is %d", a.number, a.me, d.number, peerIn(t, dan, at))
	}

	// The first key is made on the follower; both write; the server's
	// columns have its own numbers.
	must(t, a.write(t, keys, "First, from there", true), 200)
	soon(t, "Dan has the key", func() bool { return d.holds(t) == 1 })
	must(t, d.write(t, keys, "And from here", false), 200)
	sameSealed(t, here, at, there, in)
	for _, s := range []*farDevice{d, a} {
		if got := s.read(t, keys); got != "First, from there | And from here" || s.holds(t) != 1 {
			t.Fatalf("read by %d: %s", s.me, got)
		}
		must(t, s.do("PUT", roomPath(s.room, "/read"), map[string]any{"seq": 2}), 200)
	}
	soon(t, "both read points", func() bool { return listRoom(t, dan, at)["peerRead"] == 2.0 && listRoom(t, ana, in)["peerRead"] == 2.0 })

	// A new key made on the host, and its message, arrive together.
	must(t, d.write(t, keys, "Under a new key", true), 200)
	soon(t, "Ana has the second key", func() bool { return a.holds(t) == 2 })
	sameSealed(t, here, at, there, in)
	if got := a.read(t, keys); !strings.HasSuffix(got, "Under a new key") {
		t.Fatalf("under the second key: %s", got)
	}
	// Who still seals with the first is told so.
	old := a.as().Seal(keys[1], talktest.Head{Kind: 1, Room: a.number, Generation: 1}, []byte(text("Late")))
	if r := ana.post(in, old); r.status != 409 || r.code() != "talk_stale_keys" {
		t.Errorf("sealed with a key gone by: %d %s", r.status, r.raw)
	}

	// Files: named by the host's number everywhere.
	data := sealed(t, bytes.Repeat([]byte("map "), 512))
	res, raw := ana.raw("POST", roomPath(in, "/attachments"), bytes.NewReader(data), map[string]string{"Content-Type": "application/octet-stream"})
	var put struct{ ID int64 }
	if err := json.Unmarshal(raw, &put); err != nil || res.StatusCode != 200 {
		t.Fatalf("an attachment: %d %s", res.StatusCode, raw)
	}
	for _, s := range []*farDevice{d, a} {
		if res, got := s.raw("GET", roomPath(s.room, "/attachments/"+itoa(put.ID)), nil, nil); res.StatusCode != 200 || !bytes.Equal(got, data) {
			t.Errorf("the attachment for %d: %d", s.me, res.StatusCode)
		}
	}

	// Sent later, with the next key made for it.
	gen, g := a.next(t, keys)
	later := a.as().Seal(keys[gen], talktest.Head{Kind: 1, Room: a.number, Generation: gen}, []byte(text("Sent later")))
	must(t, ana.do("POST", roomPath(in, "/scheduled"), map[string]any{"body": later, "at": time.Now(), "generation": g}), 200)
	soon(t, "it is sent", func() bool {
		if _, err := there.app.Talk.ReleaseDue(t.Context()); err != nil {
			t.Fatal(err)
		}
		return strings.HasSuffix(d.read(t, keys), "Sent later")
	})

	// The Standard one beside it needs no asking, whoever starts it.
	std := startFar(t, ana.client, danAt)
	if std == in {
		t.Fatal("a Standard chat is the Encrypted one")
	}
	ana.say(t, std, "In the clear")
	soon(t, "the Standard chat is at Dan's", func() bool {
		for _, r := range must(t, dan.do("GET", "/api/v1/talk/rooms", nil), 200).body["rooms"].([]any) {
			if m := r.(map[string]any); m["far"] == true && m["standard"] == true {
				return m["unread"] == 1.0
			}
		}
		return false
	})
	if len(asking(t, dan.client)) != 0 {
		t.Error("asked again by somebody he chats with")
	}

	// Neither kind takes what is the other's, nor one chat what is sealed
	// for another.
	for what, r := range map[string]resp{
		"in the clear":          dan.post(at, plainBody(at, dan.p.User, 1, 0, text("Open"))),
		"in the clear there":    ana.post(in, plainBody(in, ana.p.User, 1, 0, text("Open"))),
		"by the room's own id":  dan.post(at, dan.p.Seal(keys[gen], talktest.Head{Kind: 1, Room: at, Generation: gen}, []byte(text("x")))),
		"by Ana's number there": ana.post(in, ana.p.Seal(keys[gen], talktest.Head{Kind: 1, Room: in, Generation: gen}, []byte(text("x")))),
		"in the chat inside":    dan.post(local, d.as().Seal(keys[gen], talktest.Head{Kind: 1, Room: d.number, Generation: 1}, []byte(text("x")))),
	} {
		if r.status != 422 || r.code() != "talk_bad_message" {
			t.Errorf("%s: %d %s", what, r.status, r.raw)
		}
	}

	// An app that does not say it reads these chats hears nothing of them.
	phone := here.client()
	phone.app = true
	must(t, phone.signin("dan", pw), 200)
	list := func(can string) string {
		_, raw := phone.raw("GET", "/api/v1/talk/rooms", nil, map[string]string{"X-Hearth-Client": "app", "Authorization": "Bearer " + phone.bearer, "X-Hearth-Talk": can})
		var l struct {
			Rooms, Keys []struct{ ID, Room int64 }
		}
		if err := json.Unmarshal(raw, &l); err != nil {
			t.Fatalf("%v: %s", err, raw)
		}
		return fmt.Sprintf("%d rooms, %d keys", len(l.Rooms), len(l.Keys))
	}
	if got := list(""); got != "2 rooms, 1 keys" {
		t.Errorf("a released app: %s", got)
	}
	if got := list("other, encrypted-servers"); got != "3 rooms, 4 keys" {
		t.Errorf("an app that reads them: %s", got)
	}

	if after := page(eve, local); after != before {
		t.Errorf("the chat inside one server changed:\n%s\n%s", before, after)
	}

	// Nor is it woken by them on its live connection.
	heard := listenAs(t, phone, "")
	all := listenAs(t, phone, "encrypted-servers")
	must(t, a.write(t, keys, "For browsers", false), 200)
	must(t, dan.send(t, local, 1, "For all", nil), 200)
	inFar, inLocal := `"room":`+itoa(at)+`,`, `"room":`+itoa(local)+`,`
	soon(t, "both are heard by an app that reads them", func() bool { s := all(); return strings.Contains(s, inFar) && strings.Contains(s, inLocal) })
	soon(t, "the chat inside is heard", func() bool { return strings.Contains(heard(), inLocal) })
	if got := heard(); strings.Contains(got, inFar) {
		t.Errorf("a released app heard: %s", got)
	}
}

// listenAs opens an app's live connection and gives what came so far.
func listenAs(t *testing.T, c *client, can string) func() string {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), "GET", c.e.base+"/api/v1/events", nil)
	for k, v := range map[string]string{"X-Hearth-Client": "app", "Authorization": "Bearer " + c.bearer, "X-Hearth-Talk": can} {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("the live connection: %v %v", res, err)
	}
	var mu sync.Mutex
	var got []byte
	go func() {
		defer res.Body.Close()
		b := make([]byte, 4096)
		for {
			n, err := res.Body.Read(b)
			mu.Lock()
			got = append(got, b[:n]...)
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		return string(got)
	}
}

// peerIn is the other person's number in a direct chat of tk's.
func peerIn(t *testing.T, tk *talker, room int64) int64 {
	t.Helper()
	return int64(peerOf(listRoom(t, tk, room))["user"].(float64))
}

// TestEncryptedGroupBetweenServers: an Encrypted group with people of three
// servers. Who is added later reads what was before; who is taken out reads
// nothing of what comes after.
func TestEncryptedGroupBetweenServers(t *testing.T) {
	here, there, _ := twoServers(t, talkOn)
	third := anotherServer(t, 2, talkOn)
	dan, eve := newTalker(t, here, "dan"), newTalker(t, here, "eve")
	ana, cy := newTalker(t, there, "ana"), newTalker(t, third, "cy")
	member := map[*talker]int64{eve: eve.p.User}
	for tk, address := range map[*talker]string{ana: "ana@" + there.base, cy: "cy@" + third.base} {
		at := startFar(t, dan.client, address)
		acceptFar(t, tk.client, "dan@"+here.base)
		soon(t, "accepted", func() bool { return peerOf(farRoom(t, dan.client, at))["state"] == nil })
		member[tk] = peerIn(t, dan, at)
	}
	at := createRoom(t, dan, "group", "Harbour", eve.p.User)
	must(t, dan.do("POST", roomPath(at, "/members"), map[string]any{"joiners": []map[string]any{{"user": member[ana]}}}), 204)
	in := farGroupOf(t, ana, "Harbour")
	keys := map[int32][]byte{}
	d, a, e := sealedAt(t, dan, at), sealedAt(t, ana, in), sealedAt(t, eve, at)
	soon(t, "all three at Ana's", func() bool { return inGroup(t, ana, in) == "ana member, dan owner, eve member" })
	must(t, a.write(t, keys, "One", true), 200)
	soon(t, "Dan has it", func() bool { return d.holds(t) == 1 })
	must(t, d.write(t, keys, "Two", false), 200)

	// Added later, with every key: a device of Dan's wraps them.
	var fp string
	for _, k := range must(t, dan.do("GET", "/api/v1/talk/people/keys?ids="+itoa(member[cy]), nil), 200).body["keys"].([]any) {
		fp = k.(map[string]any)["fingerprint"].(string)
	}
	if fp != cy.p.Fingerprint() {
		t.Fatalf("Cy's identity at Dan's: %s", fp)
	}
	join := func(wraps ...map[string]any) resp {
		return dan.do("POST", roomPath(at, "/members"), map[string]any{"joiners": []map[string]any{{"user": member[cy], "wraps": wraps}}})
	}
	if r := join(); r.status != 409 {
		t.Errorf("added without the keys: %d %s", r.status, r.raw)
	}
	must(t, join(map[string]any{"gen": 1, "wrap": talktest.Wrap(fp)}), 204)
	cin := farGroupOf(t, cy, "Harbour")
	c := sealedAt(t, cy, cin)
	soon(t, "Cy reads what was before", func() bool { return c.holds(t) == 1 && c.read(t, keys) == "One | Two" })
	// Ana's server hears of Cy before Cy's asks it for her keys: whoever
	// has the most of the group is told first, however the rows lie.
	tx, err := here.app.Pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	var joined string
	if err := tx.QueryRow(t.Context(), "UPDATE talk_followers SET sent_rev = 0 WHERE room_id = $1 AND server = (SELECT p.server FROM talk_far_people p WHERE p.user_id = $2) RETURNING server", at, member[cy]).Scan(&joined); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), "UPDATE talk_followers SET tries = tries WHERE room_id = $1 AND server <> $2", at, joined); err != nil {
		t.Fatal(err)
	}
	if told, err := store.New(tx).TalkFollowers(t.Context(), at); err != nil || len(told) != 2 || told[1].Server != joined {
		t.Errorf("a server that joins is not told last: %v %v", told, err)
	}
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	must(t, c.write(t, keys, "Three", false), 200)
	for _, s := range []*farDevice{d, a, e} {
		soon(t, "Three arrives", func() bool { return s.read(t, keys) == "One | Two | Three" })
	}

	// Taken out: the next message needs a new key, on every server, and
	// neither it nor the key goes to Cy's.
	must(t, dan.do("DELETE", roomPath(at, "/members/"+itoa(member[cy])), nil), 204)
	soon(t, "Ana's server knows", func() bool {
		return inGroup(t, ana, in) == "ana member, dan owner, eve member" && listRoom(t, ana, in)["rotate"] == true
	})
	if r := a.write(t, keys, "Under the old key", false); r.status != 409 || r.code() != "talk_stale_keys" {
		t.Fatalf("written under a key Cy has: %d %s", r.status, r.raw)
	}
	must(t, a.write(t, keys, "Without Cy", true), 200)
	soon(t, "Dan has it", func() bool { return strings.HasSuffix(d.read(t, keys), "Without Cy") })
	sameSealed(t, here, at, there, in)
	var n int
	if err := third.app.Pool.QueryRow(t.Context(), "SELECT count(*) FROM talk_room_keys k JOIN users u ON u.id = k.user_id WHERE u.username = 'cy' AND k.gen > 1").Scan(&n); err != nil || n != 0 {
		t.Errorf("Cy's server has %d keys from after: %v", n, err)
	}
	if err := here.app.Pool.QueryRow(t.Context(), "SELECT count(*) FROM talk_room_keys WHERE room_id = $1 AND gen > 1 AND user_id = $2", at, member[cy]).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d keys from after were made for Cy: %v", n, err)
	}
	// Nobody comes in by themselves.
	if r := dan.do("PUT", roomPath(at, "/access"), map[string]any{"open": map[string]any{"org": true}, "link": "keep"}); r.status != 409 || r.code() != "talk_only_here" {
		t.Errorf("opened to everybody: %d %s", r.status, r.raw)
	}
}

// TestEncryptedHostileServer: what a chat's server can say that its
// followers do not take. Dan's server speaks, with its real signature.
func TestEncryptedHostileServer(t *testing.T) {
	ctx := context.Background()
	here, there, _ := twoServers(t, talkOn)
	dan, ana, bo := newTalker(t, here, "dan"), newTalker(t, there, "ana"), newTalker(t, there, "bo")
	danAt, anaAt := "dan@"+here.base, "ana@"+there.base
	at := startSealed(t, dan.client, anaAt)
	in := acceptFar(t, ana.client, danAt)
	soon(t, "accepted", func() bool { return peerOf(listRoom(t, dan, at))["state"] == nil })
	d, a := sealedAt(t, dan, at), sealedAt(t, ana, in)
	keys := map[int32][]byte{}
	must(t, d.write(t, keys, "One", true), 200)
	sameSealed(t, here, at, there, in)
	must(t, a.write(t, keys, "Two", false), 200)
	must(t, d.write(t, keys, "Three", true), 200)
	sameSealed(t, here, at, there, in)
	var first []byte
	if err := here.app.Pool.QueryRow(ctx, "SELECT body FROM talk_messages WHERE room_id = $1 AND seq = 1", at).Scan(&first); err != nil {
		t.Fatal(err)
	}
	good := a.read(t, keys)
	seq := int64(3)
	tell := func(add map[string]any) (int, string) {
		t.Helper()
		u := map[string]any{"server": here.base, "room": at, "after": 3}
		for k, v := range add {
			u[k] = v
		}
		status, raw, err := here.app.OCM.Post(ctx, there.base, "/talk/update", u)
		if err != nil {
			t.Fatal(err)
		}
		return status, string(raw)
	}
	message := func(from string, body []byte) map[string]any {
		h := talk.HeadOf(body)
		seq++
		return map[string]any{"messages": []map[string]any{{"seq": seq, "num": seq, "at": time.Now(), "from": from, "kind": h.Kind, "client": h.Client, "body": body}}}
	}
	seal := func(p talktest.Person, room int64, gen int32) []byte {
		return p.Seal(keys[gen], talktest.Head{Kind: 1, Room: room, Generation: gen}, []byte(text("Forged")))
	}
	renamed := d.as()
	renamed.User = a.me
	other := d.as()
	other.User = 4711
	for what, m := range map[string]struct {
		from string
		body []byte
	}{
		"said before":                   {danAt, first},
		"back to an earlier key":        {danAt, seal(d.as(), d.number, 1)},
		"by Dan in Ana's name":          {anaAt, seal(renamed, d.number, 2)},
		"by Dan under Ana's number":     {danAt, seal(renamed, d.number, 2)},
		"by Dan under another number":   {danAt, seal(other, d.number, 2)},
		"for another chat":              {danAt, seal(d.as(), talk.SealingNumber(here.base, at+1), 2)},
		"by somebody who is not in it":  {"bo@" + there.base, seal(d.as(), d.number, 2)},
		"under a key that is not there": {danAt, seal(d.as(), d.number, 2)[:60]},
		"in the clear":                  {danAt, plainBody(d.number, d.me, 1, 0, text("Forged"))},
		"signed by somebody else":       {danAt, seal(talktest.Person{User: d.me, Pgen: 1, Ed: bo.p.Ed}, d.number, 2)},
	} {
		if status, raw := tell(message(m.from, m.body)); status != 200 {
			t.Errorf("a message %s: %d %s", what, status, raw)
		}
		if got := a.read(t, keys); got != good {
			t.Errorf("a message %s was kept: %s", what, got)
		}
	}

	// Generations: another in place of one, one left out, one not signed by
	// who is named.
	made := func(p talktest.Person, from string, gen int32) map[string]any {
		commit, sig := p.Generation(d.number, gen)
		return map[string]any{"gen": gen, "generations": []map[string]any{{"gen": gen, "from": from, "number": p.User, "pgen": 1, "commitment": commit, "signature": sig}}}
	}
	for what, u := range map[string]map[string]any{
		"in place of one there is":  made(d.as(), danAt, 2),
		"after one left out":        made(d.as(), danAt, 4),
		"by Dan in Ana's name":      made(renamed, anaAt, 3),
		"by Dan under Ana's number": made(renamed, danAt, 3),
	} {
		if status, raw := tell(u); status < 400 {
			t.Errorf("a generation %s: %d %s", what, status, raw)
		}
	}
	if g := listRoom(t, ana, in)["gen"]; g != 2.0 {
		t.Errorf("the chat is at generation %v", g)
	}

	// Other numbers for the people: those first seen stay.
	if status, raw := tell(map[string]any{"members": []map[string]any{
		{"address": danAt, "displayName": "Dan", "number": a.me}, {"address": anaAt, "displayName": "Ana", "number": d.me}, {"address": anaAt, "displayName": "Ana", "number": 99}}}); status != 200 {
		t.Errorf("other numbers: %d %s", status, raw)
	}
	if now := sealedAt(t, ana, in); now.me != a.me {
		t.Errorf("Ana is %d now, not %d", now.me, a.me)
	}
	if got := a.read(t, keys); got != good {
		t.Errorf("after other numbers: %s", got)
	}

	// Identities: a server says only its own people's, of those the other
	// has somebody in a chat with, and says nothing of the rest.
	for asked, want := range map[string]int{anaAt: 1, "bo@" + there.base: 0, "nobody@" + there.base: 0, danAt: 0} {
		status, raw, err := here.app.OCM.Post(ctx, there.base, "/talk/keys", map[string]any{"server": here.base, "people": []string{asked}})
		var got struct{ People []json.RawMessage }
		if err != nil || status != 200 || json.Unmarshal(raw, &got) != nil || len(got.People) != want {
			t.Errorf("the keys of %s: %d %s %v", asked, status, raw, err)
		}
	}
	if status, _, err := here.app.OCM.Post(ctx, there.base, "/talk/keys", map[string]any{"server": there.base, "people": []string{anaAt}}); err != nil || status != 401 {
		t.Errorf("keys asked for in another server's name: %d %v", status, err)
	}

	// A follower that says what is not its own.
	say := func(m map[string]any) int {
		m["room"], m["after"] = at, 3
		status, _, err := there.app.OCM.Post(ctx, here.base, "/talk/say", m)
		if err != nil {
			t.Fatal(err)
		}
		return status
	}
	forged := func(p talktest.Person) map[string]any { return map[string]any{"kind": 1, "body": seal(p, d.number, 2)} }
	asDan := a.as()
	asDan.User = d.me
	if got := say(map[string]any{"from": anaAt, "message": forged(asDan)}); got != 422 {
		t.Errorf("Ana's server writes as Dan: %d", got)
	}
	if got := say(map[string]any{"from": danAt, "message": forged(asDan)}); got != 401 {
		t.Errorf("Ana's server speaks for Dan: %d", got)
	}
	commit, sig := a.as().Generation(d.number, 3)
	next := map[string]any{"gen": 3, "number": a.me, "pgen": 1, "commitment": commit, "signature": sig}
	for what, wraps := range map[string][]map[string]any{
		"for nobody":            {},
		"for one of the two":    {{"to": anaAt, "wrap": talktest.Wrap(ana.p.Fingerprint())}},
		"for somebody else too": {{"to": anaAt, "wrap": talktest.Wrap(ana.p.Fingerprint())}, {"to": danAt, "wrap": talktest.Wrap(dan.p.Fingerprint())}, {"to": "bo@" + there.base, "wrap": talktest.Wrap(bo.p.Fingerprint())}},
		"for another identity":  {{"to": anaAt, "wrap": talktest.Wrap(ana.p.Fingerprint())}, {"to": danAt, "wrap": talktest.Wrap(bo.p.Fingerprint())}},
	} {
		next["wraps"] = wraps
		if got := say(map[string]any{"from": anaAt, "generation": next}); got < 400 {
			t.Errorf("a new key %s: %d", what, got)
		}
	}
	if g := listRoom(t, dan, at)["gen"]; g != 2.0 {
		t.Errorf("Dan's chat is at generation %v", g)
	}
}
