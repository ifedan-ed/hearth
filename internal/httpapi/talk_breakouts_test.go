package httpapi_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Breakout rooms in Talk's calls (internal/talk breakouts.go): only a
// host splits a call, at random or by hand; each person's token opens
// their own room alone while a host may visit any; a host's broadcast
// tickets are hidden and data only; seats and the timer change the plan
// and every room hears its version; the timer brings everyone back;
// moving between rooms never ends the call, and the call ends with its
// breakout rooms closed. A meeting's call the same, with a guest.

// roomHook posts a LiveKit webhook about one LiveKit room by its name.
func roomHook(t *testing.T, c *client, event, room string, user int64) {
	t.Helper()
	body := fmt.Sprintf(`{"event":%q,"room":{"name":%q},"participant":{"identity":"%d"},"id":"EV_2","createdAt":"%d"}`, event, room, user, time.Now().Unix())
	sum := sha256.Sum256([]byte(body))
	tok, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"iss": lkKey, "exp": time.Now().Add(time.Minute).Unix(),
		"sha256": base64.StdEncoding.EncodeToString(sum[:])}).SignedString([]byte(lkSecret))
	res, _ := c.raw("POST", "/api/v1/talk/calls/hook", bytes.NewReader([]byte(body)), map[string]string{"Authorization": tok, "Content-Type": "application/webhook+json"})
	if res.StatusCode != 204 && res.StatusCode != 200 {
		t.Fatalf("webhook %s %s: %d", event, room, res.StatusCode)
	}
}

// in says who LiveKit has in one LiveKit room by its name (none: no room).
func (lk *liveKitStandIn) in(room string, users ...int64) {
	lk.mu.Lock()
	defer lk.mu.Unlock()
	if len(users) == 0 {
		delete(lk.rooms, room)
		return
	}
	ids := make([]string, len(users))
	for i, u := range users {
		ids[i] = strconv.FormatInt(u, 10)
	}
	lk.rooms[room] = ids
}

// claimsOf reads a LiveKit token Hearth made.
func claimsOf(t *testing.T, tok string) (jwt.MapClaims, map[string]any) {
	t.Helper()
	var c jwt.MapClaims
	if _, err := jwt.ParseWithClaims(tok, &c, func(*jwt.Token) (any, error) { return []byte(lkSecret), nil }, jwt.WithIssuer(lkKey)); err != nil {
		t.Fatalf("token: %v", err)
	}
	return c, c["video"].(map[string]any)
}

// seatOf is the room the plan puts who in (-1: not placed).
func seatOf(b map[string]any, who int64) int {
	for _, s := range b["seats"].([]any) {
		s := s.(map[string]any)
		if int64(s["who"].(float64)) == who {
			return int(s["room"].(float64))
		}
	}
	return -1
}

