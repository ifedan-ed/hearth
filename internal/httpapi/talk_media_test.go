package httpapi_test

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hearth/internal/config"
	"hearth/internal/sealstream"
	"hearth/internal/talk"
)

// sealed makes a sealed stream of plain under a fresh key, as a member's
// device seals an attachment.
func sealed(t *testing.T, plain []byte) []byte {
	t.Helper()
	var salt [16]byte
	_, _ = rand.Read(salt[:])
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	h, err := sealstream.NewHeader(16, salt)
	if err != nil {
		t.Fatal(err)
	}
	r, err := sealstream.Encrypt(bytes.NewReader(plain), h, key)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r)
	return b
}

// png1 is the smallest PNG header a sticker's type is told by.
var png1 = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 64)...)

// TestTalkMedia: the admins' GIF switch needs GIPHY's key, and the picker
// gets the key only while it is on; sticker packs are the admins' and
// every signed-in person sees them; a sealed attachment belongs to its
// room (members only, nothing but a sealed stream taken); the page's
// policy allows GIPHY only with a key.
func TestTalkMedia(t *testing.T) {
	for _, key := range []string{"", "giphy-test-key"} {
		t.Run("key="+key, func(t *testing.T) {
			e := newEnv(t, func(c *config.Config) { c.Talk = config.Talk{Enabled: true, SealedCopyDefault: true, GiphyKey: key} })
			e.user("root", true, "user")
			admin := e.client()
			must(t, admin.signin("root", pw), 200)
			must(t, admin.do("POST", "/api/v1/auth/confirm", map[string]any{"password": pw}), 200)
			a := newTalker(t, e, "alice")
			m := must(t, a.do("GET", "/api/v1/talk/media", nil), 200).body
			if m["gifs"] != false || m["giphyKey"] != nil || m["canGifs"] != (key != "") {
				t.Fatalf("media before: %v", m)
			}
			res, _ := a.raw("GET", "/talk", nil, nil)
			csp := res.Header.Get("Content-Security-Policy")
			if strings.Contains(csp, "giphy") != (key != "") {
				t.Fatalf("the page's policy and GIPHY (key %q): %s", key, csp)
			}
			// Only admins switch; without the key it cannot be on.
			must(t, a.do("PUT", "/api/v1/admin/talk/gifs", map[string]any{"on": true}), 403)
			if key == "" {
				must(t, admin.do("PUT", "/api/v1/admin/talk/gifs", map[string]any{"on": true}), 409)
				return
			}
			must(t, admin.do("PUT", "/api/v1/admin/talk/gifs", map[string]any{"on": true}), 204)
			if m := must(t, a.do("GET", "/api/v1/talk/media", nil), 200).body; m["gifs"] != true || m["giphyKey"] != key {
				t.Fatalf("media on: %v", m)
			}

			// Sticker packs.
			pack := int64(must(t, admin.do("POST", "/api/v1/admin/talk/packs", map[string]any{"name": "Cats"}), 200).body["id"].(float64))
			up := func(c *client, body []byte) int {
				res, _ := c.raw("POST", fmt.Sprintf("/api/v1/admin/talk/packs/%d/stickers?name=Wave&w=128&h=128", pack), bytes.NewReader(body),
					map[string]string{"Content-Type": "application/octet-stream"})
				return res.StatusCode
			}
			if st := up(a.client, png1); st != 403 {
				t.Fatalf("a member added a sticker: %d", st)
			}
			if st := up(admin, []byte("not a picture at all, just words")); st != 422 {
				t.Fatalf("a non-picture: %d", st)
			}
			if st := up(admin, png1); st != 200 {
				t.Fatalf("a sticker: %d", st)
			}
			m = must(t, a.do("GET", "/api/v1/talk/media", nil), 200).body
			packs := m["packs"].([]any)
			st := packs[0].(map[string]any)["stickers"].([]any)[0].(map[string]any)
			if len(packs) != 1 || st["name"] != "Wave" || st["mime"] != "image/png" {
				t.Fatalf("packs: %v", packs)
			}
			res, body := a.raw("GET", fmt.Sprintf("/api/v1/talk/stickers/%d", int64(st["id"].(float64))), nil, nil)
			if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" || !bytes.Equal(body, png1) {
				t.Fatalf("sticker: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
			}

			// Sealed attachments: a room's, for its members.
			b := newTalker(t, e, "bob")
			c := newTalker(t, e, "carol")
			room := createRoom(t, a, "direct", "", b.p.User)
			other := createRoom(t, c, "direct", "", a.p.User)
			put := func(cl *talker, room int64, data []byte) (int, int64) {
				res, body := cl.raw("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/attachments", room), bytes.NewReader(data),
					map[string]string{"Content-Type": "application/octet-stream"})
				var out struct{ ID int64 }
				_ = json.Unmarshal(body, &out)
				return res.StatusCode, out.ID
			}
			if st, _ := put(a, room, png1); st != 422 {
				t.Fatalf("a picture not sealed: %d", st)
			}
			blob := sealed(t, png1)
			st2, id := put(a, room, blob)
			if st2 != 200 || id == 0 {
				t.Fatalf("attachment: %d", st2)
			}
			res, body = b.raw("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/attachments/%d", room, id), nil, nil)
			if res.StatusCode != 200 || !bytes.Equal(body, blob) || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
				t.Fatalf("read back: %d", res.StatusCode)
			}
			// Not through another room, not by someone outside it.
			if res, _ := a.raw("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/attachments/%d", other, id), nil, nil); res.StatusCode != 404 {
				t.Fatalf("through another room: %d", res.StatusCode)
			}
			if res, _ := c.raw("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/attachments/%d", room, id), nil, nil); res.StatusCode != 404 {
				t.Fatalf("by a non-member: %d", res.StatusCode)
			}
			if st, _ := put(c, room, blob); st != 404 {
				t.Fatalf("a non-member put one: %d", st)
			}
			// Deleting the pack leaves the chats alone.
			must(t, admin.do("DELETE", fmt.Sprintf("/api/v1/admin/talk/packs/%d", pack), nil), 204)
			if m := must(t, a.do("GET", "/api/v1/talk/media", nil), 200).body; len(m["packs"].([]any)) != 0 {
				t.Fatal("the pack is still offered")
			}
		})
	}
}

