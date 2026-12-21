package httpapi_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/jobs"
	"hearth/internal/photos/meta/metatest"
)

// photosEnv is Hearth with Photos on and its job runner running. Its
// tiers are the picture engine's (TEST_IMAGE_ENGINE, which newEnv sets
// up): pictures are never decoded in the server.
func photosEnv(t *testing.T, tweak ...func(*config.Config)) *env {
	t.Helper()
	if os.Getenv("TEST_IMAGE_ENGINE") == "" {
		t.Skip("TEST_IMAGE_ENGINE not set (scripts/build-image-engine.sh)")
	}
	e := newEnv(t, append([]func(*config.Config){func(c *config.Config) {
		c.Photos = config.Photos{Enabled: true, RateDay: 1000, RateNight: 1000}
		c.Jobs = config.Jobs{PauseMemory: 100, PauseCPU: 100, TimeZone: time.UTC}
	}}, tweak...)...)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = e.app.Jobs.Run(ctx) }()
	return e
}

// putBytes uploads a file, making the folders above it first.
func (c *client) putBytes(p string, b []byte) resp {
	c.e.t.Helper()
	parts := strings.Split(strings.Trim(p, "/"), "/")
	for i := 1; i < len(parts); i++ {
		c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/" + strings.Join(parts[:i], "/")})
	}
	res, raw := c.raw("PUT", "/api/v1/files/content?path="+url.QueryEscape(p), bytes.NewReader(b), nil)
	return resp{status: res.StatusCode, raw: raw}
}

// spine reads a timeline's spine.
func spineOf(t *testing.T, c *client, view string) resp {
	t.Helper()
	return must(t, c.do("GET", "/api/v1/photos/timeline?view="+view, nil), 200)
}

// waitIndexed waits for the dates and grid thumbnails of n photos.
func waitIndexed(t *testing.T, e *env, c *client, n int) resp {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		r := spineOf(t, c, "")
		var waiting int
		if err := e.app.Pool.QueryRow(context.Background(), "SELECT count(*) FROM photo_stages WHERE stage IN ('meta','thumb') AND state = 'waiting'").Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if int(r.body["count"].(float64)) == n && waiting == 0 {
			return r
		}
		if time.Now().After(deadline) {
			rows, err := e.app.Pool.Query(context.Background(), "SELECT kind, state, last_error, lane, priority FROM jobs WHERE kind LIKE 'photos.%'")
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var k, st, le, ln string
				var pr int
				_ = rows.Scan(&k, &st, &le, &ln, &pr)
				t.Logf("job %s %s %s %s %d", k, st, le, ln, pr)
			}
			rows.Close()
			t.Fatalf("timeline has %v photos (%d stages waiting), want %d: %s", r.body["count"], waiting, n, r.raw)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func window(t *testing.T, c *client, version float64) resp {
	t.Helper()
	return must(t, c.do("GET", fmt.Sprintf("/api/v1/photos/timeline/window?from=0&count=500&v=%d", int64(version)), nil), 200)
}

func ids(r resp) []int64 {
	var out []int64
	for _, v := range r.body["ids"].([]any) {
		out = append(out, int64(v.(float64)))
	}
	return out
}

var june = time.Date(2024, 6, 1, 18, 30, 0, 0, time.UTC)

// A library should never appear to have finished indexing between
// reading a photo and queuing its thumbnail. Observe this handoff in
// the transaction itself so a fast worker cannot hide the gap.
func TestPhotosIndexingIncludesTheThumbnail(t *testing.T) {
	e := photosEnv(t)
	ctx := context.Background()
	pool := e.app.Pool
	_, err := pool.Exec(ctx, `
		CREATE TABLE test_photo_gap (file_id bigint NOT NULL);
		CREATE FUNCTION test_photo_handoff() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.stage = 'meta' AND NEW.state = 'done' AND NOT EXISTS
				(SELECT 1 FROM photo_stages WHERE file_id = NEW.file_id AND stage = 'thumb')
			THEN
				INSERT INTO test_photo_gap VALUES (NEW.file_id);
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER test_photo_handoff AFTER INSERT OR UPDATE ON photo_stages
		FOR EACH ROW EXECUTE FUNCTION test_photo_handoff();`)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `
			DROP TRIGGER test_photo_handoff ON photo_stages;
			DROP FUNCTION test_photo_handoff();
			DROP TABLE test_photo_gap;`); err != nil {
			t.Error(err)
		}
	})
	e.user("alice", false, "user")
	c := e.client()
	must(t, c.signin("alice", pw), 200)
	must(t, c.putBytes("/Photos/a.jpg", metatest.Photo{W: 400, H: 300, Seed: 1, Taken: june}.JPEG()), 200)
	sp := waitIndexed(t, e, c, 1)
	var gap bool
	if err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM test_photo_gap)").Scan(&gap); err != nil {
		t.Fatal(err)
	}
	if gap {
		t.Fatal("metadata finished before the thumbnail was queued")
	}
	if window(t, c, sp.body["version"].(float64)).body["hashes"].([]any)[0] == "" {
		t.Fatal("the indexed photo has no ThumbHash")
	}
}

