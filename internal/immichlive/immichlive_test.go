package immichlive

import (
	"bytes"
	"context"
	"crypto/sha1"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"hearth/internal/fault"
	"hearth/internal/immichlive/standin"
)

// The policy lets through the operations Hearth uses and nothing else:
// the only changes are a favourite and a move to Immich's trash, each
// with exactly its body; no other change and no permanent delete ever
// reaches Immich, whatever code asks.
func TestPolicy(t *testing.T) {
	id := "0000000a-0000-4000-8000-00000000000a"
	for _, ok := range []string{"GET /api/server/version", "GET /api/timeline/bucket", "GET /api/assets/" + id + "/thumbnail",
		"GET /api/assets/" + id + "/original", "GET /api/albums/" + id, "GET /api/assets/" + id, "GET /api/assets/" + id + "/video/playback",
		"GET /api/server/features", "GET /api/people", "GET /api/people/" + id, "GET /api/people/" + id + "/thumbnail", "POST /api/search/smart", "POST /api/search/metadata", "POST /api/assets",
		"PUT /api/assets/" + id + ` {"isFavorite":true}`, "PUT /api/assets/" + id + ` {"isFavorite": false}`,
		"PATCH /api/assets/" + id + ` {"isFavorite":true}`, "PATCH /api/assets/" + id + ` {"isFavorite":false}`,
		`DELETE /api/assets {"ids":["` + id + `"],"force":false}`} {
		m, rest, _ := strings.Cut(ok, " ")
		p, body, _ := strings.Cut(rest, " ")
		if !allowed(m, p, []byte(body)) {
			t.Errorf("%s refused", ok)
		}
	}
	for _, no := range []string{"DELETE /api/assets", `DELETE /api/assets {"ids":["` + id + `"]}`, `DELETE /api/assets {"ids":["` + id + `"],"force":true}`,
		`DELETE /api/assets {"ids":[],"force":false}`, `DELETE /api/assets {"ids":["x"],"force":false}`,
		`DELETE /api/assets {"ids":["` + id + `"],"force":false,"x":1}`, "DELETE /api/assets/" + id,
		"PUT /api/assets/" + id, "PUT /api/assets/" + id + ` {"isFavorite":true,"isArchived":true}`, "PUT /api/assets/" + id + ` {"visibility":"locked"}`,
		"PUT /api/assets/" + id + ` {"isFavorite":"yes"}`, `PUT /api/assets {"ids":["` + id + `"],"isFavorite":true}`,
		"PATCH /api/assets/" + id, "PATCH /api/assets/" + id + ` {"isFavorite":true,"description":"other"}`,
		"PATCH /api/assets/" + id + ` {"visibility":"timeline"}`, "PATCH /api/assets/" + id + ` {"isFavorite":1}`,
		`PATCH /api/assets {"ids":["` + id + `"],"isFavorite":true}`,
		"POST /api/stacks", "DELETE /api/albums/" + id, "PUT /api/assets/" + id + "/x {\"isFavorite\":true}",
		// A read that starts a transcoding session, and people changed.
		"GET /api/assets/" + id + "/video/stream/main.m3u8", "GET /api/assets/" + id + "/video/stream/" + id,
		"PUT /api/people/" + id, "POST /api/people", "DELETE /api/people/" + id, "GET /api/people/" + id + "/statistics",
		"GET /api/assets/../users", "GET /api/assets/" + id + "/thumbnail/x", "GET /api/admin/users", "POST /api/api-keys", "GET /api/albums/not-an-id"} {
		m, rest, _ := strings.Cut(no, " ")
		p, body, _ := strings.Cut(rest, " ")
		if allowed(m, p, []byte(body)) {
			t.Errorf("%s allowed", no)
		}
	}
	// A refused body never leaves the process either.
	c0 := NewClient("http://127.0.0.1:1", "k", true, roundTrip(func(*http.Request) (*http.Response, error) {
		t.Fatal("a refused body reached the network")
		return nil, nil
	}))
	if err := c0.send(context.Background(), http.MethodDelete, "/api/assets", map[string]any{"ids": []string{id}, "force": true}, nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("a permanent delete: %v", err)
	}
	if err := c0.send(context.Background(), http.MethodPatch, "/api/assets/"+id, map[string]any{"isFavorite": true, "rating": 5}, nil); !errors.Is(err, ErrRefused) {
		t.Fatal("a change beyond a favourite was allowed")
	}
	// Refused in this process, before the network.
	c := NewClient("http://127.0.0.1:1", "k", true, roundTrip(func(*http.Request) (*http.Response, error) {
		t.Fatal("a refused operation reached the network")
		return nil, nil
	}))
	if err := c.call(context.Background(), request{method: http.MethodDelete, path: "/api/assets"}, nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("delete: %v", err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A fresh upload can appear in the timeline before the worker makes
// either preview. Only an unversioned thumbnail that returned 404 waits.
func TestPendingThumbnail(t *testing.T) {
	const id = "0000000a-0000-4000-8000-00000000000a"
	for _, tc := range []struct {
		name, size, version string
		replies             []int
		status              int
	}{
		{"ready", "thumbnail", "", []int{200}, 200},
		{"pending", "thumbnail", "", []int{404, 404, 200}, 200},
		{"missing", "thumbnail", "", []int{404, 404, 404, 404}, 404},
		{"known-version", "thumbnail", "hash", []int{404}, 404},
		{"preview", "preview", "", []int{404}, 404},
		{"invalid", "thumbnail", "", []int{400}, 404},
		{"permission", "thumbnail", "", []int{403}, 403},
		{"revoked", "thumbnail", "", []int{404, 401}, 401},
		{"slow-retry", "thumbnail", "", []int{404, 200}, 502},
		{"reconnected", "thumbnail", "", []int{404}, 404},
		{"cancelled", "thumbnail", "", []int{404}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const user = 7
				s := New(Deps{})
				calls := 0
				connect := func(client *Client, owner string) {
					_, entry := s.cached(user, true)
					_, err := s.remember(entry, &Conn{Client: client, User: user, ImmichUser: owner, Permissions: Required, at: time.Now()})
					if err != nil {
						t.Fatal(err)
					}
				}
				c := NewClient("http://127.0.0.1:1", standin.ReadOnlyKey, true, roundTrip(func(r *http.Request) (*http.Response, error) {
					if calls >= len(tc.replies) || r.Method != "GET" || r.URL.Path != "/api/assets/"+id+"/thumbnail" || r.URL.RawQuery != "size="+tc.size {
						t.Fatal("unexpected provider request")
					}
					code := tc.replies[calls]
					calls++
					if tc.name == "slow-retry" && calls == 2 {
						select {
						case <-r.Context().Done():
							return nil, r.Context().Err()
						case <-time.After(15 * time.Second):
							t.Fatal("late thumbnail had no retry deadline")
						}
					}
					if tc.name == "reconnected" {
						s.forget(user)
						connect(nil, "other")
					}
					return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader("picture"))}, nil
				}))
				// The timeline has just listed it.
				c.shownIDs = &shownIDs{}
				c.shownIDs.add(id)
				connect(c, "member")
				ctx := t.Context()
				if tc.name == "cancelled" {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, 100*time.Millisecond)
					defer cancel()
				}
				start := time.Now()
				pic, err := s.PictureOf(ctx, user, id, tc.size, tc.version)
				if calls != len(tc.replies) {
					t.Fatalf("got %d provider requests, want %d", calls, len(tc.replies))
				}
				if tc.status == 0 {
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("cancelled request returned %v", err)
					}
				} else if tc.status == 200 {
					if err != nil || string(pic.Data) != "picture" {
						t.Fatalf("thumbnail did not load, error %v", err)
					}
				} else if f, ok := fault.As(err); !ok || f.Status != tc.status {
					t.Fatalf("got %v, want HTTP %d", err, tc.status)
				}
				if elapsed := time.Since(start); elapsed > 8*time.Second || (tc.name == "ready" && elapsed != 0) {
					t.Fatalf("unexpected wait of %s", elapsed)
				}
			})
		})
	}
}

