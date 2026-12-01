package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/llm/llmtest"
)

// TestTalkDetailsMedia: a message sent as carrying media, a file or a
// voice message is listed in that section of the chat's details, newest
// first, for the room's members only; a send can mark only itself, and
// attachments up to 25 MiB of content are kept.
func TestTalkDetailsMedia(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carol")
	room := createRoom(t, a, "group", "Pictures", b.p.User)
	members := map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}
	must(t, a.send(t, room, 1, "plain", members), 200)
	b.keys[roomKeyName(room, 1)] = a.keys[roomKeyName(room, 1)]
	path := fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room)
	sendAs := func(tk *talker, text, kind string) int64 {
		t.Helper()
		body := map[string]any{"body": tk.sealed(room, 1, 0, text)}
		if kind != "" {
			body["media"] = kind
		}
		return seqOf(must(t, tk.do("POST", path, body), 200))
	}
	p1 := sendAs(a, "a picture", "media")
	f1 := sendAs(b, "a file", "file")
	v1 := sendAs(a, "a voice message", "voice")
	p2 := sendAs(b, "another picture", "media")
	must(t, a.do("POST", path, map[string]any{"body": a.sealed(room, 1, 0, "x"), "media": "nonsense"}), 422)
	list := func(tk *talker, kind string, q string) []int64 {
		t.Helper()
		r := must(t, tk.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/media?kind=%s%s", room, kind, q), nil), 200).body
		out := []int64{}
		for _, m := range r["messages"].([]any) {
			out = append(out, int64(m.(map[string]any)["seq"].(float64)))
		}
		return out
	}
	if got := list(b, "media", ""); len(got) != 2 || got[0] != p2 || got[1] != p1 {
		t.Fatalf("media: %v", got)
	}
	if got := list(a, "media", fmt.Sprintf("&before=%d", p2)); len(got) != 1 || got[0] != p1 {
		t.Fatalf("media before: %v", got)
	}
	if got := list(a, "file", ""); len(got) != 1 || got[0] != f1 {
		t.Fatalf("files: %v", got)
	}
	if got := list(b, "voice", ""); len(got) != 1 || got[0] != v1 {
		t.Fatalf("voice: %v", got)
	}
	must(t, c.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/media?kind=media", room), nil), 404)
	must(t, a.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/media?kind=other", room), nil), 422)

	// A 20 MiB attachment (over the old 8 MiB) is kept; over 26 MiB sealed
	// is refused.
	big := sealed(t, bytes.Repeat([]byte{7}, 20<<20))
	res, body := a.raw("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/attachments", room), bytes.NewReader(big), map[string]string{"Content-Type": "application/octet-stream"})
	if res.StatusCode != 200 {
		t.Fatalf("20 MiB attachment: %d %s", res.StatusCode, body)
	}
	huge := sealed(t, bytes.Repeat([]byte{7}, 27<<20))
	if res, _ := a.raw("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/attachments", room), bytes.NewReader(huge), map[string]string{"Content-Type": "application/octet-stream"}); res.StatusCode == 200 {
		t.Fatal("a 27 MiB attachment was kept")
	}
}

// TestTalkMakePicture: the smart picker's AI image is made by the image
// model the admins set, checked by the picture engine and handed back
// (nothing kept); the organisation's AI policy refuses it when the
// Copilot is off for the person or its model list leaves the image model
// out.
func TestTalkMakePicture(t *testing.T) {
	needEngine(t)
	e := newCopilotEnv(t, func(c *config.Config) { c.Talk = config.Talk{Enabled: true, SealedCopyDefault: true} })
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	a := newTalker(t, e.env, "alice")
	b := newTalker(t, e.env, "bob")
	room := createRoom(t, a, "direct", "", b.p.User)
	path := fmt.Sprintf("/api/v1/talk/rooms/%d/make-picture", room)
	must(t, a.do("POST", path, map[string]any{"prompt": "a lighthouse"}), 409)
	must(t, admin.do("PUT", "/api/v1/admin/copilot/image-model", map[string]string{"model": llmtest.ImageModel}), 200)
	r := must(t, a.do("POST", path, map[string]any{"prompt": "a lighthouse"}), 200).body
	if r["data"] == "" || r["width"].(float64) < 1 || !strings.HasPrefix(r["mime"].(string), "image/") {
		t.Fatalf("picture: %v %v %v", r["mime"], r["width"], r["height"])
	}
	if calls := e.llm.ImageCalls(); len(calls) != 1 || calls[0].Prompt != "a lighthouse" {
		t.Fatalf("image calls %+v", calls)
	}
	must(t, a.do("POST", path, map[string]any{"prompt": " "}), 422)
	ward := groupID(t, e.env, "Ward 9")
	if err := e.app.Users.SetGroups(context.Background(), audit.Actor{Name: "test"}, a.p.User, []int64{ward}); err != nil {
		t.Fatal(err)
	}
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "aiModels": []string{"standin"}})
	must(t, a.do("POST", path, map[string]any{"prompt": "a lighthouse"}), 409)
	setPolicy(t, admin, ward, map[string]any{"twoFactor": false, "graceSignins": 0, "graceDays": 0, "copilotOff": true})
	if res := a.do("POST", path, map[string]any{"prompt": "a lighthouse"}); res.status == 200 {
		t.Fatal("made under a policy that switches the Copilot off")
	}
	if len(e.llm.ImageCalls()) != 1 {
		t.Fatal("the image model was asked under the policy")
	}
}

// TestTalkFavouriteAndPeerRead: a favourite chat is listed first for the
// person who chose it only; a direct chat says how far the other person
// has read.
func TestTalkFavouriteAndPeerRead(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	c := newTalker(t, e, "carol")
	direct := createRoom(t, a, "direct", "", b.p.User)
	group := createRoom(t, a, "group", "Older", c.p.User)
	seq := seqOf(must(t, a.send(t, direct, 1, "hello", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200))
	first := func(tk *talker) int64 {
		return int64(must(t, tk.do("GET", "/api/v1/talk/rooms", nil), 200).body["rooms"].([]any)[0].(map[string]any)["id"].(float64))
	}
	if first(a) != direct {
		t.Fatal("the newest chat is not first")
	}
	must(t, a.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/favourite", group), map[string]any{"on": true}), 204)
	if first(a) != group || !roomIn(t, a, group)["favourite"].(bool) {
		t.Fatal("the favourite is not first")
	}
	if roomIn(t, c, group)["favourite"].(bool) {
		t.Fatal("a favourite is shared with others")
	}
	must(t, b.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/favourite", group), map[string]any{"on": true}), 404)
	if r := roomIn(t, a, direct); r["peerRead"] != nil {
		t.Fatalf("read before bob read: %v", r["peerRead"])
	}
	must(t, b.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/read", direct), map[string]any{"seq": seq}), 200)
	if r := roomIn(t, a, direct); int64(r["peerRead"].(float64)) != seq {
		t.Fatalf("peer read %v, want %d", r["peerRead"], seq)
	}
}
