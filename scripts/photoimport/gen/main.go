// Command gen writes the made-up photo library the Immich importer's test
// (scripts/test-photoimport.sh) uploads into a throwaway Immich: nothing
// in it is anyone's real photo. It writes into DIR:
//
//   - COUNT small pictures (160x120) over seven years, in several time
//     zones (and some with none), a third with GPS, with camera names
//     reused within a month as cameras do (IMG_0001 twice in one month,
//     different pictures), so the importer's clash rule is exercised;
//
//   - three large pictures (12 megapixels, noisy: several MB each);
//
//   - videos made by ffmpeg: a short one and a large one (over the
//     importer's 64 MiB ranged piece, so a large file is read in parts);
//
//   - a Live Photo: a still with Apple's content identifier and its
//     video carrying the same identifier;
//
//   - a RAW with its JPEG (one stem);
//
//   - manifest.json: every file with what it says of itself (time with
//     its zone, place), for the seed and the comparison.
//
//     go run ./scripts/photoimport/gen DIR COUNT
//
// Test-only: nothing in the server imports it.
package main

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"hearth/internal/photos/meta/metatest"
)

// File is one written file as the manifest lists it.
type File struct {
	Name string `json:"name"`
	// Group is what the seed does with it: small, large, video, live-still,
	// live-video, raw, raw-jpeg.
	Group string `json:"group"`
	// Taken is the camera's wall-clock time ("2024-06-01T18:30:12"),
	// Offset its zone ("+02:00", "" when the file has none).
	Taken  string   `json:"taken,omitempty"`
	Offset string   `json:"offset,omitempty"`
	Lat    *float64 `json:"lat,omitempty"`
	Lon    *float64 `json:"lon,omitempty"`
	LiveID string   `json:"liveId,omitempty"`
	// UploadAs is the name it is uploaded under when that differs (a
	// reused camera name).
	UploadAs string `json:"uploadAs,omitempty"`
}

func main() {
	if len(os.Args) != 3 {
		fail(fmt.Errorf("usage: gen DIR COUNT"))
	}
	n, err := strconv.Atoi(os.Args[2])
	if err != nil || n < 10 {
		fail(fmt.Errorf("count: %q (at least 10)", os.Args[2]))
	}
	files, err := write(os.Args[1], n)
	if err != nil {
		fail(err)
	}
	b, _ := json.MarshalIndent(files, "", " ")
	if err := os.WriteFile(filepath.Join(os.Args[1], "manifest.json"), b, 0o644); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "gen:", err)
	os.Exit(1)
}

// zones the small pictures are taken in ("" writes no zone).
var zones = []string{"+01:00", "-05:00", "+05:30", "+00:00", "", "+09:00", "-03:30"}

