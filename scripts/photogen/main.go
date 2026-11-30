// Command photogen fills a throwaway test database with a made-up photo
// library (internal/photos/photogen) for the browser's scroll test
// (web/e2e/photos-bench.spec.ts, through scripts/e2e-server.sh with
// E2E_PHOTOS_COUNT). Like resetdb it refuses anything but a local test
// database.
//
//	photogen POSTGRES_URL USERNAME COUNT STORAGE_DIR
//
// It also writes sample files for the browser tests to upload, all made
// up (metatest): photos over several days and zones, a portrait, a
// panorama, a Live Photo pair, a RAW with its JPEG, and a short real
// video when ffmpeg is there.
//
//	photogen samples DIR COUNT
package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"os/exec"
	"path/filepath"
	"time"

	"hearth/internal/db"
	"hearth/internal/photos/meta/metatest"
	"hearth/internal/photos/photogen"
)

func main() {
	if len(os.Args) == 4 && os.Args[1] == "samples" {
		n, err := strconv.Atoi(os.Args[3])
		if err != nil || n < 1 {
			fail(fmt.Errorf("count: %q", os.Args[3]))
		}
		if err := samples(os.Args[2], n); err != nil {
			fail(err)
		}
		return
	}
	if len(os.Args) != 5 {
		fail(fmt.Errorf("usage: photogen POSTGRES_URL USERNAME COUNT STORAGE_DIR"))
	}
	u, err := url.Parse(os.Args[1])
	if err != nil {
		fail(err)
	}
	if h := u.Hostname(); h != "127.0.0.1" && h != "localhost" && h != "postgres" {
		fail(fmt.Errorf("refusing to fill %s: not a local test database", h))
	}
	n, err := strconv.Atoi(os.Args[3])
	if err != nil || n < 1 {
		fail(fmt.Errorf("count: %q", os.Args[3]))
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, os.Args[1], 4)
	if err != nil {
		fail(err)
	}
	var id int64
	if err := pool.QueryRow(ctx, "SELECT id FROM users WHERE username = $1", os.Args[2]).Scan(&id); err != nil {
		fail(fmt.Errorf("user %s: %w", os.Args[2], err))
	}
	start := time.Now()
	if _, err := photogen.GenerateLibrary(ctx, pool, photogen.PhotoLibrary{UserID: id, Count: n, Seed: 11, StorageDir: os.Args[4]}); err != nil {
		fail(err)
	}
	fmt.Fprintf(os.Stderr, "photogen: %d photos for %s in %v\n", n, os.Args[2], time.Since(start).Round(time.Millisecond))
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "photogen:", err)
	os.Exit(1)
}

// samples writes n photos (and the special cases) into dir.
func samples(dir string, n int) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	base := time.Date(2025, 8, 14, 9, 30, 0, 0, time.UTC)
	write := func(name string, b []byte) error { return os.WriteFile(filepath.Join(dir, name), b, 0o644) }
	for i := 0; i < n; i++ {
		w, h := 1200, 900
		switch i % 7 {
		case 2:
			w, h = 900, 1200
		case 5:
			w, h = 1600, 900
		}
		taken := base.Add(-time.Duration(i/4) * 24 * time.Hour).Add(-time.Duration(i%4) * 47 * time.Minute)
		p := metatest.Photo{W: w, H: h, Seed: uint64(i + 1), Taken: taken, Offset: "+01:00", Make: "Testcam", Model: "T1",
			Exposure: [2]uint32{1, 250}, FNumber: [2]uint32{28, 10}, ISO: 200}
		if err := write(fmt.Sprintf("IMG_%04d.JPG", i+1), p.JPEG()); err != nil {
			return err
		}
	}
	if err := write("PANO_0001.JPG", metatest.Photo{W: 2400, H: 500, Seed: 90, Taken: base.Add(2 * time.Hour), Offset: "+01:00"}.JPEG()); err != nil {
		return err
	}
	live := "6F1C2B3A-1111-4222-8333-444455556666"
	if err := write("LIVE_0001.JPG", metatest.Photo{W: 1200, H: 900, Seed: 91, Taken: base.Add(3 * time.Hour), Offset: "+01:00", LiveID: live, Make: "Apple"}.JPEG()); err != nil {
		return err
	}
	if err := write("LIVE_0001.MOV", metatest.Movie{W: 1200, H: 900, Duration: 2 * time.Second, CreationDate: base.Add(3*time.Hour).Format("2006-01-02T15:04:05") + "+0000", LiveID: live}.MOV()); err != nil {
		return err
	}
	shot := metatest.Photo{W: 1200, H: 800, Seed: 92, Taken: base.Add(4 * time.Hour), Offset: "+01:00", Make: "Nikon"}
	if err := write("DSC_0001.JPG", shot.JPEG()); err != nil {
		return err
	}
	if err := write("DSC_0001.NEF", shot.RAW()); err != nil {
		return err
	}
	if ff, err := exec.LookPath("ffmpeg"); err == nil {
		out := filepath.Join(dir, "VID_0001.MP4")
		cmd := exec.Command(ff, "-loglevel", "error", "-y", "-f", "lavfi", "-i", "testsrc=duration=3:size=640x360:rate=24", "-pix_fmt", "yuv420p",
			"-metadata", "creation_time="+base.Add(5*time.Hour).Format(time.RFC3339), out)
		if b, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("ffmpeg: %v %s", err, b)
		}
	}
	return nil
}