func TestTalkBreakouts(t *testing.T) {
	e, lk := callsEnv(t)
	s := startCall(t, e, "group", "")
	d := newTalker(t, e, "dora")
	addMember(t, e, s.room, d.p.User)
	s.joined(t, e, s.a.p.User, s.b.p.User, s.c.p.User, d.p.User)
	base := fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/breakouts", s.room, s.call)
	main := fmt.Sprintf("hearth-call-%d", s.call)
	room := func(n int) string { return fmt.Sprintf("%s-r%d", main, n) }

	// Not split yet: closed, everyone in the main room, Alice (who
	// started the call and owns the chat) the host.
	b0 := must(t, s.b.do("GET", base, nil), 200).body
	if b0["open"] != false || b0["rooms"].(float64) != 0 || b0["host"] != false || len(b0["people"].([]any)) != 4 || b0["room"].(float64) != 0 ||
		fmt.Sprint(b0["hosts"]) != fmt.Sprintf("[%d]", s.a.p.User) {
		t.Fatalf("before: %v", b0)
	}
	// Only the host splits it, and into 1 to 50 rooms.
	must(t, s.b.do("POST", base, map[string]any{"rooms": 2, "random": true}), 403)
	if r := s.a.do("POST", base, map[string]any{"rooms": 51, "random": true}); r.status != 422 && r.status != 400 {
		t.Fatalf("51 rooms: %d", r.status)
	}

	// At random into two rooms: the three others dealt two and one, the
	// host in the main room; every room hears the plan changed.
	open := must(t, s.a.do("POST", base, map[string]any{"rooms": 2, "random": true, "minutes": 10}), 200).body
	counts := map[int]int{}
	for _, who := range []int64{s.b.p.User, s.c.p.User, d.p.User} {
		counts[seatOf(open, who)]++
	}
	if open["open"] != true || open["rooms"].(float64) != 2 || counts[1] != 2 || counts[2] != 1 || seatOf(open, s.a.p.User) != -1 ||
		open["host"] != true || open["room"].(float64) != 0 || open["endsAt"] == nil {
		t.Fatalf("opened: %v (%v)", open, counts)
	}
	// Told in the background: waited for a moment.
	for _, r := range []string{main, room(1), room(2)} {
		for i := 0; i < 50 && !strings.Contains(lk.told(), r+"/hearth.breakouts"); i++ {
			time.Sleep(20 * time.Millisecond)
		}
		if !strings.Contains(lk.told(), r+"/hearth.breakouts") {
			t.Fatalf("%s not told: %s", r, lk.told())
		}
	}

	// By hand instead: Bob and Carl in room 1, Dora in room 2.
	byHand := must(t, s.a.do("POST", base, map[string]any{"rooms": 2, "seats": []map[string]any{
		{"who": s.b.p.User, "room": 1}, {"who": s.c.p.User, "room": 1}, {"who": d.p.User, "room": 2}}}), 200).body
	if seatOf(byHand, s.b.p.User) != 1 || seatOf(byHand, s.c.p.User) != 1 || seatOf(byHand, d.p.User) != 2 || byHand["endsAt"] != nil ||
		byHand["version"].(float64) <= open["version"].(float64) {
		t.Fatalf("by hand: %v", byHand)
	}
	if r := s.a.do("POST", base, map[string]any{"rooms": 2, "seats": []map[string]any{{"who": s.b.p.User, "room": 3}}}); r.status != 422 {
		t.Fatalf("a seat in room 3 of 2: %d", r.status)
	}

	// Bob's view: his room. His token opens room 1 alone.
	bv := must(t, s.b.do("GET", base, nil), 200).body
	if bv["room"].(float64) != 1 || bv["host"] != false {
		t.Fatalf("bob's view: %v", bv)
	}
	j := must(t, s.b.do("POST", base+"/join", map[string]any{"room": 1}), 200).body
	c, v := claimsOf(t, j["token"].(string))
	if v["room"] != room(1) || c["sub"] != strconv.FormatInt(s.b.p.User, 10) || v["roomJoin"] != true || v["canPublish"] != true || v["hidden"] != nil {
		t.Fatalf("bob's token: %v", c)
	}
	must(t, s.b.do("POST", base+"/join", map[string]any{"room": 2}), 422)
	must(t, s.b.do("POST", base+"/join", map[string]any{"room": 0}), 422)
	// The host visits any room, and the main room.
	for _, n := range []int{0, 1, 2} {
		j := must(t, s.a.do("POST", base+"/join", map[string]any{"room": n}), 200).body
		if _, v := claimsOf(t, j["token"].(string)); v["room"] != map[int]string{0: main, 1: room(1), 2: room(2)}[n] {
			t.Fatalf("visit %d: %v", n, v)
		}
	}
	must(t, s.a.do("POST", base+"/join", map[string]any{"room": 3}), 422)

	// Broadcast tickets: the host's only, one per room, hidden and data
	// only, under an identity that is never a person's.
	must(t, s.b.do("POST", base+"/relay", nil), 403)
	relay := must(t, s.a.do("POST", base+"/relay", nil), 200).body
	tickets := relay["tickets"].([]any)
	if len(tickets) != 3 || relay["url"] != "wss://calls.example.test" {
		t.Fatalf("relay: %v", relay)
	}
	for i, tk := range tickets {
		tk := tk.(map[string]any)
		c, v := claimsOf(t, tk["token"].(string))
		if int(tk["room"].(float64)) != i || v["hidden"] != true || v["canPublish"] != false || v["canSubscribe"] != false || v["canPublishData"] != true ||
			c["sub"] != fmt.Sprintf("relay-%d", s.a.p.User) || v["room"] != map[int]string{0: main, 1: room(1), 2: room(2)}[i] {
			t.Fatalf("ticket %d: %v", i, c)
		}
	}

	// Moving between rooms is not leaving the call: Bob leaves the main
	// room and comes into room 1; Carl and Dora too; the main room's
	// LiveKit room closes with only Alice gone elsewhere for a moment.
	lk.in(main, s.a.p.User)
	lk.in(room(1), s.b.p.User, s.c.p.User)
	lk.in(room(2), d.p.User)
	for _, u := range []int64{s.b.p.User, s.c.p.User, d.p.User} {
		roomHook(t, e.client(), "participant_left", main, u)
	}
	roomHook(t, e.client(), "participant_joined", room(1), s.b.p.User)
	roomHook(t, e.client(), "room_finished", room(2), 0)
	if people := callPeople(t, s); people != 4 {
		t.Fatalf("people after moving: %d", people)
	}
	// A late joiner: Eve comes into the main room; placed by the host.
	ev := newTalker(t, e, "eve")
	addMember(t, e, s.room, ev.p.User)
	lk.in(main, s.a.p.User, ev.p.User)
	roomHook(t, e.client(), "participant_joined", main, ev.p.User)
	late := must(t, s.a.do("GET", base, nil), 200).body
	if seatOf(late, ev.p.User) != -1 || len(late["people"].([]any)) != 5 {
		t.Fatalf("late: %v", late)
	}
	must(t, ev.do("PUT", base+"/seats", map[string]any{"seats": []map[string]any{{"who": ev.p.User, "room": 1}}}), 403)
	placed := must(t, s.a.do("PUT", base+"/seats", map[string]any{"seats": []map[string]any{{"who": ev.p.User, "room": 2}}}), 200).body
	if seatOf(placed, ev.p.User) != 2 {
		t.Fatalf("placed: %v", placed)
	}
	if must(t, ev.do("GET", base, nil), 200).body["room"].(float64) != 2 {
		t.Fatal("eve's room")
	}

	// Someone gone from every room is out of the call; the call goes on.
	lk.in(room(2), ev.p.User)
	roomHook(t, e.client(), "participant_left", room(2), d.p.User)
	if people := callPeople(t, s); people != 4 {
		t.Fatalf("people after dora left: %d", people)
	}
	// The sweep counts every room: nobody in the main room is no end.
	lk.in(main)
	if n, err := e.app.Talk.SweepCalls(t.Context()); err != nil || n != 0 {
		t.Fatalf("sweep with people in breakout rooms: %d %v", n, err)
	}

	// The timer: set by the host; run out, the first device asking
	// finds everyone back in the main room.
	must(t, s.b.do("PUT", base+"/timer", map[string]any{"minutes": 5}), 403)
	timed := must(t, s.a.do("PUT", base+"/timer", map[string]any{"minutes": 5}), 200).body
	if timed["endsAt"] == nil {
		t.Fatalf("timer: %v", timed)
	}
	if _, err := e.app.Pool.Exec(t.Context(), `UPDATE talk_breakouts SET ends_at = now() - interval '1 second' WHERE call_id = $1`, s.call); err != nil {
		t.Fatal(err)
	}
	back := must(t, s.b.do("GET", base, nil), 200).body
	if back["open"] != false || back["room"].(float64) != 0 || back["endsAt"] != nil {
		t.Fatalf("after the timer: %v", back)
	}
	// Closed: back to the main room only; seats and tickets refused.
	must(t, s.b.do("POST", base+"/join", map[string]any{"room": 1}), 422)
	must(t, s.b.do("POST", base+"/join", map[string]any{"room": 0}), 200)
	must(t, s.a.do("POST", base+"/join", map[string]any{"room": 1}), 422)
	must(t, s.a.do("PUT", base+"/seats", map[string]any{"seats": []map[string]any{{"who": ev.p.User, "room": 1}}}), 409)
	must(t, s.a.do("POST", base+"/relay", nil), 409)

	// Opened again, then the host's close: everyone back at once.
	must(t, s.a.do("POST", base, map[string]any{"rooms": 3, "random": true}), 200)
	closed := must(t, s.a.do("POST", base+"/close", nil), 200).body
	if closed["open"] != false || closed["rooms"].(float64) != 3 {
		t.Fatalf("closed: %v", closed)
	}
	// The timer's sweep: an open plan past its end is closed by the sweep
	// when nobody asked.
	must(t, s.a.do("POST", base, map[string]any{"rooms": 2, "random": true, "minutes": 1}), 200)
	if _, err := e.app.Pool.Exec(t.Context(), `UPDATE talk_breakouts SET ends_at = now() - interval '1 second' WHERE call_id = $1`, s.call); err != nil {
		t.Fatal(err)
	}
	lk.in(main, s.a.p.User)
	if _, err := e.app.Talk.SweepCalls(t.Context()); err != nil {
		t.Fatal(err)
	}
	var open2 bool
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT open FROM talk_breakouts WHERE call_id = $1`, s.call).Scan(&open2)
	if open2 {
		t.Fatal("the sweep left a timed-out plan open")
	}

	// The call ends: every one of its LiveKit rooms closes.
	s.leave(t, s.a)
	for _, who := range []*talker{s.b, s.c, d, ev} {
		s.leave(t, who)
	}
	for _, r := range []string{main, room(1), room(2), room(3)} {
		if !strings.Contains(lk.closed(), r) {
			t.Fatalf("%s not closed: %s", r, lk.closed())
		}
	}
	must(t, s.a.do("GET", base, nil), 404)
}

// addMember puts someone in a chat as a member (no keys: the breakout
// routes read none).
func addMember(t *testing.T, e *env, room, user int64) {
	t.Helper()
	if _, err := e.app.Pool.Exec(t.Context(), `INSERT INTO talk_members (room_id, user_id, role) VALUES ($1, $2, 'member')`, room, user); err != nil {
		t.Fatal(err)
	}
}

// callPeople is how many the call has in it now.
func callPeople(t *testing.T, s callSetup) int {
	t.Helper()
	got := must(t, s.a.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/calls?seqs=%d", s.room, s.seq), nil), 200).body["calls"].([]any)
	return len(got[0].(map[string]any)["people"].([]any))
}

// TestTalkBreakoutsDirect: a call of two has none.
func TestTalkBreakoutsDirect(t *testing.T) {
	e, _ := callsEnv(t)
	s := startCall(t, e, "direct", "d")
	s.joined(t, e, s.a.p.User, s.b.p.User)
	base := fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/breakouts", s.room, s.call)
	must(t, s.a.do("POST", base, map[string]any{"rooms": 2, "random": true}), 422)
	must(t, s.a.do("POST", base+"/join", map[string]any{"room": 1}), 422)
}

// TestTalkMeetingBreakouts: a meeting's organiser splits its call, a
// guest is placed and gets their room's token alone.
func TestTalkMeetingBreakouts(t *testing.T) {
	e, lk := callsEnv(t)
	a := newTalker(t, e, "alice")
	cals := must(t, a.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)
	day := time.Now().UTC().Format("2006-01-02")
	ev := must(t, a.do("POST", fmt.Sprintf("/api/v1/pim/calendars/%d/events", int(cals[0].(map[string]any)["id"].(float64))), map[string]any{
		"title": "Workshop", "start": day + "T00:00:00", "end": day + "T23:59:00", "timeZone": "UTC", "talkMeeting": "new"}), 201).body
	meet := "/api/v1/talk/meet/" + ev["talkMeeting"].(string)
	// The door open, so the guest comes straight in.
	must(t, a.do("PUT", meet+"/door", map[string]any{"open": true}), 200)
	j := must(t, a.do("POST", meet+"/call", map[string]any{"video": false}), 200).body
	call := int64(j["call"].(map[string]any)["id"].(float64))
	anon := e.client()
	g := must(t, anon.do("POST", meet+"/guest", map[string]any{"name": "Gail"}), 200).body
	guest := map[string]string{"X-Talk-Guest": g["token"].(string), "Content-Type": "application/json"}
	gj, raw := anon.raw("POST", meet+"/call", bytes.NewReader([]byte(`{"video":false}`)), guest)
	if gj.StatusCode != 200 {
		t.Fatalf("guest call %d %s", gj.StatusCode, raw)
	}
	var gjoin struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(raw, &gjoin)
	gc, _ := claimsOf(t, gjoin.Token)
	gid, _ := strconv.ParseInt(gc["sub"].(string), 10, 64)
	hookAs(t, e.client(), lkSecret, "participant_joined", call, a.p.User)
	hookAs(t, e.client(), lkSecret, "participant_joined", call, gid)

	base := fmt.Sprintf("%s/calls/%d/breakouts", meet, call)
	// The guest is no host.
	if res, _ := anon.raw("POST", base, bytes.NewReader([]byte(`{"rooms":2,"random":true}`)), guest); res.StatusCode != 403 {
		t.Fatalf("a guest splitting: %d", res.StatusCode)
	}
	open := must(t, a.do("POST", base, map[string]any{"rooms": 2, "seats": []map[string]any{{"who": gid, "room": 2}}}), 200).body
	people := open["people"].([]any)
	if open["host"] != true || len(people) != 2 || seatOf(open, gid) != 2 {
		t.Fatalf("meeting opened: %v", open)
	}
	named := false
	for _, p := range people {
		if p := p.(map[string]any); int64(p["who"].(float64)) == gid && p["name"] == "Gail" && p["room"].(float64) == 2 {
			named = true
		}
	}
	if !named {
		t.Fatalf("the guest's line: %v", people)
	}
	res, raw := anon.raw("POST", base+"/join", bytes.NewReader([]byte(`{"room":2}`)), guest)
	if res.StatusCode != 200 {
		t.Fatalf("guest join %d %s", res.StatusCode, raw)
	}
	_ = json.Unmarshal(raw, &gjoin)
	if _, v := claimsOf(t, gjoin.Token); v["room"] != fmt.Sprintf("hearth-call-%d-r2", call) {
		t.Fatalf("guest's room: %v", v)
	}
	if res, _ := anon.raw("POST", base+"/join", bytes.NewReader([]byte(`{"room":1}`)), guest); res.StatusCode != 422 {
		t.Fatalf("guest into room 1: %d", res.StatusCode)
	}
	// Nobody with neither a session nor a guest's token.
	if res, _ := e.client().raw("GET", base, nil, nil); res.StatusCode != 401 {
		t.Fatalf("nobody: %d", res.StatusCode)
	}

	// The meeting ended: nobody stays behind in a breakout room.
	must(t, a.do("POST", meet+"/end", nil), 204)
	for n := 1; n <= 2; n++ {
		if !strings.Contains(lk.closed(), fmt.Sprintf("hearth-call-%d-r%d", call, n)) {
			t.Errorf("breakout room %d still runs; closed: %s", n, lk.closed())
		}
	}
}
