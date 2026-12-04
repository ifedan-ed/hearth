package httpapi_test

// Photos' speed budgets (docs/photos.md 10.5), held in the Go suite:
//
//   - the spine of a 100,000-photo timeline: under 40 ms on the server
//     and under 150 KB compressed;
//   - a window of 500: under 15 ms and under 30 KB compressed.
//
// Times are the median of a series of requests through the whole API on
// localhost (JSON included), each spine computed afresh (its cache
// emptied first). A shared CI box under load must not make this flaky,
// and a real regression must not pass: a series over budget is measured
// once more and the better median kept (load slows one series, a slower
// query slows both). Sizes do not depend on load at all. The times are
// held only without the race detector (raceOn), which slows every
// request several times over; CI measures them in a run without it.
//
// PHOTOS_SPEED=1 also measures the costs docs/performance.md records:
// the database per 100,000 photos, and the pipeline's throughput and tier
// sizes on camera-sized pictures.

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/files"
	"hearth/internal/photos/meta/metatest"
	"hearth/internal/photos/photogen"
)

const (
	spineBudget      = 40 * time.Millisecond
	spineBytesBudget = 150 << 10
	windowBudget     = 15 * time.Millisecond
	windowBytes      = 30 << 10
)

func gzipped(b []byte) int {
	var buf bytes.Buffer
	w, _ := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
	_, _ = w.Write(b)
	_ = w.Close()
	return buf.Len()
}

// median runs fn n times and gives the median duration.
func median(n int, fn func() time.Duration) time.Duration {
	ds := make([]time.Duration, n)
	for i := range ds {
		ds[i] = fn()
	}
	slices.Sort(ds)
	return ds[n/2]
}

// within measures twice at most: a series over budget gets one more.
func within(budget time.Duration, n int, fn func() time.Duration) (time.Duration, bool) {
	m := median(n, fn)
	if m <= budget {
		return m, true
	}
	m2 := median(n, fn)
	return min(m, m2), min(m, m2) <= budget
}

