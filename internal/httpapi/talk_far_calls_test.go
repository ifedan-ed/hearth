package httpapi_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/talk/talktest"
)

// Calls in chats between servers (internal/talk farcalls.go): two or three
// whole Hearths, each with a LiveKit stand-in of its own.

const (
	callsHere  = "wss://calls.here.example"
	callsThere = "wss://calls.there.example"
)

func callServers(t *testing.T) (here, there *env, lkHere, lkThere *liveKitStandIn) {
	t.Helper()
	lkThere, on := withCalls(t, callsThere)
	there = anotherServer(t, 1, on)
	lkHere, on = withCalls(t, callsHere)
	return newEnv(t, on, federated), there, lkHere, lkThere
}

// callNotice writes a call's notice in a Standard chat, and gives the answer.
func (tk *talker) callNotice(room, ref int64, payload string) resp {
	return tk.post(room, plainBody(room, tk.p.User, 5, ref, payload))
}

const aCall = `{"v":1,"notice":"call","video":true,"key":"c2VjcmV0"}`

// startCall starts a call in a Standard chat, and gives the answer.
func (tk *talker) startCall(t *testing.T, room int64) map[string]any {
	t.Helper()
	seq := must(t, tk.callNotice(room, 0, aCall), 200).body["seq"]
	return must(t, tk.do("POST", roomPath(room, "/calls"), map[string]any{"seq": seq, "video": true}), 200).body
}

func callID(j map[string]any) int64 { return int64(j["call"].(map[string]any)["id"].(float64)) }

// callIn is the call going on in a chat as somebody's list has it: "people
// joined", with "answered" when it was; "" for none.
func callIn(t *testing.T, tk *talker, room int64) string {
	t.Helper()
	c, _ := listRoom(t, tk, room)["call"].(map[string]any)
	if c == nil {
		return ""
	}
	out := fmt.Sprintf("%d %d", len(c["people"].([]any)), len(c["joined"].([]any)))
	if c["answeredAt"] != nil {
		out += " answered"
	}
	return out
}

// ticket reads a token made with the stand-in's key: whose, and for which
// room.
func ticket(t *testing.T, j map[string]any) (who, room string) {
	t.Helper()
	var c jwt.MapClaims
	if _, err := jwt.ParseWithClaims(j["token"].(string), &c, func(*jwt.Token) (any, error) { return []byte(lkSecret), nil }, jwt.WithIssuer(lkKey)); err != nil {
		t.Fatalf("token: %v", err)
	}
	if c["exp"].(float64)-float64(time.Now().Unix()) > 301 {
		t.Errorf("a token for longer than five minutes: %v", c)
	}
	return c["sub"].(string), c["video"].(map[string]any)["room"].(string)
}

