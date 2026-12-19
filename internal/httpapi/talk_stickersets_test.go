package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/talk"
	"hearth/internal/talk/talktest"
	"hearth/internal/telegram/tgtest"
)

const stickerToken = "424242:stand-in-bot-token"

// stickerEnv is a Talk server whose Telegram is the stand-in Bot API
// (never Telegram itself), with the jobs running. token "" is a server
// whose admin set no bot token. The picture engine converts the
// stickers, so the tests skip without it (TEST_IMAGE_ENGINE); video
// stickers also need the static ffmpeg (TEST_STICKER_FFMPEG), without
// which they are left out of a pack, as on a server without ffmpeg.
func stickerEnv(t *testing.T, token string) (*env, *tgtest.Server) {
	t.Helper()
	if os.Getenv("TEST_IMAGE_ENGINE") == "" {
		t.Skip("TEST_IMAGE_ENGINE not set (scripts/build-image-engine.sh)")
	}
	tg := tgtest.New(stickerToken)
	tg.Sample()
	srv := httptest.NewServer(tg)
	t.Cleanup(srv.Close)
	e := newEnv(t, func(c *config.Config) {
		c.Talk = config.Talk{Enabled: true, SealedCopyDefault: true, TelegramToken: token, TelegramAPI: srv.URL}
		c.Media.FFmpegPath = os.Getenv("TEST_STICKER_FFMPEG")
		// Production uses the same hearth-jail for images and FFmpeg.
		c.Media.Jail = c.Images.Limiter
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = e.app.Jobs.Run(ctx) }()
	return e, tg
}

// videos says whether this run converts video stickers.
func videos() bool { return os.Getenv("TEST_STICKER_FFMPEG") != "" }

// stickerSets is the person's picker: their packs by id, and the ids in
// their order.
func stickerSets(t *testing.T, c *client) (map[int64]map[string]any, []int64) {
	t.Helper()
	by, order := map[int64]map[string]any{}, []int64{}
	for _, s := range must(t, c.do("GET", "/api/v1/talk/sticker-sets", nil), 200).body["sets"].([]any) {
		m := s.(map[string]any)
		id := int64(m["id"].(float64))
		by[id] = m
		order = append(order, id)
	}
	return by, order
}

// addSet adds a pack by what a person pastes and gives its id.
func addSet(t *testing.T, c *client, pasted string) int64 {
	t.Helper()
	return int64(must(t, c.do("POST", "/api/v1/talk/sticker-sets", map[string]any{"link": pasted}), 200).body["id"].(float64))
}

// settled waits until the pack is no longer being fetched and gives it.
func settled(t *testing.T, c *client, id int64) map[string]any {
	t.Helper()
	for deadline := time.Now().Add(4 * time.Minute); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		by, _ := stickerSets(t, c)
		s, ok := by[id]
		if !ok {
			t.Fatalf("pack %d is not in the picker", id)
		}
		if s["state"] != talk.SetFetching {
			return s
		}
	}
	t.Fatalf("pack %d was still being fetched after four minutes", id)
	return nil
}

func emojiOf(set map[string]any) string {
	var out []string
	for _, s := range set["stickers"].([]any) {
		out = append(out, s.(map[string]any)["emoji"].(string))
	}
	return strings.Join(out, " ")
}

