package httpapi_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Moderation of Talk's calls (internal/talk moderation.go): hosts only, and
// nothing of it in a call of two; muting one person, a camera, a shared
// screen, everyone; what the others may use, in LiveKit for those there and
// in the token of whoever comes in or goes to a breakout room; one person
// let use it all the same; removed, let back in; a token made before a
// change worth no more than one after it. A meeting's call the same, with
// a guest.

const allOfThem = "camera,microphone,screen_share,screen_share_audio"

// tokenMay is what a token lets its holder publish, and that they still
// have the data channel, their raised hand and the others' sound.
func tokenMay(t *testing.T, tok string) string {
	t.Helper()
	_, v := claimsOf(t, tok)
	if v["canPublishData"] != true || v["canUpdateOwnMetadata"] != true || v["canSubscribe"] != true {
		t.Fatalf("token: %v", v)
	}
	return publishable(v["canPublish"], v["canPublishSources"])
}

func publishable(can, only any) string {
	if can != true {
		return ""
	}
	list, _ := only.([]any)
	if len(list) == 0 {
		return allOfThem
	}
	out := []string{}
	for _, s := range list {
		out = append(out, strings.ToLower(s.(string)))
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}

// given is what Hearth last told LiveKit someone in a room may publish
// ("-": nothing yet).
func (lk *liveKitStandIn) given(t *testing.T, room string, who int64) string {
	t.Helper()
	lk.mu.Lock()
	defer lk.mu.Unlock()
	p := lk.may[fmt.Sprintf("%s/%d", room, who)]
	if p == nil {
		return "-"
	}
	if p["can_publish_data"] != true || p["can_update_metadata"] != true || p["can_subscribe"] != true {
		t.Fatalf("permission: %v", p)
	}
	return publishable(p["can_publish"], p["can_publish_sources"])
}

func (lk *liveKitStandIn) publishes(room string, who int64, tracks ...map[string]any) {
	lk.mu.Lock()
	defer lk.mu.Unlock()
	lk.tracks[fmt.Sprintf("%s/%d", room, who)] = tracks
}

// mutedNow gives the tracks muted since it was last asked, and removedNow
// the people taken out of rooms.
func (lk *liveKitStandIn) mutedNow() string {
	lk.mu.Lock()
	defer lk.mu.Unlock()
	out := slices.Sorted(slices.Values(lk.muted))
	lk.muted = nil
	return strings.Join(out, " ")
}

func (lk *liveKitStandIn) removedNow() string {
	lk.mu.Lock()
	defer lk.mu.Unlock()
	out := strings.Join(lk.removed, " ")
	lk.removed = nil
	return out
}

func TestTalkModeration(t *testing.T) {
	e, lk := callsEnv(t)
	s := startCall(t, e, "group", "")
	a, b, c := s.a.p.User, s.b.p.User, s.c.p.User
	d := newTalker(t, e, "dora")
	addMember(t, e, s.room, d.p.User)
	s.joined(t, e, a, b, c)
	calls := fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d", s.room, s.call)
	base, main := calls+"/moderation", fmt.Sprintf("hearth-call-%d", s.call)
	act := func(tk *talker, want int, body map[string]any) map[string]any {
		t.Helper()
		return must(t, tk.do("POST", base, body), want).body
	}
	join := func(tk *talker, want int) string {
		t.Helper()
		r := must(t, tk.do("POST", calls+"/join", nil), want)
		if want != 200 {
			return fmt.Sprint(r.body["code"])
		}
		return tokenMay(t, r.body["token"].(string))
	}
	mic := map[string]any{"sid": "TR_mic", "source": "MICROPHONE"}
	lk.in(main, a, b, c)
	lk.publishes(main, a, mic)
	lk.publishes(main, b, mic, map[string]any{"sid": "TR_cam", "source": "CAMERA"},
		map[string]any{"sid": "TR_scr", "source": "SCREEN_SHARE"}, map[string]any{"sid": "TR_snd", "source": "SCREEN_SHARE_AUDIO"})
	lk.publishes(main, c, map[string]any{"sid": "TR_mic", "source": "MICROPHONE", "muted": true})

	// Hosts only: Alice, who started it. Not in the chat: nothing there.
	must(t, s.b.do("GET", base, nil), 403)
	for _, body := range []map[string]any{{"do": "mute", "source": "mic", "who": c}, {"do": "mute", "source": "mic"}, {"do": "set", "source": "mic"},
		{"do": "allow", "source": "mic", "who": b, "on": true}, {"do": "remove", "who": c}, {"do": "return", "who": c}} {
		act(s.b, 403, body)
	}
	must(t, newTalker(t, e, "olga").do("GET", base, nil), 404)
	if m := must(t, s.a.do("GET", base, nil), 200).body; m["version"].(float64) != 0 || fmt.Sprint(m["others"]) != "map[camera:true mic:true screen:true]" ||
		fmt.Sprint(m["hosts"]) != fmt.Sprintf("[%d]", a) {
		t.Fatalf("before: %v", m)
	}
	if got := join(s.b, 200); got != allOfThem {
		t.Fatalf("a token before: %q", got)
	}
	// Nothing Hearth does not know.
	act(s.a, 422, map[string]any{"do": "unmute", "source": "mic", "who": b})
	act(s.a, 422, map[string]any{"do": "mute", "who": b})
	act(s.a, 422, map[string]any{"do": "mute", "source": "camera"})
	act(s.a, 422, map[string]any{"do": "remove"})
	if r := act(s.a, 409, map[string]any{"do": "mute", "source": "mic", "who": d.p.User}); r["code"] != "talk_not_in_call" {
		t.Fatalf("someone not in it: %v", r)
	}
	if got := lk.mutedNow(); got != "" {
		t.Fatalf("muted by a refusal: %s", got)
	}

	// Muting: one source of one person, a screen with its sound, everyone
	// but the host who asks and those muted already.
	of := func(who int64, sid string) string { return fmt.Sprintf("%s/%d/%s", main, who, sid) }
	act(s.a, 200, map[string]any{"do": "mute", "source": "camera", "who": b})
	if got := lk.mutedNow(); got != of(b, "TR_cam") {
		t.Fatalf("camera: %s", got)
	}
	if want := fmt.Sprintf("[%s/hearth.muted/%d]", main, b); lk.told() != want {
		t.Fatalf("Bob was told %s, not %s", lk.told(), want)
	}
	act(s.a, 200, map[string]any{"do": "mute", "source": "screen", "who": b})
	if got := lk.mutedNow(); got != of(b, "TR_scr")+" "+of(b, "TR_snd") {
		t.Fatalf("screen: %s", got)
	}
	act(s.a, 200, map[string]any{"do": "mute", "source": "mic"})
	if got := lk.mutedNow(); got != of(b, "TR_mic") {
		t.Fatalf("everyone: %s", got)
	}

	// The microphone off for the others: for those there, and in every
	// token from now on; never for the host.
	m := act(s.a, 200, map[string]any{"do": "set", "source": "mic", "on": false})
	if fmt.Sprint(m["others"]) != "map[camera:true mic:false screen:true]" {
		t.Fatalf("set: %v", m)
	}
	const noMic = "camera,screen_share,screen_share_audio"
	if lk.given(t, main, b) != noMic || lk.given(t, main, c) != noMic || lk.given(t, main, a) != allOfThem {
		t.Fatalf("given: %q %q %q", lk.given(t, main, b), lk.given(t, main, c), lk.given(t, main, a))
	}
	if join(s.b, 200) != noMic || join(d, 200) != noMic || join(s.a, 200) != allOfThem {
		t.Fatal("tokens with the microphone off")
	}
	for i := 0; i < 50 && !strings.Contains(lk.told(), main+"/hearth.moderation"); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(lk.told(), main+"/hearth.moderation") {
		t.Fatalf("not told: %s", lk.told())
	}
	// Dora comes in with a token from before: she gets the rights of now.
	lk.in(main, a, b, c, d.p.User)
	s.joined(t, e, d.p.User)
	if got := lk.given(t, main, d.p.User); got != noMic {
		t.Fatalf("an older token: %q", got)
	}

	// Bob may speak all the same, and stays so in his breakout room.
	m = act(s.a, 200, map[string]any{"do": "allow", "source": "mic", "who": b, "on": true})
	if fmt.Sprint(m["allowed"]) != fmt.Sprintf("[map[camera:false mic:true screen:false who:%d]]", b) {
		t.Fatalf("allowed: %v", m["allowed"])
	}
	if lk.given(t, main, b) != allOfThem || lk.given(t, main, c) != noMic || join(s.b, 200) != allOfThem {
		t.Fatal("the exception")
	}
	must(t, s.a.do("POST", calls+"/breakouts", map[string]any{"rooms": 2, "seats": []map[string]any{{"who": b, "room": 1}, {"who": c, "room": 2}}}), 200)
	for who, want := range map[*talker]string{s.b: allOfThem, s.c: noMic} {
		n := map[*talker]int{s.b: 1, s.c: 2}[who]
		j := must(t, who.do("POST", calls+"/breakouts/join", map[string]any{"room": n}), 200).body
		if got := tokenMay(t, j["token"].(string)); got != want {
			t.Fatalf("room %d: %q", n, got)
		}
	}
	// A change reaches the breakout rooms too, whoever is where.
	r1, r2 := main+"-r1", main+"-r2"
	lk.in(main, a, d.p.User)
	lk.in(r1, b)
	lk.in(r2, c)
	act(s.a, 200, map[string]any{"do": "set", "source": "camera", "on": false})
	act(s.a, 200, map[string]any{"do": "set", "source": "screen", "on": false})
	if lk.given(t, r1, b) != "microphone" || lk.given(t, r2, c) != "" || lk.given(t, main, a) != allOfThem {
		t.Fatalf("in the rooms: %q %q", lk.given(t, r1, b), lk.given(t, r2, c))
	}
	lk.publishes(r2, c, mic)
	act(s.a, 200, map[string]any{"do": "mute", "source": "mic"})
	if got := lk.mutedNow(); got != fmt.Sprintf("%s/%d/TR_mic", r2, c) {
		t.Fatalf("everyone, in the rooms: %s", got)
	}
	must(t, s.a.do("POST", calls+"/breakouts/close", nil), 200)
	// On again for all, and off again: nobody is an exception any more.
	act(s.a, 200, map[string]any{"do": "set", "source": "mic", "on": true})
	m = act(s.a, 200, map[string]any{"do": "set", "source": "mic", "on": false})
	if len(m["allowed"].([]any)) != 0 || join(s.b, 200) != "" {
		t.Fatalf("after on and off: %v", m)
	}

	// Carl removed: out of the rooms and not back in, with a new token or
	// one from before, until the host lets him. A host is not removed.
	lk.removedNow()
	act(s.a, 409, map[string]any{"do": "remove", "who": a})
	m = act(s.a, 200, map[string]any{"do": "remove", "who": c})
	if got := lk.removedNow(); got != fmt.Sprintf("%s/%d", r2, c) {
		t.Fatalf("removed: %s", got)
	}
	if gone := m["removed"].([]any); len(gone) != 1 || int64(gone[0].(map[string]any)["who"].(float64)) != c || gone[0].(map[string]any)["name"] == "" {
		t.Fatalf("the removed: %v", m["removed"])
	}
	if got := join(s.c, 403); got != "talk_call_removed" {
		t.Fatalf("back in: %s", got)
	}
	must(t, s.c.do("POST", calls+"/breakouts/join", map[string]any{"room": 0}), 403)
	roomHook(t, e.client(), "participant_left", r2, c)
	before := callPeople(t, s)
	roomHook(t, e.client(), "participant_joined", main, c)
	if got := lk.removedNow(); got != fmt.Sprintf("%s/%d", main, c) || callPeople(t, s) != before {
		t.Fatalf("back with an older token: %s, %d in it", got, callPeople(t, s))
	}
	if m = act(s.a, 200, map[string]any{"do": "return", "who": c}); len(m["removed"].([]any)) != 0 {
		t.Fatalf("let back in: %v", m)
	}
	join(s.c, 200)

	// The chat's owner hosts besides whoever started the call.
	if _, err := e.app.Pool.Exec(t.Context(), `UPDATE talk_members SET role = 'owner' WHERE room_id = $1 AND user_id = $2`, s.room, d.p.User); err != nil {
		t.Fatal(err)
	}
	must(t, d.do("GET", base, nil), 200)
	if join(d, 200) != allOfThem {
		t.Fatal("an owner is held to the others' setting")
	}
	// The next call begins with nothing of this.
	for _, who := range []*talker{s.a, s.b, s.c, d} {
		s.leave(t, who)
	}
	must(t, s.a.do("GET", base, nil), 404)
	seq := s.a.notice(t, s.room, 1, 0, `{"v":1,"notice":"call","video":false,"key":"x"}`)
	must(t, s.a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/calls", s.room), map[string]any{"seq": seq, "video": false}), 200)
	j := must(t, s.b.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/calls", s.room), map[string]any{"seq": s.b.notice(t, s.room, 1, 0, `{"v":1,"notice":"call","video":false,"key":"y"}`), "video": false}), 200).body
	if got := tokenMay(t, j["token"].(string)); got != allOfThem {
		t.Fatalf("the next call: %q", got)
	}
}

// TestTalkCallLock: nobody new comes into a locked call, by joining, by
// pressing Call or through a breakout room; who was in it and the hosts do,
// and everyone's device learns of the lock and of who may draw.
func TestTalkCallLock(t *testing.T) {
	e, lk := callsEnv(t)
	s := startCall(t, e, "group", "")
	a, b := s.a.p.User, s.b.p.User
	d := newTalker(t, e, "dora")
	addMember(t, e, s.room, d.p.User)
	s.joined(t, e, a, b)
	lk.in(fmt.Sprintf("hearth-call-%d", s.call), a, b)
	calls := fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d", s.room, s.call)
	plan := func(tk *talker) string {
		t.Helper()
		p := must(t, tk.do("GET", calls+"/breakouts", nil), 200).body
		return fmt.Sprint(p["locked"], p["board"])
	}
	if got := plan(s.b); got != "false true" {
		t.Fatalf("before: %s", got)
	}
	must(t, s.b.do("POST", calls+"/moderation", map[string]any{"do": "lock", "on": true}), 403)
	must(t, s.b.do("POST", calls+"/moderation", map[string]any{"do": "board"}), 403)
	m := must(t, s.a.do("POST", calls+"/moderation", map[string]any{"do": "lock", "on": true}), 200).body
	if m["locked"] != true || m["board"] != true || fmt.Sprint(m["others"]) != "map[camera:true mic:true screen:true]" {
		t.Fatalf("locked: %v", m)
	}
	for i := 0; i < 50 && !strings.Contains(lk.told(), "/hearth.breakouts"); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(lk.told(), "/hearth.breakouts") || plan(s.b) != "true true" {
		t.Fatalf("not told: %s, %s", lk.told(), plan(s.b))
	}
	shut := func(tk *talker, path string, body map[string]any) {
		t.Helper()
		if r := must(t, tk.do("POST", path, body), 403); r.body["code"] != "talk_call_locked" {
			t.Fatalf("%s: %v", path, r.body)
		}
	}
	start := func(tk *talker) map[string]any {
		return map[string]any{"seq": tk.notice(t, s.room, 1, 0, `{"v":1,"notice":"call","video":false,"key":"y"}`), "video": false}
	}
	shut(s.c, calls+"/join", nil)
	shut(s.c, fmt.Sprintf("/api/v1/talk/rooms/%d/calls", s.room), start(s.c))
	shut(s.c, calls+"/breakouts/join", map[string]any{"room": 0})
	for _, tk := range []*talker{s.a, s.b} {
		must(t, tk.do("POST", calls+"/join", nil), 200)
	}
	// An owner hosts, in the call before or not.
	if _, err := e.app.Pool.Exec(t.Context(), `UPDATE talk_members SET role = 'owner' WHERE room_id = $1 AND user_id = $2`, s.room, d.p.User); err != nil {
		t.Fatal(err)
	}
	must(t, d.do("POST", calls+"/join", nil), 200)

	// The whiteboard kept to the hosts changes nothing else; open again.
	must(t, s.a.do("POST", calls+"/moderation", map[string]any{"do": "board"}), 200)
	if got := plan(s.b); got != "true false" {
		t.Fatalf("hosts draw: %s", got)
	}
	must(t, s.a.do("POST", calls+"/moderation", map[string]any{"do": "lock"}), 200)
	if got := plan(s.b); got != "false false" {
		t.Fatalf("open again: %s", got)
	}
	must(t, s.c.do("POST", calls+"/join", nil), 200)
}

// TestTalkModerationDirect: a call of two has no host.
func TestTalkModerationDirect(t *testing.T) {
	e, _ := callsEnv(t)
	s := startCall(t, e, "direct", "d")
	s.joined(t, e, s.a.p.User, s.b.p.User)
	base := fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/moderation", s.room, s.call)
	must(t, s.a.do("GET", base, nil), 422)
	must(t, s.a.do("POST", base, map[string]any{"do": "set", "source": "mic"}), 422)
	must(t, s.a.do("POST", base, map[string]any{"do": "remove", "who": s.b.p.User}), 422)
}

// TestTalkMeetingModeration: a meeting's organiser moderates its guests,
// who moderate nothing; one removed is turned away from the meeting.
func TestTalkMeetingModeration(t *testing.T) {
	e, lk := callsEnv(t)
	a := newTalker(t, e, "alice")
	cals := must(t, a.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)
	day := time.Now().UTC().Format("2006-01-02")
	ev := must(t, a.do("POST", fmt.Sprintf("/api/v1/pim/calendars/%d/events", int(cals[0].(map[string]any)["id"].(float64))), map[string]any{
		"title": "Workshop", "start": day + "T00:00:00", "end": day + "T23:59:00", "timeZone": "UTC", "talkMeeting": "new"}), 201).body
	meet := "/api/v1/talk/meet/" + ev["talkMeeting"].(string)
	must(t, a.do("PUT", meet+"/door", map[string]any{"open": true}), 200)
	j := must(t, a.do("POST", meet+"/call", map[string]any{"video": false}), 200).body
	call := int64(j["call"].(map[string]any)["id"].(float64))
	main, base := fmt.Sprintf("hearth-call-%d", call), fmt.Sprintf("%s/calls/%d/moderation", meet, call)

	anon := e.client()
	g := must(t, anon.do("POST", meet+"/guest", map[string]any{"name": "Gail"}), 200).body
	headers := map[string]string{"X-Talk-Guest": g["token"].(string), "Content-Type": "application/json"}
	ask := func(method, path, body string, want int) map[string]any {
		t.Helper()
		res, raw := anon.raw(method, path, bytes.NewReader([]byte(body)), headers)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, raw)
		}
		out := map[string]any{}
		_ = json.Unmarshal(raw, &out)
		return out
	}
	tok := ask("POST", meet+"/call", `{"video":false}`, 200)["token"].(string)
	claims, _ := claimsOf(t, tok)
	guest, _ := strconv.ParseInt(claims["sub"].(string), 10, 64)
	lk.in(main, a.p.User, guest)
	hookAs(t, e.client(), lkSecret, "participant_joined", call, a.p.User)
	hookAs(t, e.client(), lkSecret, "participant_joined", call, guest)

	ask("GET", base, "", 403)
	ask("POST", base, `{"do":"set","source":"mic"}`, 403)
	ask("POST", base, fmt.Sprintf(`{"do":"remove","who":%d}`, a.p.User), 403)
	if res, _ := e.client().raw("GET", base, nil, nil); res.StatusCode != 401 {
		t.Fatalf("nobody: %d", res.StatusCode)
	}
	must(t, a.do("POST", base, map[string]any{"do": "set", "source": "mic"}), 200)
	if lk.given(t, main, guest) != "camera,screen_share,screen_share_audio" {
		t.Fatalf("the guest: %q", lk.given(t, main, guest))
	}
	again := ask("POST", meet+"/call", `{"video":false}`, 200)["token"].(string)
	if got := tokenMay(t, again); got != "camera,screen_share,screen_share_audio" {
		t.Fatalf("the guest's next token: %q", got)
	}
	must(t, a.do("POST", base, map[string]any{"do": "allow", "source": "mic", "who": guest, "on": true}), 200)
	if lk.given(t, main, guest) != allOfThem {
		t.Fatalf("the guest let speak: %q", lk.given(t, main, guest))
	}
	// Locked: nobody new knocks, whoever waits already may be let in, and
	// those who were in the call come back.
	visitor := func(name string) func(want int) string {
		c := e.client()
		g := must(t, c.do("POST", meet+"/guest", map[string]any{"name": name}), 200).body
		h := map[string]string{"X-Talk-Guest": g["token"].(string), "Content-Type": "application/json"}
		return func(want int) string {
			t.Helper()
			res, raw := c.raw("POST", meet+"/call", bytes.NewReader([]byte(`{"video":false}`)), h)
			if res.StatusCode != want {
				t.Fatalf("%s: %d %s", name, res.StatusCode, raw)
			}
			out := map[string]any{}
			_ = json.Unmarshal(raw, &out)
			return fmt.Sprint(out["code"])
		}
	}
	early, late, open := visitor("Early"), visitor("Late"), visitor("Open")
	must(t, a.do("PUT", meet+"/door", map[string]any{"open": false}), 200)
	if got := early(409); got != "talk_meeting_lobby" {
		t.Fatalf("waits: %s", got)
	}
	must(t, a.do("POST", base, map[string]any{"do": "lock", "on": true}), 200)
	if got := late(403); got != "talk_call_locked" {
		t.Fatalf("new to a locked meeting: %s", got)
	}
	early(409)
	must(t, a.do("PUT", meet+"/door", map[string]any{"open": true}), 200)
	ask("POST", meet+"/call", `{"video":false}`, 200)
	if got := open(403); got != "talk_call_locked" {
		t.Fatalf("an open door, locked: %s", got)
	}
	early(200)
	must(t, a.do("PUT", meet+"/door", map[string]any{"open": false}), 200)
	early(200)
	must(t, a.do("POST", base, map[string]any{"do": "lock"}), 200)
	late(409)

	must(t, a.do("POST", base, map[string]any{"do": "remove", "who": guest}), 200)
	if got := lk.removedNow(); got != fmt.Sprintf("%s/%d", main, guest) {
		t.Fatalf("removed: %s", got)
	}
	if r := ask("POST", meet+"/call", `{"video":false}`, 403); r["code"] != "talk_meeting_turned_away" {
		t.Fatalf("removed and back: %v", r)
	}
}