func TestCallsBetweenServers(t *testing.T) {
	ctx := context.Background()
	here, there, lkHere, lkThere := callServers(t)
	dan, ana := newTalker(t, here, "dan"), newTalker(t, there, "ana")
	here.setProfile("dan", "Dan Reyes", "dan@example.org")
	there.setProfile("ana", "Ana Sousa", "ana@example.org")
	phonesHere, phonesThere := &rang{}, &rang{}
	here.app.Talk.SetPhones(phonesHere)
	there.app.Talk.SetPhones(phonesThere)
	policy := func(c *client) string {
		res, _ := c.raw("GET", "/", nil, nil)
		return res.Header.Get("Content-Security-Policy")
	}
	if p := policy(ana.client); strings.Contains(p, "calls.here.example") || !strings.Contains(p, callsThere) {
		t.Errorf("the page's policy before there is a chat: %s", p)
	}

	at := startFar(t, dan.client, "ana@"+there.base)
	// Nobody is called who did not accept yet.
	if r := dan.callNotice(at, 0, aCall); r.status != 409 {
		t.Errorf("called before they accepted: %d %s", r.status, r.raw)
	}
	in := acceptFar(t, ana.client, "dan@"+here.base)
	soon(t, "both can call", func() bool {
		return listRoom(t, ana, in)["calls"] == true && listRoom(t, dan, at)["calls"] == true && peerOf(listRoom(t, dan, at))["state"] == nil
	})
	// Ana's page may reach the host's calls, and nobody else's page may.
	if p := policy(ana.client); !strings.Contains(p, "connect-src 'self' "+callsHere+" https://calls.here.example") {
		t.Errorf("Ana's page's policy: %s", p)
	}
	if got := fmt.Sprint(must(t, ana.do("GET", "/api/v1/auth/me", nil), 200).body["callServers"]); got != "["+callsHere+"]" {
		t.Errorf("Ana's call servers: %s", got)
	}
	there.user("bo", false, "user")
	bo := there.client()
	must(t, bo.signin("bo", pw), 200)
	for name, c := range map[string]*client{"Bo's": bo, "nobody's": there.client(), "Dan's": dan.client} {
		if p := policy(c); strings.Contains(p, "calls.here.example") == (name != "Dan's") || strings.Contains(p, "calls.there.example") == (name == "Dan's") {
			t.Errorf("%s page's policy: %s", name, p)
		}
	}

	// Ana calls: the host carries it, and rings Dan.
	number := here.user2id(t, "@ana@"+there.base)
	j := ana.startCall(t, in)
	call := callID(j)
	who, room := ticket(t, j)
	if who != itoa(number) || j["url"] != callsHere {
		t.Fatalf("Ana's way in: %s %v", who, j["url"])
	}
	// The others in the call see her name, not her address.
	if said, _ := base64.RawURLEncoding.DecodeString(strings.Split(j["token"].(string), ".")[1]); !strings.Contains(string(said), `"name":"Ana Sousa"`) {
		t.Errorf("Ana's token: %s", said)
	}
	soon(t, "Dan's phones ring", func() bool { return len(phonesHere.all()) == 1 })
	var onHost int64
	if _, err := fmt.Sscanf(room, "hearth-call-%d", &onHost); err != nil {
		t.Fatal(err)
	}
	if got, want := phonesHere.all()[0], fmt.Sprintf(`[%d] {"room":%d,"call":%d,"caller":"Ana Sousa","video":true,"state":"ring"}`, dan.p.User, at, onHost); got != want {
		t.Errorf("rang %s, want %s", got, want)
	}
	hook := func(event string, user int64) {
		t.Helper()
		if st := hookAs(t, here.client(), lkSecret, event, onHost, user); st != 204 && st != 200 {
			t.Fatalf("webhook: %d", st)
		}
	}
	hook("participant_joined", number)
	soon(t, "Ana is in it at hers", func() bool { return callIn(t, ana, in) == "1 1" })
	must(t, dan.do("POST", roomPath(at, "/calls/"+itoa(onHost)+"/join"), nil), 200)
	hook("participant_joined", dan.p.User)
	soon(t, "answered at Ana's", func() bool { return callIn(t, ana, in) == "2 2 answered" })
	// A page loaded again comes back in with another token.
	if again, _ := ticket(t, must(t, ana.do("POST", roomPath(in, "/calls/"+itoa(call)+"/join"), nil), 200).body); again != who {
		t.Errorf("back in as %s", again)
	}
	// No breakout rooms there.
	for tk, path := range map[*talker]string{ana: roomPath(in, "/calls/"+itoa(call)), dan: roomPath(at, "/calls/"+itoa(onHost))} {
		if r := tk.do("GET", path+"/breakouts", nil); r.status != 409 || r.code() != "talk_only_here" {
			t.Errorf("breakout rooms: %d %s", r.status, r.raw)
		}
	}
	// Ana hangs up: over for both.
	if c := must(t, ana.do("POST", roomPath(in, "/calls/"+itoa(call)+"/leave"), nil), 200).body; c["endedAt"] == nil {
		t.Errorf("hung up: %v", c)
	}
	if callIn(t, dan, at) != "" || callIn(t, ana, in) != "" || lkHere.closed() != "["+room+"]" {
		t.Errorf("after hanging up: %q %q %s", callIn(t, dan, at), callIn(t, ana, in), lkHere.closed())
	}
	line := must(t, ana.do("GET", roomPath(in, "/calls?seqs="+itoa(int64(j["call"].(map[string]any)["startSeq"].(float64)))), nil), 200).body["calls"].([]any)
	if len(line) != 1 || int64(line[0].(map[string]any)["startedBy"].(float64)) != ana.p.User || len(line[0].(map[string]any)["joined"].([]any)) != 2 {
		t.Errorf("the call's line at Ana's: %v", line)
	}
	if got := phonesThere.all(); len(got) != 0 {
		t.Errorf("Ana's own phones: %q", got)
	}

	// Dan calls, and Ana says no.
	d := callID(dan.startCall(t, at))
	soon(t, "Ana's phones ring", func() bool { return len(phonesThere.all()) == 1 })
	if got := phonesThere.all()[0]; !strings.Contains(got, `"caller":"Dan Reyes","video":true,"state":"ring"`) {
		t.Errorf("Ana's phones: %s", got)
	}
	bell := string(must(t, ana.do("GET", "/api/v1/notifications", nil), 200).raw)
	if !strings.Contains(bell, "ideo call from Dan Reyes") {
		t.Errorf("Ana's bell: %s", bell)
	}
	ringing := int64(listRoom(t, ana, in)["call"].(map[string]any)["id"].(float64))
	must(t, ana.do("POST", roomPath(in, "/calls/"+itoa(ringing)+"/decline"), nil), 204)
	if callIn(t, dan, at) != "" {
		t.Error("Dan's goes on after a no")
	}
	soon(t, "over at Ana's", func() bool { return callIn(t, ana, in) == "" })
	if got := phonesThere.all(); len(got) != 2 || !strings.HasSuffix(got[1], `"state":"answered"} but this device`) {
		t.Errorf("Ana's phones after a no: %q", got)
	}

	// That a call is over does not come through: Ana's server asks.
	d = callID(dan.startCall(t, at))
	soon(t, "the call is at Ana's", func() bool { return callIn(t, ana, in) != "" })
	if _, err := here.app.Pool.Exec(ctx, "UPDATE talk_calls SET ended_at = now() WHERE id = $1", d); err != nil {
		t.Fatal(err)
	}
	if _, err := there.app.Pool.Exec(ctx, "UPDATE talk_calls SET started_at = now() - interval '2 minutes', answered_at = now() WHERE ended_at IS NULL"); err != nil {
		t.Fatal(err)
	}
	sweepFar(t, there)
	if got := callIn(t, ana, in); got != "" {
		t.Errorf("after asking: %s", got)
	}
	// Nor is Ana's LiveKit asked about any of it.
	if _, err := there.app.Talk.SweepCalls(ctx); err != nil || lkThere.closed() != "[]" {
		t.Errorf("Ana's LiveKit: %s %v", lkThere.closed(), err)
	}

	// Pressed at the same moment: one call.
	one, two := ana.startCall(t, in), dan.startCall(t, at)
	_, a := ticket(t, one)
	if _, b := ticket(t, two); a != b {
		t.Errorf("two calls: %s and %s", a, b)
	}
	must(t, dan.do("POST", roomPath(at, "/calls/"+itoa(callID(two))+"/end"), nil), 200)
	soon(t, "ended at Ana's", func() bool { return callIn(t, ana, in) == "" })

	// The host is away: no call, and nothing of one in the chat.
	start := here.stop(t)
	if r := ana.callNotice(in, 0, aCall); r.status != 409 || r.code() != "talk_server_away" {
		t.Errorf("called while the host is away: %d %s", r.status, r.raw)
	}
	start()
	same(t, here, at, there, in)
}