func write(dir string, n int) ([]File, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	put := func(name string, b []byte) error { return os.WriteFile(filepath.Join(dir, name), b, 0o644) }
	rng := rand.New(rand.NewPCG(7, 11))
	var out []File
	start := time.Date(2019, 3, 1, 8, 0, 0, 0, time.UTC)
	span := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC).Sub(start)
	for i := 0; i < n; i++ {
		taken := start.Add(time.Duration(rng.Int64N(int64(span)))).Truncate(time.Second)
		f := File{Name: fmt.Sprintf("IMG_%04d.JPG", i+1), Group: "small", Offset: zones[i%len(zones)]}
		// Every 250th picture is uploaded under the name of the one before
		// it, a minute later in the same month: a camera counting from 1
		// again. A different picture (its own seed), so the importer must
		// give it the clash name.
		if i%250 == 249 {
			prev := out[len(out)-1]
			t, _ := time.Parse("2006-01-02T15:04:05", prev.Taken)
			taken, f.Offset, f.UploadAs = t.Add(time.Minute), prev.Offset, prev.Name
			f.Name = fmt.Sprintf("CLASH_%04d.JPG", i+1)
		}
		f.Taken = taken.Format("2006-01-02T15:04:05")
		p := metatest.Photo{W: 160, H: 120, Seed: uint64(i + 1), Quality: 80, Taken: taken, Offset: f.Offset, Make: "Testcam", Model: "T1",
			Exposure: [2]uint32{1, 125}, FNumber: [2]uint32{18, 10}, ISO: 100}
		if i%3 == 0 {
			lat, lon := -60+rng.Float64()*120, -170+rng.Float64()*340
			lat, lon = float64(int(lat*1e5))/1e5, float64(int(lon*1e5))/1e5
			p.GPS, p.Lat, p.Lon = true, lat, lon
			f.Lat, f.Lon = &lat, &lon
		}
		if err := put(f.Name, p.JPEG()); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	base := time.Date(2025, 8, 14, 9, 30, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		taken := base.Add(time.Duration(i) * time.Hour)
		f := File{Name: fmt.Sprintf("BIG_%04d.JPG", i+1), Group: "large", Taken: taken.Format("2006-01-02T15:04:05"), Offset: "+02:00"}
		p := metatest.Photo{W: 4000, H: 3000, Seed: uint64(900 + i), Quality: 95, Noise: true, Taken: taken, Offset: "+02:00", Make: "Testcam", Model: "Big"}
		if err := put(f.Name, p.JPEG()); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	live := "6F1C2B3A-1111-4222-8333-444455556666"
	lt := base.Add(5 * time.Hour)
	still := metatest.Photo{W: 1200, H: 900, Seed: 91, Taken: lt, Offset: "+01:00", LiveID: live, Make: "Apple", Model: "iPhone"}
	if err := put("LIVE_0001.JPG", still.JPEG()); err != nil {
		return nil, err
	}
	out = append(out, File{Name: "LIVE_0001.JPG", Group: "live-still", Taken: lt.Format("2006-01-02T15:04:05"), Offset: "+01:00", LiveID: live})
	if err := ffmpeg(filepath.Join(dir, "LIVE_0001.MOV"), 2, "640x480", lt.Add(-time.Hour), "-metadata", "com.apple.quicktime.content.identifier="+live,
		"-movflags", "use_metadata_tags"); err != nil {
		return nil, err
	}
	out = append(out, File{Name: "LIVE_0001.MOV", Group: "live-video", LiveID: live})
	shot := metatest.Photo{W: 1200, H: 800, Seed: 92, Taken: base.Add(6 * time.Hour), Offset: "+01:00", Make: "Nikon", Model: "D1"}
	if err := put("DSC_0001.JPG", shot.JPEG()); err != nil {
		return nil, err
	}
	if err := put("DSC_0001.NEF", shot.RAW()); err != nil {
		return nil, err
	}
	rt := shot.Taken.Format("2006-01-02T15:04:05")
	out = append(out, File{Name: "DSC_0001.JPG", Group: "raw-jpeg", Taken: rt, Offset: "+01:00"}, File{Name: "DSC_0001.NEF", Group: "raw", Taken: rt, Offset: "+01:00"})
	if err := ffmpeg(filepath.Join(dir, "VID_0001.MP4"), 3, "640x360", base.Add(7*time.Hour)); err != nil {
		return nil, err
	}
	out = append(out, File{Name: "VID_0001.MP4", Group: "video"})
	// The large video: noise does not compress, so about 90 MB, past one
	// 64 MiB piece of the ranged reader.
	if err := ffmpeg(filepath.Join(dir, "VID_0002.MP4"), 12, "1280x720", base.Add(8*time.Hour), "-vf", "noise=alls=100:allf=t", "-b:v", "60M",
		"-maxrate", "60M", "-bufsize", "60M"); err != nil {
		return nil, err
	}
	out = append(out, File{Name: "VID_0002.MP4", Group: "video"})
	return out, nil
}

// ffmpeg writes a test-pattern video of secs seconds and the given size,
// created at t (UTC), with extra arguments before the output.
func ffmpeg(out string, secs int, size string, t time.Time, extra ...string) error {
	args := []string{"-loglevel", "error", "-y", "-f", "lavfi", "-i", fmt.Sprintf("testsrc=duration=%d:size=%s:rate=24", secs, size),
		"-pix_fmt", "yuv420p", "-c:v", "libx264", "-preset", "ultrafast", "-threads", "2", "-metadata", "creation_time=" + t.Format(time.RFC3339)}
	args = append(append(args, extra...), out)
	if b, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg %s: %v %s", filepath.Base(out), err, b)
	}
	return nil
}
