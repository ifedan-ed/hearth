package httpapi_test

import (
	"fmt"
	"testing"
)

// TestModerationBetweenServers: a group's owner moderates its call with
// somebody of another server in it, and bans them from the group. Both only
// on the server the group is on.
func TestModerationBetweenServers(t *testing.T) {
	here, there, lkHere, _ := callServers(t)
	dan, ana := newTalker(t, here, "dan"), newTalker(t, there, "ana")
	there.setProfile("ana", "Ana Sousa", "ana@example.org")
	first := startFar(t, dan.client, "ana@"+there.base)
	acceptFar(t, ana.client, "dan@"+here.base)
	soon(t, "accepted", func() bool { return peerOf(farRoom(t, dan.client, first))["state"] == nil })
	number := peerIn(t, dan, first)
	at := createStandard(t, dan, "group", "Garden")
	add := func(want int) resp {
		t.Helper()
		return must(t, dan.do("POST", roomPath(at, "/members"), map[string]any{"joiners": []map[string]any{{"user": number}}}), want)
	}
	add(204)
	in := farGroupOf(t, ana, "Garden")

	call := callID(dan.startCall(t, at))
	soon(t, "the call is at Ana's", func() bool { return callIn(t, ana, in) != "" })
	hers := roomPath(in, "/calls/"+itoa(int64(listRoom(t, ana, in)["call"].(map[string]any)["id"].(float64))))
	join := func(want int) resp {
		t.Helper()
		return must(t, ana.do("POST", hers+"/join", nil), want)
	}
	if got := tokenMay(t, join(200).body["token"].(string)); got != allOfThem {
		t.Fatalf("Ana may at first: %q", got)
	}
	main := fmt.Sprintf("hearth-call-%d", call)
	lkHere.in(main, dan.p.User, number)
	lkHere.publishes(main, number, map[string]any{"sid": "TR_mic", "source": "MICROPHONE"})
	for _, u := range []int64{dan.p.User, number} {
		hookAs(t, here.client(), lkSecret, "participant_joined", call, u)
	}
	act := func(body map[string]any) map[string]any {
		t.Helper()
		return must(t, dan.do("POST", roomPath(at, "/calls/"+itoa(call)+"/moderation"), body), 200).body
	}
	act(map[string]any{"do": "mute", "source": "mic", "who": number})
	if got, want := lkHere.mutedNow(), fmt.Sprintf("%s/%d/TR_mic", main, number); got != want {
		t.Errorf("muted %q, not %q", got, want)
	}
	// Nobody else may speak: she comes in anew without a microphone.
	const noMic = "camera,screen_share,screen_share_audio"
	act(map[string]any{"do": "set", "source": "mic", "on": false})
	if got := lkHere.given(t, main, number); got != noMic {
		t.Errorf("Ana may now: %q", got)
	}
	if got := tokenMay(t, join(200).body["token"].(string)); got != noMic {
		t.Errorf("Ana's next token: %q", got)
	}
	// Put out, and back in.
	lkHere.removedNow()
	m := act(map[string]any{"do": "remove", "who": number})
	if got := fmt.Sprint(m["removed"]); got != fmt.Sprintf("[map[name:Ana Sousa who:%d]]", number) {
		t.Errorf("removed: %s", got)
	}
	if got, want := lkHere.removedNow(), fmt.Sprintf("%s/%d", main, number); got != want {
		t.Errorf("out of LiveKit: %q, not %q", got, want)
	}
	if r := join(403); r.code() != "talk_call_removed" {
		t.Errorf("back in though removed: %s", r.raw)
	}
	act(map[string]any{"do": "return", "who": number})
	join(200)
	// None of it on her own server.
	if r := ana.do("GET", hers+"/moderation", nil); r.status != 409 || r.code() != "talk_only_here" {
		t.Errorf("moderation at Ana's: %d %s", r.status, r.raw)
	}
	must(t, dan.do("POST", roomPath(at, "/calls/"+itoa(call)+"/end"), nil), 200)
	soon(t, "ended at Ana's", func() bool { return callIn(t, ana, in) == "" })

	// Banned: the group goes from her server, and nobody adds her again.
	if r := ana.do("GET", roomPath(in, "/bans"), nil); r.status != 409 || r.code() != "talk_only_here" {
		t.Errorf("bans at Ana's: %d %s", r.status, r.raw)
	}
	ban := roomPath(at, "/bans/"+itoa(number))
	must(t, dan.do("PUT", ban, nil), 204)
	soon(t, "gone at Ana's", func() bool { return farRoom(t, ana.client, in) == nil })
	list := must(t, dan.do("GET", roomPath(at, "/bans"), nil), 200).body
	if p := list["people"].([]any); len(p) != 1 || p[0].(map[string]any)["displayName"] != "Ana Sousa" {
		t.Errorf("banned: %v", list)
	}
	if r := add(409); r.code() != "talk_banned_person" {
		t.Errorf("added though banned: %s", r.raw)
	}
	must(t, dan.do("DELETE", ban, nil), 204)
	add(204)
	farGroupOf(t, ana, "Garden")
}