// user2id is somebody's number on a server, by username.
func (e *env) user2id(t *testing.T, username string) int64 {
	t.Helper()
	var id int64
	if err := e.app.Pool.QueryRow(context.Background(), "SELECT id FROM users WHERE username = $1", username).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestCallsNotThere: a server without calls is not called.
func TestCallsNotThere(t *testing.T) {
	there := anotherServer(t, 1, talkOn)
	_, on := withCalls(t, callsHere)
	here := newEnv(t, on, federated)
	dan, ana := newTalker(t, here, "dan"), newTalker(t, there, "ana")
	at := startFar(t, dan.client, "ana@"+there.base)
	in := acceptFar(t, ana.client, "dan@"+here.base)
	soon(t, "accepted", func() bool { return peerOf(listRoom(t, dan, at))["state"] == nil })
	if r := dan.callNotice(at, 0, aCall); r.status != 409 || r.code() != "talk_no_calls_there" {
		t.Errorf("Dan calls: %d %s", r.status, r.raw)
	}
	if r := ana.callNotice(in, 0, aCall); r.status != 404 || r.code() != "talk_calls_off" {
		t.Errorf("Ana calls: %d %s", r.status, r.raw)
	}
	if listRoom(t, ana, in)["calls"] == true {
		t.Error("Ana is offered calls")
	}
}

// TestEncryptedCallBetweenServers: a call in an Encrypted group of three
// servers, and somebody taken out during it.
func TestEncryptedCallBetweenServers(t *testing.T) {
	here, there, lkHere, _ := callServers(t)
	_, on := withCalls(t, "wss://calls.third.example")
	third := anotherServer(t, 2, on)
	phones := &rang{}
	third.app.Talk.SetPhones(phones)
	dan, ana, cy := newTalker(t, here, "dan"), newTalker(t, there, "ana"), newTalker(t, third, "cy")
	member := map[*talker]int64{}
	for tk, address := range map[*talker]string{ana: "ana@" + there.base, cy: "cy@" + third.base} {
		at := startFar(t, dan.client, address)
		acceptFar(t, tk.client, "dan@"+here.base)
		soon(t, "accepted", func() bool { return peerOf(farRoom(t, dan.client, at))["state"] == nil })
		member[tk] = peerIn(t, dan, at)
	}
	at := createRoom(t, dan, "group", "Harbour")
	must(t, dan.do("POST", roomPath(at, "/members"), map[string]any{"joiners": []map[string]any{{"user": member[ana]}, {"user": member[cy]}}}), 204)
	in, cin := farGroupOf(t, ana, "Harbour"), farGroupOf(t, cy, "Harbour")
	keys := map[int32][]byte{}
	d, a, c := sealedAt(t, dan, at), sealedAt(t, ana, in), sealedAt(t, cy, cin)
	soon(t, "all three at Ana's", func() bool { return strings.Count(inGroup(t, ana, in), ",") == 2 })
	must(t, d.write(t, keys, "One", true), 200)
	soon(t, "the key is everywhere", func() bool { return a.holds(t) == 1 && c.holds(t) == 1 })

	notice := func(s *farDevice, gen int32, ref int64, payload string) int64 {
		t.Helper()
		body := s.as().Seal(keys[gen], talktest.Head{Kind: 5, Room: s.number, Generation: gen, Ref: ref}, []byte(payload))
		return int64(must(t, s.do("POST", roomPath(s.room, "/messages"), map[string]any{"body": body}), 200).body["seq"].(float64))
	}
	heard, stop := openStream(t, ana.client)
	defer stop()
	first := notice(a, 1, 0, aCall)
	j := must(t, ana.do("POST", roomPath(in, "/calls"), map[string]any{"seq": first, "video": false}), 200).body
	_, room := ticket(t, j)
	soon(t, "Cy's phones ring", func() bool { return len(phones.all()) == 1 })
	if got := phones.all()[0]; !strings.Contains(got, `"caller":"Harbour","state":"ring"`) {
		t.Errorf("Cy's phones: %s", got)
	}
	// The key is there with it, the same bytes as Ana sealed.
	sameSealed(t, there, in, third, cin)
	cyCall := int64(listRoom(t, cy, cin)["call"].(map[string]any)["id"].(float64))
	who, cyRoom := ticket(t, must(t, cy.do("POST", roomPath(cin, "/calls/"+itoa(cyCall)+"/join"), nil), 200).body)
	if who != itoa(member[cy]) || cyRoom != room {
		t.Errorf("Cy goes in as %s to %s, not %d to %s", who, cyRoom, member[cy], room)
	}
	var onHost int64
	_, _ = fmt.Sscanf(room, "hearth-call-%d", &onHost)
	for _, u := range member {
		hookAs(t, here.client(), lkSecret, "participant_joined", onHost, u)
	}
	soon(t, "both in it at Ana's", func() bool { return callIn(t, ana, in) == "2 2 answered" })

	// Cy is taken out: of the call too, and Ana's device is asked for a new
	// key, which goes to all but Cy.
	must(t, dan.do("DELETE", roomPath(at, "/members/"+itoa(member[cy])), nil), 204)
	// The servers of a test share Valkey's channels, so Ana's stream has
	// Dan's events too: hers name her room.
	for l := ""; !strings.Contains(l, fmt.Sprintf(`"room":%d,`, in)); {
		l = waitFor(t, heard, `"rekey":true`)
	}
	lkHere.mu.Lock()
	removed := fmt.Sprint(lkHere.removed)
	lkHere.mu.Unlock()
	if removed != fmt.Sprintf("[%s/%d]", room, member[cy]) {
		t.Errorf("taken out of LiveKit: %s", removed)
	}
	if r := cy.do("POST", roomPath(cin, "/calls/"+itoa(cyCall)+"/join"), nil); r.status != 404 {
		t.Errorf("Cy is let back in: %d %s", r.status, r.raw)
	}
	if listRoom(t, ana, in)["rotate"] != true {
		t.Fatal("asked for a new key before it is known that Cy is out")
	}
	must(t, a.write(t, keys, "Without Cy", true), 200)
	next := notice(a, 2, first, `{"v":1,"notice":"callkey","n":1,"key":"c2VjcmV0"}`)
	if k := must(t, ana.do("POST", roomPath(in, "/calls/"+itoa(callID(j))+"/key"), map[string]any{"seq": next}), 200).body; int64(k["keySeq"].(float64)) != next {
		t.Errorf("the new key at Ana's: %v", k)
	}
	if got := listRoom(t, dan, at)["call"].(map[string]any)["keySeq"]; int64(got.(float64)) != next {
		t.Errorf("the new key at Dan's: %v", got)
	}
	// Whoever started it may end it for everyone.
	must(t, ana.do("POST", roomPath(in, "/calls/"+itoa(callID(j))+"/end"), nil), 200)
	if callIn(t, dan, at) != "" || callIn(t, ana, in) != "" {
		t.Error("it goes on after End for everyone")
	}
}

// TestCallsHostileServer: what the other server of a chat can say about
// calls that is not taken, with its real signature.
func TestCallsHostileServer(t *testing.T) {
	ctx := context.Background()
	here, there, _, _ := callServers(t)
	phones := &rang{}
	there.app.Talk.SetPhones(phones)
	dan, eve, ana := newTalker(t, here, "dan"), newTalker(t, here, "eve"), newTalker(t, there, "ana")
	there.user("bo", false, "user")
	at := startFar(t, dan.client, "ana@"+there.base)
	in := acceptFar(t, ana.client, "dan@"+here.base)
	soon(t, "both can call", func() bool {
		return listRoom(t, ana, in)["calls"] == true && peerOf(listRoom(t, dan, at))["state"] == nil
	})
	dan.say(t, at, "One")
	same(t, here, at, there, in)

	// The follower's server asks the host for what is not its people's.
	local := createRoom(t, dan, "direct", "", eve.p.User)
	must(t, dan.send(t, local, 1, "One", map[int64]string{dan.p.User: dan.p.Fingerprint(), eve.p.User: eve.p.Fingerprint()}), 200)
	seq := dan.notice(t, local, 1, 0, aCall)
	inside := callID(must(t, dan.do("POST", roomPath(local, "/calls"), map[string]any{"seq": seq, "video": false}), 200).body)
	for what, say := range map[string]map[string]any{
		"a call in a chat they are not in":        {"room": local, "from": "ana@" + there.base, "call": map[string]any{"do": "join", "call": inside}},
		"another chat's call":                     {"room": at, "from": "ana@" + there.base, "call": map[string]any{"do": "join", "call": inside}},
		"somebody who is not in the chat":         {"room": at, "from": "bo@" + there.base, "call": map[string]any{"do": "state", "call": inside}},
		"a person of the host":                    {"room": at, "from": "dan@" + here.base, "call": map[string]any{"do": "state", "call": inside}},
		"a call begun with somebody's else words": {"room": at, "from": "ana@" + there.base, "call": map[string]any{"do": "start", "seq": 1}},
		"something else":                          {"room": at, "from": "ana@" + there.base, "call": map[string]any{"do": "listen", "call": inside}},
	} {
		status, raw, err := there.app.OCM.Post(ctx, here.base, "/talk/say", say)
		if err != nil || status < 400 || strings.Contains(string(raw), "token") {
			t.Errorf("%s: %d %s %v", what, status, raw, err)
		}
	}
	if callIn(t, eve, local) == "" {
		t.Error("the call inside is over")
	}

	// The host tells the follower.
	tell := func(add map[string]any) int {
		t.Helper()
		u := map[string]any{"server": here.base, "room": at}
		for k, v := range add {
			u[k] = v
		}
		status, _, err := here.app.OCM.Post(ctx, there.base, "/talk/update", u)
		if err != nil {
			t.Fatal(err)
		}
		return status
	}
	for _, address := range []string{"https://calls.evil.example", "ws://calls.evil.example", "wss://calls.evil.example/x", "wss://calls.evil.example; script-src *",
		"wss://*.evil.example", "wss://calls.evil.example https://x.example", "wss://10.0.0.1", "wss://a@calls.evil.example", "wss://calls.evil.example\n"} {
		tell(map[string]any{"calls": address})
		if got := fmt.Sprint(must(t, ana.do("GET", "/api/v1/auth/me", nil), 200).body["callServers"]); got != "["+callsHere+"]" {
			t.Errorf("%q was taken: %s", address, got)
		}
	}
	// Checked again as the page is answered.
	if _, err := there.app.Pool.Exec(ctx, "UPDATE talk_rooms SET calls_url = 'wss://calls.evil.example; script-src *' WHERE id = $1", in); err != nil {
		t.Fatal(err)
	}
	if res, _ := ana.raw("GET", "/", nil, nil); strings.Contains(res.Header.Get("Content-Security-Policy"), "evil") {
		t.Errorf("in the policy: %s", res.Header.Get("Content-Security-Policy"))
	}
	now := time.Now()
	for what, c := range map[string]map[string]any{
		"begun with a written message": {"call": 9, "startSeq": 1, "keySeq": 1, "at": now, "startedAt": now, "ring": true},
		"begun with nothing":           {"call": 9, "startSeq": 7, "keySeq": 7, "at": now, "startedAt": now, "ring": true},
	} {
		if status := tell(map[string]any{"call": c}); status < 400 {
			t.Errorf("a call %s: %d", what, status)
		}
	}
	seq = int64(must(t, dan.callNotice(at, 0, aCall), 200).body["seq"].(float64))
	same(t, here, at, there, in)
	call := map[string]any{"call": 9, "startSeq": seq, "keySeq": 1, "at": now, "startedAt": now, "ring": true}
	if status := tell(map[string]any{"call": call}); status < 400 {
		t.Errorf("a call whose key is a written message: %d", status)
	}
	call["keySeq"], call["at"] = seq, now.Add(48*time.Hour)
	if status := tell(map[string]any{"call": call}); status < 400 {
		t.Errorf("a call of the day after tomorrow: %d", status)
	}
	if got := callIn(t, ana, in); got != "" {
		t.Errorf("Ana has a call: %s", got)
	}
	// People who are not in the chat are not in its call either.
	call["at"], call["people"] = time.Now(), []string{"ana@" + there.base, "bo@" + there.base, "eve@" + here.base}
	if status := tell(map[string]any{"call": call}); status != 200 || callIn(t, ana, in) != "1 0" {
		t.Errorf("a call with others in it: %d %q", status, callIn(t, ana, in))
	}
	// Older news changes nothing, and the same start is no other call.
	call["at"], call["endedAt"] = now.Add(-time.Minute), now
	tell(map[string]any{"call": call})
	call["at"], call["call"] = time.Now(), 10
	if status := tell(map[string]any{"call": call}); status < 400 || callIn(t, ana, in) != "1 0" {
		t.Errorf("another call from the same start: %d %q", status, callIn(t, ana, in))
	}
	// It rang once. A word to ring that comes when Ana has been in it, or
	// after a newer one, rings nothing.
	delete(call, "endedAt")
	call["call"], call["joined"] = 9, []string{"ana@" + there.base}
	for what, when := range map[string]time.Time{"after she joined": time.Now(), "older than another": now.Add(-time.Second)} {
		call["at"] = when
		if status := tell(map[string]any{"call": call}); status != 200 {
			t.Errorf("a word to ring, %s: %d", what, status)
		}
	}
	delete(call, "joined")
	call["at"] = now.Add(-time.Second)
	tell(map[string]any{"call": call})
	if got := phones.all(); len(got) != 1 || !strings.Contains(got[0], `"state":"ring"`) {
		t.Errorf("Ana's phones: %q", got)
	}
}
