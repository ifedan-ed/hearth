package httpapi_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/photos/meta/metatest"
)

// folderSpine reads a folder's timeline (Files' Timeline view).
func folderSpine(t *testing.T, c *client, folder string) resp {
	t.Helper()
	return must(t, c.do("GET", "/api/v1/photos/timeline?folder="+url.QueryEscape(folder), nil), 200)
}

// waitFolder waits until a folder's timeline holds n photos.
func waitFolder(t *testing.T, c *client, folder string, n int) resp {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		r := folderSpine(t, c, folder)
		if int(r.body["count"].(float64)) == n {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s's timeline holds %v, want %d: %s", folder, r.body["count"], n, r.raw)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// dayOf is a time's day as the spine counts them (days since 1970).
func dayOf(at time.Time) float64 { return float64(at.Unix() / 86400) }

// A picture written is in the timeline at once, at the date it was taken
// and with its shape, read from its headers beside the write: the job
// runner is not running here, so no job can have placed it. A copy and a new version are placed the same way.
func TestTimelineDatesOnWrite(t *testing.T) {
	e := newEnv(t, func(c *config.Config) {
		c.Photos = config.Photos{Enabled: true, RateDay: 1000, RateNight: 1000}
	})
	e.user("ada", false, "user")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	folderSpine(t, c, "/") // the timeline on: the person's tree is indexed from now
	must(t, c.putBytes("/Trip/sea.jpg", metatest.Photo{W: 300, H: 200, Seed: 1, Taken: june}.JPEG()), 200)
	must(t, c.putBytes("/Trip/tall.heic", metatest.Photo{W: 200, H: 400, Seed: 2, Taken: june.Add(-48 * time.Hour)}.HEIC(0)), 200)
	sp := waitFolder(t, c, "/Trip", 2)
	days := sp.body["days"].([]any)
	if len(days) != 2 || days[0] != dayOf(june) || days[1] != dayOf(june.Add(-48*time.Hour)) {
		t.Fatalf("days %v, want the dates taken %v and %v", days, dayOf(june), dayOf(june.Add(-48*time.Hour)))
	}
	var source string
	var w, h int
	_ = e.app.Pool.QueryRow(context.Background(), `SELECT a.date_source, a.width, a.height FROM photo_assets a JOIN fs_entries f ON f.id = a.file_id
		WHERE f.name = 'sea.jpg'`).Scan(&source, &w, &h)
	if source != "exif" || w != 300 || h != 200 {
		t.Fatalf("asset: %s %dx%d", source, w, h)
	}
	// A copy, and the same name written again with another date.
	must(t, c.do("POST", "/api/v1/files/copy", map[string]string{"from": "/Trip/sea.jpg", "to": "/Trip/sea copy.jpg"}), 200)
	waitFolder(t, c, "/Trip", 3)
	later := june.Add(24 * time.Hour * 30)
	must(t, c.putBytes("/Trip/sea.jpg", metatest.Photo{W: 300, H: 200, Seed: 3, Taken: later}.JPEG()), 200)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		days := folderSpine(t, c, "/Trip").body["days"].([]any)
		if days[0] == dayOf(later) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a new version keeps its old date: %v", days)
		}
	}
}

