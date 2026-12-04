package immichlive

import (
	"bytes"
	"context"
	"crypto/sha1"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hearth/internal/immichlive/standin"
)

// The policy lets through the operations Hearth uses and nothing else:
// no change and no delete ever reaches Immich, whatever code asks.
func TestPolicy(t *testing.T) {
	id := "0000000a-0000-4000-8000-00000000000a"
	for _, ok := range []string{"GET /api/server/version", "GET /api/timeline/bucket", "GET /api/assets/" + id + "/thumbnail",
		"GET /api/assets/" + id + "/original", "GET /api/albums/" + id, "POST /api/search/smart", "POST /api/search/metadata", "POST /api/assets"} {
		m, p, _ := strings.Cut(ok, " ")
		if !allowed(m, p) {
			t.Errorf("%s refused", ok)
		}
	}
	for _, no := range []string{"DELETE /api/assets", "PUT /api/assets/" + id, "PUT /api/assets", "POST /api/stacks", "DELETE /api/albums/" + id,
		"GET /api/assets/../users", "GET /api/assets/" + id + "/thumbnail/x", "GET /api/admin/users", "POST /api/api-keys", "GET /api/albums/not-an-id"} {
		m, p, _ := strings.Cut(no, " ")
		if allowed(m, p) {
			t.Errorf("%s allowed", no)
		}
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
