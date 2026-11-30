package httpapi_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
)

// TestTalkFileChatFollowsAccess: a file's chat keeps only the people who
// can read the file (internal/talk/fileaccess). For each way of losing
// access, the one who lost it is taken out by the job that follows the
// change: they can no longer read the chat or post to it, they are gone
// from its members, and the room must rotate, so the next generation is
// wrapped for those left and never for them. Whoever keeps access stays.
// Given access again, they join again by opening the chat and ask for the
// keys made while they were out.
func TestTalkFileChatFollowsAccess(t *testing.T) {
	e := talkEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = e.app.Jobs.Run(ctx) }()
	admin := audit.Actor{Name: "test"}
	a := newTalker(t, e, "alice")

	// chat opens the file's chat as the owner and as b, who can read it
	// now, and Alice writes generation 1 for both.
	chat := func(t *testing.T, file int64, b *talker) int64 {
		t.Helper()
		room := int64(must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/files/%d/room", file), nil), 200).body["id"].(float64))
		must(t, b.do("POST", fmt.Sprintf("/api/v1/talk/files/%d/room", file), nil), 200)
		must(t, a.send(t, room, 1, "before", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
		b.keys[roomKeyName(room, 1)] = a.keys[roomKeyName(room, 1)]
		must(t, b.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), nil), 200)
		return room
	}
	member := func(room, uid int64) bool {
		var n int
		if err := e.app.Pool.QueryRow(context.Background(), `SELECT count(*) FROM talk_members WHERE room_id = $1 AND user_id = $2`, room, uid).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	// out waits for the job to take everyone in uids out of the room,
	// saying what the access jobs met when it does not.
	out := func(t *testing.T, room int64, uids ...int64) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for slices.ContainsFunc(uids, func(u int64) bool { return member(room, u) }) {
			if time.Now().After(deadline) {
				var jobs []string
				rows, _ := e.app.Pool.Query(context.Background(), `SELECT state || ' ' || attempts || ' ' || last_error || ' ' || payload::text FROM jobs WHERE kind = 'talk.file_access'`)
				for rows.Next() {
					var j string
					_ = rows.Scan(&j)
					jobs = append(jobs, j)
				}
				rows.Close()
				t.Fatalf("still in the file's chat after losing the file; access jobs: %v", jobs)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	// lost waits for the job to take b out, then checks what that means.
	lost := func(t *testing.T, room int64, b *talker) {
		t.Helper()
		out(t, room, b.p.User)
		// Cannot read the chat, nor post to it.
		must(t, b.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), nil), 404)
		must(t, b.send(t, room, 1, "still here?", nil), 404)
		for _, r := range must(t, b.do("GET", "/api/v1/talk/rooms", nil), 200).body["rooms"].([]any) {
			if int64(r.(map[string]any)["id"].(float64)) == room {
				t.Fatal("the room is still in their list")
			}
		}
		// Gone from the members Alice sees.
		for _, m := range must(t, a.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d", room), nil), 200).body["members"].([]any) {
			if int64(m.(map[string]any)["user"].(float64)) == b.p.User {
				t.Fatal("still in the member list")
			}
		}
		// The room rotates: generation 1 is closed, generation 2 is for
		// Alice alone (a wrap for the one who left is refused).
		must(t, a.send(t, room, 1, "old key", nil), 409)
		must(t, a.send(t, room, 2, "after", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 409)
		must(t, a.send(t, room, 2, "after", map[int64]string{a.p.User: a.p.Fingerprint()}), 200)
		var wraps int
		_ = e.app.Pool.QueryRow(context.Background(), `SELECT count(*) FROM talk_room_keys WHERE room_id = $1 AND user_id = $2 AND gen = 2`, room, b.p.User).Scan(&wraps)
		if wraps != 0 {
			t.Fatal("the one who lost the file got the new generation")
		}
	}

	t.Run("share taken back, then given again", func(t *testing.T) {
		b := newTalker(t, e, "bob")
		file := upload(t, a.client, "/Unshared.txt", "x")
		sh := shareTo(t, a.client, map[string]any{"path": "/Unshared.txt", "type": "user", "withId": b.p.User, "permissions": 1})
		room := chat(t, file, b)
		must(t, a.do("DELETE", fmt.Sprintf("/api/v1/shares/%d", pnum(sh.body["id"])), nil), 204)
		lost(t, room, b)
		// Back: the same chat, waiting for generation 2, which Alice's
		// device is asked for.
		shareTo(t, a.client, map[string]any{"path": "/Unshared.txt", "type": "user", "withId": b.p.User, "permissions": 1})
		if got := int64(must(t, b.do("POST", fmt.Sprintf("/api/v1/talk/files/%d/room", file), nil), 200).body["id"].(float64)); got != room {
			t.Fatalf("back in room %d, not %d", got, room)
		}
		var entry map[string]any
		for _, r := range must(t, b.do("GET", "/api/v1/talk/rooms", nil), 200).body["rooms"].([]any) {
			if m := r.(map[string]any); int64(m["id"].(float64)) == room {
				entry = m
			}
		}
		if entry == nil || entry["waiting"] != true {
			t.Fatalf("bob back: %v", entry)
		}
		asked := false
		for _, r := range must(t, a.do("GET", "/api/v1/talk/rooms", nil), 200).body["requests"].([]any) {
			m := r.(map[string]any)
			asked = asked || (int64(m["room"].(float64)) == room && int64(m["user"].(float64)) == b.p.User)
		}
		if !asked {
			t.Fatal("alice is not asked for bob's keys")
		}
	})

	t.Run("share expired", func(t *testing.T) {
		b := newTalker(t, e, "bea")
		file := upload(t, a.client, "/Expiring.txt", "x")
		sh := shareTo(t, a.client, map[string]any{"path": "/Expiring.txt", "type": "user", "withId": b.p.User, "permissions": 1})
		room := chat(t, file, b)
		if _, err := e.app.Pool.Exec(context.Background(), `UPDATE shares SET expires_at = now() - interval '1 second' WHERE id = $1`, pnum(sh.body["id"])); err != nil {
			t.Fatal(err)
		}
		if _, err := e.app.Shares.ExpireDue(context.Background()); err != nil {
			t.Fatal(err)
		}
		lost(t, room, b)
	})

	t.Run("share left", func(t *testing.T) {
		b := newTalker(t, e, "bart")
		file := upload(t, a.client, "/Left.txt", "x")
		shareTo(t, a.client, map[string]any{"path": "/Left.txt", "type": "user", "withId": b.p.User, "permissions": 1})
		room := chat(t, file, b)
		must(t, b.do("DELETE", "/api/v1/files?path="+q("/Left.txt"), nil), 204)
		lost(t, room, b)
	})

	t.Run("out of the team it was shared with", func(t *testing.T) {
		b := newTalker(t, e, "bram")
		tm := must(t, a.do("POST", "/api/v1/teams", map[string]string{"name": "Crew"}), 201)
		team := pnum(tm.body["team"].(map[string]any)["id"])
		must(t, a.do("PUT", fmt.Sprintf("/api/v1/teams/%d/members/%d", team, b.p.User), map[string]string{"role": "member"}), 200)
		file := upload(t, a.client, "/Crew.txt", "x")
		sh := must(t, a.do("POST", "/api/v1/shares", map[string]any{"path": "/Crew.txt", "type": "team", "withId": team, "permissions": 1}), 201)
		must(t, b.do("POST", fmt.Sprintf("/api/v1/shares/%d/place", pnum(sh.body["id"])), nil), 200)
		room := chat(t, file, b)
		must(t, a.do("DELETE", fmt.Sprintf("/api/v1/teams/%d/members/%d", team, b.p.User), nil), 204)
		lost(t, room, b)
	})

	t.Run("out of the group it was shared with", func(t *testing.T) {
		b := newTalker(t, e, "bill")
		g, err := e.app.Users.CreateGroup(context.Background(), admin, "Readers")
		if err != nil {
			t.Fatal(err)
		}
		if err := e.app.Users.SetGroups(context.Background(), admin, b.p.User, []int64{g.ID}); err != nil {
			t.Fatal(err)
		}
		file := upload(t, a.client, "/Readers.txt", "x")
		sh := must(t, a.do("POST", "/api/v1/shares", map[string]any{"path": "/Readers.txt", "type": "group", "withId": g.ID, "permissions": 1}), 201)
		must(t, b.do("POST", fmt.Sprintf("/api/v1/shares/%d/place", pnum(sh.body["id"])), nil), 200)
		room := chat(t, file, b)
		if err := e.app.Users.SetGroups(context.Background(), admin, b.p.User, nil); err != nil {
			t.Fatal(err)
		}
		lost(t, room, b)
	})

	t.Run("space access taken", func(t *testing.T) {
		// A space's library (team folders became spaces, sharing step S5):
		// a group given Can edit, then taken off by the space's manager.
		b := newTalker(t, e, "bo")
		gb, _ := e.app.Users.CreateGroup(context.Background(), admin, "Helpers")
		if err := e.app.Users.SetGroups(context.Background(), admin, b.p.User, []int64{gb.ID}); err != nil {
			t.Fatal(err)
		}
		sp := must(t, a.do("POST", "/api/v1/spaces", map[string]any{"title": "Projects", "template": "blank"}), 201)
		base := fmt.Sprintf("/api/v1/spaces/%d", pnum(sp.body["id"]))
		object := map[string]any{"kind": "space", "id": pnum(sp.body["id"])}
		mine := must(t, a.do("GET", base+fmt.Sprintf("/permissions?kind=space&object=%d", pnum(sp.body["id"])), nil), 200).body["grants"].([]any)
		with := append(append([]any{}, mine...), map[string]any{"kind": "group", "id": gb.ID, "level": "edit"})
		must(t, a.do("PUT", base+"/permissions", map[string]any{"object": object, "grants": with}), 200)
		file := upload(t, a.client, "/Projects/Plan.txt", "x")
		room := chat(t, file, b)
		must(t, a.do("PUT", base+"/permissions", map[string]any{"object": object, "grants": mine}), 200)
		lost(t, room, b)
	})

	t.Run("guest switched off", func(t *testing.T) {
		b := newTalkerAs(t, e, "gina", "guest")
		file := upload(t, a.client, "/Guest.txt", "x")
		shareTo(t, a.client, map[string]any{"path": "/Guest.txt", "type": "user", "withId": b.p.User, "permissions": 1})
		room := chat(t, file, b)
		if err := e.app.Users.SetDisabled(context.Background(), admin, b.p.User, true); err != nil {
			t.Fatal(err)
		}
		out(t, room, b.p.User)
		// Their sessions ended with the switch, so the rest is Alice's side.
		must(t, a.send(t, room, 2, "after", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 409)
		must(t, a.send(t, room, 2, "after", map[int64]string{a.p.User: a.p.Fingerprint()}), 200)
	})

	t.Run("moved out of the shared folder", func(t *testing.T) {
		b := newTalker(t, e, "ben")
		must(t, a.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Shared"}), 201)
		file := upload(t, a.client, "/Shared/Draft.txt", "x")
		shareTo(t, a.client, map[string]any{"path": "/Shared", "type": "user", "withId": b.p.User, "permissions": 1})
		room := chat(t, file, b)
		must(t, a.do("POST", "/api/v1/files/move", map[string]any{"from": "/Shared/Draft.txt", "to": "/Draft.txt"}), 200)
		lost(t, room, b)
	})

	t.Run("deleted to the trash, purged", func(t *testing.T) {
		b := newTalker(t, e, "bert")
		file := upload(t, a.client, "/Trashed.txt", "x")
		shareTo(t, a.client, map[string]any{"path": "/Trashed.txt", "type": "user", "withId": b.p.User, "permissions": 1})
		room := chat(t, file, b)
		must(t, a.do("DELETE", "/api/v1/files?path="+q("/Trashed.txt"), nil), 204)
		// Bob's files still open, without the trashed one, once his mount
		// table is built again (a share of a file in the trash broke it).
		e.app.Files.Invalidate(b.p.User)
		if r := must(t, b.do("GET", "/api/v1/files/list?path=/", nil), 200); strings.Contains(string(r.raw), "Trashed.txt") {
			t.Fatalf("a trashed file still shared: %s", r.raw)
		}
		// Nobody reads a file in the trash: both are out.
		out(t, room, a.p.User, b.p.User)
		must(t, b.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), nil), 404)
		must(t, b.send(t, room, 1, "still here?", nil), 404)
		// Restored, Alice opens it again: the same chat, her keys kept, and
		// her next message makes generation 2 for her alone (Bob reads the
		// file again, but is in its chat only once he opens it).
		var item int64
		for _, it := range must(t, a.do("GET", "/api/v1/trash", nil), 200).body["items"].([]any) {
			if m := it.(map[string]any); m["name"] == "Trashed.txt" {
				item = pnum(m["id"])
			}
		}
		must(t, a.do("POST", fmt.Sprintf("/api/v1/trash/%d/restore", item), nil), 200)
		if got := int64(must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/files/%d/room", file), nil), 200).body["id"].(float64)); got != room {
			t.Fatalf("restored file's chat %d, not %d", got, room)
		}
		must(t, a.send(t, room, 2, "back", map[int64]string{a.p.User: a.p.Fingerprint()}), 200)
		// Deleted again and purged: the chat keeps nobody.
		must(t, a.do("DELETE", "/api/v1/files?path="+q("/Trashed.txt"), nil), 204)
		for _, it := range must(t, a.do("GET", "/api/v1/trash", nil), 200).body["items"].([]any) {
			if m := it.(map[string]any); m["name"] == "Trashed.txt" {
				must(t, a.do("DELETE", fmt.Sprintf("/api/v1/trash/%d", pnum(m["id"])), nil), 204)
			}
		}
		out(t, room, a.p.User)
	})

	// Alice kept every file she still reads: still in those chats.
	var rooms int
	_ = e.app.Pool.QueryRow(context.Background(), `SELECT count(*) FROM talk_members m JOIN talk_rooms r ON r.id = m.room_id WHERE r.kind = 'file' AND m.user_id = $1`, a.p.User).Scan(&rooms)
	if rooms != 8 {
		t.Fatalf("alice is in %d file chats, want 8", rooms)
	}
}