func TestPhotosTimelineBudgets(t *testing.T) {
	if testing.Short() {
		t.Skip("generates 100,000 photos")
	}
	e := photosEnv(t)
	e.user("bench", false, "user")
	c := e.client()
	must(t, c.signin("bench", pw), 200)
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Photos"}), 201)
	ctx := context.Background()
	start := time.Now()
	if _, err := photogen.GenerateLibrary(ctx, e.app.Pool, photogen.PhotoLibrary{UserID: e.idOf("bench"), Count: 100_000, Seed: 7}); err != nil {
		t.Fatal(err)
	}
	t.Logf("100,000 photos generated in %v", time.Since(start).Round(time.Millisecond))
	first := must(t, c.do("GET", "/api/v1/photos/timeline", nil), 200)
	if n := first.body["count"].(float64); n != 100_000 {
		t.Fatalf("spine has %v photos", n)
	}
	version := int64(first.body["version"].(float64))

	// Opening Photos on an instance that has not seen this library: the
	// prepared spine is read (one row), nothing cached in memory.
	spine, ok := within(spineBudget, 9, func() time.Duration {
		e.app.Photos.Forget(e.idOf("bench"))
		s := time.Now()
		must(t, c.do("GET", "/api/v1/photos/timeline", nil), 200)
		return time.Since(s)
	})
	// After a change: the spine is made again from the index (an
	// index-only scan of a hundred thousand rows). Reported; the budget is
	// the read above, as the plan puts it.
	rebuild := median(5, func() time.Duration {
		if _, err := e.app.Pool.Exec(ctx, "UPDATE photo_libraries SET version = version + 1 WHERE user_id = $1", e.idOf("bench")); err != nil {
			t.Fatal(err)
		}
		s := time.Now()
		r := must(t, c.do("GET", "/api/v1/photos/timeline", nil), 200)
		version = int64(r.body["version"].(float64))
		return time.Since(s)
	})
	t.Logf("spine made again after a change: %v median", rebuild)
	size := gzipped(first.raw)
	t.Logf("spine of 100,000: %v median (budget %v), %d KB raw, %d KB compressed (budget %d KB)", spine, spineBudget, len(first.raw)>>10, size>>10, spineBytesBudget>>10)
	if !ok && !raceOn {
		t.Errorf("spine over budget: %v", spine)
	}
	if size > spineBytesBudget {
		t.Errorf("spine %d KB compressed, over budget", size>>10)
	}
	must(t, c.do("GET", "/api/v1/photos/timeline", nil), 200) // cached again for the windows
	// The window's budget is the server's own work (the plan's
	// BenchmarkTimelineWindow); the whole request, with the sign-in
	// check and JSON, is reported beside it.
	var raw []byte
	at := []int{0, 50_000, 99_500}
	i := 0
	u := files.User{ID: e.idOf("bench"), Username: "bench"}
	win, ok := within(windowBudget, 15, func() time.Duration {
		s := time.Now()
		if _, err := e.app.Photos.WindowOf(ctx, u, "", "", at[i%3], 500, version); err != nil {
			t.Fatal(err)
		}
		i++
		return time.Since(s)
	})
	api := median(15, func() time.Duration {
		s := time.Now()
		r := must(t, c.do("GET", fmt.Sprintf("/api/v1/photos/timeline/window?from=%d&count=500&v=%d", at[i%3], version), nil), 200)
		raw = r.raw
		i++
		return time.Since(s)
	})
	wsize := gzipped(raw)
	t.Logf("window of 500: %v median on the server (budget %v), %v through the API, %d KB compressed (budget %d KB)", win, windowBudget, api, wsize>>10, windowBytes>>10)
	if !ok && !raceOn {
		t.Errorf("window over budget: %v", win)
	}
	if wsize > windowBytes {
		t.Errorf("window %d KB compressed, over budget", wsize>>10)
	}

	if os.Getenv("PHOTOS_SPEED") == "1" {
		var bytes int64
		for _, tbl := range []string{"photo_assets", "photo_items", "photo_stages"} {
			var n int64
			_ = e.app.Pool.QueryRow(ctx, "SELECT pg_total_relation_size($1)", tbl).Scan(&n)
			t.Logf("%s: %d MB", tbl, n>>20)
			bytes += n
		}
		t.Logf("Photos' tables for 100,000 photos: %d MB (fs_entries' own rows are Files')", bytes>>20)
	}
}

