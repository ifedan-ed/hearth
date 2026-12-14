package preview

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestLoopbackSecondReadWhileFirstOpen is ffmpeg's seek as it does it: the
// first response (the whole file) is left open, unread past its start,
// while a second asks for the end. The second must answer at once. With
// one reader shared under a lock it waited for the first, which waited on
// its full socket: every video larger than the socket's buffers timed out
// (2026-12-07).
func TestLoopbackSecondReadWhileFirstOpen(t *testing.T) {
	data := make([]byte, 64<<20) // far past any loopback socket buffer
	for i := range data {
		data[i] = byte(i * 7)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	url, stop, err := serveLoopback(ctx, BytesSource(data))
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	// Separate connections, as ffmpeg's are.
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}

	first, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Body.Close()
	head := make([]byte, 1024)
	if _, err := io.ReadFull(first.Body, head); err != nil || !bytes.Equal(head, data[:1024]) {
		t.Fatalf("first read: %v", err)
	}
	// Give the first handler time to fill its socket and block.
	time.Sleep(200 * time.Millisecond)

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	req.Header.Set("Range", "bytes=-4096")
	began := time.Now()
	second, err := client.Do(req)
	if err != nil {
		t.Fatalf("second read: %v (after %s)", err, time.Since(began))
	}
	tail, err := io.ReadAll(second.Body)
	second.Body.Close()
	if err != nil || second.StatusCode != http.StatusPartialContent || !bytes.Equal(tail, data[len(data)-4096:]) {
		t.Fatalf("second read: %d, %d bytes, %v", second.StatusCode, len(tail), err)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("the second read waited %s for the first", took)
	}
}

// TestLoopbackRefusesOtherPaths: only the random path is served.
func TestLoopbackRefusesOtherPaths(t *testing.T) {
	url, stop, err := serveLoopback(context.Background(), BytesSource("video"))
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	res, err := http.Get(url[:len(url)-4] + "0000")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("another path answered %d", res.StatusCode)
	}
}

// TestVideoLargeIndexAtEnd is the failing case end to end: an MP4 well
// over the socket buffers with its index (moov) at the end, as cameras
// and ffmpeg's default write it, and a WebM of the same size. Both must
// give a poster frame well inside the time limit.
func TestVideoLargeIndexAtEnd(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed; the image ships one (Dockerfile)")
	}
	g := New(Config{FFmpegPath: ff, Timeout: 20 * time.Second})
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
		args := append([]string{"-loglevel", "error", "-f", "lavfi",
			"-i", "testsrc2=size=640x360:rate=25:duration=4,noise=alls=100:allf=t+u"}, v.codec...)
		if out, err := exec.Command(ff, append(args, "-pix_fmt", "yuv420p", p)...).CombinedOutput(); err != nil {
			if v.mime == "video/webm" {
				t.Logf("no VP8 encoder here; WebM not exercised: %v %s", err, out)
				continue
			}
			t.Fatalf("making %s: %v %s", v.name, err, out)
		}
		info, _ := os.Stat(p)
		if info.Size() < 16<<20 {
			t.Fatalf("%s is only %d bytes: not past the socket buffers", v.name, info.Size())
		}
		began := time.Now()
		data, ctype, err := g.Generate(context.Background(), v.mime, FileSource{Path: p, Len: info.Size()}, 256, 256)
		if err != nil || ctype != "image/jpeg" {
			t.Fatalf("%s (%d MB): %s %v after %s", v.name, info.Size()>>20, ctype, err, time.Since(began))
		}
		if b := decode(t, data).Bounds(); b.Dx() != 256 || b.Dy() != 144 {
			t.Fatalf("%s: size %v", v.name, b)
		}
		t.Logf("%s, %d MB: a frame in %s", v.name, info.Size()>>20, time.Since(began).Round(time.Millisecond))
	}
}

// TestVideoReservedColourMatrix: a video whose colour matrix is marked
// "reserved" (some phones write it) still gives a poster frame. ffmpeg
// 7.1 refused such a video ("Invalid color space"); the image's ffmpeg
// reads it as unspecified. Run with the image's own static ffmpeg
// (TEST_STICKER_FFMPEG, scripts/build-image-engine.sh), since a test
// machine's may be another version.
func TestVideoReservedColourMatrix(t *testing.T) {
	ff := os.Getenv("TEST_STICKER_FFMPEG")
	if ff == "" {
		t.Skip("TEST_STICKER_FFMPEG not set (scripts/build-image-engine.sh puts the image's static ffmpeg in imageops/bin)")
	}
	if _, err := os.Stat(ff); err != nil {
		t.Skipf("the image's ffmpeg is not built here: %v", err)
	}
	p := filepath.Join(t.TempDir(), "reserved.mp4")
	if out, err := exec.Command(ff, "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=640x360:rate=10:duration=2",
		"-pix_fmt", "yuv420p", "-c:v", "libx264", "-bsf:v", "h264_metadata=matrix_coefficients=3", p).CombinedOutput(); err != nil {
		t.Fatalf("making the video: %v %s", err, out)
	}
	info, _ := os.Stat(p)
	g := New(Config{FFmpegPath: ff})
	data, ctype, err := g.Generate(context.Background(), "video/mp4", FileSource{Path: p, Len: info.Size()}, 256, 256)
	if err != nil || ctype != "image/jpeg" {
		t.Fatalf("%s %v", ctype, err)
	}
	if b := decode(t, data).Bounds(); b.Dx() != 256 || b.Dy() != 144 {
		t.Fatalf("size %v", b)
	}
}
