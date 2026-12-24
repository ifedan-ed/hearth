package httpapi_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/immichlive"
	"hearth/internal/immichlive/standin"
)

// The Immich side of Photos through the API, over a large library: a
// view's opening, people, search by words, details, a video with ranges,
// a download, Save to Files, what a read-only key and another person get,
// and an Immich that refuses the key or is gone.
func TestImmichPhotos(t *testing.T) {
	im := standin.New(standin.Options{Large: true, Count: 2000})
	srv := httptest.NewServer(im)
	t.Cleanup(srv.Close)
	e := photosEnv(t)
	e.user("root", true, "user")
	e.user("ada", false, "user")
	e.user("ben", false, "user")
	admin, ada, ben := e.client(), e.client(), e.client()
	must(t, admin.signin("root", pw), 200)
	must(t, ada.signin("ada", pw), 200)
	must(t, ben.signin("ben", pw), 200)
	must(t, admin.do("PUT", "/api/v1/admin/immich", map[string]string{"defaultUrl": srv.URL}), 200)
	const base = "/api/v1/immich"
	st := must(t, ada.do("PUT", base, map[string]string{"url": srv.URL, "key": standin.Key}), 200).body
	if st["people"] != true {
		t.Fatalf("status: %v", st)
	}

	// Photos is in the app menu for someone with an Immich, photos in Files
	// or not; for nobody else.
	for c, want := range map[*client]bool{ada: true, ben: false} {
		if r := must(t, c.do("GET", "/api/v1/auth/me", nil), 200); strings.Contains(string(r.raw), `"id":"photos"`) != want {
			t.Fatalf("Photos in the app menu: want %v", want)
		}
	}

	// The opening: every month, and the first ones' photos.
	open := must(t, ada.do("GET", base+"/timeline", nil), 200).body
	months, first := open["months"].([]any), open["first"].([]any)
	total := 0
	for _, m := range months {
		total += int(m.(map[string]any)["count"].(float64))
	}
	ids := first[0].(map[string]any)["ids"].([]any)
	if total != 2000 || len(ids) != int(months[0].(map[string]any)["count"].(float64)) {
		t.Fatalf("opening: %d photos, first month %d", total, len(ids))
	}
	favs := must(t, ada.do("GET", base+"/timeline?favourites=true", nil), 200).body["months"].([]any)
	bucket := favs[0].(map[string]any)["bucket"].(string)
	if n := len(must(t, ada.do("GET", base+"/month?favourites=true&bucket="+bucket, nil), 200).body["ids"].([]any)); n != int(favs[0].(map[string]any)["count"].(float64)) {
		t.Fatalf("a month of favourites: %d", n)
	}

	// An album's month holds the album's photos of it, not everyone's.
	album := must(t, ada.do("GET", base+"/albums", nil), 200).body["albums"].([]any)[0].(map[string]any)["id"].(string)
	in := must(t, ada.do("GET", base+"/months?album="+album, nil), 200).body["months"].([]any)[0].(map[string]any)
	if n := len(must(t, ada.do("GET", base+"/month?album="+album+"&bucket="+in["bucket"].(string), nil), 200).body["ids"].([]any)); n != int(in["count"].(float64)) {
		t.Fatalf("a month of an album: %d of %v", n, in["count"])
	}

	// Its cover: Immich's own choice is an archived picture here, which is
	// not shown.
	first0 := must(t, ada.do("GET", base+"/albums", nil), 200).body["albums"].([]any)[0].(map[string]any)["cover"].(string)
	if a, _ := im.Asset(first0); a.Visibility != "archive" {
		t.Fatalf("the stand-in's cover: %+v", a)
	}
	if res, pic := ada.raw("GET", base+"/albums/"+album+"/cover?v=1&cover="+first0, nil, nil); res.StatusCode != 200 || len(pic) == 0 {
		t.Fatalf("a cover: %d", res.StatusCode)
	}
	if slices.Contains(im.Requests(), "GET /api/assets/"+first0+"/thumbnail") {
		t.Fatal("an archived picture is the album's cover")
	}

	// People, one's name, their picture (kept) and their photos.
	people := must(t, ada.do("GET", base+"/people", nil), 200).body["people"].([]any)
	amara := people[0].(map[string]any)["id"].(string)
	if len(people) != 4 || must(t, ada.do("GET", base+"/people/"+amara, nil), 200).body["name"] != "Amara" {
		t.Fatalf("people: %v", people)
	}
	face, _ := ada.raw("GET", base+"/people/"+amara+"/picture?v=1", nil, nil)
	if face.StatusCode != 200 || !strings.Contains(face.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("a face: %d %v", face.StatusCode, face.Header)
	}
	must(t, ada.do("GET", base+"/timeline?person="+amara, nil), 200)
	must(t, ada.do("GET", base+"/timeline?person=..", nil), 404)

	// Search by words, and by what this Immich has on.
	if w := must(t, ada.do("GET", base+"/ways", nil), 200).body; w["meaning"] != true || w["text"] != true {
		t.Fatalf("ways: %v", w)
	}
	if n := len(must(t, ada.do("GET", base+"/search?by=description&q=birthday", nil), 200).body["items"].(map[string]any)["ids"].([]any)); n != 40 {
		t.Fatalf("by description: %d", n)
	}
	must(t, ada.do("GET", base+"/search?by=path&q=x", nil), 422)

	// One picture; a locked, archived or hidden one is not there.
	var photo, clip string
	for _, id := range im.IDs() {
		if a, _ := im.Asset(id); a.Video && clip == "" {
			clip = id
		} else if !a.Video && a.Owner == standin.Owner && photo == "" {
			photo = id
		}
	}
	a, _ := im.Asset(photo)
	if d := must(t, ada.do("GET", base+"/assets/"+photo, nil), 200).body; d["name"] != a.Name || d["mine"] != true || !strings.HasPrefix(d["place"].(string), a.City) {
		t.Fatalf("details: %v", d)
	}
	kept := im.Kept()
	for _, id := range kept {
		must(t, ada.do("GET", base+"/assets/"+id, nil), 404)
		must(t, ada.do("POST", base+"/assets/"+id+"/save", map[string]string{"folder": "/"}), 404)
	}

	// Nor do its bytes open by address, in any size, whatever a browser
	// says it has; Immich is asked about it, never for it.
	for _, id := range kept {
		for _, p := range []string{"/picture/thumbnail", "/picture/thumbnail?v=x", "/picture/preview", "/original", "/original?download=true", "/video"} {
			if res, _ := ada.raw("GET", base+"/assets/"+id+p, nil, nil); res.StatusCode != 404 {
				t.Fatalf("a kept picture's %s: %d", p, res.StatusCode)
			}
		}
		etag := immichlive.ETagOf(e.idOf("ada"), id, "thumbnail", "x")
		if res, _ := ada.raw("GET", base+"/assets/"+id+"/picture/thumbnail?v=x", nil, map[string]string{"If-None-Match": etag}); res.StatusCode != 404 {
			t.Fatalf("a kept picture the browser says it has: %d", res.StatusCode)
		}
		if slices.ContainsFunc(im.Requests(), func(r string) bool { return strings.HasPrefix(r, "GET /api/assets/"+id+"/") }) {
			t.Fatalf("Immich was asked for a kept picture's bytes: %s", id)
		}
	}
	// The timeline's thumbnails cost Immich one request each and no more:
	// its own lists said they may be shown.
	asked := len(im.Requests())
	for _, id := range ids[:8] {
		if res, _ := ada.raw("GET", base+"/assets/"+id.(string)+"/picture/thumbnail?v=y", nil, nil); res.StatusCode != 200 {
			t.Fatalf("a thumbnail: %d", res.StatusCode)
		}
	}
	if n := len(im.Requests()) - asked; n != 8 {
		t.Fatalf("8 thumbnails cost Immich %d requests", n)
	}

	// A video: whole, a range (seeking), past its end; never as a page.
	res, whole := ada.raw("GET", base+"/assets/"+clip+"/video", nil, nil)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "video/webm" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("a video: %d %v", res.StatusCode, res.Header)
	}
	res, part := ada.raw("GET", base+"/assets/"+clip+"/video", nil, map[string]string{"Range": "bytes=500-999"})
	if res.StatusCode != 206 || !bytes.Equal(part, whole[500:1000]) || res.Header.Get("Content-Range") == "" {
		t.Fatalf("a range: %d %v", res.StatusCode, res.Header)
	}
	if res, _ := ada.raw("GET", base+"/assets/"+clip+"/video", nil, map[string]string{"Range": "bytes=99999999-"}); res.StatusCode != 404 {
		t.Fatalf("past the end: %d", res.StatusCode)
	}

	// A download carries the picture's own name.
	res, orig := ada.raw("GET", base+"/assets/"+photo+"/original?download=true", nil, nil)
	if d := res.Header.Get("Content-Disposition"); res.StatusCode != 200 || !strings.HasPrefix(d, "attachment") || !strings.Contains(d, a.Name) {
		t.Fatalf("download: %d %s", res.StatusCode, d)
	}

	// Save to Files: the original's bytes, dated when it was taken; again,
	// under a free name.
	must(t, ada.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Trip"}), 201)
	save := func(id, folder string, status int) map[string]any {
		t.Helper()
		return must(t, ada.do("POST", base+"/assets/"+id+"/save", map[string]string{"folder": folder}), status).body
	}
	it := save(photo, "/Trip", 200)
	when, _ := time.Parse(time.RFC3339, it["mtime"].(string))
	if it["path"] != "/Trip/"+a.Name || !when.Equal(a.Taken.Add(-time.Hour).Truncate(time.Second)) && !when.Equal(a.Taken.Add(-time.Hour)) {
		t.Fatalf("saved: %v (taken %v)", it, a.Taken)
	}
	if _, got := ada.raw("GET", "/api/v1/files/content?path="+url.QueryEscape("/Trip/"+a.Name), nil, nil); !bytes.Equal(got, orig) {
		t.Fatal("the saved file is not the original")
	}
	if again := save(photo, "/Trip", 200); again["path"] == it["path"] {
		t.Fatalf("saved twice over itself: %v", again)
	}
	save(photo, "/Nowhere", 404)

	// Ben has no connection; a key without person.read shows no people.
	for _, p := range []string{"/timeline", "/people", "/ways", "/assets/" + photo, "/assets/" + clip + "/video"} {
		must(t, ben.do("GET", base+p, nil), 404)
	}
	if st := must(t, ben.do("PUT", base, map[string]string{"url": srv.URL, "key": standin.ReadOnlyKey}), 200).body; st["people"] != false {
		t.Fatalf("a read-only key: %v", st)
	}
	must(t, ben.do("GET", base+"/people", nil), 403)
	must(t, ben.do("GET", base+"/timeline", nil), 200)

	// Nothing but reads reached Immich, and none that starts work there.
	for _, r := range im.Requests() {
		if m, p, _ := strings.Cut(r, " "); (m != http.MethodGet && !strings.HasPrefix(p, "/api/search/")) || strings.Contains(p, "/video/stream") {
			t.Fatalf("Immich was asked %s", r)
		}
	}
	if slices.ContainsFunc(kept, func(id string) bool { return slices.Contains(im.Requests(), "GET /api/assets/"+id+"/original") }) {
		t.Fatal("a kept picture was read")
	}

	// The key deleted in Immich, then Immich gone: each says so, quickly,
	// and the rest of Hearth is untouched.
	im.Revoke()
	if r := ada.do("GET", base+"/timeline", nil); r.status != 401 || r.code() != "immich_key" {
		t.Fatalf("a deleted key: %d %s", r.status, r.raw)
	}
	srv.Close()
	start := time.Now()
	if r := ada.do("GET", base+"/timeline", nil); r.status != 502 || r.code() != "immich_unreachable" {
		t.Fatalf("Immich gone: %d %s", r.status, r.raw)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("said after %v", d)
	}
	must(t, ada.do("GET", "/api/v1/files/list?path=/Trip", nil), 200)
}
