package httpapi_test

import (
	"fmt"
	"testing"
	"time"

	"hearth/internal/talk"
)

// TestTalkExpiryBetweenServers: messages of a chat between two servers go on
// both, each sweeping its own copy; either person sets it; a message that
// expired before the other server was back goes there as its place alone.
func TestTalkExpiryBetweenServers(t *testing.T) {
	for _, standard := range []bool{true, false} {
		t.Run(map[bool]string{true: "Standard", false: "Encrypted"}[standard], func(t *testing.T) {
			here, there, _ := twoServers(t, talkOn)
			dan, ana := newTalker(t, here, "dan"), newTalker(t, there, "ana")
			start := startSealed
			if standard {
				start = startFar
			}
			at := start(t, dan.client, "ana@"+there.base)
			in := acceptFar(t, ana.client, "dan@"+here.base)
			soon(t, "accepted", func() bool { return peerOf(farRoom(t, dan.client, at))["state"] == nil })

			keys := map[int32][]byte{}
			var d, a *farDevice
			if !standard {
				d, a = sealedAt(t, dan, at), sealedAt(t, ana, in)
			}
			say := func(tk *talker, words string) int64 {
				t.Helper()
				if standard {
					room := map[*talker]int64{dan: at, ana: in}[tk]
					return pnum(must(t, tk.post(room, plainBody(room, tk.p.User, 1, 0, text(words))), 200).body["seq"])
				}
				return pnum(must(t, map[*talker]*farDevice{dan: d, ana: a}[tk].write(t, keys, words, len(keys) == 0), 200).body["seq"])
			}
			rows := func(e *env, room int64, where string) int {
				return count(t, e, "SELECT count(*) FROM talk_messages WHERE room_id = $1 AND "+where, room)
			}
			both := func(what string, ok func(e *env, room int64) bool) {
				t.Helper()
				soon(t, what, func() bool { return ok(here, at) && ok(there, in) })
			}

			say(ana, "for good")
			if !standard {
				soon(t, "Dan has the key", func() bool { return d.holds(t) == 1 })
			}
			// Set by who is not on the chat's server.
			must(t, ana.expiry(in, 60), 422)
			must(t, ana.expiry(in, 3600), 204)
			for tk, room := range map[*talker]int64{dan: at, ana: in} {
				if got := pnum(farRoom(t, tk.client, room)["expire"]); got != 3600 {
					t.Fatalf("the list: %d", got)
				}
			}
			say(ana, "from there")
			say(dan, "from here")
			both("both messages, with one time to go", func(e *env, room int64) bool { return rows(e, room, "expires_at IS NOT NULL") == 2 })
			if n := rows(there, in, "expires_at - created_at BETWEEN interval '59 minutes' AND interval '61 minutes'"); n != 2 {
				t.Fatalf("%d go an hour after they were sent", n)
			}

			// Each server for itself: the other one hears nothing of it.
			moveOn(t, there, 61*time.Minute)
			if n := expireNow(t, there); n != 2 || expireNow(t, here) != 0 {
				t.Fatalf("there: %d went", n)
			}
			moveOn(t, here, 61*time.Minute)
			if n := expireNow(t, here); n != 2 {
				t.Fatalf("here: %d went", n)
			}
			both("nothing left of them", func(e *env, room int64) bool {
				return rows(e, room, "kind = 0 AND length(body) = 0") == 2 && rows(e, room, "kind = 1") == 1
			})
			if standard {
				// About one that is gone: refused, not kept to be sent again.
				if r := ana.post(in, plainBody(in, ana.p.User, 3, 2, `{"v":1}`)); r.status != 404 {
					t.Errorf("about an expired message: %d %s", r.status, r.raw)
				}
			}

			// Away while one is written and goes.
			back := there.stop(t)
			say(dan, "never seen there")
			moveOn(t, here, 61*time.Minute)
			if n := expireNow(t, here); n != 1 {
				t.Fatalf("while the other is away: %d went", n)
			}
			// And one whose time has come, but not the sweep's.
			say(dan, "nor this")
			moveOn(t, here, 61*time.Minute)
			back()
			sweepFar(t, here)
			both("their places alone", func(e *env, room int64) bool { return rows(e, room, "seq <= 5") == 5 })
			if n := rows(there, in, "kind = 0 AND length(body) = 0"); n != 4 {
				t.Fatalf("%d places there, want 4", n)
			}
			expireNow(t, here)
			for tk, room := range map[*talker]int64{dan: at, ana: in} {
				r := farRoom(t, tk.client, room)
				if pnum(r["removed"]) != 4 || pnum(r["lastSeq"]) != 5 {
					t.Fatalf("the list after: %v", r)
				}
			}
			if r := farRoom(t, ana.client, in); r["unread"].(float64) != 0 {
				t.Fatalf("Ana's unread: %v", r["unread"])
			}

			// Off again, from the chat's server.
			must(t, dan.expiry(at, 0), 204)
			soon(t, "Ana's server knows", func() bool { return farRoom(t, ana.client, in)["expire"] == nil })
			last := say(ana, "for good too")
			both("it stays", func(e *env, room int64) bool {
				return rows(e, room, fmt.Sprintf("seq = %d AND kind = 1 AND expires_at IS NULL", last)) == 1
			})
		})
	}
}