// A slow image request can reach the server after another tab has
// replaced the photo. The reply is current, but the old address must
// never keep it for a year under the previous version's key.
func TestPhotosTierAfterReplacement(t *testing.T) {
	e := photosEnv(t)
	e.user("alice", false, "user")
	c := e.client()
	must(t, c.signin("alice", pw), 200)
	const path = "/Photos/landscape.jpg"
	put := func(seed uint64) {
		t.Helper()
		must(t, c.putBytes(path, metatest.Photo{W: 400, H: 300, Seed: seed, Taken: june}.JPEG()), 200)
	}
	put(18)
	sp := waitIndexed(t, e, c, 1)
	w := window(t, c, sp.body["version"].(float64))
	id := ids(w)[0]
	old := w.body["keys"].([]any)[0].(string)
	get := func(key, cache string) []byte {
		t.Helper()
		addr := fmt.Sprintf("/api/v1/photos/%d/tier/grid", id)
		if key != "" {
			addr += "?k=" + url.QueryEscape(key)
		}
		res, data := c.raw("GET", addr, nil, nil)
		if res.StatusCode != 200 || len(data) < 100 || res.Header.Get("Cache-Control") != cache {
			t.Fatalf("key %q got %d and %q, want current image and %q", key, res.StatusCode, res.Header.Get("Cache-Control"), cache)
		}
		return data
	}
	const immutable = "private, max-age=31536000, immutable"
	const check = "private, no-cache"
	before := get(old, immutable)
	put(25)
	waitIndexed(t, e, c, 1)
	details := must(t, c.do("GET", fmt.Sprintf("/api/v1/photos/%d", id), nil), 200)
	current := details.body["key"].(string)
	if old == current || current == "" {
		t.Fatal("the replacement did not change the picture key")
	}
	after := get(current, immutable)
	if bytes.Equal(before, after) {
		t.Fatal("replaced photo still shows the original image")
	}
	for _, key := range []string{old, ""} {
		if !bytes.Equal(get(key, check), after) {
			t.Fatal("stale address did not return the current picture")
		}
	}
}

