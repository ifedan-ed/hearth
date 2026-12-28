package httpapi_test

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

// TestTalkHostRestored: the server a chat is numbered on is put back from
// a backup. What is written there afterwards comes to the other server and
// is unread there, though that one has messages the restore lost; and a new
// chat has a number no lost one had.
func TestTalkHostRestored(t *testing.T) {
	ctx := context.Background()
	here, there, _ := twoServers(t, talkOn)
	dan, ana := newTalker(t, here, "dan"), newTalker(t, there, "ana")
	at := startFar(t, dan.client, "ana@"+there.base)
	in := acceptFar(t, ana.client, "dan@"+here.base)
	soon(t, "accepted", func() bool { return peerOf(farRoom(t, dan.client, at))["state"] == nil })
	dan.say(t, at, "Kept")
	for _, s := range []string{"Lost 1", "Lost 2", "Lost 3"} {
		dan.say(t, at, s)
	}
	same(t, here, at, there, in)
	must(t, ana.do("PUT", roomPath(in, "/read"), map[string]any{"seq": 4}), 200)

	// The database as it was after the first message.
	for _, q := range []string{"DELETE FROM talk_messages WHERE seq > 1", "UPDATE talk_rooms SET last_seq = 1, msgs = 1",
		"UPDATE talk_members SET read_seq = least(read_seq, 1), read_msgs = least(read_msgs, 1)", "UPDATE talk_followers SET sent_seq = 1"} {
		if _, err := here.app.Pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := here.app.Feed.NewEpoch(ctx); err != nil {
		t.Fatal(err)
	}

	dan.say(t, at, "After the restore")
	soon(t, "it arrives", func() bool { return strings.Contains(chatOf(t, there, in), "After the restore") })
	if v := farRoom(t, ana.client, in); v["unread"] != 1.0 {
		t.Errorf("unread at the other server: %v", v["unread"])
	}
	ana.say(t, in, "And back")
	if got := chatOf(t, here, at); strings.Count(got, "\n") != 3 || !strings.Contains(got, "And back") {
		t.Errorf("the chat where it was restored:\n%s", got)
	}
	r := must(t, dan.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": "New", "members": []int64{}, "standard": true}), 200)
	if id := int64(r.body["id"].(float64)); id < 1<<32 {
		t.Errorf("a new chat has the number %d, which a lost one may have had", id)
	}
}

// TestTalkRestoredHere: in a chat of one server too, a message written after
// a restore has a number no lost one had: a phone keeps one message for
// each, and would never show the new one. It is unread as any other.
func TestTalkRestoredHere(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, talkOn)
	dan, ana := newTalker(t, e, "dan"), newTalker(t, e, "ana")
	r := must(t, dan.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": "Rota", "members": []int64{ana.p.User}, "standard": true}), 200)
	room := int64(r.body["id"].(float64))
	dan.say(t, room, "Before")
	var lost int64
	if err := e.app.Pool.QueryRow(ctx, "SELECT last_seq FROM talk_rooms WHERE id = $1", room).Scan(&lost); err != nil {
		t.Fatal(err)
	}
	must(t, ana.do("PUT", roomPath(room, "/read"), map[string]any{"seq": lost}), 200)
	if err := e.app.Feed.NewEpoch(ctx); err != nil {
		t.Fatal(err)
	}
	dan.say(t, room, "After")
	var seq int64
	if err := e.app.Pool.QueryRow(ctx, "SELECT max(seq) FROM talk_messages WHERE room_id = $1", room).Scan(&seq); err != nil {
		t.Fatal(err)
	}
	if seq <= lost+1000 {
		t.Errorf("the message has the number %d, after %d", seq, lost)
	}
	if v := farRoom(t, ana.client, room); v["unread"] != 1.0 {
		t.Errorf("unread: %v", v["unread"])
	}
	if got := chatOf(t, e, room); !strings.Contains(got, "Before") || !strings.Contains(got, "After") {
		t.Errorf("the chat:\n%s", got)
	}
}

// TestTalkKeysAfterRestore: a device asks for the chat keys after the last
// it has. A key made after a restore reaches it, though the device has had
// some the restore lost.
func TestTalkKeysAfterRestore(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, talkOn)
	dan, ana := newTalker(t, e, "dan"), newTalker(t, e, "ana")
	fps := map[int64]string{dan.p.User: dan.p.Fingerprint(), ana.p.User: ana.p.Fingerprint()}
	room := createRoom(t, dan, "direct", "", ana.p.User)
	must(t, dan.send(t, room, 1, "Kept", fps), 200)
	var before int64
	if err := e.app.Pool.QueryRow(ctx, "SELECT last_value FROM talk_change_seq").Scan(&before); err != nil {
		t.Fatal(err)
	}
	// A key more after the backup, which Ana's device takes.
	rota := createRoom(t, dan, "group", "Rota", ana.p.User)
	must(t, dan.send(t, rota, 1, "Lost", fps), 200)
	has := func(after int64) (keysTo int64, rooms []int64) {
		b := must(t, ana.do("GET", "/api/v1/talk/rooms?keysAfter="+itoa(after), nil), 200).body
		for _, k := range b["keys"].([]any) {
			rooms = append(rooms, int64(k.(map[string]any)["room"].(float64)))
		}
		return int64(b["keysTo"].(float64)), rooms
	}
	held, _ := has(0)

	// The database as it was before that chat.
	if _, err := e.app.Pool.Exec(ctx, "DELETE FROM talk_rooms WHERE id = $1", rota); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Pool.Exec(ctx, "SELECT setval('talk_change_seq', $1)", before); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Feed.NewEpoch(ctx); err != nil {
		t.Fatal(err)
	}
	garden := createRoom(t, dan, "group", "Garden", ana.p.User)
	must(t, dan.send(t, garden, 1, "After", fps), 200)
	if _, rooms := has(held); len(rooms) != 1 || rooms[0] != garden {
		t.Errorf("Ana's device, which has the keys up to %d, is given those of chats %v, not of %d", held, rooms, garden)
	}
}

// TestShareWordsArrive: that a share was taken back is said again by a job
// when the other server is away.
func TestShareWordsArrive(t *testing.T) {
	ctx := context.Background()
	here, there, _ := twoServers(t)
	here.user("dan", false, "user")
	there.user("ana", false, "user")
	dan, ana := here.client(), there.client()
	must(t, dan.signin("dan", pw), 200)
	must(t, ana.signin("ana", pw), 200)
	must(t, dan.put("/plan.txt", "by train"), 200)
	id := int64(must(t, dan.do("POST", "/api/v1/shares", map[string]any{"path": "/plan.txt", "type": "remote", "with": "ana@" + there.base, "permissions": 1}), 201).body["id"].(float64))
	var secret string
	if err := here.app.Pool.QueryRow(ctx, "SELECT token FROM shares WHERE id = $1", id).Scan(&secret); err != nil || secret == "" {
		t.Fatalf("the share's secret: %q %v", secret, err)
	}
	start := there.stop(t)
	must(t, dan.do("DELETE", "/api/v1/shares/"+itoa(id), nil), 204)
	waiting := func() int64 {
		return here.dbCount("SELECT count(*) FROM jobs WHERE kind = 'shares.tell' AND state = 'pending'")
	}
	eventually(t, "it is to be said again", 10*time.Second, func() bool { return waiting() == 1 })
	if n := here.dbCount("SELECT count(*) FROM jobs WHERE kind = 'shares.tell' AND payload::text LIKE '%' || $1 || '%'", secret); n != 0 {
		t.Error("the share's secret stands in the job")
	}
	start()
	if _, err := here.app.Pool.Exec(ctx, "UPDATE jobs SET run_at = now() WHERE kind = 'shares.tell'"); err != nil {
		t.Fatal(err)
	}
	here.runJobs()
	eventually(t, "the other server heard", 20*time.Second, func() bool {
		return len(must(t, ana.do("GET", "/api/v1/shares/remote", nil), 200).body["shares"].([]any)) == 0
	})
}

// TestListWaitsForNoServer: a folder another server shared, not opened yet
// and its server hanging, does not hold up the person's own files; it is in
// the list once the server answers.
func TestListWaitsForNoServer(t *testing.T) {
	const firstLook = 700 * time.Millisecond // internal/files firstlook.go
	here, there, _ := twoServers(t)
	here.user("dan", false, "user")
	there.user("ana", false, "user")
	dan, ana := here.client(), there.client()
	must(t, dan.signin("dan", pw), 200)
	must(t, ana.signin("ana", pw), 200)
	must(t, ana.put("/own.txt", "mine"), 200)
	must(t, dan.put("/plan.txt", "by train"), 200)
	must(t, dan.do("POST", "/api/v1/shares", map[string]any{"path": "/plan.txt", "type": "remote", "with": "ana@" + there.base, "permissions": 1}), 201)
	var id string
	eventually(t, "it arrives", 10*time.Second, func() bool {
		in := must(t, ana.do("GET", "/api/v1/shares/remote", nil), 200).body["shares"].([]any)
		if len(in) == 1 {
			id = itoa(int64(in[0].(map[string]any)["id"].(float64)))
		}
		return len(in) == 1
	})
	must(t, ana.do("POST", "/api/v1/shares/remote/"+id+"/accept", nil), 204)
	if _, err := there.app.Pool.Exec(context.Background(), "DELETE FROM fs_entries WHERE storage_key = 'remote:' || $1", id); err != nil {
		t.Fatal(err)
	}
	names := func() string {
		out := ""
		for _, e := range must(t, ana.do("GET", "/api/v1/files/list?path=/", nil), 200).body["children"].([]any) {
			out += e.(map[string]any)["name"].(string) + " "
		}
		return out
	}
	// It takes connections and says nothing.
	at := here.srv.Listener.Addr().String()
	start := here.stop(t)
	var mute net.Listener
	soon(t, "the address is free", func() (ok bool) { var err error; mute, err = net.Listen("tcp", at); return err == nil })
	for range 3 {
		at := time.Now()
		if got := names(); !strings.Contains(got, "own.txt") {
			t.Errorf("her own files are missing: %s", got)
		}
		if took := time.Since(at); took > 2*time.Second {
			t.Errorf("her own files took %v", took)
		}
	}
	_ = mute.Close()
	start()
	eventually(t, "the shared file is there", 60*time.Second, func() bool { return strings.Contains(names(), "plan") })

	// Seen once, it is listed as it was, and its server is not asked.
	start = here.stop(t)
	soon(t, "the address is free", func() (ok bool) { var err error; mute, err = net.Listen("tcp", at); return err == nil })
	began := time.Now()
	if got := names(); !strings.Contains(got, "plan") || time.Since(began) > firstLook {
		t.Errorf("after %v: %s", time.Since(began), got)
	}
	_ = mute.Close()
	start()
}
