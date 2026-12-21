package httpapi_test

import (
	"bytes"
	"fmt"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"hearth/internal/immichlive/standin"
	"hearth/internal/photos/meta/metatest"
)

// A person's own Immich, against the stand-in (a made-up library): the
// admins' default address (the one address allowed on a private
// network), connecting with the person's key, the picker's reads, the
// pictures with their cache headers, an original, Send to Immich (and
// sending it again), the legacy lookup and what another person and a
// bad id get.
func TestImmich(t *testing.T) {
	for _, major := range []int{3, 4} {
		t.Run(fmt.Sprintf("v%d", major), func(t *testing.T) { testImmich(t, major) })
	}
}

func testImmich(t *testing.T, major int) {
	im := standin.New(standin.Options{Count: 60, Major: major})
	srv := httptest.NewServer(im)
	t.Cleanup(srv.Close)
	e := newEnv(t)
	e.user("root", true, "user")
	e.user("ada", false, "user")
	e.user("ben", false, "user")
	admin, ada, ben := e.client(), e.client(), e.client()
	must(t, admin.signin("root", pw), 200)
	must(t, ada.signin("ada", pw), 200)
	must(t, ben.signin("ben", pw), 200)

	// Not connected: the status says so, the reads say so.
	if st := must(t, ada.do("GET", "/api/v1/immich", nil), 200).body; st["connected"] != false || st["defaultUrl"] != "" {
		t.Fatalf("status before: %v", st)
	}
	if r := ada.do("GET", "/api/v1/immich/months", nil); r.status != 404 || r.code() != "immich_not_connected" {
		t.Fatalf("months unconnected: %d %s", r.status, r.raw)
	}
	// A private address a person types is refused (netguard): only the
	// admins' default may be one.
	if r := ada.do("PUT", "/api/v1/immich", map[string]string{"url": srv.URL, "key": standin.Key}); r.status != 502 {
		t.Fatalf("a private address typed by a person: %d %s", r.status, r.raw)
	}
	must(t, ada.do("PUT", "/api/v1/admin/immich", map[string]string{"defaultUrl": srv.URL}), 403)
	must(t, admin.do("PUT", "/api/v1/admin/immich", map[string]string{"defaultUrl": srv.URL + "/api/"}), 200)
	if st := must(t, ada.do("GET", "/api/v1/immich", nil), 200).body; st["defaultUrl"] != srv.URL {
		t.Fatalf("default address not offered as given: %v", st)
	}
	// A wrong key, then the right one.
	if r := ada.do("PUT", "/api/v1/immich", map[string]string{"url": srv.URL, "key": "wrong"}); r.status != 401 || r.code() != "immich_key" {
		t.Fatalf("wrong key: %d %s", r.status, r.raw)
	}
	st := must(t, ada.do("PUT", "/api/v1/immich", map[string]string{"url": srv.URL, "key": standin.Key}), 200).body
	if st["connected"] != true || st["name"] != "Sam Example" || st["send"] != true || st["favourite"] != true || st["trash"] != true {
		t.Fatalf("connected: %v", st)
	}
	// The key is sealed, never stored as given.
	var sealed []byte
	if err := e.app.Pool.QueryRow(t.Context(), "SELECT key FROM immich_connections WHERE user_id = $1", e.idOf("ada")).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte(standin.Key)) {
		t.Fatal("the API key is stored in the clear")
	}
	if boot := must(t, ada.do("GET", "/api/v1/auth/me", nil), 200).body; boot["immich"] != true || boot["immichSend"] != true {
		t.Fatal("the first screen must offer picking and sending")
	}

	// The picker's reads.
	months := must(t, ada.do("GET", "/api/v1/immich/months", nil), 200).body["months"].([]any)
	total := 0
	for _, m := range months {
		total += int(m.(map[string]any)["count"].(float64))
	}
	if total != 60 {
		t.Fatalf("months hold %d photos", total)
	}
	bucket := months[0].(map[string]any)["bucket"].(string)
	items := must(t, ada.do("GET", "/api/v1/immich/month?bucket="+bucket, nil), 200).body
	idsOf := func(b map[string]any) []string {
		var out []string
		for _, v := range b["ids"].([]any) {
			out = append(out, v.(string))
		}
		return out
	}
	first := idsOf(items)
	if len(first) != int(months[0].(map[string]any)["count"].(float64)) || len(items["ratios"].([]any)) != len(first) {
		t.Fatalf("a month: %v", items)
	}
	albums := must(t, ada.do("GET", "/api/v1/immich/albums", nil), 200).body["albums"].([]any)
	if len(albums) != 4 {
		t.Fatalf("albums: %v", albums)
	}
	album := albums[0].(map[string]any)["id"].(string)
	must(t, ada.do("GET", "/api/v1/immich/months?album="+album, nil), 200)
	must(t, ada.do("GET", "/api/v1/immich/months?album=not-an-id", nil), 404)
	found := must(t, ada.do("GET", "/api/v1/immich/search?q=beach", nil), 200).body
	if len(found["items"].(map[string]any)["ids"].([]any)) == 0 {
		t.Fatalf("search: %v", found)
	}

	// A picture: with its version it is kept for good; asked again with
	// its ETag it costs Immich nothing.
	res, body := ada.raw("GET", "/api/v1/immich/assets/"+first[0]+"/picture/thumbnail?v=abc", nil, nil)
	if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") || res.Header.Get("ETag") == "" {
		t.Fatalf("picture: %d %v", res.StatusCode, res.Header)
	}
	if _, err := jpeg.Decode(bytes.NewReader(body)); err != nil {
		t.Fatalf("picture is not a JPEG: %v", err)
	}
	asked := len(im.Requests())
	res, _ = ada.raw("GET", "/api/v1/immich/assets/"+first[0]+"/picture/thumbnail?v=abc", nil, map[string]string{"If-None-Match": res.Header.Get("ETag")})
	if res.StatusCode != 304 || len(im.Requests()) != asked {
		t.Fatalf("a picture asked again: %d, Immich asked %d more times", res.StatusCode, len(im.Requests())-asked)
	}
	// Ids are Immich's form only; another person has no connection.
	if res, _ := ada.raw("GET", "/api/v1/immich/assets/..%2Fusers%2Fme/picture/thumbnail", nil, nil); res.StatusCode != 404 {
		t.Fatalf("a path for an id: %d", res.StatusCode)
	}
	if res, _ := ben.raw("GET", "/api/v1/immich/assets/"+first[0]+"/picture/thumbnail", nil, nil); res.StatusCode != 404 {
		t.Fatalf("ben reads ada's Immich: %d", res.StatusCode)
	}
	// An original, as a picked photo is fetched.
	res, body = ada.raw("GET", "/api/v1/immich/assets/"+first[0]+"/original", nil, nil)
	if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Disposition"), "IMG_") || len(body) == 0 {
		t.Fatalf("original: %d %v", res.StatusCode, res.Header)
	}

	// Send to Immich: a new asset; sent again, Immich already has it.
	// Older clients can still find it by its checksum.
	must(t, ada.putBytes("/Trip/sea.jpg", metatest.Photo{W: 300, H: 200, Seed: 4, Taken: june}.JPEG()), 200)
	must(t, ada.putBytes("/Trip/notes.txt", []byte("not a picture")), 200)
	fid := func(p string) int64 {
		return int64(must(t, ada.do("GET", "/api/v1/files/stat?path="+p, nil), 200).body["id"].(float64))
	}
	sea := fid("/Trip/sea.jpg")
	if r := ada.do("GET", fmt.Sprintf("/api/v1/immich/find?file=%d", sea), nil); r.status != 404 || r.code() != "not_in_immich" {
		t.Fatalf("find before sending: %d %s", r.status, r.raw)
	}
	sent := must(t, ada.do("POST", "/api/v1/immich/send", map[string]int64{"file": sea}), 200).body
	ups := im.Uploads()
	if len(ups) != 1 || sent["already"] != false || sent["url"] != srv.URL+"/photos/"+ups[0] {
		t.Fatalf("sent: %v (uploads %v)", sent, ups)
	}
	a, _ := im.Asset(ups[0])
	if a.Name != "sea.jpg" || a.W != 300 {
		t.Fatalf("what reached Immich: %+v", a)
	}
	again := must(t, ada.do("POST", "/api/v1/immich/send", map[string]int64{"file": sea}), 200).body
	if again["already"] != true || again["url"] != sent["url"] || len(im.Uploads()) != 1 {
		t.Fatalf("sent twice: %v", again)
	}
	if f := must(t, ada.do("GET", fmt.Sprintf("/api/v1/immich/find?file=%d", sea), nil), 200).body; f["url"] != sent["url"] {
		t.Fatalf("find: %v", f)
	}
	must(t, ada.do("POST", "/api/v1/immich/send", map[string]int64{"file": fid("/Trip/notes.txt")}), 422)
	// Ben cannot send Ada's file (not his), nor has he a connection.
	if r := ben.do("POST", "/api/v1/immich/send", map[string]int64{"file": sea}); r.status != 404 {
		t.Fatalf("ben sends: %d %s", r.status, r.raw)
	}

	// Favourite and Delete (to Immich's trash, still there).
	must(t, ada.do("PUT", "/api/v1/immich/assets/"+first[0]+"/favourite", map[string]bool{"favourite": true}), 204)
	if a, _ := im.Asset(first[0]); !a.Fav {
		t.Fatal("not a favourite in Immich")
	}
	must(t, ada.do("PUT", "/api/v1/immich/assets/"+first[0]+"/favourite", map[string]bool{"favourite": false}), 204)
	if a, _ := im.Asset(first[0]); a.Fav {
		t.Fatal("still a favourite in Immich")
	}
	must(t, ada.do("PUT", "/api/v1/immich/assets/not-an-id/favourite", map[string]bool{"favourite": true}), 404)
	must(t, ada.do("POST", "/api/v1/immich/trash", map[string][]string{"assets": {"not-an-id"}}), 404)
	must(t, ben.do("POST", "/api/v1/immich/trash", map[string][]string{"assets": {first[1]}}), 404)
	must(t, ada.do("POST", "/api/v1/immich/trash", map[string][]string{"assets": {first[1]}}), 204)
	if a, ok := im.Asset(first[1]); !ok || !a.Trashed || slices.Contains(im.IDs(), first[1]) {
		t.Fatal("not moved to Immich's trash")
	}

	// Replacing a key takes effect in Settings, the first screen and
	// the endpoints, including with a previously cached connection.
	readOnly := must(t, ada.do("PUT", "/api/v1/immich", map[string]string{"url": srv.URL, "key": standin.ReadOnlyKey}), 200).body
	if readOnly["send"] != false || readOnly["favourite"] != false || readOnly["trash"] != false {
		t.Fatal("read-only key advertised changes")
	}
	for range 2 {
		if boot := must(t, ada.do("GET", "/api/v1/auth/me", nil), 200).body; boot["immich"] != true || boot["immichSend"] == true {
			t.Fatal("read-only key should offer picking alone")
		}
		must(t, ada.do("GET", "/api/v1/immich/months", nil), 200)
	}
	asked = len(im.Requests())
	must(t, ada.do("POST", "/api/v1/immich/send", map[string]int64{"file": sea}), 403)
	must(t, ada.do("PUT", "/api/v1/immich/assets/"+first[0]+"/favourite", map[string]bool{"favourite": true}), 403)
	must(t, ada.do("POST", "/api/v1/immich/trash", map[string][]string{"assets": {first[0]}}), 403)
	if len(im.Requests()) != asked {
		t.Fatal("a write with a read-only key reached the provider")
	}

	// Sending and moving to trash keep the same methods in both versions.
	update := map[int]string{3: "PUT", 4: "PATCH"}[major]
	for _, r := range im.Requests() {
		if !strings.HasPrefix(r, http.MethodGet+" ") && r != "POST /api/assets" && r != "POST /api/search/smart" && r != "POST /api/search/metadata" &&
			r != update+" /api/assets/"+first[0] && r != "DELETE /api/assets" {
			t.Fatalf("Immich was asked %s", r)
		}
	}

	// Disconnect: the key is gone.
	must(t, ada.do("DELETE", "/api/v1/immich", nil), 204)
	if boot := must(t, ada.do("GET", "/api/v1/auth/me", nil), 200).body; boot["immich"] == true || boot["immichSend"] == true {
		t.Fatal("disconnect left Immich on the first screen")
	}
	if r := ada.do("GET", "/api/v1/immich/months", nil); r.status != 404 {
		t.Fatalf("months after disconnecting: %d", r.status)
	}
	var n int
	_ = e.app.Pool.QueryRow(t.Context(), "SELECT count(*) FROM immich_connections").Scan(&n)
	if n != 0 {
		t.Fatal("the connection outlived the disconnect")
	}
}