func TestPhotosTimelineAndAccess(t *testing.T) {
	e := photosEnv(t)
	e.user("alice", false, "user")
	e.user("bob", false, "user")
	al, bo := e.client(), e.client()
	must(t, al.signin("alice", pw), 200)
	must(t, bo.signin("bob", pw), 200)

	// Before any Photos folder, Photos is not in Alice's apps.
	if strings.Contains(string(must(t, al.do("GET", "/api/v1/auth/me", nil), 200).raw), `"id":"photos"`) {
		t.Fatal("Photos listed before it is used")
	}
	// Three photos taken on three days in three zones, a video, and a
	// text file that is not a photo.
	must(t, al.putBytes("/Photos/2024/a.jpg", metatest.Photo{W: 400, H: 300, Seed: 1, Taken: june, Offset: "+02:00"}.JPEG()), 200)
	must(t, al.putBytes("/Photos/2024/b.jpg", metatest.Photo{W: 300, H: 400, Seed: 2, Taken: june.AddDate(0, 0, -1), Offset: "-05:00"}.JPEG()), 200)
	must(t, al.putBytes("/Photos/old/c.jpg", metatest.Photo{W: 600, H: 200, Seed: 3, Taken: june.AddDate(-3, 0, 0)}.JPEG()), 200)
	must(t, al.putBytes("/Photos/notes.txt", []byte("not a photo")), 200)
	if !strings.Contains(string(must(t, al.do("GET", "/api/v1/auth/me", nil), 200).raw), `"id":"photos"`) {
		t.Fatal("Photos not listed for someone with a Photos folder")
	}
	sp := waitIndexed(t, e, al, 3)
	days := sp.body["days"].([]any)
	if len(days) != 3 || days[0].(float64) <= days[1].(float64) {
		t.Fatalf("days %v: newest first, one each", days)
	}
	shapes, _ := base64.StdEncoding.DecodeString(sp.body["shapes"].(string))
	// a.jpg (4:3 landscape) is newest: its shape byte is above square.
	if len(shapes) != 3 || shapes[0] <= 128 || shapes[1] >= 128 {
		t.Fatalf("shapes %v", shapes)
	}
	w := window(t, al, sp.body["version"].(float64))
	got := ids(w)
	if len(got) != 3 {
		t.Fatalf("window %s", w.raw)
	}
	for _, h := range w.body["hashes"].([]any) {
		if h.(string) == "" {
			t.Fatalf("a photo without its ThumbHash: %s", w.raw)
		}
	}
	first := got[0]
	// Details: the local time where it was taken, its zone.
	d := must(t, al.do("GET", fmt.Sprintf("/api/v1/photos/%d", first), nil), 200)
	if d.body["takenLocal"] != "2024-06-01T18:30:00" || d.body["offset"].(float64) != 120 || d.body["path"] != "/Photos/2024/a.jpg" {
		t.Fatalf("details %s", d.raw)
	}
	// Pictures: the grid tier, cached for a year with its key.
	key := w.body["keys"].([]any)[0].(string)
	res, raw := al.raw("GET", fmt.Sprintf("/api/v1/photos/%d/tier/grid?k=%s", first, key), nil, nil)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/jpeg" || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") || len(raw) < 100 {
		t.Fatalf("grid tier %d %v", res.StatusCode, res.Header)
	}
	if res, _ := al.raw("GET", fmt.Sprintf("/api/v1/photos/%d/tier/preview", first), nil, nil); res.StatusCode != 200 {
		t.Fatalf("preview %d", res.StatusCode)
	}

	// Bob sees none of it by id: not the details, not a picture, not an
	// action. The answer is the same as for an id that does not exist.
	for _, p := range []string{fmt.Sprintf("/api/v1/photos/%d", first), fmt.Sprintf("/api/v1/photos/%d/tier/grid", first), "/api/v1/photos/999999"} {
		if r := bo.do("GET", p, nil); r.status != 404 {
			t.Fatalf("bob got %s: %d %s", p, r.status, r.raw)
		}
	}
	r := must(t, bo.do("POST", "/api/v1/photos/actions", map[string]any{"ids": got, "action": "delete"}), 200)
	if r.body["done"].(float64) != 0 {
		t.Fatal("bob deleted alice's photos")
	}
	if n := int(waitIndexed(t, e, al, 3).body["count"].(float64)); n != 3 {
		t.Fatal("alice lost photos")
	}

	// Sharing a folder with Bob and showing it in his timeline: he sees
	// those photos; when the share goes, they go.
	share := shareTo(t, al, map[string]any{"path": "/Photos/2024", "type": "user", "withId": e.idOf("bob"), "permissions": 1})
	must(t, bo.do("POST", "/api/v1/photos/sources", map[string]any{"path": "/2024"}), 201)
	waitIndexed(t, e, bo, 2)
	bw := window(t, bo, spineOf(t, bo, "").body["version"].(float64))
	if res, _ := bo.raw("GET", fmt.Sprintf("/api/v1/photos/%d/tier/grid", ids(bw)[0]), nil, nil); res.StatusCode != 200 {
		t.Fatalf("bob cannot see a shared photo: %d", res.StatusCode)
	}
	// Bob may not delete what he may only read.
	if n := must(t, bo.do("POST", "/api/v1/photos/actions", map[string]any{"ids": ids(bw), "action": "delete"}), 200); n.body["done"].(float64) != 0 {
		// Files refuses with 403; done stays 0.
		t.Fatalf("read-only share: %s", n.raw)
	}
	must(t, al.do("DELETE", fmt.Sprintf("/api/v1/shares/%d", int64(share.body["id"].(float64))), nil), 204)
	if res, _ := bo.raw("GET", fmt.Sprintf("/api/v1/photos/%d/tier/grid", ids(bw)[0]), nil, nil); res.StatusCode != 404 {
		t.Fatalf("photo still visible after the share went: %d", res.StatusCode)
	}

	// Archive takes a photo out of the timeline into Archive; favourite is
	// Files' favourite.
	must(t, al.do("POST", "/api/v1/photos/actions", map[string]any{"ids": []int64{first}, "action": "archive"}), 200)
	must(t, al.do("POST", "/api/v1/photos/actions", map[string]any{"ids": []int64{got[1]}, "action": "favourite"}), 200)
	if n := spineOf(t, al, "").body["count"].(float64); n != 2 {
		t.Fatalf("archived photo still in the timeline: %v", n)
	}
	if n := spineOf(t, al, "archive").body["count"].(float64); n != 1 {
		t.Fatalf("archive holds %v", n)
	}
	if n := spineOf(t, al, "favourites").body["count"].(float64); n != 1 {
		t.Fatalf("favourites hold %v", n)
	}
	if !strings.Contains(string(must(t, al.do("GET", "/api/v1/files/favourites", nil), 200).raw), "b.jpg") {
		t.Fatal("favourite not in Files")
	}
	// Hidden needs the password again.
	must(t, al.do("POST", "/api/v1/photos/actions", map[string]any{"ids": []int64{got[2]}, "action": "hide"}), 200)
	if n := spineOf(t, al, "").body["count"].(float64); n != 1 {
		t.Fatalf("hidden photo in the timeline: %v", n)
	}

	// Delete goes to Files' trash; Photos' trash lists it; restoring
	// brings it back to the timeline.
	must(t, al.do("POST", "/api/v1/photos/actions", map[string]any{"ids": []int64{got[1]}, "action": "delete"}), 200)
	tr := must(t, al.do("GET", "/api/v1/photos/trash", nil), 200)
	items := tr.body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("trash %s", tr.raw)
	}
	trashID := int64(items[0].(map[string]any)["trashId"].(float64))
	if res, _ := al.raw("GET", fmt.Sprintf("/api/v1/photos/trash/%d/tier/grid", trashID), nil, nil); res.StatusCode != 200 {
		t.Fatalf("trash picture %d", res.StatusCode)
	}
	if res, _ := bo.raw("GET", fmt.Sprintf("/api/v1/photos/trash/%d/tier/grid", trashID), nil, nil); res.StatusCode != 404 {
		t.Fatalf("bob sees alice's trash: %d", res.StatusCode)
	}
	if n := spineOf(t, al, "").body["count"].(float64); n != 0 {
		t.Fatalf("deleted photo in the timeline: %v", n)
	}
	must(t, al.do("POST", fmt.Sprintf("/api/v1/trash/%d/restore", trashID), nil), 200)
	waitIndexed(t, e, al, 1)

	// Photos is only a view: drop its tables' rows and every file is
	// still there.
	_, err := e.app.Pool.Exec(context.Background(), "DELETE FROM photo_assets")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/Photos/2024/a.jpg", "/Photos/2024/b.jpg", "/Photos/old/c.jpg"} {
		must(t, al.do("GET", "/api/v1/files/stat?path="+url.QueryEscape(p), nil), 200)
	}
}