// A folder's timeline holds what listing shows in it (Maintainer,
// 2026-12-04): a folder shared with the person and placed inside it is in
// it, and leaves with the share. External storage is left out until the
// person includes that mount; once it cannot be read, the timeline still
// answers, naming it offline.
func TestTimelineMounts(t *testing.T) {
	root := t.TempDir()
	media := filepath.Join(root, "media")
	if err := os.MkdirAll(media, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(media, "nas.jpg"), metatest.Photo{W: 120, H: 80, Seed: 9, Taken: june}.JPEG(), 0o644); err != nil {
		t.Fatal(err)
	}
	e := photosEnv(t, func(c *config.Config) { c.Files.LocalRoots = []string{root} })
	e.user("root", true, "user")
	adaU := e.user("ada", false, "user")
	e.user("ben", false, "user")
	admin, ada, ben := e.client(), e.client(), e.client()
	must(t, admin.signin("root", pw), 200)
	must(t, ada.signin("ada", pw), 200)
	must(t, ben.signin("ben", pw), 200)

	must(t, ada.putBytes("/Holidays/own.jpg", metatest.Photo{W: 300, H: 200, Seed: 1, Taken: june}.JPEG()), 200)
	must(t, ben.putBytes("/Trip/a.jpg", metatest.Photo{W: 300, H: 200, Seed: 2, Taken: june}.JPEG()), 200)
	must(t, ben.putBytes("/Trip/b.jpg", metatest.Photo{W: 300, H: 200, Seed: 3, Taken: june}.JPEG()), 200)
	sh := must(t, ben.do("POST", "/api/v1/shares", map[string]any{"path": "/Trip", "type": "user", "withId": adaU.ID, "permissions": 1}), 201)
	shareID := int64(sh.body["id"].(float64))
	must(t, ada.do("POST", fmt.Sprintf("/api/v1/shares/%d/place", shareID), nil), 200)
	must(t, ada.do("POST", "/api/v1/files/move", map[string]string{"from": "/Trip", "to": "/Holidays/Trip"}), 200)

	// The share placed inside /Holidays is in its timeline and in all of
	// Files'; a folder beside it is not.
	waitFolder(t, ada, "/Holidays", 3)
	waitFolder(t, ada, "/Holidays/Trip", 2)
	waitFolder(t, ada, "/", 3)
	// Ben's own timeline is his: the share changes nothing there.
	waitFolder(t, ben, "/", 2)

	// External storage: in the folder, left out, offered in Mounts.
	must(t, admin.do("POST", "/api/v1/admin/mounts", map[string]any{"name": "Media", "kind": "local", "readOnly": true,
		"params": map[string]string{"path": media}}), 201)
	sp := folderSpine(t, ada, "/")
	ms, _ := sp.body["mounts"].([]any)
	if len(ms) != 1 || ms[0].(map[string]any)["point"] != "/Media" || ms[0].(map[string]any)["shown"] != false {
		t.Fatalf("external mount not offered, or shown unasked: %s", sp.raw)
	}
	if sp.body["count"] != 3.0 {
		t.Fatalf("external storage in the timeline unasked: %s", sp.raw)
	}
	must(t, ada.do("PUT", "/api/v1/photos/mounts", map[string]any{"folder": "/Media", "shown": true}), 204)
	waitFolder(t, ada, "/", 4)
	waitFolder(t, ada, "/Media", 1)

	// The storage gone: the timeline still answers at once, with what was
	// read, and names the mount offline once a read fails.
	if err := os.RemoveAll(media); err != nil {
		t.Fatal(err)
	}
	must(t, ada.do("PUT", "/api/v1/photos/mounts", map[string]any{"folder": "/Media", "shown": false}), 204)
	waitFolder(t, ada, "/", 3)
	must(t, ada.do("PUT", "/api/v1/photos/mounts", map[string]any{"folder": "/Media", "shown": true}), 204)
	deadline := time.Now().Add(30 * time.Second)
	for {
		start := time.Now()
		sp := folderSpine(t, ada, "/")
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("a timeline waited %v on a storage that is gone", d)
		}
		ms := sp.body["mounts"].([]any)
		if ms[0].(map[string]any)["offline"] == true {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not named offline: %s", sp.raw)
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Another person never asked for it: not in their timeline.
	if sp := folderSpine(t, ben, "/"); sp.body["count"] != 2.0 {
		t.Fatalf("ben's timeline: %s", sp.raw)
	}

	// The share taken back: its photos leave Ada's timelines.
	must(t, ben.do("DELETE", fmt.Sprintf("/api/v1/shares/%d", shareID), nil), 204)
	waitFolder(t, ada, "/Holidays", 1)
	waitFolder(t, ada, "/", 1)
}
