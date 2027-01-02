package meta_test

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"hearth/internal/photos/meta"
	"hearth/internal/photos/meta/metatest"
)

func read(t *testing.T, b []byte) meta.Info {
	t.Helper()
	i, err := meta.Read(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	return i
}

var noon = time.Date(2024, 6, 1, 18, 30, 12, 0, time.UTC)

func TestJPEGDateWithZone(t *testing.T) {
	i := read(t, metatest.Photo{W: 64, H: 48, Taken: noon, Offset: "+02:00", Make: "Apple", Model: "iPhone 15",
		Exposure: [2]uint32{1, 120}, FNumber: [2]uint32{18, 10}, ISO: 64, LensModel: "back camera"}.JPEG())
	if !i.HasTaken || !i.Taken.Equal(noon) || !i.HasOffset || i.Offset != 120 {
		t.Fatalf("date %v %v offset %v %d", i.HasTaken, i.Taken, i.HasOffset, i.Offset)
	}
	if got := i.InstantUTC(); !got.Equal(noon.Add(-2 * time.Hour)) {
		t.Fatalf("instant %v", got)
	}
	if i.Width != 64 || i.Height != 48 || i.Make != "Apple" || i.Model != "iPhone 15" || i.Exposure != "1/120" || i.FNumber != 1.8 ||
		i.ISO != 64 || i.Lens != "back camera" {
		t.Fatalf("%+v", i)
	}
}

// A camera that writes no zone but has GPS: the zone is the difference
// between its clock and the GPS clock (UTC), to the quarter hour.
func TestZoneFromGPSClock(t *testing.T) {
	gps := noon.Add(-5*time.Hour - 30*time.Minute + 7*time.Second) // India, a few seconds of drift
	i := read(t, metatest.Photo{W: 32, H: 32, Taken: noon, GPS: true, Lat: 28.6139, Lon: -77.209, GPSTime: gps}.JPEG())
	if !i.HasOffset || i.Offset != 330 {
		t.Fatalf("offset %v %d", i.HasOffset, i.Offset)
	}
	if !i.HasGPS || math.Abs(i.Latitude-28.6139) > 1e-4 || math.Abs(i.Longitude+77.209) > 1e-4 {
		t.Fatalf("gps %v %v %v", i.HasGPS, i.Latitude, i.Longitude)
	}
}

func TestNoZoneNoGPS(t *testing.T) {
	i := read(t, metatest.Photo{W: 32, H: 32, Taken: noon}.JPEG())
	if !i.HasTaken || i.HasOffset || !i.InstantUTC().Equal(noon) {
		t.Fatalf("%+v", i)
	}
	i = read(t, metatest.Photo{W: 32, H: 32, NoEXIF: true}.JPEG())
	if i.HasTaken || i.Width != 32 {
		t.Fatalf("%+v", i)
	}
}

// 0,0 is "no fix", not a place in the sea.
func TestZeroGPSIsNone(t *testing.T) {
	if i := read(t, metatest.Photo{W: 8, H: 8, GPS: true}.JPEG()); i.HasGPS {
		t.Fatal("0,0 taken as a place")
	}
}

func TestOrientationSwapsShownSize(t *testing.T) {
	i := read(t, metatest.Photo{W: 60, H: 40, Orient: 6, Taken: noon}.JPEG())
	if i.Orientation != 6 || i.Width != 40 || i.Height != 60 {
		t.Fatalf("%+v", i)
	}
}

func TestLiveIDFromAppleMakerNote(t *testing.T) {
	id := "7A9C3E10-1B2D-4E5F-8A9B-0C1D2E3F4A5B"
	i := read(t, metatest.Photo{W: 16, H: 16, Taken: noon, LiveID: id, Make: "Apple"}.JPEG())
	if i.LiveID != id {
		t.Fatalf("live id %q", i.LiveID)
	}
}

func TestHEIC(t *testing.T) {
	id := "LIVE-1"
	i := read(t, metatest.Photo{W: 4032, H: 3024, Taken: noon, Offset: "-07:00", Orient: 6, LiveID: id, Make: "Apple"}.HEIC(3))
	// irot turns it: shown 3024 x 4032; the EXIF orientation is not applied
	// again.
	if i.Width != 3024 || i.Height != 4032 || i.Orientation != 1 {
		t.Fatalf("size %dx%d orientation %d", i.Width, i.Height, i.Orientation)
	}
	if !i.HasTaken || !i.Taken.Equal(noon) || i.Offset != -420 || i.LiveID != id || i.Make != "Apple" {
		t.Fatalf("%+v", i)
	}
	i = read(t, metatest.Photo{W: 400, H: 300, Taken: noon}.HEIC(0))
	if i.Width != 400 || i.Height != 300 {
		t.Fatalf("unturned %dx%d", i.Width, i.Height)
	}
}

func TestQuickTimeApple(t *testing.T) {
	m := metatest.Movie{W: 1920, H: 1080, Duration: 2900 * time.Millisecond, Created: noon.Add(-2 * time.Hour),
		CreationDate: "2024-06-01T18:30:12+0200", Location: "+48.8584+002.2945+035.000/", LiveID: "LIVE-1", Make: "Apple", Turned: true}
	i := read(t, m.MOV())
	if !i.Video || i.Width != 1080 || i.Height != 1920 || i.Duration != 2900*time.Millisecond {
		t.Fatalf("%+v", i)
	}
	if !i.Taken.Equal(noon) || !i.HasOffset || i.Offset != 120 || i.Instant {
		t.Fatalf("date %v offset %v %d", i.Taken, i.HasOffset, i.Offset)
	}
	if !i.HasGPS || math.Abs(i.Latitude-48.8584) > 1e-6 || math.Abs(i.Longitude-2.2945) > 1e-6 || i.Altitude != 35 {
		t.Fatalf("place %+v", i)
	}
	if i.LiveID != "LIVE-1" || i.Make != "Apple" {
		t.Fatalf("%+v", i)
	}
}

// An Android video: only mvhd's UTC instant and the udta location.
// What a video says of its camera is text the database takes, whatever
// bytes stand there.
func TestMovieTextIsClean(t *testing.T) {
	i := read(t, metatest.Movie{W: 40, H: 30, Make: "App\xffle\x00junk", LiveID: "LIVE\x00"}.MOV())
	if i.Make != "Apple" || i.LiveID != "LIVE" {
		t.Fatalf("%q %q", i.Make, i.LiveID)
	}
}

func TestMP4Android(t *testing.T) {
	m := metatest.Movie{W: 1280, H: 720, Duration: 10 * time.Second, Created: noon, XYZ: "+51.5007-000.1246/"}
	i := read(t, m.MOV())
	if !i.Instant || !i.Taken.Equal(noon) || i.HasOffset {
		t.Fatalf("date %+v", i)
	}
	if !i.HasGPS || math.Abs(i.Longitude+0.1246) > 1e-6 {
		t.Fatalf("place %+v", i)
	}
}

func TestRAWPreview(t *testing.T) {
	b := metatest.Photo{W: 300, H: 200, Taken: noon, Offset: "+01:00", Orient: 8, Make: "Nikon"}.RAW()
	i := read(t, b)
	if i.PreviewLength == 0 {
		t.Fatal("no preview found")
	}
	prev := b[i.PreviewOffset : i.PreviewOffset+i.PreviewLength]
	cfg, format, err := image.DecodeConfig(bytes.NewReader(prev))
	if err != nil || format != "jpeg" || cfg.Width != 300 {
		t.Fatalf("preview %v %s %+v", err, format, cfg)
	}
	if i.Width != 200 || i.Height != 300 || i.Make != "Nikon" || i.Offset != 60 {
		t.Fatalf("%+v", i)
	}
}

func TestPNGAndUnknown(t *testing.T) {
	var buf bytes.Buffer
	_ = png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 33, 17)))
	if i := read(t, buf.Bytes()); i.Width != 33 || i.Height != 17 {
		t.Fatalf("%+v", i)
	}
	if _, err := meta.Read(bytes.NewReader([]byte("hello, world")), 12); err != meta.ErrUnknown {
		t.Fatalf("text read as %v", err)
	}
}