// TestTalkStickerSets: a pack is fetched once for the whole server and
// added per person. A person adds it by its link; it is converted in the
// background and its stickers are WebP pictures anyone signed in can
// load; a second person gets the server's copy with no second fetch;
// taking it out of one picker leaves the other's; the order is each
// person's own; a pack Telegram does not have fails with its reason and
// is tried again when added again; a guest's account starts no import;
// the admins see every pack with its size and remove one for everybody.
func TestTalkStickerSets(t *testing.T) {
	e, tg := stickerEnv(t, stickerToken)
	e.user("root", true, "user")
	admin := e.client()
	must(t, admin.signin("root", pw), 200)
	must(t, admin.do("POST", "/api/v1/auth/confirm", map[string]any{"password": pw}), 200)
	a, b := newTalker(t, e, "alice"), newTalker(t, e, "bob")

	if l := must(t, a.do("GET", "/api/v1/talk/sticker-sets", nil), 200).body; l["canImport"] != true || len(l["sets"].([]any)) != 0 {
		t.Fatalf("an empty picker: %v", l)
	}
	for _, bad := range []string{"https://example.org/addstickers/HearthShapes", "a pack", "https://t.me/addstickers/../getMe"} {
		if r := a.do("POST", "/api/v1/talk/sticker-sets", map[string]any{"link": bad}); r.status != 422 || r.code() != "talk_bad_sticker_link" {
			t.Fatalf("%q: %d %s", bad, r.status, r.raw)
		}
	}
	if tg.Calls("getStickerSet") != 0 {
		t.Fatal("a bad link reached Telegram")
	}

	// Alice adds the pack by its link: fetched, converted, ready.
	shapes := addSet(t, a.client, "https://t.me/addstickers/HearthShapes")
	set := settled(t, a.client, shapes)
	want, count := "🟢 🟦", 2
	if videos() {
		want, count = "🟢 🟦 🟧", 3
	}
	if set["state"] != talk.SetReady || set["title"] != "Hearth shapes" || set["name"] != "hearthshapes" || set["total"] != 3.0 || emojiOf(set) != want {
		t.Fatalf("the pack: %v", set)
	}
	for i, s := range set["stickers"].([]any) {
		st := s.(map[string]any)
		id := int64(st["id"].(float64))
		for _, path := range []string{"", "/thumb"} {
			res, body := b.raw("GET", fmt.Sprintf("/api/v1/talk/sticker-sets/stickers/%d%s", id, path), nil, nil)
			if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/webp" || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") ||
				len(body) < 12 || string(body[:4]) != "RIFF" || string(body[8:12]) != "WEBP" {
				t.Fatalf("sticker %d%s: %d %s, %d bytes", id, path, res.StatusCode, res.Header.Get("Content-Type"), len(body))
			}
			moves := strings.Contains(string(body), "ANMF")
			if path == "/thumb" && moves {
				t.Fatalf("sticker %d: the picker's still is animated", id)
			}
			if path == "" && moves != (i > 0) || (path == "" && (st["animated"] == true) != moves) {
				t.Fatalf("sticker %d (%v): animated in the list %v, in its bytes %v", i, st["emoji"], st["animated"], moves)
			}
		}
		if w, h := st["w"].(float64), st["h"].(float64); w < 16 || w > 320 || h < 16 || h > 320 {
			t.Fatalf("sticker %d: %vx%v", id, w, h)
		}
	}
	first := int64(set["stickers"].([]any)[0].(map[string]any)["id"].(float64))
	if res, _ := e.client().raw("GET", fmt.Sprintf("/api/v1/talk/sticker-sets/stickers/%d", first), nil, nil); res.StatusCode != 401 {
		t.Fatalf("a sticker without a sign-in: %d", res.StatusCode)
	}

	// Bob has nothing until he adds it; the server's copy is his at once,
	// by the bare name in another case, and Telegram is not asked again.
	if by, _ := stickerSets(t, b.client); len(by) != 0 {
		t.Fatalf("Bob's picker before: %v", by)
	}
	sets, files := tg.Calls("getStickerSet"), tg.Calls("getFile")
	if got := addSet(t, b.client, "HEARTHshapes"); got != shapes {
		t.Fatalf("Bob got pack %d, Alice %d", got, shapes)
	}
	if by, _ := stickerSets(t, b.client); by[shapes]["state"] != talk.SetReady || emojiOf(by[shapes]) != want {
		t.Fatalf("Bob's picker: %v", by)
	}
	addSet(t, b.client, "hearthshapes") // again: nothing changes
	if tg.Calls("getStickerSet") != sets || tg.Calls("getFile") != files {
		t.Fatal("a pack the server has was fetched again")
	}

	// Taking it out is Bob's alone, and only once.
	must(t, b.do("DELETE", fmt.Sprintf("/api/v1/talk/sticker-sets/%d", shapes), nil), 204)
	must(t, b.do("DELETE", fmt.Sprintf("/api/v1/talk/sticker-sets/%d", shapes), nil), 404)
	if by, _ := stickerSets(t, b.client); len(by) != 0 {
		t.Fatalf("Bob's picker after: %v", by)
	}
	if by, _ := stickerSets(t, a.client); len(by) != 1 {
		t.Fatalf("Alice's picker after Bob took his out: %v", by)
	}
	// A sticker of a pack one does not have still loads (a chat shows it).
	if res, _ := b.raw("GET", fmt.Sprintf("/api/v1/talk/sticker-sets/stickers/%d", first), nil, nil); res.StatusCode != 200 {
		t.Fatalf("a sticker of a pack not in the picker: %d", res.StatusCode)
	}

	// A pack Telegram does not have: failed with its reason; adding it
	// again asks Telegram again.
	gone := addSet(t, a.client, "t.me/addstickers/NoSuchPack")
	if s := settled(t, a.client, gone); s["state"] != talk.SetFailed || !strings.Contains(s["error"].(string), "no pack of that name") {
		t.Fatalf("a pack Telegram lacks: %v", s)
	}
	sets = tg.Calls("getStickerSet")
	if again := addSet(t, a.client, "nosuchpack"); again != gone {
		t.Fatalf("the retry made another pack: %d and %d", again, gone)
	}
	for i := 0; tg.Calls("getStickerSet") == sets; i++ {
		if i > 300 {
			t.Fatal("adding a failed pack again did not ask Telegram again")
		}
		time.Sleep(100 * time.Millisecond)
	}
	settled(t, a.client, gone)
	// An emoji set is not a sticker pack.
	tg.Add("HearthEmoji", "Emoji", "custom_emoji", tgtest.File{Emoji: "🙂", Kind: "still", Data: tgtest.Still()})
	if s := settled(t, a.client, addSet(t, a.client, "HearthEmoji")); s["state"] != talk.SetFailed || !strings.Contains(s["error"].(string), "Only sticker packs") {
		t.Fatalf("an emoji set: %v", s)
	}

	// Each person's order is their own: Alice puts a second pack first.
	tg.Add("HearthTwo", "Second", "", tgtest.File{Emoji: "⭐", Kind: "still", Data: tgtest.Still()})
	two := addSet(t, a.client, "HearthTwo")
	settled(t, a.client, two)
	addSet(t, b.client, "HearthShapes")
	addSet(t, b.client, "HearthTwo")
	must(t, a.do("PUT", "/api/v1/talk/sticker-sets/order", map[string]any{"sets": []int64{two, shapes}}), 204)
	if _, order := stickerSets(t, a.client); len(order) != 4 || order[0] != two || order[1] != shapes {
		t.Fatalf("Alice's order: %v (second %d, shapes %d)", order, two, shapes)
	}
	if _, order := stickerSets(t, b.client); len(order) != 2 || order[0] != shapes || order[1] != two {
		t.Fatalf("Bob's order changed with Alice's: %v", order)
	}

	// A guest's account adds what the server has and starts no import.
	g := newTalkerAs(t, e, "gus", "guest")
	if got := addSet(t, g.client, "HearthTwo"); got != two {
		t.Fatalf("a guest adding a pack the server has: %d", got)
	}
	tg.Add("HearthThree", "Third", "", tgtest.File{Emoji: "⭐", Kind: "still", Data: tgtest.Still()})
	sets = tg.Calls("getStickerSet")
	if r := g.do("POST", "/api/v1/talk/sticker-sets", map[string]any{"link": "HearthThree"}); r.status != 403 || tg.Calls("getStickerSet") != sets {
		t.Fatalf("a guest starting an import: %d %s", r.status, r.raw)
	}

	// The admins: every pack with its size and its people; others not.
	must(t, a.do("GET", "/api/v1/admin/talk/sticker-sets", nil), 403)
	must(t, a.do("DELETE", fmt.Sprintf("/api/v1/admin/talk/sticker-sets/%d", shapes), nil), 403)
	list := must(t, admin.do("GET", "/api/v1/admin/talk/sticker-sets", nil), 200).body
	if list["canImport"] != true || list["videos"] != videos() || len(list["sets"].([]any)) != 4 {
		t.Fatalf("the admins' list: %v", list)
	}
	for _, s := range list["sets"].([]any) {
		m := s.(map[string]any)
		switch int64(m["id"].(float64)) {
		case shapes:
			if m["people"] != 2.0 || m["stickers"] != float64(count) || m["bytes"].(float64) < 1000 || m["addedBy"] != "alice" || m["state"] != talk.SetReady {
				t.Fatalf("shapes for the admins: %v", m)
			}
		case gone:
			if m["state"] != talk.SetFailed || m["bytes"] != 0.0 || m["people"] != 1.0 {
				t.Fatalf("the failed pack for the admins: %v", m)
			}
		}
	}
	// Removed by an admin, the pack is gone from every picker and its
	// pictures from the server.
	must(t, admin.do("DELETE", fmt.Sprintf("/api/v1/admin/talk/sticker-sets/%d", shapes), nil), 204)
	must(t, admin.do("DELETE", fmt.Sprintf("/api/v1/admin/talk/sticker-sets/%d", shapes), nil), 404)
	for _, c := range []*client{a.client, b.client} {
		if by, _ := stickerSets(t, c); by[shapes] != nil {
			t.Fatalf("the removed pack is still in a picker: %v", by)
		}
	}
	if res, _ := a.raw("GET", fmt.Sprintf("/api/v1/talk/sticker-sets/stickers/%d", first), nil, nil); res.StatusCode != 404 {
		t.Fatalf("a removed pack's sticker: %d", res.StatusCode)
	}
	var left int
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM talk_set_stickers WHERE set_id = $1`, shapes).Scan(&left)
	if left != 0 {
		t.Fatalf("%d pictures of the removed pack are still kept", left)
	}
}

// TestTalkStickerHostileSet: a pack with files that are not what they
// say (a gzip that unpacks without end, nested brackets, an animation
// two minutes long, a web page as a picture, a video over the limit,
// noise as a video) is brought in without them: the good stickers are
// kept, in their places, and the server goes on.
func TestTalkStickerHostileSet(t *testing.T) {
	e, tg := stickerEnv(t, stickerToken)
	a := newTalker(t, e, "alice")
	set := settled(t, a.client, addSet(t, a.client, "HearthHostile"))
	if set["state"] != talk.SetReady || set["total"] != 8.0 || emojiOf(set) != "🟢 🟦" {
		t.Fatalf("the hostile pack: %v", set)
	}
	var stored int
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM talk_set_stickers WHERE length(data) > 524288 OR length(thumb) > 65536 OR width > 320 OR height > 320`).Scan(&stored)
	if stored != 0 {
		t.Fatal("a sticker over the bounds was kept")
	}
	// A pack of nothing but bad files fails, and says so.
	tg.Add("HearthBad", "Bad", "", tgtest.File{Emoji: "🎭", Kind: "still", Data: []byte("<html></html>")}, tgtest.File{Emoji: "🕳", Kind: "animated", Data: []byte("not gzip")})
	if s := settled(t, a.client, addSet(t, a.client, "HearthBad")); s["state"] != talk.SetFailed || !strings.Contains(s["error"].(string), "None of the pack") {
		t.Fatalf("a pack of bad files: %v", s)
	}
}

