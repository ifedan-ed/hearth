package immichlive

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"hearth/internal/immichlive/standin"
)

// large is a client on a large library of n pictures.
func large(t *testing.T, n int) (*standin.Server, *Client) {
	t.Helper()
	im := standin.New(standin.Options{Large: true, Count: n})
	srv := httptest.NewServer(im)
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, standin.Key, true, nil)
	c.me = standin.Owner
	return im, c
}

// Every view Photos reads: its months hold what they say, only pictures
// of the timeline (never a locked, archived or hidden one, all of which
// the stand-in would hand to a read that did not name the visibility),
// and someone else's pictures are marked.
func TestViews(t *testing.T) {
	im, c := large(t, 3000)
	ctx := t.Context()
	albums, err := c.Albums(ctx)
	if err != nil || len(albums) != 5 {
		t.Fatalf("albums: %v %v", albums, err)
	}
	ola := albums[4]
	if ola.By != "Ola Other" || albums[0].By != "" || ola.Version == "" {
		t.Fatalf("whose albums: %+v", albums)
	}
	people, err := c.People(ctx, 1)
	if err != nil || len(people.People) != 4 || people.Next != 0 {
		t.Fatalf("people (a hidden one left out): %+v %v", people, err)
	}
	if p, err := c.PersonOf(ctx, people.People[1].ID); err != nil || p.Name != "Bola" {
		t.Fatalf("a person: %+v %v", p, err)
	}
	for name, v := range map[string]struct {
		f    Filter
		is   func(standin.Asset) bool
		want int // 0: some
	}{
		"timeline":   {Filter{}, func(a standin.Asset) bool { return !a.AlbumOnly }, 3000},
		"favourites": {Filter{Favourites: true}, func(a standin.Asset) bool { return a.Fav && a.Owner == standin.Owner }, 0},
		"person":     {Filter{Person: people.People[0].ID}, func(a standin.Asset) bool { return slices.Contains(a.People, 0) }, 0},
		"shared":     {Filter{Album: ola.ID}, func(a standin.Asset) bool { return a.Owner == standin.Partner }, 60},
	} {
		o, err := c.Open(ctx, v.f)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		n, others := 0, 0
		for i, m := range o.Months {
			items, err := c.MonthItems(ctx, v.f, m.Bucket)
			if err != nil || len(items.IDs) != m.Count || m.Count == 0 {
				t.Fatalf("%s %s: %d of %d, %v", name, m.Bucket, len(items.IDs), m.Count, err)
			}
			if i < len(o.First) && !slices.Equal(o.First[i].IDs, items.IDs) {
				t.Fatalf("%s: the opening's month %d differs", name, i)
			}
			for j, id := range items.IDs {
				a, _ := im.Asset(id)
				if (a.Visibility != "" && a.Visibility != "timeline") || !v.is(a) {
					t.Fatalf("%s: got %+v", name, a)
				}
				if (items.Flags[j]&FlagOthers != 0) != (a.Owner == standin.Partner) {
					t.Fatalf("%s: whose picture: %+v flags %d", name, a, items.Flags[j])
				}
				if items.Taken[j] != a.Taken.Unix() {
					t.Fatalf("%s: taken %d, not %v", name, items.Taken[j], a.Taken)
				}
				if a.Owner == standin.Partner {
					others++
				}
			}
			n += m.Count
		}
		if n == 0 || (v.want > 0 && n != v.want) || len(o.First) == 0 {
			t.Fatalf("%s: %d pictures, %d months in the opening", name, n, len(o.First))
		}
		if (name == "timeline" || name == "shared") != (others > 0) {
			t.Fatalf("%s: %d of someone else's", name, others)
		}
	}
}

