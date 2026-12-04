package httpapi_test

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"

	"hearth/internal/talk/talktest"
)

// Conversations as Nextcloud Talk has them (internal/talk
// conversations.go; docs/plans/talk.md, section 4a): a group made with
// nobody else, Note to self, open conversations found and joined by
// those they are open to (never by others), links, and the keys of those
// who join by themselves (the room's sealed copy, else a key request).

func roomPath(room int64, rest string) string { return fmt.Sprintf("/api/v1/talk/rooms/%d%s", room, rest) }

// listRoom is the person's view of one room in their list.
func listRoom(t *testing.T, c *talker, room int64) map[string]any {
	t.Helper()
	for _, r := range must(t, c.do("GET", "/api/v1/talk/rooms", nil), 200).body["rooms"].([]any) {
		if m := r.(map[string]any); int64(m["id"].(float64)) == room {
			return m
		}
	}
	return nil
}

// openIDs is what Browse lists for c.
func openIDs(t *testing.T, c *talker) map[int64]bool {
	t.Helper()
	out := map[int64]bool{}
	for _, r := range must(t, c.do("GET", "/api/v1/talk/open", nil), 200).body["rooms"].([]any) {
		out[int64(r.(map[string]any)["id"].(float64))] = true
	}
	return out
}

func TestTalkConversationWithNobody(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	// A group with only its maker, a name and a description.
	r := must(t, a.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "standard": false, "name": "Ideas", "description": "Loose thoughts", "members": []int64{}}), 200)
	room := int64(r.body["id"].(float64))
	v := listRoom(t, a, room)
	if v["members"].(float64) != 1 || v["description"] != "Loose thoughts" || v["rotate"] != true || v["role"] != "owner" {
		t.Fatalf("new conversation: %v", v)
	}
	// Proper keys with one member: the first message makes generation 1,
	// signed by its sender and wrapped for them alone.
	must(t, a.send(t, room, 1, "first thought", map[int64]string{a.p.User: a.p.Fingerprint()}), 200)
	var wraps int
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM talk_room_keys WHERE room_id = $1`, room).Scan(&wraps)
	if wraps != 1 {
		t.Fatalf("wraps of a one-member room: %d", wraps)
	}
	// Bob added later reads the history from before.
	must(t, a.do("POST", roomPath(room, "/members"), map[string]any{"joiners": []map[string]any{{"user": b.p.User,
		"wraps": []map[string]any{{"gen": 1, "wrap": talktest.Wrap(b.p.Fingerprint())}}}}}), 204)
	if l := must(t, b.do("GET", "/api/v1/talk/rooms", nil), 200).body; len(l["keys"].([]any)) != 1 {
		t.Fatalf("bob's keys: %v", l["keys"])
	}
	if p := must(t, b.do("GET", roomPath(room, "/messages"), nil), 200).body; len(p["messages"].([]any)) != 1 {
		t.Fatalf("bob's history: %v", p)
	}
	// Name and description again; checks.
	must(t, b.do("PUT", roomPath(room, "/about"), map[string]any{"name": "Ideas 2", "description": ""}), 204)
	if v := listRoom(t, a, room); v["name"] != "Ideas 2" || v["description"] != nil {
		t.Fatalf("about: %v", v)
	}
	must(t, a.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": " ", "members": []int64{}}), 422)
	must(t, a.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": "Long", "description": strings.Repeat("x", 2001), "members": []int64{}}), 422)
	must(t, a.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "direct", "members": []int64{}}), 422)
}

func TestTalkNoteToSelf(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	id := int64(must(t, a.do("POST", "/api/v1/talk/self", nil), 200).body["id"].(float64))
	if again := int64(must(t, a.do("POST", "/api/v1/talk/self", nil), 200).body["id"].(float64)); again != id {
		t.Fatalf("a second Note to self: %d, %d", id, again)
	}
	if bs := int64(must(t, b.do("POST", "/api/v1/talk/self", nil), 200).body["id"].(float64)); bs == id {
		t.Fatal("bob got alice's Note to self")
	}
	if v := listRoom(t, a, id); v["kind"] != "self" || v["members"].(float64) != 1 {
		t.Fatalf("note to self: %v", v)
	}
	must(t, a.send(t, id, 1, "buy milk", map[int64]string{a.p.User: a.p.Fingerprint()}), 200)
	// Nobody else comes in, nobody leaves, nothing about it changes.
	must(t, a.do("POST", roomPath(id, "/members"), map[string]any{"joiners": []map[string]any{{"user": b.p.User}}}), 403)
	must(t, a.do("DELETE", roomPath(id, fmt.Sprintf("/members/%d", a.p.User)), nil), 403)
	must(t, a.do("PUT", roomPath(id, "/about"), map[string]any{"name": "Mine", "description": ""}), 403)
	must(t, a.do("PUT", roomPath(id, "/access"), map[string]any{"open": map[string]any{"org": true}, "link": "keep"}), 403)
	must(t, b.do("GET", roomPath(id, "/messages"), nil), 404)
}

func TestTalkOpenConversations(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carol")
	g := newTalkerAs(t, e, "gus", "guest")
	room := int64(must(t, a.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "standard": false, "name": "Town hall", "members": []int64{b.p.User},
		"open": map[string]any{"org": true}}), 200).body["id"].(float64))
	// Listed for members who are not in it; never for a guest, who may
	// neither browse nor join.
	if !openIDs(t, c)[room] || openIDs(t, a)[room] || openIDs(t, b)[room] {
		t.Fatal("open conversation listed wrongly")
	}
	must(t, g.do("GET", "/api/v1/talk/open", nil), 403)
	must(t, g.do("POST", fmt.Sprintf("/api/v1/talk/open/%d/join", room), nil), 403)
	must(t, c.do("GET", roomPath(room, "/messages"), nil), 404)

	// Generation 1, and its sealed copy from Alice's device: only the real
	// key (its commitment), only by a member, never replaced.
	must(t, a.send(t, room, 1, "welcome", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	key := a.keys[roomKeyName(room, 1)]
	must(t, a.do("POST", roomPath(room, "/copies"), map[string]any{"keys": []map[string]any{{"gen": 1, "key": make([]byte, 32)}}}), 422)
	must(t, a.do("POST", roomPath(room, "/copies"), map[string]any{"keys": []map[string]any{{"gen": 2, "key": key}}}), 422)
	must(t, c.do("POST", roomPath(room, "/copies"), map[string]any{"keys": []map[string]any{{"gen": 1, "key": key}}}), 404)
	must(t, a.do("POST", roomPath(room, "/copies"), map[string]any{"keys": []map[string]any{{"gen": 1, "key": key}}}), 204)

	// Carol joins: in the room, its key given whole with its record, the
	// release in the audit log; Browse no longer lists it for her.
	j := must(t, c.do("POST", fmt.Sprintf("/api/v1/talk/open/%d/join", room), nil), 200).body
	keys := j["keys"].([]any)
	if len(keys) != 1 || !bytes.Equal(b64(t, keys[0].(map[string]any)["key"]), key) || len(j["signers"].([]any)) != 1 {
		t.Fatalf("joined: %v", j)
	}
	var released int
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = 'talk.room_copy' AND target_id = $1`, fmt.Sprint(room)).Scan(&released)
	if released != 1 {
		t.Fatalf("releases recorded: %d", released)
	}
	if openIDs(t, c)[room] || listRoom(t, c, room) == nil {
		t.Fatal("carol is not in the room")
	}
	// Her device wraps the key for herself; then she is a member like any.
	must(t, c.do("POST", roomPath(room, fmt.Sprintf("/keys/%d", c.p.User)), map[string]any{"wraps": []map[string]any{{"gen": 1, "wrap": talktest.Wrap(c.p.Fingerprint())}}}), 204)
	if v := listRoom(t, c, room); v["waiting"] != false {
		t.Fatalf("carol waits: %v", v)
	}
	if p := must(t, c.do("GET", roomPath(room, "/messages"), nil), 200).body; len(p["messages"].([]any)) != 1 {
		t.Fatalf("carol's history: %v", p)
	}

	// Bob leaves; Alice makes generation 2 and keeps no copy of it: the
	// next joiner gets no keys from the server and asks a member's device.
	must(t, b.do("DELETE", roomPath(room, fmt.Sprintf("/members/%d", b.p.User)), nil), 204)
	must(t, a.send(t, room, 2, "after bob", map[int64]string{a.p.User: a.p.Fingerprint(), c.p.User: c.p.Fingerprint()}), 200)
	d := newTalker(t, e, "dan")
	j = must(t, d.do("POST", fmt.Sprintf("/api/v1/talk/open/%d/join", room), nil), 200).body
	if len(j["keys"].([]any)) != 0 {
		t.Fatalf("keys from an incomplete copy: %v", j)
	}
	if v := listRoom(t, d, room); v["waiting"] != true {
		t.Fatalf("dan is not waiting: %v", v)
	}
	reqs := must(t, a.do("GET", "/api/v1/talk/rooms", nil), 200).body["requests"].([]any)
	if len(reqs) != 1 || int64(reqs[0].(map[string]any)["user"].(float64)) != d.p.User {
		t.Fatalf("requests: %v", reqs)
	}
	// Bob may join again while it is open.
	must(t, b.do("POST", fmt.Sprintf("/api/v1/talk/open/%d/join", room), nil), 200)

	// A member who keeps no sealed copy of their own may make none for a
	// room (the server would then hold what it could not open before).
	_, _ = e.app.Pool.Exec(t.Context(), `UPDATE talk_accounts SET unlock_sealed = NULL WHERE user_id = $1`, c.p.User)
	must(t, c.do("POST", roomPath(room, "/copies"), map[string]any{"keys": []map[string]any{{"gen": 2, "key": a.keys[roomKeyName(room, 2)]}}}), 409)

	// Only the owner changes who can find it. Closed and with no link, the
	// copies go and nobody else may join, by id or otherwise.
	must(t, c.do("PUT", roomPath(room, "/access"), map[string]any{"open": map[string]any{}, "link": "off"}), 403)
	must(t, a.do("PUT", roomPath(room, "/access"), map[string]any{"open": map[string]any{}, "link": "off"}), 200)
	var copies int
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM talk_room_copies WHERE room_id = $1`, room).Scan(&copies)
	if copies != 0 {
		t.Fatalf("copies of a closed room: %d", copies)
	}
	f := newTalker(t, e, "fay")
	if openIDs(t, f)[room] {
		t.Fatal("a closed room is listed")
	}
	must(t, f.do("POST", fmt.Sprintf("/api/v1/talk/open/%d/join", room), nil), 404)
	must(t, a.do("POST", roomPath(room, "/copies"), map[string]any{"keys": []map[string]any{{"gen": 1, "key": key}}}), 404)
}

func TestTalkTeamConversations(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carol")
	team := num(t, must(t, a.do("POST", "/api/v1/teams", map[string]string{"name": "Crew"}), 201).body, "team.id")
	must(t, a.do("PUT", fmt.Sprintf("/api/v1/teams/%d/members/%d", team, b.p.User), map[string]string{"role": "member"}), 200)
	// Opening to a team one is not in is refused.
	must(t, c.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": "Not mine", "members": []int64{}, "open": map[string]any{"team": team}}), 403)
	must(t, a.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": "Both", "members": []int64{}, "open": map[string]any{"org": true, "team": team}}), 422)
	room := int64(must(t, a.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "standard": false, "name": "Crew room", "members": []int64{},
		"open": map[string]any{"team": team}}), 200).body["id"].(float64))
	if teams := must(t, a.do("GET", "/api/v1/talk/teams", nil), 200).body["teams"].([]any); len(teams) != 1 {
		t.Fatalf("teams: %v", teams)
	}
	// The team's members find it; others neither find nor join it.
	if !openIDs(t, b)[room] || openIDs(t, c)[room] {
		t.Fatal("team room listed wrongly")
	}
	must(t, c.do("POST", fmt.Sprintf("/api/v1/talk/open/%d/join", room), nil), 404)
	must(t, b.do("POST", fmt.Sprintf("/api/v1/talk/open/%d/join", room), nil), 200)
	// Out of the team, out of reach (though a member stays a member).
	must(t, a.do("DELETE", fmt.Sprintf("/api/v1/teams/%d/members/%d", team, b.p.User), nil), 204)
	if openIDs(t, b)[room] {
		t.Fatal("listed for someone out of the team")
	}
}

func TestTalkConversationLinks(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	c := newTalker(t, e, "carol")
	g := newTalkerAs(t, e, "gus", "guest")
	room := int64(must(t, a.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "standard": false, "name": "Book club", "description": "Monthly", "members": []int64{}}), 200).body["id"].(float64))
	must(t, a.send(t, room, 1, "chapter one", map[int64]string{a.p.User: a.p.Fingerprint()}), 200)
	// Not open: no copy may be kept.
	must(t, a.do("POST", roomPath(room, "/copies"), map[string]any{"keys": []map[string]any{{"gen": 1, "key": a.keys[roomKeyName(room, 1)]}}}), 404)
	tok := must(t, a.do("PUT", roomPath(room, "/access"), map[string]any{"open": map[string]any{}, "link": "new"}), 200).body["link"].(string)
	if len(tok) != 22 || listRoom(t, a, room)["link"] != tok {
		t.Fatalf("link: %q", tok)
	}
	must(t, a.do("POST", roomPath(room, "/copies"), map[string]any{"keys": []map[string]any{{"gen": 1, "key": a.keys[roomKeyName(room, 1)]}}}), 204)
	// Not listed anywhere; the link shows it to a member, never a guest.
	if openIDs(t, c)[room] {
		t.Fatal("a link-only room is listed")
	}
	if p := must(t, c.do("GET", "/api/v1/talk/links/"+tok, nil), 200).body; p["name"] != "Book club" || p["description"] != "Monthly" || p["member"] != nil {
		t.Fatalf("peek: %v", p)
	}
	must(t, g.do("GET", "/api/v1/talk/links/"+tok, nil), 403)
	must(t, c.do("GET", "/api/v1/talk/links/AAAAAAAAAAAAAAAAAAAAAA", nil), 404)
	must(t, c.do("POST", fmt.Sprintf("/api/v1/talk/open/%d/join", room), nil), 404)
	j := must(t, c.do("POST", "/api/v1/talk/links/"+tok+"/join", nil), 200).body
	if int64(j["room"].(float64)) != room || len(j["keys"].([]any)) != 1 {
		t.Fatalf("joined by link: %v", j)
	}
	// A new link: the old one stops working.
	tok2 := must(t, a.do("PUT", roomPath(room, "/access"), map[string]any{"open": map[string]any{}, "link": "new"}), 200).body["link"].(string)
	d := newTalker(t, e, "dan")
	must(t, d.do("POST", "/api/v1/talk/links/"+tok+"/join", nil), 404)
	must(t, d.do("GET", "/api/v1/talk/links/"+tok2, nil), 200)
	must(t, a.do("PUT", roomPath(room, "/access"), map[string]any{"open": map[string]any{}, "link": "off"}), 200)
	must(t, d.do("GET", "/api/v1/talk/links/"+tok2, nil), 404)
}

func TestTalkConversationPicture(t *testing.T) {
	if os.Getenv("TEST_IMAGE_ENGINE") == "" {
		t.Skip("TEST_IMAGE_ENGINE not set (scripts/build-image-engine.sh)")
	}
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	c := newTalker(t, e, "carol")
	room := int64(must(t, a.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "standard": false, "name": "Pics", "members": []int64{}}), 200).body["id"].(float64))
	img := image.NewRGBA(image.Rect(0, 0, 900, 600))
	for i := range img.Pix {
		img.Pix[i] = byte(i)
	}
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	must(t, a.do("PUT", roomPath(room, "/picture"), buf.Bytes()), 204)
	must(t, a.do("PUT", roomPath(room, "/picture"), []byte("not a picture")), 422)
	stamp := listRoom(t, a, room)["picture"]
	if stamp == nil {
		t.Fatal("no picture stamp")
	}
	got := must(t, a.do("GET", fmt.Sprintf("/api/v1/talk/pictures/%d", room), nil), 200)
	if !strings.HasPrefix(got.header.Get("Content-Type"), "image/") || len(got.raw) > 256<<10 {
		t.Fatalf("picture: %s, %d bytes", got.header.Get("Content-Type"), len(got.raw))
	}
	// Made to fit 256 px by the engine (its answer is a PNG here).
	cfg, _, err := image.DecodeConfig(bytes.NewReader(got.raw))
	if err != nil || cfg.Width != 256 || cfg.Height > 256 {
		t.Fatalf("picture not made small: %dx%d (%v)", cfg.Width, cfg.Height, err)
	}
	// Not for someone who may not join; for them once it is open.
	must(t, c.do("GET", fmt.Sprintf("/api/v1/talk/pictures/%d", room), nil), 404)
	tok := must(t, a.do("PUT", roomPath(room, "/access"), map[string]any{"open": map[string]any{}, "link": "new"}), 200).body["link"].(string)
	must(t, c.do("GET", fmt.Sprintf("/api/v1/talk/pictures/%d?link=%s", room, tok), nil), 200)
	must(t, c.do("GET", fmt.Sprintf("/api/v1/talk/pictures/%d?link=%s", room+1, tok), nil), 404)
	must(t, a.do("DELETE", roomPath(room, "/picture"), nil), 204)
	must(t, a.do("GET", fmt.Sprintf("/api/v1/talk/pictures/%d", room), nil), 404)
}

// b64 reads bytes the API gave as base64.
func b64(t *testing.T, v any) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(v.(string))
	if err != nil {
		t.Fatal(err)
	}
	return b
}
