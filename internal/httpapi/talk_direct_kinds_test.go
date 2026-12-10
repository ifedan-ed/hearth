package httpapi_test

import (
	"sync"
	"testing"

	"hearth/internal/db"
)

// Two direct chats per pair, one of each kind (decisions.md, "Two direct
// chats per pair"): a request for a kind opens that kind's chat, making
// it when missing; a request with no kind (a client from before both
// kinds) opens the one that exists, Standard first, and makes the
// default (Encrypted) only when there is none. The answer stays {id}:
// the installed apps read nothing else.

// openDirect asks for a's direct chat with peer; standard nil leaves the
// kind out, as an older client does.
func openDirect(t *testing.T, a *talker, peer int64, standard *bool) int64 {
	t.Helper()
	body := map[string]any{"kind": "direct", "members": []int64{peer}}
	if standard != nil {
		body["standard"] = *standard
	}
	r := must(t, a.do("POST", "/api/v1/talk/rooms", body), 200)
	if len(r.body) != 1 || r.body["id"] == nil {
		t.Fatalf("the answer changed shape: %s", r.raw)
	}
	return int64(r.body["id"].(float64))
}

func TestTalkDirectKinds(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carol")
	yes, no := true, false

	// Both kinds with one person: two chats, each of its kind.
	sealed := openDirect(t, a, b.p.User, &no)
	open := openDirect(t, a, b.p.User, &yes)
	if sealed == open {
		t.Fatalf("one chat %d for both kinds", sealed)
	}
	for room, want := range map[int64]bool{sealed: false, open: true} {
		v := listRoom(t, b, room)
		if v == nil || v["standard"] != want || v["peer"].(map[string]any)["username"] != "alice" {
			t.Fatalf("room %d in bob's list: %v (standard %v wanted)", room, v, want)
		}
	}
	// Asked again, by either person: the chat of the kind asked for.
	for _, x := range []struct {
		who  *talker
		peer int64
		kind *bool
		want int64
	}{{a, b.p.User, &no, sealed}, {a, b.p.User, &yes, open}, {b, a.p.User, &no, sealed}, {b, a.p.User, &yes, open},
		// No kind: the one that exists, Standard first.
		{a, b.p.User, nil, open}, {b, a.p.User, nil, open}} {
		if got := openDirect(t, x.who, x.peer, x.kind); got != x.want {
			t.Fatalf("asked %v: room %d, want %d", x.kind, got, x.want)
		}
	}
	// The first chat keeps the pair's old key, which a release from
	// before both kinds looks up; the second has its kind after it.
	keys := map[int64]string{}
	for _, id := range []int64{sealed, open} {
		var k string
		if err := e.app.Pool.QueryRow(t.Context(), `SELECT direct_key FROM talk_rooms WHERE id = $1`, id).Scan(&k); err != nil {
			t.Fatal(err)
		}
		keys[id] = k
	}
	low, high := a.p.User, b.p.User
	if low > high {
		low, high = high, low
	}
	pairKey := itoa(low) + ":" + itoa(high)
	if keys[sealed] != pairKey || keys[open] != pairKey+":standard" {
		t.Fatalf("keys %v, want %q and %q", keys, pairKey, pairKey+":standard")
	}
	// The database holds one of each kind per pair, whatever writes it.
	_, err := e.app.Pool.Exec(t.Context(), `INSERT INTO talk_rooms (kind, direct_key, members, standard) VALUES ('direct', $1, 2, true)`, pairKey+":other")
	if !db.IsUniqueViolation(err) {
		t.Fatalf("a second Standard chat for the pair was stored: %v", err)
	}

	// An older client with one chat there: no kind gives it, Encrypted
	// as it is; nothing new is made.
	first := openDirect(t, a, c.p.User, nil)
	if listRoom(t, a, first)["standard"] != false {
		t.Fatal("a direct chat made with no kind is not Encrypted")
	}
	if again := openDirect(t, c, a.p.User, nil); again != first {
		t.Fatalf("no kind made a second chat %d (first %d)", again, first)
	}
	if again := openDirect(t, c, a.p.User, &no); again != first {
		t.Fatalf("Encrypted asked: %d, want %d", again, first)
	}
	second := openDirect(t, c, a.p.User, &yes)
	if second == first || listRoom(t, a, second)["standard"] != true {
		t.Fatalf("Standard asked: %d (Encrypted is %d)", second, first)
	}
	var n int
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM talk_rooms WHERE kind = 'direct'`).Scan(&n)
	if n != 4 {
		t.Fatalf("%d direct rooms, want 4", n)
	}

	// A hidden chat comes back when it is asked for again, only that one.
	must(t, a.do("PUT", "/api/v1/talk/rooms/"+itoa(sealed)+"/hide", nil), 204)
	must(t, a.do("PUT", "/api/v1/talk/rooms/"+itoa(open)+"/hide", nil), 204)
	if openDirect(t, a, b.p.User, &no) != sealed || listRoom(t, a, sealed) == nil || listRoom(t, a, open) != nil {
		t.Fatal("asking for the Encrypted chat did not bring back exactly it")
	}
}

// TestTalkDirectKindsAtOnce: both people starting both kinds at the same
// moment end with one chat of each kind, never more and never an error.
func TestTalkDirectKindsAtOnce(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	yes, no := true, false
	type got struct {
		standard bool
		id       int64
	}
	// A client of its own for each request (a client is one browser:
	// not to be shared between goroutines), half of them each person's.
	clients := make([]*client, 12)
	for i := range clients {
		clients[i] = e.client()
		name := "alice"
		if i%2 == 1 {
			name = "bob"
		}
		must(t, clients[i].signin(name, pw), 200)
	}
	var mu sync.Mutex
	var all []got
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			who, peer := clients[i], b.p.User
			if i%2 == 1 {
				peer = a.p.User
			}
			kind := &no
			if i%4 >= 2 {
				kind = &yes
			}
			r := who.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "direct", "members": []int64{peer}, "standard": *kind})
			if r.status != 200 {
				t.Errorf("status %d: %s", r.status, r.raw)
				return
			}
			mu.Lock()
			all = append(all, got{*kind, int64(r.body["id"].(float64))})
			mu.Unlock()
		}()
	}
	wg.Wait()
	ids := map[bool]map[int64]bool{true: {}, false: {}}
	for _, g := range all {
		ids[g.standard][g.id] = true
	}
	if len(ids[true]) != 1 || len(ids[false]) != 1 {
		t.Fatalf("rooms by kind: %v", ids)
	}
	var n int
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM talk_rooms WHERE kind = 'direct'`).Scan(&n)
	if n != 2 {
		t.Fatalf("%d direct rooms, want 2", n)
	}
}