// Search by words: in each field, page by page, newest first; what is not
// in the timeline is never found. The ways follow what the server has on.
func TestWords(t *testing.T) {
	im, c := large(t, 30_000)
	ctx := t.Context()
	if w, err := c.Ways(ctx); err != nil || !w.Meaning || !w.Text {
		t.Fatalf("ways: %+v %v", w, err)
	}
	for by, q := range map[string]string{"description": "birthday", "text": "platform 9", "name": "img_0299"} {
		seen := map[string]bool{}
		var last int64
		for page := 1; page > 0; {
			p, err := c.Words(ctx, by, q, page)
			if err != nil {
				t.Fatal(err)
			}
			for i, id := range p.Items.IDs {
				if a, _ := im.Asset(id); seen[id] || a.Visibility != "" {
					t.Fatalf("%s: %+v again or not of the timeline", by, a)
				}
				if last != 0 && p.Items.Taken[i] > last {
					t.Fatalf("%s: not newest first", by)
				}
				last, seen[id] = p.Items.Taken[i], true
			}
			page = p.Next
		}
		if len(seen) < 50 {
			t.Fatalf("%s: %d found", by, len(seen))
		}
	}
	if _, err := c.Words(ctx, "originalPath", "x", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a field not offered: %v", err)
	}
	off := httptest.NewServer(standin.New(standin.Options{NoSmart: true}))
	defer off.Close()
	if w, err := NewClient(off.URL, standin.Key, true, nil).Ways(ctx); err != nil || w.Meaning || w.Text {
		t.Fatalf("ways with machine learning off: %+v %v", w, err)
	}
}

// One picture's details; a locked, archived, hidden or deleted one is not
// found though its id is right.
func TestDetails(t *testing.T) {
	im, c := large(t, 200)
	ctx := t.Context()
	ids := im.IDs()
	var plain, partner, stacked string
	for _, id := range ids {
		switch a, _ := im.Asset(id); {
		case a.AlbumOnly || a.Video:
		case a.Owner == standin.Partner:
			partner = id
		case a.Stack > 0:
			stacked = id
		default:
			plain = id
		}
	}
	a, _ := im.Asset(plain)
	d, err := c.DetailsOf(ctx, plain)
	if err != nil || d.Name != a.Name || d.Width != a.W || d.Place != a.City+", "+a.Country || d.CameraModel != "X-T5" || !d.Mine || d.Stack != 0 {
		t.Fatalf("details: %+v %v", d, err)
	}
	if d.Offset == nil || *d.Offset != 60 || d.TakenLocal != a.Taken.Format("2006-01-02T15:04:05") || d.Exif["exposure"] != "1/250" {
		t.Fatalf("when and how: %+v", d)
	}
	if d, err := c.DetailsOf(ctx, partner); err != nil || d.Mine {
		t.Fatalf("a partner's: %+v %v", d, err)
	}
	if d, err := c.DetailsOf(ctx, stacked); err != nil || d.Stack != 4 {
		t.Fatalf("a stack: %+v %v", d, err)
	}
	if err := c.Trash(ctx, []string{plain}); err != nil {
		t.Fatal(err)
	}
	for _, id := range append(im.Kept(), plain) {
		if d, err := c.DetailsOf(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("shown: %+v %v", d, err)
		}
	}
}

// A video whole and in part; a range past the end is not found, as Immich
// has it.
func TestVideo(t *testing.T) {
	im, c := large(t, 60)
	ctx := t.Context()
	i := slices.IndexFunc(im.IDs(), func(id string) bool { a, _ := im.Asset(id); return a.Video })
	id := im.IDs()[i]
	read := func(rng string) (*http.Response, []byte) {
		t.Helper()
		res, err := c.Video(ctx, id, rng, "")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res, b
	}
	res, all := read("")
	if res.StatusCode != 200 || res.ContentLength != int64(len(all)) || len(all) < 10_000 {
		t.Fatalf("whole: %d, %d bytes", res.StatusCode, len(all))
	}
	res, part := read("bytes=1000-1999")
	if res.StatusCode != 206 || !slices.Equal(part, all[1000:2000]) || res.Header.Get("Content-Range") == "" {
		t.Fatalf("a range: %d, %d bytes", res.StatusCode, len(part))
	}
	if _, err := c.Video(ctx, id, "bytes=99999999-", ""); !IsStatus(err, http.StatusNotFound) {
		t.Fatalf("past the end: %v", err)
	}
	// Leaving stops the read.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Video(gone, id, "", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("a reader gone: %v", err)
	}
}