// TestTalkExpiryGroupBetweenServers: a group's owner sets it, its line goes
// to the other server, somebody of another server may be added to a chat
// whose messages expire, and a fetched file is not kept there for good.
func TestTalkExpiryGroupBetweenServers(t *testing.T) {
	here, there, _ := twoServers(t, talkOn)
	dan, ana := newTalker(t, here, "dan"), newTalker(t, there, "ana")
	direct := startFar(t, dan.client, "ana@"+there.base)
	acceptFar(t, ana.client, "dan@"+here.base)
	soon(t, "accepted", func() bool { return peerOf(farRoom(t, dan.client, direct))["state"] == nil })
	member := pnum(peerOf(farRoom(t, dan.client, direct))["user"])

	at := createStandard(t, dan, "group", "Garden")
	must(t, dan.expiry(at, 3600), 204)
	dan.say(t, at, "gone before anybody came")
	moveOn(t, here, 61*time.Minute)
	if n := expireNow(t, here); n != 1 {
		t.Fatalf("%d went", n)
	}
	must(t, dan.do("POST", roomPath(at, "/members"), map[string]any{"joiners": []map[string]any{{"user": member}}}), 204)
	in := farGroupOf(t, ana, "Garden")
	soon(t, "the group's setting", func() bool { return pnum(farRoom(t, ana.client, in)["expire"]) == 3600 })
	must(t, ana.expiry(in, 0), 403)

	must(t, dan.expiry(at, 86400), 204)
	must(t, dan.post(at, plainBody(at, dan.p.User, talk.KindNotice, 0, `{"v":1,"notice":"expiry","seconds":86400,"text":"Messages expire after 1 day"}`)), 200)
	soon(t, "the line about it", func() bool {
		return count(t, there, "SELECT count(*) FROM talk_messages WHERE room_id = $1 AND kind = 5 AND expires_at IS NULL", in) == 1
	})

	file := dan.upload(t, at)
	must(t, dan.post(at, plainBody(at, dan.p.User, 1, 0, fmt.Sprintf(`{"v":1,"file":{"id":%d,"name":"plan.txt","mime":"text/plain"}}`, file))), 200)
	copyOf := "SELECT coalesce(max(id), 0) FROM talk_attachments WHERE room_id = $1 AND host_id <> 0"
	soon(t, "the file's place", func() bool { return count(t, there, copyOf, in) != 0 })
	open := func() int {
		res, _ := ana.raw("GET", roomPath(in, fmt.Sprintf("/attachments/%d", count(t, there, copyOf, in))), nil, nil)
		return res.StatusCode
	}
	if s := open(); s != 200 {
		t.Fatalf("the file there: %d", s)
	}
	moveOn(t, there, 25*time.Hour)
	expireNow(t, there)
	if n := count(t, there, "SELECT count(*) FROM talk_attachments WHERE room_id = $1 AND length(data) > 0", in); n != 0 {
		t.Fatalf("%d copies of files kept there", n)
	}
	// Fetched again while the chat's server has it, and not after.
	if s := open(); s != 200 {
		t.Fatalf("fetched again: %d", s)
	}
	moveOn(t, here, 49*time.Hour)
	expireNow(t, here)
	moveOn(t, there, 25*time.Hour)
	expireNow(t, there)
	if s := open(); s != 404 {
		t.Fatalf("after it went: %d", s)
	}
}