// Moves in Files keep a photo (same id), a folder's timeline narrows to
// it, a rescan finds files written behind Hearth's back, and end-to-end
// folders are never sources.
func TestPhotosFollowFiles(t *testing.T) {
	e := photosEnv(t)
	e.user("carol", false, "user")
	c := e.client()
	must(t, c.signin("carol", pw), 200)
	must(t, c.putBytes("/Photos/x/one.jpg", metatest.Photo{W: 50, H: 50, Seed: 9, Taken: june}.JPEG()), 200)
	must(t, c.putBytes("/Photos/x/two.jpg", metatest.Photo{W: 50, H: 50, Seed: 8, Taken: june}.JPEG()), 200)
	w := window(t, c, waitIndexed(t, e, c, 2).body["version"].(float64))
	before := ids(w)
	must(t, c.do("POST", "/api/v1/files/move", map[string]any{"from": "/Photos/x/one.jpg", "to": "/Photos/one.jpg"}), 200)
	after := ids(window(t, c, waitIndexed(t, e, c, 2).body["version"].(float64)))
	if fmt.Sprint(sorted(before)) != fmt.Sprint(sorted(after)) {
		t.Fatalf("a move changed the photo: %v -> %v", before, after)
	}
	// The whole tree is the library (Files' Timeline view): a folder moved
	// out of /Photos keeps its photos, and a folder's timeline holds only
	// what is under it.
	must(t, c.do("POST", "/api/v1/files/move", map[string]any{"from": "/Photos/x", "to": "/Elsewhere"}), 200)
	waitIndexed(t, e, c, 2)
	for folder, n := range map[string]float64{"/Elsewhere": 1, "/Photos": 1, "/": 2, "/Nowhere": -1} {
		r := c.do("GET", "/api/v1/photos/timeline?folder="+url.QueryEscape(folder), nil)
		if n < 0 {
			if r.status != 404 {
				t.Fatalf("a missing folder's timeline: %d", r.status)
			}
			continue
		}
		if r.status != 200 || r.body["count"].(float64) != n {
			t.Fatalf("timeline of %s: %d %s", folder, r.status, r.raw)
		}
		w := must(t, c.do("GET", fmt.Sprintf("/api/v1/photos/timeline/window?folder=%s&from=0&v=%d", url.QueryEscape(folder), int64(r.body["version"].(float64))), nil), 200)
		if len(ids(w)) != int(n) {
			t.Fatalf("window of %s: %s", folder, w.raw)
		}
	}
	// End-to-end folders are never indexed, and never a source.
	must(t, c.putBytes("/Photos/secret/z.jpg", metatest.Photo{W: 50, H: 50, Seed: 7, Taken: june}.JPEG()), 200)
	waitIndexed(t, e, c, 3)
	must(t, c.putBytes("/Vault/v.jpg", metatest.Photo{W: 50, H: 50, Seed: 6, Taken: june}.JPEG()), 200)
	waitIndexed(t, e, c, 4)
	for _, p := range []string{"Photos/secret", "Vault"} {
		if _, err := e.app.Pool.Exec(context.Background(), `INSERT INTO crypt_folders (entry_id, mode, state)
			SELECT id, 'e2ee', 'on' FROM fs_entries WHERE storage_key = 'home:' || $1::bigint AND path = $2`, e.idOf("carol"), p); err != nil {
			t.Fatal(err)
		}
	}
	src := must(t, c.do("GET", "/api/v1/photos/settings", nil), 200).body["sources"].([]any)[0].(map[string]any)
	must(t, c.do("POST", fmt.Sprintf("/api/v1/photos/sources/%d/rescan", int64(src["id"].(float64))), nil), 204)
	waitIndexed(t, e, c, 2)
	if r := c.do("POST", "/api/v1/photos/sources", map[string]any{"path": "/Vault"}); r.code() != "end_to_end" {
		t.Fatalf("an end-to-end folder as a source: %d %s", r.status, r.raw)
	}
	// A source inside another is refused.
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Photos/sub"}), 201)
	if r := c.do("POST", "/api/v1/photos/sources", map[string]any{"path": "/Photos/sub"}); r.status != 409 {
		t.Fatal("a source inside the Photos folder was accepted")
	}
}

