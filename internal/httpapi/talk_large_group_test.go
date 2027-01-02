package httpapi_test

import "testing"

// TestTalkLargeGroupMembers: a group's details name every member, however
// many: a device makes the group's next key for those named, and the
// server takes it only with a wrap for each member with keys. Named by the
// first 500, nobody could write in a larger Encrypted group again.
func TestTalkLargeGroupMembers(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	z := newTalker(t, e, "zoe")
	room := createRoom(t, a, "group", "Everyone", z.p.User)
	if _, err := e.app.Pool.Exec(t.Context(), `WITH u AS (
			INSERT INTO users (username, display_name, password_hash, webauthn_handle)
			SELECT 'member' || g, 'Member ' || g, 'x', decode(lpad(to_hex(g), 64, '0'), 'hex') FROM generate_series(1, 600) g RETURNING id)
		INSERT INTO talk_members (room_id, user_id, role, read_seq) SELECT $1, id, 'member', 0 FROM u`, room); err != nil {
		t.Fatal(err)
	}
	members := must(t, a.do("GET", "/api/v1/talk/rooms/"+itoa(room), nil), 200).body["members"].([]any)
	if len(members) != 602 {
		t.Fatalf("%d members named of 602", len(members))
	}
	with := 0
	for _, m := range members {
		if m := m.(map[string]any); m["pending"] == false {
			with++
		}
	}
	if with != 2 {
		t.Fatalf("%d members with keys, want alice and zoe", with)
	}
}
