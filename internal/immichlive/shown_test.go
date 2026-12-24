package immichlive

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"hearth/internal/immichlive/standin"
)

// A picture archived in Immich after a list gave it: its thumbnail opens
// for a quarter of an hour at most, its preview, original and video for a
// minute, also when Hearth's cache holds it; and Immich is asked once for
// each such time, not for each picture.
func TestShownByAddress(t *testing.T) {
	cache, err := NewCache(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		im := standin.New(standin.Options{Large: true, Count: 3000})
		s := New(Deps{Cache: cache})
		c := NewClient("http://immich.test", standin.Key, true, roundTrip(func(r *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			im.ServeHTTP(w, r)
			return w.Result(), nil
		}))
		ctx := t.Context()
		const user = 7
		s.mu.Lock()
		c.shownIDs = s.shownOf(user, "http://immich.test", standin.Owner)
		s.mu.Unlock()
		// connect stands for the connection being read again (connTTL).
		connect := func() {
			s.forget(user)
			_, entry := s.cached(user, true)
			if _, err := s.remember(entry, &Conn{Client: c, User: user, ImmichUser: standin.Owner, at: time.Now()}); err != nil {
				t.Fatal(err)
			}
		}
		connect()
		o, err := c.Open(ctx, Filter{})
		if err != nil {
			t.Fatal(err)
		}
		var photo, clip string
		var photos []string
		for _, id := range o.First[0].IDs {
			if a, _ := im.Asset(id); a.Video {
				clip = id
			} else if a.Owner == standin.Owner {
				photos = append(photos, id)
			}
		}
		if clip == "" || len(photos) < 3 {
			t.Fatal("the first month lacks a video or photos")
		}
		photo = photos[0]
		questions := func() (n int) {
			for _, r := range im.Requests() {
				if r == "GET /api/assets/"+photo || r == "GET /api/assets/"+clip {
					n++
				}
			}
			return n
		}
		opens := func(what string, want bool) {
			t.Helper()
			connect()
			var err error
			switch what {
			case "video":
				var res *http.Response
				if res, err = c.Video(ctx, clip, "bytes=0-9", ""); err == nil {
					res.Body.Close()
				}
			case "original":
				var res *http.Response
				if res, err = c.Original(ctx, photo); err == nil {
					res.Body.Close()
				}
			case "held":
				err = s.Holds(ctx, user, photo, "thumbnail")
			default:
				_, err = s.PictureOf(ctx, user, photo, what, "v")
			}
			if (err == nil) != want || (!want && !errors.Is(err, ErrNotFound)) {
				t.Fatalf("%s: %v, want it to open: %v", what, err, want)
			}
		}
		all := []string{"thumbnail", "held", "preview", "original", "video"}
		for _, w := range all {
			opens(w, true)
		}
		if n := questions(); n != 0 {
			t.Fatalf("Immich was asked %d times about pictures it had just listed", n)
		}
		im.Archive(photo)
		im.Archive(clip)
		time.Sleep(fullTime)
		opens("thumbnail", true)
		for _, w := range []string{"preview", "original", "video"} {
			opens(w, false)
		}
		// Found out, it is out everywhere.
		opens("thumbnail", false)

		// One no larger picture was asked for: the quarter of an hour.
		photo = photos[1]
		if _, err := c.Open(ctx, Filter{}); err != nil {
			t.Fatal(err)
		}
		opens("thumbnail", true)
		im.Archive(photo)
		time.Sleep(smallTime)
		opens("held", false)
		opens("thumbnail", false)

		// Trashed from here: at once.
		photo = photos[2]
		if _, err := c.Open(ctx, Filter{}); err != nil {
			t.Fatal(err)
		}
		opens("thumbnail", true)
		if err := c.Trash(ctx, []string{photo}); err != nil {
			t.Fatal(err)
		}
		for _, w := range all[:4] {
			opens(w, false)
		}
	})
}

// The memory is bounded for a person, and what no one used is let go.
func TestShownBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(Deps{})
		m := s.shownOf(1, "u", "a")
		for i := range 5 * maxShown {
			m.add(strconv.Itoa(i))
		}
		if n := len(m.young) + len(m.old); n > 2*maxShown || !m.has(strconv.Itoa(5*maxShown-1), time.Second) || m.has("0", time.Hour) {
			t.Fatalf("%d ids kept", n)
		}
		if s.shownOf(1, "u", "a") != m || s.shownOf(1, "u", "b") == m || s.shownOf(2, "u", "a") == m {
			t.Fatal("one memory for each person and account")
		}
		time.Sleep(smallTime + time.Second)
		s.shownOf(3, strings.Repeat("u", 3), "a")
		if len(s.shown) != 1 {
			t.Fatalf("%d memories kept", len(s.shown))
		}
	})
}