func sorted(v []int64) []int64 {
	out := append([]int64(nil), v...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// Live Photos and RAW pairs show as one tile, and are deleted together.
func TestPhotosPairs(t *testing.T) {
	e := photosEnv(t)
	e.user("dora", false, "user")
	c := e.client()
	must(t, c.signin("dora", pw), 200)
	id := "4D3C2B1A-0000-4000-8000-123456789ABC"
	must(t, c.putBytes("/Photos/IMG_1.JPG", metatest.Photo{W: 40, H: 30, Seed: 1, Taken: june, LiveID: id, Make: "Apple"}.JPEG()), 200)
	must(t, c.putBytes("/Photos/IMG_1.MOV", metatest.Movie{W: 40, H: 30, Duration: 2 * time.Second, CreationDate: "2024-06-01T18:30:00+0000", LiveID: id}.MOV()), 200)
	must(t, c.putBytes("/Photos/DSC_2.JPG", metatest.Photo{W: 60, H: 40, Seed: 2, Taken: june.Add(-time.Hour)}.JPEG()), 200)
	must(t, c.putBytes("/Photos/DSC_2.NEF", metatest.Photo{W: 60, H: 40, Seed: 2, Taken: june.Add(-time.Hour)}.RAW()), 200)
	sp := waitIndexed(t, e, c, 2)
	w := window(t, c, sp.body["version"].(float64))
	flags := w.body["flags"].([]any)
	if int(flags[0].(float64))&4 == 0 || int(flags[1].(float64))&8 == 0 {
		t.Fatalf("pairs not marked: %s", w.raw)
	}
	d := must(t, c.do("GET", fmt.Sprintf("/api/v1/photos/%d", ids(w)[0]), nil), 200)
	if d.body["livePath"] != "/Photos/IMG_1.MOV" {
		t.Fatalf("live video %s", d.raw)
	}
	must(t, c.do("POST", "/api/v1/photos/actions", map[string]any{"ids": ids(w), "action": "delete"}), 200)
	for _, p := range []string{"/Photos/IMG_1.JPG", "/Photos/IMG_1.MOV", "/Photos/DSC_2.JPG", "/Photos/DSC_2.NEF"} {
		if r := c.do("GET", "/api/v1/files/stat?path="+url.QueryEscape(p), nil); r.status != 404 {
			t.Fatalf("%s left behind", p)
		}
	}
}

func (e *env) idOf(name string) int64 {
	var id int64
	if err := e.app.Pool.QueryRow(context.Background(), `SELECT id FROM users WHERE username = $1`, name).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// TestPhotoStagesDoneWhenPicturesExist: a stage whose picture was made
// already (by someone looking at the photo while its job waited) is
// marked done when its job runs, never left waiting with no job (45
// photos on live, 2026-12-07 to 2026-12-14).
func TestPhotoStagesDoneWhenPicturesExist(t *testing.T) {
	e := photosEnv(t)
	e.user("alice", false, "user")
	al := e.client()
	must(t, al.signin("alice", pw), 200)
	must(t, al.putBytes("/Photos/a.jpg", metatest.Photo{W: 400, H: 300, Seed: 1, Taken: june}.JPEG()), 200)
	waitIndexed(t, e, al, 1)
	ctx := context.Background()
	stages := func() (done, other int) {
		_ = e.app.Pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state = 'done'), count(*) FILTER (WHERE state <> 'done')
			FROM photo_stages WHERE stage IN ('thumb', 'preview')`).Scan(&done, &other)
		return
	}
	// Both pictures made, as a viewer and the backlog do.
	deadline := time.Now().Add(20 * time.Second)
	for d, _ := stages(); d != 2; d, _ = stages() {
		if time.Now().After(deadline) {
			t.Fatalf("pictures not made: %d stages done", d)
		}
		time.Sleep(100 * time.Millisecond)
	}
	// The stages are queued again while the pictures stand.
	var id int64
	if err := e.app.Pool.QueryRow(ctx, `SELECT file_id FROM photo_assets`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Pool.Exec(ctx, `UPDATE photo_stages SET state = 'waiting' WHERE stage IN ('thumb', 'preview')`); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Jobs.EnqueueMany(ctx, "photos.thumb", 50, []jobs.Batch{{Key: fmt.Sprint(id), Payload: map[string]any{"file": id, "priority": 50}}}); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(20 * time.Second)
	for d, o := stages(); d != 2 || o != 0; d, o = stages() {
		if time.Now().After(deadline) {
			t.Fatalf("stages left waiting with their pictures made: %d done, %d not", d, o)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