// Files from anyone: cut short anywhere, or filled with noise after a
// valid start, the reader returns (an error or what it could read) and
// never panics or reads out of bounds.
func TestHostileFiles(t *testing.T) {
	seeds := [][]byte{
		metatest.Photo{W: 16, H: 16, Taken: noon, GPS: true, Lat: 1, Lon: 1, LiveID: "x", Offset: "+01:00"}.JPEG(),
		metatest.Photo{W: 64, H: 64, Taken: noon}.HEIC(1),
		metatest.Movie{W: 10, H: 10, Duration: time.Second, CreationDate: "2024-06-01T18:30:12+0200", Location: "+1+1/"}.MOV(),
		metatest.Photo{W: 20, H: 20, Taken: noon}.RAW(),
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for _, s := range seeds {
		for cut := 0; cut < len(s); cut += max(1, len(s)/200) {
			b := s[:cut]
			_, _ = meta.Read(bytes.NewReader(b), int64(len(b)))
		}
		for n := 0; n < 300; n++ {
			b := append([]byte(nil), s...)
			for k := 0; k < 8; k++ {
				b[rng.IntN(len(b))] = byte(rng.Uint32())
			}
			_, _ = meta.Read(bytes.NewReader(b), int64(len(b)))
		}
	}
}

// countedReads counts the reads made of a file.
type countedReads struct {
	*bytes.Reader
	n int
}

func (c *countedReads) ReadAt(p []byte, off int64) (int, error) {
	c.n++
	return c.Reader.ReadAt(p, off)
}

// Directories within directories: only so many are read of one file,
// however many it holds.
func TestNestedDirectoriesAreBounded(t *testing.T) {
	b := []byte("MM\x00*\x00\x00\x00\x08")
	for range 5000 {
		// One entry, SubIFDs (0x014A), a long: the directory right after.
		b = append(b, 0, 1, 0x01, 0x4A, 0, 4, 0, 0, 0, 1)
		b = binary.BigEndian.AppendUint32(b, uint32(len(b)+8))
		b = append(b, 0, 0, 0, 0)
	}
	r := &countedReads{Reader: bytes.NewReader(b)}
	_, _ = meta.Read(r, int64(len(b)))
	if r.n > 500 {
		t.Fatalf("%d reads of a file of nested directories", r.n)
	}
}

func FuzzRead(f *testing.F) {
	f.Add(metatest.Photo{W: 8, H: 8, Taken: noon, LiveID: "x"}.JPEG())
	f.Add(metatest.Photo{W: 8, H: 8, Taken: noon}.HEIC(0))
	f.Add(metatest.Movie{W: 8, H: 8, CreationDate: "2024-06-01T18:30:12+0200"}.MOV())
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _ = meta.Read(bytes.NewReader(b), int64(len(b)))
	})
}