// TestTalkStickerImportOff: without a bot token no import is offered: the
// picker says so, a pack the server lacks is refused, nothing is asked
// of Telegram; a pack the server already has can still be added.
func TestTalkStickerImportOff(t *testing.T) {
	e, tg := stickerEnv(t, "")
	e.user("root", true, "user")
	admin := e.client()
	must(t, admin.signin("root", pw), 200)
	a := newTalker(t, e, "alice")
	if l := must(t, a.do("GET", "/api/v1/talk/sticker-sets", nil), 200).body; l["canImport"] != false {
		t.Fatalf("the picker without a token: %v", l)
	}
	if r := a.do("POST", "/api/v1/talk/sticker-sets", map[string]any{"link": "HearthShapes"}); r.status != 409 || r.code() != "talk_sticker_import_off" {
		t.Fatalf("an import without a token: %d %s", r.status, r.raw)
	}
	if l := must(t, admin.do("GET", "/api/v1/admin/talk/sticker-sets", nil), 200).body; l["canImport"] != false || len(l["sets"].([]any)) != 0 {
		t.Fatalf("the admins' list without a token: %v", l)
	}
	if n := tg.Calls("getStickerSet"); n != 0 {
		t.Fatalf("Telegram was asked %d times without a token", n)
	}
	// A pack brought in while there was a token stays usable.
	var id int64
	if err := e.app.Pool.QueryRow(t.Context(), `INSERT INTO talk_sticker_sets (name, title, state, total) VALUES ('kept', 'Kept', 'ready', 0) RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if got := addSet(t, a.client, "t.me/addstickers/Kept"); got != id {
		t.Fatalf("a kept pack: %d, want %d", got, id)
	}
}

// TestTalkStickerImportResumes: an import that stops (Telegram asking
// to wait, a deploy) goes on from where it was: the stickers already
// kept are not fetched again. One that uses up its tries is marked
// failed, never left "fetching", and nothing in a failure names the
// bot token.
func TestTalkStickerImportResumes(t *testing.T) {
	e, tg := stickerEnv(t, stickerToken)
	a := newTalker(t, e, "alice")
	ctx := t.Context()
	var id int64
	if err := e.app.Pool.QueryRow(ctx, `INSERT INTO talk_sticker_sets (name) VALUES ('hearthmany') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO talk_sticker_installs (user_id, set_id) VALUES ($1, $2)`, a.p.User, id); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{"set": id})
	// Telegram asks to wait: the try ends with an error (the job is tried
	// again later) and the pack is still being fetched.
	tg.Busy(1)
	if err := e.app.Talk.StickerImportJob(ctx, payload); err == nil || strings.Contains(err.Error(), stickerToken) {
		t.Fatalf("a try while Telegram is busy: %v", err)
	}
	if by, _ := stickerSets(t, a.client); by[id]["state"] != talk.SetFetching {
		t.Fatalf("after a busy try: %v", by[id])
	}
	// A try cut short part of the way (its time ran out, a deploy).
	short, cancel := context.WithCancel(ctx)
	go func() {
		for tg.Calls("getFile") < 10 {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
	}()
	if err := e.app.Talk.StickerImportJob(short, payload); err == nil {
		t.Fatal("a try cut short reported success")
	}
	by, _ := stickerSets(t, a.client)
	part := len(by[id]["stickers"].([]any))
	if by[id]["state"] != talk.SetFetching || by[id]["total"] != 120.0 || part < 5 || part >= 120 {
		t.Fatalf("after a try cut short: state %v, %d of %v kept", by[id]["state"], part, by[id]["total"])
	}
	// The next try brings in only the rest.
	before := tg.Calls("getFile")
	began := time.Now()
	if err := e.app.Talk.StickerImportJob(ctx, payload); err != nil {
		t.Fatal(err)
	}
	t.Logf("the rest of a 120-sticker pack (%d stickers, ten of them animated) took %s", 120-part, time.Since(began).Round(time.Millisecond))
	by, _ = stickerSets(t, a.client)
	if by[id]["state"] != talk.SetReady || len(by[id]["stickers"].([]any)) != 120 || by[id]["title"] != "Hearth many" {
		t.Fatalf("after the last try: %v %d", by[id]["state"], len(by[id]["stickers"].([]any)))
	}
	if fetched := tg.Calls("getFile") - before; fetched != 120-part {
		t.Fatalf("the last try fetched %d files for %d missing stickers", fetched, 120-part)
	}
	// A ready pack is left alone.
	before = tg.Calls("getStickerSet")
	if err := e.app.Talk.StickerImportJob(ctx, payload); err != nil || tg.Calls("getStickerSet") != before {
		t.Fatalf("a ready pack was fetched again: %v", err)
	}
	// Tries used up: failed, with a reason for the person.
	var lost int64
	_ = e.app.Pool.QueryRow(ctx, `INSERT INTO talk_sticker_sets (name) VALUES ('hearthlost') RETURNING id`).Scan(&lost)
	_, _ = e.app.Pool.Exec(ctx, `INSERT INTO talk_sticker_installs (user_id, set_id, pos) VALUES ($1, $2, 9)`, a.p.User, lost)
	lostPayload, _ := json.Marshal(map[string]any{"set": lost})
	e.app.Talk.StickerImportFailed(ctx, lostPayload, context.DeadlineExceeded)
	by, _ = stickerSets(t, a.client)
	if by[lost]["state"] != talk.SetFailed || by[lost]["error"] == "" || strings.Contains(fmt.Sprint(by[lost]), stickerToken) {
		t.Fatalf("a pack whose tries ran out: %v", by[lost])
	}
	e.app.Talk.StickerImportFailed(ctx, payload, context.DeadlineExceeded)
	if by, _ = stickerSets(t, a.client); by[id]["state"] != talk.SetReady {
		t.Fatal("a late failure notice undid a ready pack")
	}
}

// TestTalkStickerInBothChats: a sticker travels as a reference to the
// pack's picture, in a Standard chat in the message as stored and in an
// Encrypted chat inside the sealed text, where the server can read
// nothing of it.
func TestTalkStickerInBothChats(t *testing.T) {
	e, _ := stickerEnv(t, stickerToken)
	a, b := newTalker(t, e, "alice"), newTalker(t, e, "bob")
	set := settled(t, a.client, addSet(t, a.client, "HearthShapes"))
	st := set["stickers"].([]any)[1].(map[string]any)
	id := int64(st["id"].(float64))
	ref := func(marker string) string {
		return fmt.Sprintf(`{"v":1,"pic":{"id":0,"key":"","mime":"image/webp","w":%v,"h":%v,"name":%s},"sticker":{"id":%d,"set":%d,"animated":true}}`,
			st["w"], st["h"], jsonString(marker), id, int64(set["id"].(float64)))
	}

	// Standard: stored as sent; Bob reads the reference and loads the
	// picture though he never added the pack; the chat's line is the
	// sticker's emoji.
	std := createStandard(t, a, "direct", "", b.p.User)
	seq := int64(must(t, a.do("POST", roomPath(std, "/messages"), map[string]any{"body": plainBody(std, a.p.User, 1, 0, ref("🟦"))}), 200).body["seq"].(float64))
	got := payloads(t, b.client, roomPath(std, "/messages"), nil)[seq]
	if s, _ := got["sticker"].(map[string]any); s == nil || s["id"] != float64(id) || got["pic"].(map[string]any)["key"] != "" {
		t.Fatalf("the Standard chat's sticker: %v", got)
	}
	if res, _ := b.raw("GET", fmt.Sprintf("/api/v1/talk/sticker-sets/stickers/%d", id), nil, nil); res.StatusCode != 200 {
		t.Fatalf("Bob loading the sticker: %d", res.StatusCode)
	}
	if words := talk.Words(talk.KindMessage, []byte(ref("🟦"))); words == nil || *words != "🟦" {
		t.Fatalf("what the search index keeps of a sticker: %v", words)
	}

	// Encrypted: the same reference inside the sealed text. The server
	// takes the message and holds nothing of what it says.
	enc := createRoom(t, a, "direct", "", b.p.User)
	must(t, a.send(t, enc, 1, "hello", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	marker := "sealed-sticker-marker-7c1e"
	sealed := a.p.Seal(a.keys[roomKeyName(enc, 1)], talktest.Head{Kind: 1, Room: enc, Generation: 1}, []byte(ref(marker)))
	must(t, a.do("POST", roomPath(enc, "/messages"), map[string]any{"body": sealed}), 200)
	for _, tbl := range []string{"talk_messages", "talk_rooms", "talk_members", "jobs", "talk_media"} {
		var dump *string
		if err := e.app.Pool.QueryRow(t.Context(), fmt.Sprintf(`SELECT string_agg(row_to_json(r)::text, E'\n') FROM %q r`, tbl)).Scan(&dump); err != nil {
			t.Fatalf("%s: %v", tbl, err)
		}
		if dump != nil && (strings.Contains(*dump, marker) || strings.Contains(*dump, fmt.Sprintf("%x", marker))) {
			t.Fatalf("table %s holds the sealed sticker's text", tbl)
		}
	}
	var kept int
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM talk_messages WHERE room_id = $1`, enc).Scan(&kept)
	if kept != 2 {
		t.Fatalf("the Encrypted chat holds %d messages", kept)
	}
}