// TestPhotosPipelineSpeed measures the pipeline on camera-sized pictures:
// how long meta and the grid picture take each, and the tiers' sizes.
func TestPhotosPipelineSpeed(t *testing.T) {
	if os.Getenv("PHOTOS_SPEED") != "1" {
		t.Skip("PHOTOS_SPEED=1 runs the measurement")
	}
	e := photosEnv(t)
	e.user("speed", false, "user")
	c := e.client()
	must(t, c.signin("speed", pw), 200)
	// The files first, with Photos not yet opened (nothing indexes them),
	// then Photos opened: the scan, metadata, grid pictures and previews
	// are timed alone.
	const n = 40
	var orig int
	for i := 0; i < n; i++ {
		b := metatest.Photo{W: 4032, H: 3024, Seed: uint64(i), Noise: true, Quality: 90, Taken: june.Add(-time.Duration(i) * time.Hour), Offset: "+01:00"}.JPEG()
		orig += len(b)
		must(t, c.putBytes(fmt.Sprintf("/Photos/s%02d.jpg", i), b), 200)
	}
	ctx := context.Background()
	start := time.Now()
	spineOf(t, c, "")
	left := func(stage string) int {
		var k int
		_ = e.app.Pool.QueryRow(ctx, "SELECT count(*) FROM photo_stages WHERE stage = $1 AND state = 'done'", stage).Scan(&k)
		return n - k
	}
	var gridAt time.Duration
	for deadline := time.Now().Add(5 * time.Minute); left("preview") > 0; time.Sleep(50 * time.Millisecond) {
		if gridAt == 0 && left("thumb") == 0 {
			gridAt = time.Since(start)
		}
		if time.Now().After(deadline) {
			t.Fatalf("not done: %d grids, %d previews left", left("thumb"), left("preview"))
		}
	}
	all := time.Since(start)
	w := window(t, c, spineOf(t, c, "").body["version"].(float64))
	var gs, ps int
	for _, id := range ids(w) {
		_, g := c.raw("GET", fmt.Sprintf("/api/v1/photos/%d/tier/grid", id), nil, nil)
		_, p := c.raw("GET", fmt.Sprintf("/api/v1/photos/%d/tier/preview", id), nil, nil)
		gs, ps = gs+len(g), ps+len(p)
	}
	t.Logf("%d photos of 12 MP (%d KB each), two lanes: read and grid pictures for all in %v (%v a photo); previews too in %v (%v a photo)",
		n, orig/n>>10, gridAt.Round(time.Millisecond), (gridAt / n).Round(time.Millisecond), all.Round(time.Millisecond), (all / n).Round(time.Millisecond))
	t.Logf("tiers: grid %d KB, preview %d KB on average", gs/n>>10, ps/n>>10)
}

// TestPhotosUploadSpeed measures what an upload costs with the person's
// timeline on: the PUT's own time (the job runner is not running, so only
// the work done in the request is in it), for camera-sized JPEGs and
// HEICs. Maintainer, 2026-12-04: reading the date and size when a picture is
// written must not slow uploads; docs/performance.md has the figures
// before and after.
func TestPhotosUploadSpeed(t *testing.T) {
	if os.Getenv("PHOTOS_SPEED") != "1" {
		t.Skip("PHOTOS_SPEED=1 runs the measurement")
	}
	e := newEnv(t, func(c *config.Config) {
		c.Photos = config.Photos{Enabled: true, RateDay: 1000, RateNight: 1000}
	})
	e.user("up", false, "user")
	c := e.client()
	must(t, c.signin("up", pw), 200)
	spineOf(t, c, "") // the timeline is on: its source covers the home
	c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Up"})
	const n = 30
	bodies := make([][]byte, n)
	var size int
	for i := range bodies {
		p := metatest.Photo{W: 4032, H: 3024, Seed: uint64(i), Noise: true, Quality: 90, Taken: june.Add(-time.Duration(i) * time.Hour), Offset: "+01:00"}
		if i%3 == 2 {
			bodies[i] = p.HEIC(0)
		} else {
			bodies[i] = p.JPEG()
		}
		size += len(bodies[i])
	}
	put := func(i int, round int) time.Duration {
		ext := ".jpg"
		if i%3 == 2 {
			ext = ".heic"
		}
		start := time.Now()
		res, _ := c.raw("PUT", fmt.Sprintf("/api/v1/files/content?path=%%2FUp%%2Fr%d-%02d%s", round, i, ext), bytes.NewReader(bodies[i]), nil)
		d := time.Since(start)
		if res.StatusCode != 200 {
			t.Fatalf("upload: %d", res.StatusCode)
		}
		return d
	}
	for i := 0; i < 5; i++ {
		put(i, 9) // warm up
	}
	var all []time.Duration
	for round := 0; round < 3; round++ {
		for i := range bodies {
			all = append(all, put(i, round))
		}
	}
	slices.Sort(all)
	t.Logf("upload of a %d KB picture (JPEG and HEIC, 12 MP), timeline on: median %v, 90th %v (%d uploads)",
		size/n>>10, all[len(all)/2].Round(10*time.Microsecond), all[len(all)*9/10].Round(10*time.Microsecond), len(all))
}
