package photos

import (
	"context"
	"image"
	"image/color"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/photos/meta"
	"hearth/internal/testenv"
)

// ShapeOf and the database's photo_shape are one formula.
func TestShapeMatchesDatabase(t *testing.T) {
	pool := testenv.Postgres(t)
	for _, wh := range [][2]int{{1, 1}, {4032, 3024}, {3024, 4032}, {16, 9}, {1, 8}, {8, 1}, {100, 1}, {1, 100}, {0, 5}, {7, 3}} {
		var db int
		if err := pool.QueryRow(context.Background(), "SELECT photo_shape($1, $2)", wh[0], wh[1]).Scan(&db); err != nil {
			t.Fatal(err)
		}
		if got := ShapeOf(wh[0], wh[1]); got != db {
			t.Errorf("%v: Go %d, database %d", wh, got, db)
		}
	}
	if ShapeOf(1, 1) != 128 || ShapeOf(0, 0) != 128 || ShapeOf(8, 1) != 255 || ShapeOf(1, 8) != 0 {
		t.Fatal("anchors")
	}
}

func TestThumbhash(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 300, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 300; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 255 / 300), 80, uint8(255 - y), 255})
		}
	}
	h := Thumbhash(img)
	if len(h) < 20 || len(h) > 30 {
		t.Fatalf("%d bytes", len(h))
	}
	// Landscape bit, no alpha bit.
	if h[4]&0x80 == 0 || h[2]&0x80 != 0 {
		t.Fatalf("header %x", h[:5])
	}
	// The web's decoder test (layout.test.ts) reads these same bytes.
	want := []byte{94, 86, 10, 85, 154, 128, 135, 135, 141, 136, 136, 135, 136, 136, 135, 135, 131, 128, 8, 136, 120}
	if string(h) != string(want) {
		t.Fatalf("hash %v, want %v", h, want)
	}
}

func TestDecideDates(t *testing.T) {
	mtime := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	e := store.FsEntry{Mime: "image/jpeg", Mtime: mtime}
	taken := time.Date(2024, 6, 1, 23, 50, 0, 0, time.UTC)
	// A photo at 23:50 local, +02:00: the day stays the 1st where it was
	// taken; the instant is 21:50 UTC.
	p := decide(meta.Info{Taken: taken, HasTaken: true, Offset: 120, HasOffset: true}, e)
	if !p.takenLocal.Equal(taken) || !p.takenAt.Equal(taken.Add(-2*time.Hour)) || *p.offset != 120 || p.source != "exif" {
		t.Fatalf("%+v", p)
	}
	// No zone: the camera's clock for both.
	p = decide(meta.Info{Taken: taken, HasTaken: true}, e)
	if !p.takenAt.Equal(taken) || p.offset != nil {
		t.Fatalf("%+v", p)
	}
	// Nothing said: the file's time, marked.
	p = decide(meta.Info{}, e)
	if !p.takenAt.Equal(mtime) || p.source != "file" {
		t.Fatalf("%+v", p)
	}
	// A video's UTC instant.
	p = decide(meta.Info{Taken: taken, HasTaken: true, Instant: true, Video: true}, store.FsEntry{Mime: "video/mp4", Mtime: mtime})
	if p.kind != "video" || p.source != "video" || !p.takenAt.Equal(taken) {
		t.Fatalf("%+v", p)
	}
}

func TestTierBoxes(t *testing.T) {
	for _, c := range []struct {
		t      Tier
		w, h   int
		bw, bh int
	}{
		{tierGrid, 4032, 3024, 480, 360}, {tierGrid, 3024, 4032, 360, 480}, {tierGrid, 12000, 1000, 4096, 360},
		{tierGrid, 0, 0, 360, 360}, {tierPreview, 4032, 3024, 1600, 1600},
	} {
		if w, h := box(c.t, c.w, c.h); w != c.bw || h != c.bh {
			t.Errorf("%s %dx%d: %dx%d", c.t, c.w, c.h, w, h)
		}
	}
}