// TestTalkStickerSetsForEveryone: an admin adds a pack for everyone by
// its link. It is brought in once, and once ready it is in every
// person's picker, after their own packs, without any of them adding it,
// and in the picker of a person added later. Only admins may add one. A
// person hides it from their own picker (it is then listed as hidden)
// and shows it again by adding it; hiding is theirs alone. Putting packs
// in order keeps a pack for everyone in its place. The admins see the
// flag and turn it off: the pack leaves the pickers of those who did not
// add it themselves. Removed by an admin, it is gone from every picker.
func TestTalkStickerSetsForEveryone(t *testing.T) {
	e, tg := stickerEnv(t, stickerToken)
	e.user("root", true, "user")
	admin := e.client()
	must(t, admin.signin("root", pw), 200)
	must(t, admin.do("POST", "/api/v1/auth/confirm", map[string]any{"password": pw}), 200)
	a, b := newTalker(t, e, "alice"), newTalker(t, e, "bob")
	tg.Add("HearthAll", "For all", "", tgtest.File{Emoji: "⭐", Kind: "still", Data: tgtest.Still()}, tgtest.File{Emoji: "🌙", Kind: "still", Data: tgtest.Still()})
	tg.Add("HearthMine", "Mine", "", tgtest.File{Emoji: "🍀", Kind: "still", Data: tgtest.Still()})
	everyoneOf := func(id int64) bool {
		for _, s := range must(t, admin.do("GET", "/api/v1/admin/talk/sticker-sets", nil), 200).body["sets"].([]any) {
			if m := s.(map[string]any); int64(m["id"].(float64)) == id {
				return m["everyone"] == true
			}
		}
		t.Fatalf("pack %d is not in the admins' list", id)
		return false
	}
	hiddenOf := func(c *client) []any {
		return must(t, c.do("GET", "/api/v1/talk/sticker-sets", nil), 200).body["hidden"].([]any)
	}

	// Only an admin adds a pack for everyone; a bad link is refused.
	must(t, a.do("POST", "/api/v1/admin/talk/sticker-sets", map[string]any{"link": "HearthAll"}), 403)
	if r := admin.do("POST", "/api/v1/admin/talk/sticker-sets", map[string]any{"link": "https://example.org/x"}); r.status != 422 {
		t.Fatalf("a bad link for everyone: %d %s", r.status, r.raw)
	}
	// Alice has a pack of her own first.
	mine := addSet(t, a.client, "HearthMine")
	settled(t, a.client, mine)
	all := int64(must(t, admin.do("POST", "/api/v1/admin/talk/sticker-sets", map[string]any{"link": "https://t.me/addstickers/HearthAll"}), 200).body["id"].(float64))
	for i := 0; ; i++ {
		var state string
		_ = e.app.Pool.QueryRow(t.Context(), `SELECT state FROM talk_sticker_sets WHERE id = $1`, all).Scan(&state)
		if state == talk.SetReady {
			break
		}
		if i > 2400 || state == talk.SetFailed {
			t.Fatalf("the pack for everyone did not come in: %q", state)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !everyoneOf(all) {
		t.Fatal("the admins' list does not mark the pack for everyone")
	}
	// In every picker, after the person's own, with its stickers; the
	// admin's own too. Nobody added it: no row per person.
	if by, order := stickerSets(t, a.client); len(order) != 2 || order[0] != mine || order[1] != all || by[all]["everyone"] != true || emojiOf(by[all]) != "⭐ 🌙" {
		t.Fatalf("Alice's picker: %v %v", order, by)
	}
	if by, order := stickerSets(t, b.client); len(order) != 1 || by[all] == nil || by[all]["everyone"] != true {
		t.Fatalf("Bob's picker: %v", order)
	}
	if _, order := stickerSets(t, admin); len(order) != 1 || order[0] != all {
		t.Fatalf("the admin's picker: %v", order)
	}
	var rows int
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM talk_sticker_installs WHERE set_id = $1`, all).Scan(&rows)
	if rows != 0 {
		t.Fatalf("%d install rows for a pack for everyone", rows)
	}
	// A person added later has it too.
	c := newTalker(t, e, "carol")
	if by, _ := stickerSets(t, c.client); by[all] == nil {
		t.Fatal("a person added later does not have the pack for everyone")
	}

	// Bob hides it: gone from his picker, listed as hidden; Alice's is as
	// it was. Hiding it twice says it is not in his picker.
	must(t, b.do("DELETE", fmt.Sprintf("/api/v1/talk/sticker-sets/%d", all), nil), 204)
	must(t, b.do("DELETE", fmt.Sprintf("/api/v1/talk/sticker-sets/%d", all), nil), 404)
	if by, _ := stickerSets(t, b.client); by[all] != nil {
		t.Fatal("a hidden pack is still in Bob's picker")
	}
	if h := hiddenOf(b.client); len(h) != 1 || int64(h[0].(map[string]any)["id"].(float64)) != all || h[0].(map[string]any)["name"] != "hearthall" {
		t.Fatalf("Bob's hidden packs: %v", h)
	}
	if by, _ := stickerSets(t, a.client); by[all] == nil || len(hiddenOf(a.client)) != 0 {
		t.Fatal("Bob hiding the pack changed Alice's picker")
	}
	// Shown again by adding it, with no fetch from Telegram.
	calls := tg.Calls("getStickerSet")
	if got := addSet(t, b.client, "hearthall"); got != all {
		t.Fatalf("showing the pack again gave %d, want %d", got, all)
	}
	if by, _ := stickerSets(t, b.client); by[all] == nil || len(hiddenOf(b.client)) != 0 || tg.Calls("getStickerSet") != calls {
		t.Fatal("the pack was not shown again")
	}

	// Carol puts it before her own pack: the order is kept.
	cm := addSet(t, c.client, "HearthMine")
	must(t, c.do("PUT", "/api/v1/talk/sticker-sets/order", map[string]any{"sets": []int64{all, cm}}), 204)
	if _, order := stickerSets(t, c.client); len(order) != 2 || order[0] != all || order[1] != cm {
		t.Fatalf("Carol's order: %v", order)
	}

	// Turned off: the pack leaves the pickers of those who did not add
	// it (Alice), stays with those who did (Bob added it again, Carol
	// ordered it), and nobody lists it as hidden.
	must(t, a.do("PUT", fmt.Sprintf("/api/v1/admin/talk/sticker-sets/%d/everyone", all), map[string]any{"everyone": false}), 403)
	must(t, admin.do("PUT", fmt.Sprintf("/api/v1/admin/talk/sticker-sets/%d/everyone", all), map[string]any{"everyone": false}), 204)
	must(t, admin.do("PUT", "/api/v1/admin/talk/sticker-sets/999999/everyone", map[string]any{"everyone": true}), 404)
	if everyoneOf(all) {
		t.Fatal("the pack is still marked for everyone")
	}
	if by, _ := stickerSets(t, a.client); by[all] != nil {
		t.Fatal("turned off, the pack is still in Alice's picker")
	}
	for _, p := range []*client{b.client, c.client} {
		if by, _ := stickerSets(t, p); by[all] == nil || by[all]["everyone"] == true {
			t.Fatalf("a person who added the pack lost it: %v", by)
		}
	}
	// On again, and Alice hides it: then removed by an admin, it is gone
	// from every picker and from every hidden list.
	must(t, admin.do("PUT", fmt.Sprintf("/api/v1/admin/talk/sticker-sets/%d/everyone", all), map[string]any{"everyone": true}), 204)
	must(t, a.do("DELETE", fmt.Sprintf("/api/v1/talk/sticker-sets/%d", all), nil), 204)
	if len(hiddenOf(a.client)) != 1 {
		t.Fatal("Alice's hidden list")
	}
	must(t, admin.do("DELETE", fmt.Sprintf("/api/v1/admin/talk/sticker-sets/%d", all), nil), 204)
	for _, p := range []*client{a.client, b.client, c.client, admin} {
		if by, _ := stickerSets(t, p); by[all] != nil || len(hiddenOf(p)) != 0 {
			t.Fatalf("the removed pack is still somewhere: %v", by)
		}
	}
	// A pack a person removes that is not for everyone is not hidden.
	must(t, a.do("DELETE", fmt.Sprintf("/api/v1/talk/sticker-sets/%d", mine), nil), 204)
	if len(hiddenOf(a.client)) != 0 {
		t.Fatal("a pack of one's own was listed as hidden")
	}
}
