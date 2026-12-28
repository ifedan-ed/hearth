package httpapi_test

import (
	"fmt"
	"testing"
	"time"
)

// TestGroupOfManyServers: a group with people of five other servers. What
// one writes is at all the others soon, also while two of them are away, and
// writing takes no longer for it.
func TestGroupOfManyServers(t *testing.T) {
	// Each takes some seconds to start. docs/performance.md has the figures
	// of twelve; Valkey's 16 databases, one a server, allow no more than 15.
	const others = 5
	// All of them before anybody signs in: a new one empties the caches.
	servers := make([]*env, others)
	for i := range servers {
		servers[i] = anotherServer(t, i+1, talkOn)
	}
	here := newEnv(t, talkOn, federated)
	dan := newTalker(t, here, "dan")
	type member struct {
		e  *env
		tk *talker
		in int64
	}
	var all []*member
	var joiners []map[string]any
	for i, e := range servers {
		m := &member{e: e, tk: newTalker(t, e, fmt.Sprintf("p%d", i))}
		first := startFar(t, dan.client, fmt.Sprintf("p%d@%s", i, e.base))
		acceptFar(t, m.tk.client, "dan@"+here.base)
		soon(t, "accepted", func() bool { return peerOf(farRoom(t, dan.client, first))["state"] == nil })
		joiners = append(joiners, map[string]any{"user": peerIn(t, dan, first)})
		all = append(all, m)
	}
	at := createStandard(t, dan, "group", "Harbours")
	start := time.Now()
	must(t, dan.do("POST", roomPath(at, "/members"), map[string]any{"joiners": joiners}), 204)
	t.Logf("%d servers added in %v", others, time.Since(start).Round(time.Millisecond))
	for _, m := range all {
		m.in = farGroupOf(t, m.tk, "Harbours")
	}
	// told writes something and waits until these have it too.
	told := func(what string, write func(), there []*member) {
		t.Helper()
		start := time.Now()
		write()
		wrote := time.Since(start)
		for _, m := range there {
			same(t, here, at, m.e, m.in)
		}
		t.Logf("%s: written in %v, at %d servers after %v", what, wrote.Round(time.Millisecond), len(there), time.Since(start).Round(time.Millisecond))
		if wrote > 2*time.Second {
			t.Errorf("%s: writing took %v", what, wrote)
		}
	}
	told("the first", func() { dan.say(t, at, "Hello, all") }, all)
	told("from one of them", func() { all[3].tk.say(t, all[3].in, "Hello from the fourth") }, all)
	told("fifty in a row", func() {
		for i := range 50 {
			dan.say(t, at, fmt.Sprintf("line %d", i))
		}
	}, all)
	back := []func(){all[0].e.stop(t), all[1].e.stop(t)}
	told("two away", func() { dan.say(t, at, "While two are away") }, all[2:])
	told("two away, from another", func() { all[4].tk.say(t, all[4].in, "Also meanwhile") }, all[2:])
	for _, up := range back {
		up()
	}
	told("all back", func() { dan.say(t, at, "Welcome back") }, all)
}
