package preview

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearth/internal/confined"
	"hearth/internal/confined/jailtest"
)

// testFFmpeg is the image's static ffmpeg (TEST_STICKER_FFMPEG, put in
// imageops/bin by scripts/build-image-engine.sh) and the same ffmpeg in
// the jail, as the server runs it. The jail runs only a static program,
// so a test machine's own ffmpeg will not do; without the image's the
// video tests skip.
func testFFmpeg(t *testing.T) (string, *FFmpeg) {
	t.Helper()
	ff := os.Getenv("TEST_STICKER_FFMPEG")
	if ff == "" {
		t.Skip("TEST_STICKER_FFMPEG not set (scripts/build-image-engine.sh puts the image's static ffmpeg in imageops/bin)")
	}
	if _, err := os.Stat(ff); err != nil {
		t.Skipf("the image's ffmpeg is not built here: %v", err)
	}
	jailed, err := NewFFmpeg(ff, jailtest.Program(t), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return ff, jailed
}

// makeVideo writes a test video with ffmpeg's own pattern source.
func makeVideo(t *testing.T, ff, path string, args ...string) os.FileInfo {
	t.Helper()
	if out, err := exec.Command(ff, append([]string{"-loglevel", "error", "-f", "lavfi"}, append(args, path)...)...).CombinedOutput(); err != nil {
		t.Fatalf("making %s: %v %s", filepath.Base(path), err, out)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// TestFFmpegOnlyInTheJail: ffmpeg is never run without the jail. No
// ffmpeg is no video previews; ffmpeg without the jail program is an
// error, not ffmpeg run bare.
func TestFFmpegOnlyInTheJail(t *testing.T) {
	if f, err := NewFFmpeg("", "", ""); f != nil || err != nil {
		t.Fatalf("no ffmpeg: %v %v", f, err)
	}
	if New(Config{}).Supported("video/mp4") {
		t.Fatal("video previews without ffmpeg")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewFFmpeg(self, filepath.Join(t.TempDir(), "hearth-jail"), ""); err == nil || !strings.Contains(err.Error(), "jail") {
		t.Fatalf("ffmpeg without the jail program: %v", err)
	}
}

// TestVideoInTheJail: the poster frame comes from ffmpeg inside the jail,
// whatever the video is held in: a plain local file (handed over as its
// descriptor) and bytes from elsewhere (copied into memory). The jail
// holds: a playlist naming a local file, given as a video, gives no frame
// and reads nothing (the format list refuses it, and the jail would).
func TestVideoInTheJail(t *testing.T) {
	ff, jailed := testFFmpeg(t)
	g := New(Config{FFmpeg: jailed, Timeout: 20 * time.Second})
	p := filepath.Join(t.TempDir(), "clip.mp4")
	info := makeVideo(t, ff, p, "-i", "testsrc=size=640x360:rate=10:duration=2", "-pix_fmt", "yuv420p", "-c:v", "libx264")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	for name, src := range map[string]Source{
		"local file": FileSource{Path: p, Len: info.Size()},
		"elsewhere":  BytesSource(data),
	} {
		out, ctype, err := g.Generate(ctx, "video/mp4", src, 256, 256)
		if err != nil || ctype != "image/jpeg" {
			t.Fatalf("%s: %s %v", name, ctype, err)
		}
		if b := decode(t, out).Bounds(); b.Dx() != 256 || b.Dy() != 144 {
			t.Fatalf("%s: size %v", name, b)
		}
	}
	// Twice from the same open file: each run reads from its start.
	for i := 0; i < 2; i++ {
		if _, _, err := g.Generate(ctx, "video/mp4", FileSource{Path: p, Len: info.Size()}, 128, 128); err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
	}
	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("not for ffmpeg"), 0o600); err != nil {
		t.Fatal(err)
	}
	m3u := []byte("#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1,\nfile://" + secret + "\n#EXT-X-ENDLIST\n")
	if _, _, err := g.Generate(ctx, "video/mp4", BytesSource(m3u), 160, 160); err == nil {
		t.Fatal("a playlist was accepted as a video")
	}
}

// bigSource claims a size past the copy limit and fails if read.
type bigSource struct{}

func (bigSource) Size() int64 { return maxVideoCopy + 1 }
func (bigSource) Open(context.Context) (io.ReadSeekCloser, error) {
	return nil, errors.New("read although over the limit")
}

// TestVideoNotLocalOverTheCopyLimit: a video that is not a plain local
// file and is larger than the copy limit is refused before a byte is read
// (it would otherwise sit whole in memory).
func TestVideoNotLocalOverTheCopyLimit(t *testing.T) {
	_, jailed := testFFmpeg(t)
	g := New(Config{FFmpeg: jailed})
	_, _, err := g.Generate(ctx, "video/mp4", bigSource{}, 128, 128)
	if err == nil || !strings.Contains(err.Error(), "copied for a poster frame") {
		t.Fatalf("over the limit: %v", err)
	}
}

// TestVideoMemoryCapHolds: a run is stopped by its memory cap, not the
// server: a frame far larger than the cap allows cannot be made. A 8192 x
// 8192 video scaled to the largest box needs more than ffmpegMemoryMB in
// frames and filter buffers, so ffmpeg fails cleanly and quickly.
func TestVideoMemoryCapHolds(t *testing.T) {
	ff, _ := testFFmpeg(t)
	tight, err := confined.New(confined.Config{Path: ff, Workers: 1, Timeout: 20 * time.Second, MemoryMB: 64, FileMB: 1,
		WorkDir: t.TempDir(), Prefix: "hearth-video-", Jail: &confined.Jail{Program: jailtest.Program(t)}})
	if err != nil {
		t.Fatal(err)
	}
	g := New(Config{FFmpeg: &FFmpeg{r: tight}, Timeout: 20 * time.Second})
	p := filepath.Join(t.TempDir(), "huge.mkv")
	info := makeVideo(t, ff, p, "-i", "testsrc=size=4096x4096:rate=1:duration=2", "-pix_fmt", "yuv444p", "-c:v", "ffv1")
	began := time.Now()
	if _, _, err := g.Generate(ctx, "video/x-matroska", FileSource{Path: p, Len: info.Size()}, 4096, 4096); err == nil {
		t.Fatal("a 4096 x 4096 frame was made within 64 MB")
	}
	if took := time.Since(began); took > 15*time.Second {
		t.Fatalf("the cap took %s to stop ffmpeg", took)
	}
}

// TestVideoLargeIndexAtEnd: an MP4 well over 16 MB with its index (moov)
// at the end, as cameras and ffmpeg's default write it, and a WebM of the
// same size. Both give a poster frame well inside the time limit: ffmpeg
// seeks in the descriptor it was handed. (Until 2026-12-14 the file was
// served over loopback HTTP, and a reader shared between ffmpeg's two
// connections held every such video to the 30 s limit.)
func TestVideoLargeIndexAtEnd(t *testing.T) {
	ff, jailed := testFFmpeg(t)
	g := New(Config{FFmpeg: jailed, Timeout: 20 * time.Second})
	dir := t.TempDir()
	for _, v := range []struct {
		name, mime string
		codec      []string
	}{
		{"big.mp4", "video/mp4", []string{"-c:v", "mpeg4", "-q:v", "2"}},
		// VP8 at its fastest: noise at its usual speed takes minutes.
		{"big.webm", "video/webm", []string{"-c:v", "libvpx", "-deadline", "realtime", "-cpu-used", "16", "-b:v", "60M"}},
	} {
		p := filepath.Join(dir, v.name)
		// Noise does not compress: some 30 MB in four seconds.
		args := append([]string{"-i", "testsrc2=size=640x360:rate=25:duration=4,noise=alls=100:allf=t+u"}, v.codec...)
		info := makeVideo(t, ff, p, append(args, "-pix_fmt", "yuv420p")...)
		if info.Size() < 16<<20 {
			t.Fatalf("%s is only %d bytes", v.name, info.Size())
		}
		began := time.Now()
		data, ctype, err := g.Generate(context.Background(), v.mime, FileSource{Path: p, Len: info.Size()}, 256, 256)
		if err != nil || ctype != "image/jpeg" {
			t.Fatalf("%s (%d MB): %s %v after %s", v.name, info.Size()>>20, ctype, err, time.Since(began))
		}
		if b := decode(t, data).Bounds(); b.Dx() != 256 || b.Dy() != 144 {
			t.Fatalf("%s: size %v", v.name, b)
		}
		if took := time.Since(began); took > 5*time.Second {
			t.Fatalf("%s: %s for one frame", v.name, took)
		}
		t.Logf("%s, %d MB: a frame in %s", v.name, info.Size()>>20, time.Since(began).Round(time.Millisecond))
	}
}

// TestVideoReservedColourMatrix: a video whose colour matrix is marked
// "reserved" (some phones write it) still gives a poster frame. ffmpeg
// 7.1 refused such a video ("Invalid color space", 2026-12-14); the
// image's ffmpeg reads it as unspecified.
func TestVideoReservedColourMatrix(t *testing.T) {
	ff, jailed := testFFmpeg(t)
	p := filepath.Join(t.TempDir(), "reserved.mp4")
	info := makeVideo(t, ff, p, "-i", "testsrc=size=640x360:rate=10:duration=2",
		"-pix_fmt", "yuv420p", "-c:v", "libx264", "-bsf:v", "h264_metadata=matrix_coefficients=3")
	g := New(Config{FFmpeg: jailed})
	data, ctype, err := g.Generate(context.Background(), "video/mp4", FileSource{Path: p, Len: info.Size()}, 256, 256)
	if err != nil || ctype != "image/jpeg" {
		t.Fatalf("%s %v", ctype, err)
	}
	if b := decode(t, data).Bounds(); b.Dx() != 256 || b.Dy() != 144 {
		t.Fatalf("size %v", b)
	}
}

// TestVideoHDR: an iPhone-style HDR video (10-bit HEVC, BT.2020 primaries,
// HLG transfer) gives a poster frame.
func TestVideoHDR(t *testing.T) {
	ff, jailed := testFFmpeg(t)
	p := filepath.Join(t.TempDir(), "hdr.mov")
	info := makeVideo(t, ff, p, "-i", "testsrc=size=640x360:rate=10:duration=2", "-pix_fmt", "yuv420p10le", "-c:v", "libx265",
		"-x265-params", "log-level=error", "-color_primaries", "bt2020", "-color_trc", "arib-std-b67", "-colorspace", "bt2020nc", "-tag:v", "hvc1")
	g := New(Config{FFmpeg: jailed})
	data, _, err := g.Generate(context.Background(), "video/quicktime", FileSource{Path: p, Len: info.Size()}, 256, 256)
	if err != nil {
		t.Fatal(err)
	}
	if b := decode(t, data).Bounds(); b.Dx() != 256 || b.Dy() != 144 {
		t.Fatalf("size %v", b)
	}
}
