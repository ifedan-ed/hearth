package stickers

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/imageops"
	"hearth/internal/telegram"
	"hearth/internal/telegram/tgtest"
)

// converter is a Converter over the picture engine named by
// TEST_IMAGE_ENGINE (scripts/build-image-engine.sh builds it; the tests
// skip without it) and, for video stickers, the static ffmpeg named by
// TEST_STICKER_FFMPEG (the same script puts it beside the engine).
func converter(t *testing.T) *Converter {
	t.Helper()
	p := os.Getenv("TEST_IMAGE_ENGINE")
	if p == "" {
		t.Skip("TEST_IMAGE_ENGINE not set (scripts/build-image-engine.sh builds imageops/bin/hearth-image)")
	}
	jail := jailtest.Program(t)
	e, err := imageops.New(imageops.Config{Path: p, Limiter: jail, Workers: 2, Threads: 2, Timeout: time.Minute, MemoryMB: 1024, MaxPixels: 100_000_000, MaxInput: 64 << 20, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(Config{Images: e, FFmpeg: os.Getenv("TEST_STICKER_FFMPEG"), Jail: jail, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// needVideos skips a test of video stickers without the static ffmpeg.
func needVideos(t *testing.T, c *Converter) {
	t.Helper()
	if !c.Videos() {
		t.Skip("TEST_STICKER_FFMPEG not set (scripts/build-image-engine.sh puts the image's static ffmpeg in imageops/bin)")
	}
}

// refused asserts the file was refused as a file (not a server fault)
// and gives the reason.
func refused(t *testing.T, what string, err error) string {
	t.Helper()
	var r *Refused
	if !errors.As(err, &r) {
		t.Fatalf("%s: want a refusal, got %v", what, err)
	}
	return r.Reason
}

// TestWebPShape: the canvas and frame count are read from the chunks,
// and a file cut short or with a chunk reaching past its end is not a
// shape at all.
func TestWebPShape(t *testing.T) {
	chunk := func(name string, body []byte) []byte {
		out := append([]byte(name), byte(len(body)), byte(len(body)>>8), 0, 0)
		out = append(out, body...)
		if len(body)%2 == 1 {
			out = append(out, 0)
		}
		return out
	}
	vp8x := chunk("VP8X", []byte{0x12, 0, 0, 0, 255, 0, 0, 127, 0, 0})
	file := func(chunks ...[]byte) []byte {
		body := append([]byte("WEBP"), bytes.Join(chunks, nil)...)
		return append([]byte{'R', 'I', 'F', 'F', byte(len(body)), byte(len(body) >> 8), 0, 0}, body...)
	}
	// A frame shown for ms milliseconds (the time is bytes 12 to 14).
	frame := func(ms, extra int) []byte {
		body := make([]byte, 16+extra)
		body[12], body[13], body[14] = byte(ms), byte(ms>>8), byte(ms>>16)
		return chunk("ANMF", body)
	}
	w, h, n, ms, ok := webpShape(file(vp8x, chunk("ANIM", make([]byte, 6)), frame(33, 1), frame(5000, 0)))
	if !ok || w != 256 || h != 128 || n != 2 || ms != 5033 {
		t.Fatalf("shape: %dx%d, %d frames, %d ms, %v", w, h, n, ms, ok)
	}
	if _, _, n, ms, ok := webpShape(file(vp8x)); !ok || n != 1 || ms != 0 {
		t.Fatalf("a still: %d frames, %d ms, %v", n, ms, ok)
	}
	bad := file(vp8x, frame(40, 0))
	bad[len(bad)-20] = 0xff // the last chunk now claims more bytes than there are
	for name, b := range map[string][]byte{"short": []byte("RIFF"), "not webp": []byte("RIFF\x00\x00\x00\x00WAVEfmt "), "overrun": bad, "no header": file(chunk("VP8 ", make([]byte, 10))),
		"a frame too short for its time": file(vp8x, chunk("ANMF", make([]byte, 8)))} {
		if _, _, _, _, ok := webpShape(b); ok {
			t.Errorf("%s: read as a shape", name)
		}
	}
}

// TestEachKindBecomesWebP: Telegram's three kinds of sticker file each
// come out as a WebP within the bounds with a small still beside it; the
// animation and the video stay animated and keep their transparency.
func TestEachKindBecomesWebP(t *testing.T) {
	c := converter(t)
	for _, tc := range []struct {
		kind     string
		data     []byte
		side     int
		animated bool
	}{
		{telegram.Still, tgtest.Still(), StillSide, false},
		{telegram.Animated, tgtest.TGS(30), Side, true},
		{telegram.Video, tgtest.Video(), Side, true},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			if tc.kind == telegram.Video {
				needVideos(t, c)
			}
			began := time.Now()
			s, err := c.Convert(t.Context(), tc.kind, tc.data)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%s: %d bytes in, %d out (%dx%d), still %d bytes, %s", tc.kind, len(tc.data), len(s.Data), s.Width, s.Height, len(s.Thumb), time.Since(began).Round(time.Millisecond))
			if !isWebP(s.Data) || !isWebP(s.Thumb) || s.Width != tc.side || s.Height != tc.side || s.Animated != tc.animated {
				t.Fatalf("converted: %dx%d animated=%v", s.Width, s.Height, s.Animated)
			}
			if len(s.Data) > MaxBytes || len(s.Thumb) > MaxThumb {
				t.Fatalf("over the bounds: %d and %d bytes", len(s.Data), len(s.Thumb))
			}
			if tc.animated {
				w, h, frames, ms, ok := webpShape(s.Data)
				// One second at 30 frames a second (ffmpeg may close the
				// video with one frame more or less).
				if !ok || w != Side || h != Side || frames < 29 || frames > 31 || (tc.kind == telegram.Animated && frames != 30) || ms < 930 || ms > 1070 {
					t.Fatalf("animation: %dx%d, %d frames in %d ms, %v", w, h, frames, ms, ok)
				}
				if !bytes.Contains(s.Data, []byte("ALPH")) {
					t.Fatal("the animation lost its transparency")
				}
			}
			// The small still is a still, whatever the sticker is.
			if bytes.Contains(s.Thumb, []byte("ANMF")) {
				t.Fatal("the small still is animated")
			}
		})
	}
}

// TestBounds: a file over a bound is refused whole, with the bound in
// the reason: too many bytes for its kind, an animation too long or
// unpacking past its limit, a video too long.
func TestBounds(t *testing.T) {
	c := converter(t)
	ctx := t.Context()
	_, err := c.Convert(ctx, telegram.Still, append(tgtest.Still(), make([]byte, MaxStill)...))
	if r := refused(t, "a heavy still", err); !strings.Contains(r, "at most") {
		t.Fatal(r)
	}
	_, err = c.Convert(ctx, telegram.Animated, tgtest.TGS(30*(MaxSeconds+4)))
	if r := refused(t, "a long animation", err); !strings.Contains(r, "at most 6 s") {
		t.Fatal(r)
	}
	// A gzip that unpacks to 64 MB of nothing: stopped at MaxLottie.
	bomb := tgtest.Gzip(bytes.Repeat([]byte(" "), 64<<20))
	if len(bomb) > MaxAnimation {
		t.Fatalf("the bomb must pass the file's own limit to test the unpacking: %d bytes", len(bomb))
	}
	began := time.Now()
	_, err = c.Convert(ctx, telegram.Animated, bomb)
	if r := refused(t, "a gzip bomb", err); !strings.Contains(r, "unpacked") || time.Since(began) > 5*time.Second {
		t.Fatalf("%s after %s", r, time.Since(began))
	}
	// A canvas far over any sticker's: refused from the header.
	huge := bytes.Replace(tgtest.Lottie(30), []byte(`"w":512,"h":512`), []byte(`"w":900000,"h":900000`), 1)
	_, err = c.Convert(ctx, telegram.Animated, tgtest.Gzip(huge))
	refused(t, "a huge canvas", err)
	// A frame count far over the cap is drawn with fewer frames, never more.
	s, err := c.Convert(ctx, telegram.Animated, tgtest.TGS(30*MaxSeconds))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, frames, ms, _ := webpShape(s.Data); frames > MaxFrames || ms > MaxSeconds*1000+100 || len(s.Data) > MaxBytes {
		t.Fatalf("%d frames in %d ms, %d bytes", frames, ms, len(s.Data))
	}
	needVideos(t, c)
	_, err = c.Convert(ctx, telegram.Video, tgtest.LongVideo())
	if r := refused(t, "a long video", err); !strings.Contains(r, "longer than") {
		t.Fatal(r)
	}
}

// TestHostileFiles: files that are not what Telegram says they are, or
// that are built to hurt their reader, are refused as files; the
// converter goes on working after each.
func TestHostileFiles(t *testing.T) {
	c := converter(t)
	ctx := t.Context()
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"><image href="file:///etc/passwd"/></svg>`)
	deep := tgtest.Gzip([]byte(strings.Repeat("[", 200000)))
	script := bytes.Replace(tgtest.Lottie(30), []byte(`"a":0,"k":100}`), []byte(`"a":0,"k":100,"x":"var $bm_rt = thisComp.layer('x').content('y'); while(true){}"}`), 1)
	asset := bytes.Replace(tgtest.Lottie(30), []byte(`"assets":[]`), []byte(`"assets":[{"id":"i","w":512,"h":512,"u":"/etc/","p":"passwd","e":0},{"id":"j","w":512,"h":512,"u":"","p":"http://127.0.0.1:1/x.png","e":0}]`), 1)
	for _, tc := range []struct {
		name, kind string
		data       []byte
	}{
		{"an SVG as a still", telegram.Still, svg},
		{"a web page as a still", telegram.Still, []byte("<html><script>alert(1)</script></html>")},
		{"a JPEG as a still", telegram.Still, append([]byte{0xff, 0xd8, 0xff, 0xe0}, make([]byte, 64)...)},
		{"a WebP header and noise", telegram.Still, append([]byte("RIFF\xff\xff\x00\x00WEBPVP8 \xf0\xff\x00\x00"), bytes.Repeat([]byte{0x9d, 0x01, 0x2a}, 400)...)},
		{"a still that is a Lottie file", telegram.Still, tgtest.TGS(30)},
		{"an animation that is not gzip", telegram.Animated, tgtest.Lottie(30)},
		{"an animation of nested brackets", telegram.Animated, deep},
		{"an animation that is a picture", telegram.Animated, tgtest.Gzip(tgtest.Still())},
		{"an animation cut short", telegram.Animated, tgtest.TGS(30)[:200]},
		{"a kind nobody has", "hologram", tgtest.Still()},
	} {
		if _, err := c.Convert(ctx, tc.kind, tc.data); err == nil {
			t.Errorf("%s: converted", tc.name)
		} else {
			refused(t, tc.name, err)
		}
	}
	// An expression (script) and assets naming a file and an address are
	// not run or fetched: the animation is drawn without them, or
	// refused, and either way nothing of the machine is in the result.
	for name, data := range map[string][]byte{"an expression": script, "assets on the disk and the network": asset} {
		s, err := c.Convert(ctx, telegram.Animated, tgtest.Gzip(data))
		if err != nil {
			refused(t, name, err)
			continue
		}
		if bytes.Contains(s.Data, []byte("root:")) {
			t.Errorf("%s: the result holds a file of the machine", name)
		}
	}
	if c.Videos() {
		for name, data := range map[string][]byte{
			"a video that is noise":       append(bytes.Clone(ebml), bytes.Repeat([]byte{0xff}, 4096)...),
			"a video that is not a WebM":  tgtest.Still(),
			"a video that is a playlist":  []byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\nfile:///etc/passwd\n"),
			"a WebM header then a script": append(bytes.Clone(ebml), []byte("ffconcat version 1.0\nfile /etc/passwd\n")...),
		} {
			if _, err := c.Convert(ctx, telegram.Video, data); err == nil {
				t.Errorf("%s: converted", name)
			} else {
				refused(t, name, err)
			}
		}
	}
	// Still working.
	if _, err := c.Convert(ctx, telegram.Still, tgtest.Still()); err != nil {
		t.Fatal(err)
	}
}

// TestVideosNeedFFmpeg: without ffmpeg a video sticker is refused with
// the setting's name, and the other kinds still convert.
func TestVideosNeedFFmpeg(t *testing.T) {
	c := converter(t)
	c.ffmpeg = nil
	_, err := c.Convert(t.Context(), telegram.Video, tgtest.Video())
	if r := refused(t, "no ffmpeg", err); !strings.Contains(r, "FFMPEG_PATH") {
		t.Fatal(r)
	}
	if _, err := c.Convert(t.Context(), telegram.Still, tgtest.Still()); err != nil {
		t.Fatal(err)
	}
}

// TestNoEngineNoConverter: without the picture engine there is no
// converter, and asking it whether videos work is still safe.
func TestNoEngineNoConverter(t *testing.T) {
	c, err := New(Config{})
	if c != nil || err != nil || c.Videos() {
		t.Fatalf("a converter without an engine: %v %v", c, err)
	}
}