// TestTalkXkcd: the daily job reads xkcd's JSON (here a stand-in), keeps
// every comic once, skips 404 as xkcd does, and the index finds comics by
// number and by words in the title, alt text or transcript; a comic's
// picture comes only from xkcd's picture host.
func TestTalkXkcd(t *testing.T) {
	type c struct {
		Num        int    `json:"num"`
		SafeTitle  string `json:"safe_title"`
		Alt        string `json:"alt"`
		Transcript string `json:"transcript"`
		Img        string `json:"img"`
		Year       string `json:"year"`
		Month      string `json:"month"`
		Day        string `json:"day"`
	}
	var space *httptest.Server
	comics := map[int]c{}
	hits := 0
	space = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if strings.HasPrefix(r.URL.Path, "/comics/") {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png1)
			return
		}
		n := 6
		if r.URL.Path != "/info.0.json" {
			if _, err := fmt.Sscanf(r.URL.Path, "/%d/info.0.json", &n); err != nil {
				http.NotFound(w, r)
				return
			}
		}
		cm, ok := comics[n]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(cm)
	}))
	defer space.Close()
	host := strings.TrimPrefix(space.URL, "http://")
	for i, title := range []string{"Barrel", "Petit Trees", "Island", "Landscape", "Blown apart", "Irony"} {
		comics[i+1] = c{Num: i + 1, SafeTitle: title, Alt: "alt of " + title, Img: space.URL + fmt.Sprintf("/comics/%d.png", i+1), Year: "2006", Month: "1", Day: fmt.Sprint(i + 1)}
	}
	cm := comics[4]
	cm.Transcript = "A hilly landscape with a compiler in it"
	comics[4] = cm
	delete(comics, 3) // as xkcd's 404

	e := talkEnv(t)
	e.app.Talk.UseXkcd(talk.XkcdSpace{Base: space.URL, Images: host})
	if err := e.app.Talk.XkcdRefresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	a := newTalker(t, e, "alice")
	find := func(q string) []any {
		return must(t, a.do("GET", "/api/v1/talk/xkcd?q="+q, nil), 200).body["comics"].([]any)
	}
	if got := find("5"); len(got) != 1 || got[0].(map[string]any)["title"] != "Blown apart" || got[0].(map[string]any)["published"] != "2006-01-05" {
		t.Fatalf("by number: %v", got)
	}
	if got := find("3"); len(got) != 0 {
		t.Fatalf("a missing comic: %v", got)
	}
	if got := find("compiler"); len(got) != 1 || got[0].(map[string]any)["num"].(float64) != 4 {
		t.Fatalf("by transcript: %v", got)
	}
	if got := find("trees"); len(got) != 1 || got[0].(map[string]any)["num"].(float64) != 2 {
		t.Fatalf("by title: %v", got)
	}
	// A second run fetches only the newest again.
	before := hits
	if err := e.app.Talk.XkcdRefresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if hits-before != 2 { // the newest, and 3 (still missing)
		t.Fatalf("a second run made %d requests", hits-before)
	}
	res, body := a.raw("GET", "/api/v1/talk/xkcd/2/picture", nil, nil)
	if res.StatusCode != 200 || !bytes.Equal(body, png1) {
		t.Fatalf("picture: %d", res.StatusCode)
	}
	// A picture address elsewhere is never fetched.
	e.app.Talk.UseXkcd(talk.XkcdSpace{Base: space.URL, Images: "imgs.xkcd.com"})
	if res, _ := a.raw("GET", "/api/v1/talk/xkcd/2/picture", nil, nil); res.StatusCode != 404 {
		t.Fatalf("a picture off xkcd's host: %d", res.StatusCode)
	}
}