// A query starts with upload permission. While it reads the database,
// the same user disconnects or changes to a read-only key.
func TestDelayedConnectionAfterForget(t *testing.T) {
	for _, replace := range []bool{false, true} {
		s := New(Deps{})
		const user = 7
		old := &Conn{User: user, Permissions: Sending, at: time.Now()}
		_, pending := s.cached(user, true)
		_, other := s.cached(user+1, true)
		s.forget(user)
		var current *Conn
		if replace {
			_, fresh := s.cached(user, true)
			current = &Conn{User: user, Permissions: Required, at: time.Now()}
			if _, err := s.remember(fresh, current); err != nil {
				t.Fatal(err)
			}
		}
		if c, err := s.remember(pending, old); !errors.Is(err, ErrNotConnected) || c != nil {
			t.Fatal("a delayed upload key survived disconnect")
		}
		if c, _ := s.cached(user, false); c != current {
			t.Fatal("the old key displaced the current connection")
		}
		if _, err := s.remember(other, &Conn{User: user + 1, at: time.Now()}); err != nil {
			t.Fatal("another user lost their connection")
		}
	}
}

func TestConnectionAtCapacity(t *testing.T) {
	s := New(Deps{})
	_, pending := s.cached(1, true)
	for id := int64(2); id <= maxConnections+1; id++ {
		_, entry := s.cached(id, true)
		if _, err := s.remember(entry, &Conn{User: id, at: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.remember(pending, &Conn{User: 1, at: time.Now()}); err != nil {
		t.Fatal("cache eviction interrupted a pending read")
	}
	if size := len(s.conns); size > maxConnections {
		t.Fatalf("connection cache grew to %d", size)
	}
}

// A success response has to identify the resulting asset and the outcome.
// In particular, do not report an unknown status as a new upload.
func TestSendRequiresReceipt(t *testing.T) {
	for _, response := range []string{
		`{"status":"created"}`,
		`{"id":"invalid","status":"duplicate"}`,
		`{"id":"0000000a-0000-4000-8000-00000000000a","status":"unknown"}`,
	} {
		c := NewClient("http://127.0.0.1:1", "k", true, roundTrip(func(r *http.Request) (*http.Response, error) {
			_, _ = io.Copy(io.Discard, r.Body)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
		}))
		id, dup, err := c.Send(t.Context(), strings.NewReader("picture"), "p.jpg", "image/jpeg", time.Now(), time.Now())
		if !errors.Is(err, ErrUnreachable) || id != "" || dup {
			t.Fatal("an incomplete upload receipt was accepted")
		}
	}
}

func TestUnsupportedFavouriteVersion(t *testing.T) {
	im := standin.New(standin.Options{Count: 1, Major: 5})
	srv := httptest.NewServer(im)
	defer srv.Close()
	c := NewClient(srv.URL, standin.Key, true, nil)
	if f, ok := fault.As(c.SetFavourite(t.Context(), im.IDs()[0], true)); !ok || f.Code != "immich_version" {
		t.Fatal("unrecognised server version allowed")
	}
	if !slices.Equal(im.Requests(), []string{"GET /api/server/version"}) {
		t.Fatal("sent a write before establishing the Immich API version")
	}
}

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://Photos.Example.org/":    "https://photos.example.org",
		"https://photos.example.org/api": "https://photos.example.org",
		" http://10.0.0.2:2283/api/ ":    "http://10.0.0.2:2283",
		"https://example.org/immich/":    "https://example.org/immich",
	} {
		if got, err := NormalizeURL(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "photos.example.org", "ftp://x", "https://u:p@x", "https://x/?a=1", "https://x/#f"} {
		if _, err := NormalizeURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// The client against the stand-in: the picker's reads, a picture, an
// original, Send (again: a duplicate) and Find by checksum.
func TestClient(t *testing.T) {
	im := standin.New(standin.Options{Count: 40})
	srv := httptest.NewServer(im)
	defer srv.Close()
	ctx := context.Background()
	c := NewClient(srv.URL, standin.Key, true, nil)
	if v, err := c.Version(ctx); err != nil || v.Major != 3 {
		t.Fatalf("version %v %v", v, err)
	}
	ms, err := c.Months(ctx, Filter{})
	if err != nil || len(ms) == 0 {
		t.Fatalf("months %v %v", ms, err)
	}
	n := 0
	for _, m := range ms {
		items, err := c.MonthItems(ctx, Filter{}, m.Bucket)
		if err != nil || len(items.IDs) != m.Count {
			t.Fatalf("month %s: %d of %d, %v", m.Bucket, len(items.IDs), m.Count, err)
		}
		n += m.Count
	}
	if n != 40 {
		t.Fatalf("%d photos", n)
	}
	albums, err := c.Albums(ctx)
	if err != nil || len(albums) != 4 {
		t.Fatalf("albums %v %v", albums, err)
	}
	p, err := c.Smart(ctx, "sunset", 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range p.Items.IDs {
		if !ValidID(id) {
			t.Fatalf("search gave %q", id)
		}
	}
	first := im.IDs()[0]
	res, err := c.Original(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	orig, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if id, err := c.Find(ctx, sha1Of(orig)); err != nil || id != first {
		t.Fatalf("find an original: %q %v", id, err)
	}
	body := []byte(strings.Repeat("x", 10))
	if _, _, err := c.Send(ctx, bytes.NewReader(body), "a.jpg", "image/jpeg", time.Now(), time.Now()); err == nil {
		t.Fatal("not a picture, accepted")
	}
	id, dup, err := c.Send(ctx, bytes.NewReader(orig), "copy.jpg", "image/jpeg", time.Now(), time.Now())
	if err != nil || !dup || id != first {
		t.Fatalf("the same bytes again: %q %v %v", id, dup, err)
	}
	if c.WebURL(first) != srv.URL+"/photos/"+first {
		t.Fatal(c.WebURL(first))
	}
	// A wrong key is the key's fault.
	bad := NewClient(srv.URL, "wrong", true, nil)
	if _, err := bad.Months(ctx, Filter{}); !errors.Is(Public(err), ErrKey) {
		t.Fatalf("wrong key: %v", err)
	}
	// A private address is refused unless allowed (the admins' default).
	if _, err := NewClient(srv.URL, standin.Key, false, nil).Version(ctx); err == nil {
		t.Fatal("a private address reached")
	}
}

// Favourite and Delete: the favourite set and cleared, Delete moves to
// the trash (the picture leaves every read and is still there, not gone
// for good); a key without asset.update or asset.delete is refused by
// Immich and told so.
func TestFavouriteAndTrash(t *testing.T) {
	im := standin.New(standin.Options{Count: 20})
	srv := httptest.NewServer(im)
	defer srv.Close()
	ctx := context.Background()
	c := NewClient(srv.URL, standin.Key, true, nil)
	ids := im.IDs()
	first, second := ids[0], ids[1]
	for _, on := range []bool{true, false, true} {
		if err := c.SetFavourite(ctx, first, on); err != nil {
			t.Fatal(err)
		}
		if a, _ := im.Asset(first); a.Fav != on {
			t.Fatalf("favourite %v: %v", on, a.Fav)
		}
	}
	if err := c.Trash(ctx, []string{first, second}); err != nil {
		t.Fatal(err)
	}
	if left := im.IDs(); slices.Contains(left, first) || slices.Contains(left, second) || len(left) != len(ids)-2 {
		t.Fatalf("after Delete: %d of %d", len(left), len(ids))
	}
	if a, ok := im.Asset(first); !ok || !a.Trashed {
		t.Fatal("deleted for good, not moved to the trash")
	}
	p, err := c.Smart(ctx, "beach", 1)
	if err != nil || slices.Contains(p.Items.IDs, first) || slices.Contains(p.Items.IDs, second) {
		t.Fatalf("a trashed picture found: %v", err)
	}
	// A key that may only read.
	ro := standin.New(standin.Options{Count: 5, Permissions: Required})
	srv2 := httptest.NewServer(ro)
	defer srv2.Close()
	c2 := NewClient(srv2.URL, standin.Key, true, nil)
	id := ro.IDs()[0]
	for _, err := range []error{c2.SetFavourite(ctx, id, true), c2.Trash(ctx, []string{id})} {
		if f, ok := fault.As(Public(err)); !ok || f.Code != "immich_permission" {
			t.Fatalf("a read-only key: %v", err)
		}
	}
	if a, _ := ro.Asset(id); a.Fav || a.Trashed {
		t.Fatal("a read-only key changed Immich")
	}
}

// Pictures in Immich's locked folder never reach a picker: not in the
// timeline, not in an album that holds one, not in smart search. Each
// read names the timeline's visibility itself; the stand-in answers a
// read that names none with the locked pictures too.
func TestLockedFolderLeftOut(t *testing.T) {
	im := standin.New(standin.Options{Count: 40})
	srv := httptest.NewServer(im)
	defer srv.Close()
	ctx := context.Background()
	c := NewClient(srv.URL, standin.Key, true, nil)
	locked := im.Locked()
	if len(locked) != 2 {
		t.Fatalf("the stand-in's locked folder: %v", locked)
	}
	isLocked := func(id string) bool { return slices.Contains(locked, id) }
	// Every month of the timeline and of every album.
	albums, err := c.Albums(ctx)
	if err != nil {
		t.Fatal(err)
	}
	inAlbums := 0
	for _, f := range append([]Filter{{}}, func() (fs []Filter) {
		for _, a := range albums {
			fs = append(fs, Filter{Album: a.ID})
		}
		return
	}()...) {
		ms, err := c.Months(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ms {
			items, err := c.MonthItems(ctx, f, m.Bucket)
			if err != nil || len(items.IDs) != m.Count {
				t.Fatalf("%v %s: %d of %d, %v", f, m.Bucket, len(items.IDs), m.Count, err)
			}
			for _, id := range items.IDs {
				if isLocked(id) {
					t.Fatalf("%v %s: a locked picture %s", f, m.Bucket, id)
				}
			}
			if f.Album != "" {
				inAlbums += m.Count
			}
		}
	}
	if inAlbums == 0 {
		t.Fatal("no album pictures read")
	}
	// Smart search, every page; "beach" finds both locked pictures when
	// no visibility is named.
	found := 0
	for page := 1; page > 0; {
		p, err := c.Smart(ctx, "beach", page)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range p.Items.IDs {
			if isLocked(id) {
				t.Fatalf("search: a locked picture %s", id)
			}
		}
		found += len(p.Items.IDs)
		page = p.Next
	}
	if found == 0 {
		t.Fatal("search found nothing")
	}
	// The stand-in does hand them out to a read that does not ask.
	var all struct {
		Assets struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		} `json:"assets"`
	}
	if err := c.send(ctx, http.MethodPost, "/api/search/smart", map[string]any{"query": "beach", "size": 1000}, &all); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, x := range all.Assets.Items {
		if isLocked(x.ID) {
			n++
		}
	}
	if n != len(locked) {
		t.Fatalf("the stand-in hid %d locked pictures itself", len(locked)-n)
	}
}

// The disk cache keeps pictures within its size, least recently used
// first out, and finds them again after a restart.
func TestCache(t *testing.T) {
	dir := t.TempDir()
	c, err := NewCache(dir, 8000)
	if err != nil {
		t.Fatal(err)
	}
	pic := bytes.Repeat([]byte{7}, 900)
	for i := range 12 {
		c.Put(cacheKey(1, "a", "thumbnail", string(rune('a'+i))), "image/jpeg", pic)
	}
	if c.Size() > 8000 {
		t.Fatalf("cache holds %d", c.Size())
	}
	if _, _, ok := c.Get(cacheKey(1, "a", "thumbnail", "a")); ok {
		t.Fatal("the oldest is still there")
	}
	data, mime, ok := c.Get(cacheKey(1, "a", "thumbnail", "l"))
	if !ok || mime != "image/jpeg" || !bytes.Equal(data, pic) {
		t.Fatal("the newest is gone")
	}
	// Too big for the cache: not kept.
	c.Put(cacheKey(1, "b", "preview", "x"), "image/jpeg", make([]byte, 2000))
	if _, _, ok := c.Get(cacheKey(1, "b", "preview", "x")); ok {
		t.Fatal("a picture over an eighth of the cache was kept")
	}
	again, err := NewCache(dir, 8000)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := again.Get(cacheKey(1, "a", "thumbnail", "l")); !ok || again.Size() != c.Size() {
		t.Fatalf("after a restart: %d vs %d", again.Size(), c.Size())
	}
	// Another person's key is another entry.
	if cacheKey(1, "a", "thumbnail", "l") == cacheKey(2, "a", "thumbnail", "l") {
		t.Fatal("keys shared between people")
	}
}

func sha1Of(b []byte) []byte {
	h := sha1.Sum(b)
	return h[:]
}
