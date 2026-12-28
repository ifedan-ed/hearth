package httpapi_test

import (
	"context"
	"testing"
)

// TestCallsAfterRestore: one of two servers is put back from a backup of
// before a call that is going on. That call ends at the other too, and
// whoever calls next is heard, answered and hung up on both.
func TestCallsAfterRestore(t *testing.T) {
	for _, c := range []struct {
		name          string
		host, anaNext bool
	}{{"the host, Dan of it calls next", true, false}, {"the host, Ana calls next", true, true},
		{"the other server, Dan calls next", false, false}, {"the other server, Ana of it calls next", false, true}} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			here, there, _, _ := callServers(t)
			dan, ana := newTalker(t, here, "dan"), newTalker(t, there, "ana")
			at := startFar(t, dan.client, "ana@"+there.base)
			in := acceptFar(t, ana.client, "dan@"+here.base)
			soon(t, "both can call", func() bool {
				return listRoom(t, ana, in)["calls"] == true && listRoom(t, dan, at)["calls"] == true && peerOf(listRoom(t, dan, at))["state"] == nil
			})
			number := here.user2id(t, "@ana@"+there.base)
			hook := func(call, user int64) {
				t.Helper()
				if st := hookAs(t, here.client(), lkSecret, "participant_joined", call, user); st != 204 && st != 200 {
					t.Fatalf("webhook: %d", st)
				}
			}
			// both has a call answered, and gives its number at each server.
			both := func(anaCalls bool) (onHost, onOther int64) {
				t.Helper()
				id := func(tk *talker, room int64) (n int64) {
					soon(t, tk.p.Fingerprint()[:4]+" hears of the call", func() bool {
						if v, _ := listRoom(t, tk, room)["call"].(map[string]any); v != nil {
							n = int64(v["id"].(float64))
						}
						return n != 0
					})
					return n
				}
				if anaCalls {
					ana.startCall(t, in)
				} else {
					dan.startCall(t, at)
				}
				onHost, onOther = id(dan, at), id(ana, in)
				if anaCalls {
					hook(onHost, number)
					must(t, dan.do("POST", roomPath(at, "/calls/"+itoa(onHost)+"/join"), nil), 200)
					hook(onHost, dan.p.User)
				} else {
					hook(onHost, dan.p.User)
					must(t, ana.do("POST", roomPath(in, "/calls/"+itoa(onOther)+"/join"), nil), 200)
					hook(onHost, number)
				}
				soon(t, "answered on both", func() bool { return callIn(t, dan, at) == "2 2 answered" && callIn(t, ana, in) == "2 2 answered" })
				return onHost, onOther
			}
			dan.say(t, at, "Kept")
			same(t, here, at, there, in)
			old, _ := both(false)

			// One server's database as it was after the first message.
			back := there
			if c.host {
				back = here
			}
			for _, q := range []string{"DELETE FROM talk_calls", "DELETE FROM talk_messages WHERE seq > 1", "UPDATE talk_rooms SET last_seq = 1, msgs = 1",
				"UPDATE talk_followers SET sent_seq = 1"} {
				if _, err := back.app.Pool.Exec(ctx, q); err != nil {
					t.Fatal(err)
				}
			}
			if err := back.app.Feed.NewEpoch(ctx); err != nil {
				t.Fatal(err)
			}
			if c.host {
				// Ana's server asks how the call is once it is a while old.
				if _, err := there.app.Pool.Exec(ctx, "UPDATE talk_calls SET started_at = now() - interval '2 minutes', answered_at = now() - interval '2 minutes'"); err != nil {
					t.Fatal(err)
				}
				sweepFar(t, there)
				if got := callIn(t, ana, in); got != "" {
					t.Errorf("the call the restore lost goes on at Ana's: %s", got)
				}
			} else {
				must(t, dan.do("POST", roomPath(at, "/calls/"+itoa(old)+"/leave"), nil), 200)
				soon(t, "over on both", func() bool { return callIn(t, dan, at) == "" && callIn(t, ana, in) == "" })
			}

			onHost, onOther := both(c.anaNext)
			if c.anaNext {
				must(t, dan.do("POST", roomPath(at, "/calls/"+itoa(onHost)+"/leave"), nil), 200)
			} else {
				must(t, ana.do("POST", roomPath(in, "/calls/"+itoa(onOther)+"/leave"), nil), 200)
			}
			soon(t, "hung up on both", func() bool { return callIn(t, dan, at) == "" && callIn(t, ana, in) == "" })
			dan.say(t, at, "Good to hear you")
			soon(t, "words after it", func() bool { return listRoom(t, ana, in)["unread"] != 0.0 })
		})
	}
}
