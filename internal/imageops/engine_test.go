package imageops

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
)

// engine is the hearth-image named by TEST_IMAGE_ENGINE
// (scripts/build-image-engine.sh builds imageops/bin/hearth-image, and
// scripts/test.sh sets it); the tests skip without it.
func engine(t *testing.T, mut func(*Config)) *Engine {
	t.Helper()
	p := os.Getenv("TEST_IMAGE_ENGINE")
	if p == "" {
		t.Skip("TEST_IMAGE_ENGINE not set (scripts/build-image-engine.sh builds imageops/bin/hearth-image)")
	}
	cfg := Config{Path: p, Limiter: jailtest.Program(t), Workers: 4, Threads: 2, Timeout: time.Minute, MemoryMB: 2048, MaxPixels: 100_000_000, MaxInput: 256 << 20, WorkDir: t.TempDir()}
	if mut != nil {
		mut(&cfg)
	}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func render(t *testing.T, e *Engine, data []byte, r Recipe) ([]byte, *Result) {
	t.Helper()
	res, err := e.Render(context.Background(), bytes.NewReader(data), r, nil, 0)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	defer res.Close()
	out, err := io.ReadAll(res)
	if err != nil {
		t.Fatal(err)
	}
	return out, res
}

func decodePNG(t *testing.T, b []byte) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// near says two colours are within d of each other on every channel.
func near(c color.Color, r, g, b uint8, d int) bool {
	cr, cg, cb, _ := c.RGBA()
	abs := func(a uint32, b uint8) int {
		v := int(a>>8) - int(b)
		if v < 0 {
			return -v
		}
		return v
	}
	return abs(cr, r) <= d && abs(cg, g) <= d && abs(cb, b) <= d
}

func TestOffWithoutPath(t *testing.T) {
	e, err := New(Config{})
	if err != nil || e != nil || e.Enabled() {
		t.Fatalf("New(empty) = %v, %v", e, err)
	}
	if _, err := e.Info(context.Background(), strings.NewReader("x")); !errors.Is(err, ErrOff) {
		t.Fatalf("Info on a nil engine = %v", err)
	}
}

func TestEveryFormatIsRead(t *testing.T) {
	e := engine(t, nil)
	for name, want := range map[string]struct {
		format string
		w, h   int
	}{
		"camera.jpg": {"jpeg", 64, 48}, "sideways.jpg": {"jpeg", 48, 64}, "alpha.png": {"png", 64, 48},
		"scene.webp": {"webp", 64, 48}, "scene.tiff": {"tiff", 64, 48}, "scene.bmp": {"bmp", 64, 48},
		"animated.gif": {"gif", 64, 48}, "cmyk.jpg": {"jpeg", 64, 48}, "scene.heic": {"heif", 64, 48}, "scene.avif": {"avif", 64, 48},
	} {
		t.Run(name, func(t *testing.T) {
			in, err := e.Info(context.Background(), bytes.NewReader(fixture(t, name)))
			if err != nil {
				t.Fatal(err)
			}
			if in.Format != want.format || in.Width != want.w || in.Height != want.h {
				t.Fatalf("info = %+v", in)
			}
			// A thumbnail of every kind, upright, within its box.
			th, mime, err := e.Thumbnail(context.Background(), bytes.NewReader(fixture(t, name)), 32, 32)
			if err != nil {
				t.Fatal(err)
			}
			img, _, err := image.Decode(bytes.NewReader(th))
			if err != nil || (mime != "image/jpeg" && mime != "image/png") {
				t.Fatalf("thumbnail %s: %v", mime, err)
			}
			b := img.Bounds()
			if b.Dx() > 32 || b.Dy() > 32 || (want.w > want.h) != (b.Dx() > b.Dy()) {
				t.Fatalf("thumbnail %dx%d", b.Dx(), b.Dy())
			}
		})
	}
	in, _ := e.Info(context.Background(), bytes.NewReader(fixture(t, "animated.gif")))
	if !in.Animated {
		t.Error("the GIF's frames were not seen")
	}
	in, _ = e.Info(context.Background(), bytes.NewReader(fixture(t, "alpha.png")))
	if !in.Alpha {
		t.Error("transparency not seen")
	}
}

func TestCameraDetails(t *testing.T) {
	e := engine(t, nil)
	in, err := e.Info(context.Background(), bytes.NewReader(fixture(t, "camera.jpg")))
	if err != nil {
		t.Fatal(err)
	}
	c := in.Camera
	if c == nil || c.Make != "Hearth" || c.Model != "Test Camera" || !strings.HasPrefix(c.Taken, "2026-11-24T10:20:30") ||
		c.ISO != 200 || c.FNumber != 2.8 || c.Exposure != 0.004 || c.Location == nil || !in.ColorProfile {
		t.Fatalf("camera = %+v (%+v)", c, in)
	}
	if d := c.Location.Lat - 6.45; d > 1e-6 || d < -1e-6 || c.Location.Lon < 3.383 || c.Location.Lon > 3.384 {
		t.Fatalf("location = %+v", c.Location)
	}
	in, _ = e.Info(context.Background(), bytes.NewReader(fixture(t, "sideways.jpg")))
	if in.Orientation != 6 {
		t.Fatalf("orientation = %d", in.Orientation)
	}
}

// The scene has red top left, green top right, blue bottom left, yellow
// bottom right (testdata/make.py).
func TestOperationsAgainstReference(t *testing.T) {
	e := engine(t, nil)
	src := fixture(t, "alpha.png")
	png := func(ops ...Op) image.Image {
		out, _ := render(t, e, src, Recipe{Ops: ops, Output: Output{Format: PNG}})
		return decodePNG(t, out)
	}
	corner := func(img image.Image, x, y int) color.Color { return img.At(img.Bounds().Min.X+x, img.Bounds().Min.Y+y) }

	r := png(Op{Op: OpRotate, Turns: 1})
	if b := r.Bounds(); b.Dx() != 48 || b.Dy() != 64 || !near(corner(r, 2, 10), 30, 30, 220, 8) {
		t.Fatalf("turned right: %v, top left %v", r.Bounds(), corner(r, 2, 10))
	}
	f := png(Op{Op: OpFlip, Axis: "h"})
	if !near(corner(f, 10, 10), 30, 200, 30, 8) {
		t.Fatalf("flipped: top left %v", corner(f, 10, 10))
	}
	f = png(Op{Op: OpFlip, Axis: "v"})
	if !near(corner(f, 10, 10), 30, 30, 220, 8) {
		t.Fatalf("flipped down: top left %v", corner(f, 10, 10))
	}
	c := png(Op{Op: OpCrop, X: 0.5, Y: 0.5, W: 0.5, H: 0.5})
	if b := c.Bounds(); b.Dx() != 32 || b.Dy() != 24 || !near(corner(c, 5, 5), 230, 230, 30, 8) {
		t.Fatalf("crop: %v %v", c.Bounds(), corner(c, 5, 5))
	}
	s := png(Op{Op: OpResize, Width: 16, Fit: FitInside})
	if b := s.Bounds(); b.Dx() != 16 || b.Dy() != 12 {
		t.Fatalf("resize: %v", s.Bounds())
	}
	s = png(Op{Op: OpResize, Width: 20, Height: 20, Fit: FitExact})
	if b := s.Bounds(); b.Dx() != 20 || b.Dy() != 20 {
		t.Fatalf("exact: %v", s.Bounds())
	}
	g := png(Op{Op: OpAdjust, Adjust: &Adjust{Saturation: -100}})
	if cr, cg, cb, _ := corner(g, 10, 10).RGBA(); cr != cg || cg != cb {
		t.Fatalf("grey: %v", corner(g, 10, 10))
	}
	st := png(Op{Op: OpStraighten, Degrees: 10})
	if b := st.Bounds(); b.Dx() >= 64 || b.Dy() >= 48 || b.Dx()*48 > b.Dy()*64+64 {
		t.Fatalf("straighten keeps proportions inside: %v", st.Bounds())
	}
	// Transparency survives a PNG render.
	if _, _, _, a := png(Op{Op: OpFlip, Axis: "h"}).At(3, 40).RGBA(); a != 0 {
		t.Fatalf("alpha lost: %d", a)
	}
	// A layer drawn over the picture: a white box in its middle.
	o := png(Op{Op: OpOverlay, Layer: `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 48"><rect x="28" y="20" width="8" height="8" fill="#fff"/></svg>`})
	if !near(corner(o, 32, 24), 255, 255, 255, 2) {
		t.Fatalf("layer: %v", corner(o, 32, 24))
	}
	w := png(Op{Op: OpWatermark, Watermark: &WatermarkSpec{Text: "HEARTH", Anchor: "c", Size: 0.8, Opacity: 1, Color: "#ffffff"}})
	white := 0
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			if near(w.At(x, y), 255, 255, 255, 30) {
				white++
			}
		}
	}
	if white < 40 {
		t.Fatalf("watermark drew %d white pixels", white)
	}
}

// Redaction replaces the pixels: the saved file's box is one flat colour,
// whatever was under it, and no detail (or preview picture) survives.
func TestRedactionRemovesPixelsAndDetails(t *testing.T) {
	e := engine(t, nil)
	out, _ := render(t, e, fixture(t, "camera.jpg"), Recipe{
		Ops:    []Op{{Op: OpRedact, Rects: []Rect{{X: 0, Y: 0, W: 0.5, H: 0.5}}, Color: "#000000"}},
		Output: Output{Format: PNG, Metadata: KeepAll},
	})
	img := decodePNG(t, out)
	for y := 0; y < 24; y++ {
		for x := 0; x < 32; x++ {
			if r, g, b, _ := img.At(x, y).RGBA(); r != 0 || g != 0 || b != 0 {
				t.Fatalf("pixel %d,%d left: %d %d %d", x, y, r>>8, g>>8, b>>8)
			}
		}
	}
	in, err := e.Info(context.Background(), bytes.NewReader(out))
	if err != nil || in.Camera != nil {
		t.Fatalf("details survived redaction: %+v %v", in.Camera, err)
	}
	if !in.ColorProfile {
		t.Error("the colour profile went too")
	}
}

func TestDetailsKeptOrRemovedAsAsked(t *testing.T) {
	e := engine(t, nil)
	src := fixture(t, "camera.jpg")
	for _, keep := range []string{KeepAll, KeepNoLocation, KeepNone} {
		for _, format := range []string{JPEG, PNG, WebP} {
			out, _ := render(t, e, src, Recipe{Ops: []Op{{Op: OpFlip, Axis: "h"}}, Output: Output{Format: format, Metadata: keep}})
			in, err := e.Info(context.Background(), bytes.NewReader(out))
			if err != nil {
				t.Fatal(err)
			}
			hasCam := in.Camera != nil && in.Camera.Make == "Hearth"
			hasPlace := in.Camera != nil && in.Camera.Location != nil
			if hasCam != (keep != KeepNone) || hasPlace != (keep == KeepAll) || !in.ColorProfile || in.Orientation != 1 {
				t.Errorf("%s %s: camera %v place %v profile %v orientation %d", format, keep, hasCam, hasPlace, in.ColorProfile, in.Orientation)
			}
		}
	}
	// A picture stored sideways comes out upright with orientation 1.
	out, res := render(t, e, fixture(t, "sideways.jpg"), Recipe{Output: Output{Format: JPEG}})
	in, _ := e.Info(context.Background(), bytes.NewReader(out))
	if res.Width != 48 || res.Height != 64 || in.Orientation != 1 || in.Width != 48 {
		t.Fatalf("upright: %dx%d orientation %d", res.Width, res.Height, in.Orientation)
	}
}

func TestStripLeavesPixelsAlone(t *testing.T) {
	e := engine(t, nil)
	src := fixture(t, "camera.jpg")
	for _, what := range []string{"location", "all"} {
		res, err := e.Strip(context.Background(), bytes.NewReader(src), what)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := io.ReadAll(res)
		res.Close()
		a, _ := jpeg.Decode(bytes.NewReader(src))
		b, err := jpeg.Decode(bytes.NewReader(out))
		if err != nil {
			t.Fatal(err)
		}
		for y := 0; y < 48; y++ {
			for x := 0; x < 64; x++ {
				if a.At(x, y) != b.At(x, y) {
					t.Fatalf("%s: pixel %d,%d changed", what, x, y)
				}
			}
		}
		in, _ := e.Info(context.Background(), bytes.NewReader(out))
		if what == "location" && (in.Camera == nil || in.Camera.Location != nil || in.Camera.Make != "Hearth") {
			t.Errorf("location: %+v", in.Camera)
		}
		if what == "all" && in.Camera != nil {
			t.Errorf("all: %+v", in.Camera)
		}
	}
	if _, err := e.Strip(context.Background(), bytes.NewReader(fixture(t, "scene.heic")), "all"); err == nil {
		t.Error("HEIC stripped in place")
	}
}

// A photo stored on its side still shows upright once its details are gone,
// and nothing that followed the picture in the file is left.
func TestStripKeepsTheWayUp(t *testing.T) {
	e := engine(t, nil)
	src := append(fixture(t, "sideways.jpg"), fixture(t, "camera.jpg")...)
	for _, what := range []string{"location", "all"} {
		res, err := e.Strip(context.Background(), bytes.NewReader(src), what)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := io.ReadAll(res)
		res.Close()
		in, err := e.Info(context.Background(), bytes.NewReader(out))
		if err != nil || in.Orientation != 6 || in.Width != 48 || in.Height != 64 || (in.Camera == nil) != (what == "all") {
			t.Errorf("%s: %+v %v", what, in, err)
		}
		if n := bytes.Count(out, []byte("\xff\xd8\xff")); n != 1 {
			t.Errorf("%s: %d pictures in the file", what, n)
		}
	}
}

func TestFormatsWritten(t *testing.T) {
	e := engine(t, nil)
	for _, f := range []string{JPEG, PNG, WebP, AVIF} {
		out, res := render(t, e, fixture(t, "scene.heic"), Recipe{Output: Output{Format: f, Quality: 70}})
		in, err := e.Info(context.Background(), bytes.NewReader(out))
		want := map[string]string{JPEG: "jpeg", PNG: "png", WebP: "webp", AVIF: "avif"}[f]
		if err != nil || in.Format != want || res.Width != 64 || res.Height != 48 || res.Mime != "image/"+want {
			t.Fatalf("%s: %+v %v (%s)", f, in, err, res.Mime)
		}
	}
	// Lower quality, smaller file.
	big, _ := render(t, e, fixture(t, "camera.jpg"), Recipe{Ops: []Op{{Op: OpResize, Width: 640, Fit: FitInside}}, Output: Output{Format: JPEG, Quality: 95}})
	small, _ := render(t, e, fixture(t, "camera.jpg"), Recipe{Ops: []Op{{Op: OpResize, Width: 640, Fit: FitInside}}, Output: Output{Format: JPEG, Quality: 30}})
	if len(small) >= len(big) {
		t.Fatalf("quality 30 = %d bytes, 95 = %d", len(small), len(big))
	}
}

func TestHostileFilesAreRefusedSafely(t *testing.T) {
	e := engine(t, nil)
	ctx := context.Background()
	if _, err := e.Info(ctx, bytes.NewReader(fixture(t, "bomb.png"))); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("bomb: %v", err)
	}
	if _, _, err := e.Thumbnail(ctx, bytes.NewReader(fixture(t, "bomb.png")), 64, 64); err == nil {
		t.Fatal("bomb thumbnail made")
	}
	var ie *Error
	if _, err := e.Info(ctx, bytes.NewReader(fixture(t, "notapicture.jpg"))); !errors.As(err, &ie) {
		t.Fatalf("not a picture: %v", err)
	}
	// Truncated: refused or drawn, never a crash.
	if _, _, err := e.Thumbnail(ctx, bytes.NewReader(fixture(t, "truncated.jpg")), 64, 64); err != nil && !errors.As(err, &ie) {
		t.Fatalf("truncated: %v", err)
	}
	for _, cut := range []string{"scene.heic", "scene.avif", "scene.webp", "alpha.png", "scene.tiff"} {
		d := fixture(t, cut)
		if _, _, err := e.Thumbnail(ctx, bytes.NewReader(d[:len(d)*2/3]), 64, 64); err != nil && !errors.As(err, &ie) {
			t.Fatalf("%s cut short: %v", cut, err)
		}
	}
	// An SVG of a billion laughs never parses; a huge canvas is bounded.
	laughs := `<?xml version="1.0"?><!DOCTYPE svg [<!ENTITY a "lol"><!ENTITY b "&a;&a;&a;&a;&a;&a;&a;&a;">]><svg xmlns="http://www.w3.org/2000/svg"><text>&b;</text></svg>`
	if _, _, err := e.Thumbnail(ctx, strings.NewReader(laughs), 64, 64); err == nil {
		t.Fatal("billion laughs drawn")
	}
	huge := `<svg xmlns="http://www.w3.org/2000/svg" width="1000000" height="1000000"><rect width="1000000" height="1000000" fill="red"/></svg>`
	start := time.Now()
	th, _, err := e.Thumbnail(ctx, strings.NewReader(huge), 64, 64)
	if err != nil || time.Since(start) > 10*time.Second {
		t.Fatalf("huge canvas thumbnail: %v", err)
	}
	if img, _, _ := image.Decode(bytes.NewReader(th)); img == nil || img.Bounds().Dx() > 64 {
		t.Fatal("huge canvas not bounded")
	}
	if _, err := e.Render(ctx, strings.NewReader(huge), Recipe{Output: Output{Format: PNG}}, nil, 0); err != nil {
		t.Fatalf("huge canvas at natural size should be capped, got %v", err)
	}
	if _, err := e.Render(ctx, strings.NewReader(huge), Recipe{Output: Output{Format: PNG}}, nil, 300_000); err == nil {
		t.Fatal("a 300000-pixel-wide drawing was made")
	}
}

// Defence in depth: hand the engine an unsanitised SVG directly (as no
// caller can) that points at a server on this machine: it draws, and
// nothing is fetched; and the process confines itself.
func TestEngineFetchesNothingAndIsConfined(t *testing.T) {
	e := engine(t, nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var hits atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			hits.Add(1)
			c.Close()
		}
	}()
	addr := "http://" + ln.Addr().String()
	svg := `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="40" height="40">` +
		`<image href="` + addr + `/a.png" width="40" height="40"/><image xlink:href="/etc/passwd" width="10" height="10"/>` +
		`<style>@import url(` + addr + `/s.css);</style><rect width="10" height="10" fill="url(` + addr + `/p#x)"/>` +
		`<script>fetch("` + addr + `")</script></svg>`
	j, err := e.newJob()
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if err := j.PutBytes("in", []byte(svg)); err != nil {
		t.Fatal(err)
	}
	rep, err := j.run(context.Background(), map[string]any{"cmd": "thumbnail", "max_width": 40, "max_height": 40, "output": map[string]any{"name": "out"}})
	if err != nil {
		t.Fatalf("engine on a raw SVG: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if hits.Load() != 0 {
		t.Fatalf("the engine connected %d times", hits.Load())
	}
	if rep.Sandbox != "seccomp+landlock" {
		t.Fatalf("sandbox = %q", rep.Sandbox)
	}
}

func TestLimitsStopAJobNotTheServer(t *testing.T) {
	// A 12-megapixel picture under 64 MB of memory: refused or
	// killed, reported as a picture error.
	big := image.NewRGBA(image.Rect(0, 0, 4000, 3000))
	var buf bytes.Buffer
	_ = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, big)
	small := engine(t, func(c *Config) { c.MemoryMB = 64 })
	_, err := small.Render(context.Background(), bytes.NewReader(buf.Bytes()), Recipe{Output: Output{Format: JPEG}}, nil, 0)
	var ie *Error
	if !errors.As(err, &ie) {
		t.Fatalf("under 64 MB: %v", err)
	}
	few := engine(t, func(c *Config) { c.MaxPixels = 1_000_000 })
	if _, err := few.Info(context.Background(), bytes.NewReader(buf.Bytes())); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("pixel limit: %v", err)
	}
	slow := engine(t, func(c *Config) { c.Timeout = time.Millisecond })
	if _, err := slow.Render(context.Background(), bytes.NewReader(buf.Bytes()), Recipe{Output: Output{Format: AVIF}}, nil, 0); !errors.Is(err, ErrTimeout) {
		t.Fatalf("timeout: %v", err)
	}
	tiny := engine(t, func(c *Config) { c.MaxInput = 100 })
	if _, err := tiny.Info(context.Background(), bytes.NewReader(buf.Bytes())); !errors.Is(err, ErrInput) {
		t.Fatalf("input limit: %v", err)
	}
}

func TestRecipeValidation(t *testing.T) {
	bad := []Op{
		{Op: OpRotate, Turns: 4}, {Op: OpFlip, Axis: "x"}, {Op: OpStraighten, Degrees: 60}, {Op: OpCrop, X: 0.5, W: 0.6, H: 1},
		{Op: OpAdjust}, {Op: OpAdjust, Adjust: &Adjust{Exposure: 101}}, {Op: OpRedact}, {Op: OpOverlay},
		{Op: OpWatermark, Watermark: &WatermarkSpec{Anchor: "c", Size: 0.5, Opacity: 1}}, {Op: OpResize, Fit: FitInside},
		{Op: OpResize, Width: 10, Fit: FitExact}, {Op: "blur"}, {Op: OpAngle, Degrees: 181}, {Op: OpAngle, Degrees: 30, Fill: "red"},
	}
	for _, o := range bad {
		if err := o.Validate(); err == nil {
			t.Errorf("%+v accepted", o)
		}
	}
	good := Recipe{Ops: []Op{{Op: OpRotate, Turns: 1}, {Op: OpCrop, X: 0, Y: 0, W: 1, H: 1}, {Op: OpResize, Width: 10, Fit: FitInside}}, Output: Output{Format: WebP}}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{GIF, BMP, TIFF, ICO} {
		if err := (Recipe{Output: Output{Format: f}}).Validate(); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	if (Recipe{Output: Output{Format: "heic"}}).Validate() == nil {
		t.Error("heic output accepted")
	}
	if (Recipe{Output: Output{Format: ICO, MaxBytes: 4096}}).Validate() == nil {
		t.Error("an icon with a size limit accepted")
	}
}

// bigJPEG is a photo-like w x h JPEG (gradients and grain) made here, so
// the shrink-on-load path (a JPEG decoded already shrunk) is exercised.
func bigJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	seed := uint32(11)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			seed = seed*1103515245 + 12345
			n := int(seed>>16)%31 - 15
			c := func(v int) uint8 { return uint8(min(255, max(0, v+n))) }
			img.Set(x, y, color.RGBA{c(x * 255 / w), c(y * 255 / h), c(128), 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// Every way of giving a size, on a picture large enough to be decoded
// already shrunk, comes out at exactly the size asked; the same sizes
// from a full decode (a PNG of the same picture is never shrunk on load).
func TestResizeModes(t *testing.T) {
	e := engine(t, nil)
	src := bigJPEG(t, 2400, 1600)
	size := func(data []byte, ops ...Op) (int, int) {
		_, res := render(t, e, data, Recipe{Ops: ops, Output: Output{Format: JPEG, Quality: 80}})
		return res.Width, res.Height
	}
	for _, c := range []struct {
		name string
		ops  []Op
		w, h int
	}{
		{"longest side, landscape", []Op{{Op: OpResize, LongSide: 600}}, 600, 400},
		// The batch dialog's old bug: a portrait sent as a width came out
		// taller than the longest side asked.
		{"longest side, portrait", []Op{{Op: OpRotate, Turns: 1}, {Op: OpResize, LongSide: 600}}, 400, 600},
		{"percent", []Op{{Op: OpResize, Percent: 10}}, 240, 160},
		{"width only", []Op{{Op: OpResize, Width: 300}}, 300, 200},
		{"fit inside a box", []Op{{Op: OpResize, Width: 300, Height: 300, Fit: FitInside}}, 300, 200},
		{"fill a box", []Op{{Op: OpResize, Width: 300, Height: 300, Fit: FitCover, Position: "tl"}}, 300, 300},
		{"exact", []Op{{Op: OpResize, Width: 300, Height: 100, Fit: FitExact}}, 300, 100},
		{"never larger", []Op{{Op: OpResize, LongSide: 5000, NoEnlarge: true}}, 2400, 1600},
		{"larger", []Op{{Op: OpResize, Percent: 125}}, 3000, 2000},
		{"sharpened", []Op{{Op: OpResize, LongSide: 500, Sharpen: true}}, 500, 333},
	} {
		if w, h := size(src, c.ops...); w != c.w || h != c.h {
			t.Errorf("%s: %dx%d, want %dx%d", c.name, w, h, c.w, c.h)
		}
	}
	// A picture stored sideways is sized as shown (48 x 64).
	if w, h := size(fixture(t, "sideways.jpg"), Op{Op: OpResize, LongSide: 32}); w != 24 || h != 32 {
		t.Errorf("sideways: %dx%d, want 24x32", w, h)
	}
	// Filling a tall box from the wide scene keeps a strip of it at the
	// side asked for: on the left, red above blue; on the right, green
	// above yellow.
	at := func(pos string, y int) color.Color {
		out, _ := render(t, e, fixture(t, "alpha.png"), Recipe{Ops: []Op{{Op: OpResize, Width: 8, Height: 16, Fit: FitCover, Position: pos}}, Output: Output{Format: PNG}})
		return decodePNG(t, out).At(4, y)
	}
	if c := at("cl", 3); !near(c, 220, 30, 30, 40) {
		t.Errorf("fill, left kept: %v", c)
	}
	if c := at("cr", 12); !near(c, 230, 230, 30, 40) {
		t.Errorf("fill, right kept: %v", c)
	}
	for _, bad := range []Op{
		{Op: OpResize},
		{Op: OpResize, LongSide: 10, Percent: 50},
		{Op: OpResize, Width: 10, Fit: FitCover},
		{Op: OpResize, Width: 10, Height: 10, Position: "tl"},
		{Op: OpResize, Percent: 2000},
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

// Shrinking on load is quicker and looks the same as a full decode: the
// result differs from the full-decode result by a few levels at most.
func TestShrinkOnLoadMatchesFullDecode(t *testing.T) {
	e := engine(t, nil)
	src := bigJPEG(t, 3200, 2400)
	small := Recipe{Ops: []Op{{Op: OpResize, LongSide: 400}}, Output: Output{Format: PNG}}
	// A crop of the whole picture first turns shrinking on load off.
	whole := Recipe{Ops: []Op{{Op: OpCrop, X: 0, Y: 0, W: 1, H: 1}, {Op: OpResize, LongSide: 400}}, Output: Output{Format: PNG}}
	fast, fres := render(t, e, src, small)
	full, gres := render(t, e, src, whole)
	// The quickest of five, taken in turn: a decode is some 40 ms, and one
	// alone measures what else the machine did in them (GitHub, 2026-12-24:
	// 42 ms against 40).
	shrunkMS, fullMS := fres.Timing.DecodeMS, gres.Timing.DecodeMS
	for range 4 {
		_, f := render(t, e, src, small)
		_, g := render(t, e, src, whole)
		shrunkMS, fullMS = min(shrunkMS, f.Timing.DecodeMS), min(fullMS, g.Timing.DecodeMS)
	}
	a, b := decodePNG(t, fast), decodePNG(t, full)
	if a.Bounds() != b.Bounds() || a.Bounds().Dx() != 400 {
		t.Fatalf("sizes %v and %v", a.Bounds(), b.Bounds())
	}
	var diff, n float64
	for y := 0; y < 300; y += 3 {
		for x := 0; x < 400; x += 3 {
			ar, ag, ab, _ := a.At(x, y).RGBA()
			br, bg, bb, _ := b.At(x, y).RGBA()
			for _, d := range []int{int(ar>>8) - int(br>>8), int(ag>>8) - int(bg>>8), int(ab>>8) - int(bb>>8)} {
				diff += float64(max(d, -d))
				n++
			}
		}
	}
	if m := diff / n; m > 3 {
		t.Fatalf("mean difference %.2f levels", m)
	}
	t.Logf("decode %d ms shrunk on load, %d ms in full", shrunkMS, fullMS)
	if shrunkMS > fullMS {
		t.Errorf("shrinking on load was slower: %d ms against %d ms", shrunkMS, fullMS)
	}
}

// A JPEG cut short in its picture data, or with stray bytes before its end,
// is drawn as browsers draw it, and can be edited.
func TestSlightlyDamagedJPEGIsDrawn(t *testing.T) {
	e := engine(t, nil)
	src := fixture(t, "camera.jpg")
	whole, _ := render(t, e, src, Recipe{Output: Output{Format: PNG}})
	r, g, b, _ := decodePNG(t, whole).At(5, 5).RGBA()
	end := len(src) - 2
	for name, data := range map[string][]byte{
		"cut short":   src[:end-60],
		"stray bytes": slices.Concat(src[:end], []byte("stray"), src[end:]),
	} {
		small, _, err := e.Thumbnail(context.Background(), bytes.NewReader(data), 32, 32)
		if err != nil || len(small) == 0 {
			t.Errorf("%s: no thumbnail: %v", name, err)
			continue
		}
		out, res := render(t, e, data, Recipe{Output: Output{Format: PNG}})
		if c := decodePNG(t, out).At(5, 5); res.Width != 64 || res.Height != 48 || !near(c, uint8(r>>8), uint8(g>>8), uint8(b>>8), 4) {
			t.Errorf("%s: %dx%d, %v", name, res.Width, res.Height, c)
		}
	}
}

// Colours: a Display P3 picture converted to sRGB has stronger sRGB
// numbers and no profile; kept, its profile goes with it. AVIF, written
// without a profile, is always converted.
func TestColourProfileKeptOrConverted(t *testing.T) {
	e := engine(t, nil)
	src := fixture(t, "p3.jpg")
	redOf := func(out []byte) color.Color {
		img, _, err := image.Decode(bytes.NewReader(out))
		if err != nil {
			t.Fatal(err)
		}
		return img.At(10, 10)
	}
	kept, _ := render(t, e, src, Recipe{Output: Output{Format: PNG}})
	conv, _ := render(t, e, src, Recipe{Output: Output{Format: PNG, SRGB: true}})
	ik, _ := e.Info(context.Background(), bytes.NewReader(kept))
	ic, _ := e.Info(context.Background(), bytes.NewReader(conv))
	if !ik.ColorProfile || ic.ColorProfile {
		t.Fatalf("profile kept %v, after sRGB %v", ik.ColorProfile, ic.ColorProfile)
	}
	// The scene's red quarter is (220, 30, 30) in P3; LittleCMS makes it
	// about (239, 0, 3) in sRGB.
	if c := redOf(kept); !near(c, 220, 30, 30, 8) {
		t.Errorf("kept: %v", c)
	}
	if c := redOf(conv); !near(c, 239, 0, 3, 10) {
		t.Errorf("converted: %v", c)
	}
	// A thumbnail has no profile, so its colours are converted too.
	small, _, err := e.Thumbnail(context.Background(), bytes.NewReader(src), 64, 64)
	if err != nil {
		t.Fatal(err)
	}
	if c := redOf(small); !near(c, 239, 0, 3, 14) {
		t.Errorf("thumbnail: %v", c)
	}
	// An sRGB picture is left as it is, profile and all.
	same, _ := render(t, e, fixture(t, "camera.jpg"), Recipe{Output: Output{Format: PNG, SRGB: true}})
	if in, _ := e.Info(context.Background(), bytes.NewReader(same)); !in.ColorProfile {
		t.Error("an sRGB picture lost its profile")
	}
	avif, _ := render(t, e, src, Recipe{Output: Output{Format: AVIF, Quality: 90}})
	back, _ := render(t, e, avif, Recipe{Output: Output{Format: PNG}})
	if c := redOf(back); !near(c, 239, 0, 3, 14) {
		t.Errorf("AVIF from P3: %v (the colours were not converted)", c)
	}
}

// A size limit lowers the quality first and makes the picture smaller
// only when that is not enough; the details and the turn stay right.
func TestMaxBytes(t *testing.T) {
	e := engine(t, nil)
	src := bigJPEG(t, 1600, 1200)
	_, full := render(t, e, src, Recipe{Output: Output{Format: JPEG, Quality: 90}})
	limit := full.Size * 6 / 10
	out, res := render(t, e, src, Recipe{Output: Output{Format: JPEG, Quality: 90, MaxBytes: limit}})
	if int64(len(out)) > limit || res.Width != 1600 || res.Quality >= 90 || res.Quality < 40 {
		t.Fatalf("%d bytes (limit %d), %dx%d, quality %d", len(out), limit, res.Width, res.Height, res.Quality)
	}
	out, res = render(t, e, src, Recipe{Output: Output{Format: WebP, Quality: 80, MaxBytes: 30 << 10}})
	if len(out) > 30<<10 || res.Width >= 1600 || res.Width*1200 != res.Height*1600 && abs(res.Width*1200-res.Height*1600) > 1600 {
		t.Fatalf("30 KB WebP: %d bytes, %dx%d", len(out), res.Width, res.Height)
	}
	cam, _ := render(t, e, fixture(t, "camera.jpg"), Recipe{Ops: []Op{{Op: OpResize, Percent: 50}}, Output: Output{Format: JPEG, MaxBytes: 4096, Metadata: KeepNoLocation}})
	in, _ := e.Info(context.Background(), bytes.NewReader(cam))
	if len(cam) > 4096 || in.Camera == nil || in.Camera.Make != "Hearth" || in.Camera.Location != nil {
		t.Fatalf("details through a size limit: %d bytes, %+v", len(cam), in.Camera)
	}
	if err := (Recipe{Output: Output{Format: JPEG, MaxBytes: 10}}).Validate(); err == nil {
		t.Error("a 10-byte limit was accepted")
	}
}

func abs(v int) int { return max(v, -v) }

// Framing: fit and pad to a box, pad to a ratio, a border; the colour
// around the picture as asked, transparent too.
func TestFraming(t *testing.T) {
	e := engine(t, nil)
	src := fixture(t, "alpha.png") // 64 x 48
	png := func(ops ...Op) image.Image {
		out, _ := render(t, e, src, Recipe{Ops: ops, Output: Output{Format: PNG}})
		return decodePNG(t, out)
	}
	c := png(Op{Op: OpResize, Width: 100, Height: 100, Fit: FitContain, Fill: "#000000"})
	if b := c.Bounds(); b.Dx() != 100 || b.Dy() != 100 || !near(c.At(50, 5), 0, 0, 0, 2) || !near(c.At(10, 30), 220, 30, 30, 30) {
		t.Fatalf("contain: %v, band %v, picture %v", c.Bounds(), c.At(50, 5), c.At(10, 30))
	}
	sq := png(Op{Op: OpPad, RatioW: 1, RatioH: 1, Position: "tc"})
	if b := sq.Bounds(); b.Dx() != 64 || b.Dy() != 64 || !near(sq.At(32, 60), 255, 255, 255, 2) || !near(sq.At(10, 10), 220, 30, 30, 30) {
		t.Fatalf("pad to a square: %v, %v %v", sq.Bounds(), sq.At(32, 60), sq.At(10, 10))
	}
	bd := png(Op{Op: OpBorder, Border: 0.1, Fill: "#ffffff00"})
	if b := bd.Bounds(); b.Dx() != 74 || b.Dy() != 58 {
		t.Fatalf("border: %v", bd.Bounds())
	}
	if _, _, _, a := bd.At(1, 1).RGBA(); a != 0 {
		t.Errorf("a transparent border has alpha %d", a>>8)
	}
	for _, bad := range []Op{{Op: OpPad, RatioW: 1}, {Op: OpBorder, Border: 0.9}, {Op: OpBorder, Border: 0.1, Fill: "red"}, {Op: OpResize, Width: 10, Fit: FitContain}} {
		if err := bad.Validate(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

// TestBackgroundReadsPicturesItsMemoryDecodes: the background copy (the
// text reader's) draws smaller a picture over the picture tools' pixel
// limit when its memory can decode it, as the 13,000 x 12,615 diagram
// that failed recognition for good on 2026-11-28; the ordinary engine
// still refuses it.
func TestBackgroundReadsPicturesItsMemoryDecodes(t *testing.T) {
	const w, h = 13000, 12615
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	for y := 6000; y < 6600; y++ { // a dark band, so the picture is not blank
		for x := 1000; x < 12000; x++ {
			img.Pix[y*img.Stride+x] = 0
		}
	}
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	img = nil
	people := engine(t, func(c *Config) { c.MemoryMB = 3072 })
	shrink := Recipe{Ops: []Op{{Op: OpResize, Width: 4000, Height: 4000, Fit: FitInside}}, Output: Output{Format: PNG, Metadata: KeepNone}}
	if _, err := people.Info(context.Background(), bytes.NewReader(buf.Bytes())); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("the picture tools' limit: %v", err)
	}
	bg := people.Background()
	res, err := bg.Render(context.Background(), bytes.NewReader(buf.Bytes()), shrink, nil, 0)
	if err != nil {
		t.Fatalf("the background copy: %v", err)
	}
	defer res.Close()
	if res.Width != 4000 || res.Height != 3882 {
		t.Fatalf("drawn %d x %d, want 4000 x 3882", res.Width, res.Height)
	}
}

// The formats for converted copies: GIF, BMP and TIFF read back at the
// picture's size and upright (the EXIF turn applied), in sRGB (they carry
// no profile, so a P3 photo is converted, not left to look dull), and an
// icon holds the picture squared at each size up to its own.
func TestConvertedFormats(t *testing.T) {
	e := engine(t, nil)
	for _, c := range []struct{ format, info, mime string }{{GIF, "gif", "image/gif"}, {BMP, "bmp", "image/bmp"}, {TIFF, "tiff", "image/tiff"}} {
		out, res := render(t, e, fixture(t, "sideways.jpg"), Recipe{Output: Output{Format: c.format}})
		in, err := e.Info(context.Background(), bytes.NewReader(out))
		if err != nil || in.Format != c.info || in.Width != 48 || in.Height != 64 || res.Mime != c.mime || in.Orientation > 1 {
			t.Fatalf("%s: %+v %v (%s)", c.format, in, err, res.Mime)
		}
		if in.Camera != nil || in.ColorProfile {
			t.Errorf("%s kept details or a profile: %+v", c.format, in)
		}
	}
	// P3's red quarter, (220, 30, 30), is about (239, 0, 3) in sRGB.
	for _, f := range []string{BMP, TIFF, GIF} {
		out, _ := render(t, e, fixture(t, "p3.jpg"), Recipe{Output: Output{Format: f}})
		back, _ := render(t, e, out, Recipe{Output: Output{Format: PNG}})
		if c := decodePNG(t, back).At(10, 10); !near(c, 239, 0, 3, 16) {
			t.Errorf("%s from P3: %v (the colours were not converted)", f, c)
		}
	}
	// The icon: 64 x 48 squared to 64, then 48, 32 and 16, each a PNG.
	ico, res := render(t, e, fixture(t, "camera.jpg"), Recipe{Output: Output{Format: ICO}})
	if !bytes.HasPrefix(ico, []byte{0, 0, 1, 0}) || res.Mime != "image/vnd.microsoft.icon" || res.Width != 64 || res.Height != 64 {
		t.Fatalf("not an icon: % x (%s, %dx%d)", ico[:min(8, len(ico))], res.Mime, res.Width, res.Height)
	}
	if n := int(ico[4]) | int(ico[5])<<8; n != 4 {
		t.Fatalf("%d sizes in the icon, want 4", n)
	}
	for i, want := range []int{64, 48, 32, 16} {
		entry := ico[6+16*i:]
		if int(entry[0]) != want || int(entry[1]) != want {
			t.Errorf("size %d is %dx%d, want %d", i, entry[0], entry[1], want)
		}
		off := int(entry[12]) | int(entry[13])<<8 | int(entry[14])<<16 | int(entry[15])<<24
		if !bytes.HasPrefix(ico[off:], []byte("\x89PNG")) {
			t.Errorf("size %d is not a PNG", want)
		}
	}
	// GIF has no quality: a size limit makes the picture smaller.
	src := bigJPEG(t, 800, 600)
	out, res := render(t, e, src, Recipe{Output: Output{Format: GIF, MaxBytes: 60 << 10}})
	if len(out) > 60<<10 || res.Width >= 800 || abs(res.Width*600-res.Height*800) > 800 {
		t.Fatalf("60 KB GIF: %d bytes, %dx%d", len(out), res.Width, res.Height)
	}
}

// A turn by any angle keeps the whole picture: the canvas is the box
// around it and the corners take the fill (transparent, or a colour,
// and white when JPEG flattens transparency); quarter turns are exact.
func TestAngle(t *testing.T) {
	e := engine(t, nil)
	img := image.NewRGBA(image.Rect(0, 0, 400, 300))
	for i := range img.Pix {
		img.Pix[i] = []uint8{20, 60, 200, 255}[i%4]
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	src := b.Bytes()
	// 400 x 300 at 30 degrees: 400 cos 30 + 300 sin 30 = 496.4, and
	// 400 sin 30 + 300 cos 30 = 459.8.
	out, res := render(t, e, src, Recipe{Ops: []Op{{Op: OpAngle, Degrees: 30, Fill: "#ff0000"}}, Output: Output{Format: PNG}})
	if res.Width != 496 || res.Height != 460 {
		t.Fatalf("30 degrees: %dx%d", res.Width, res.Height)
	}
	pic := decodePNG(t, out)
	if c := pic.At(2, 2); !near(c, 255, 0, 0, 2) {
		t.Errorf("corner %v, want the red fill", c)
	}
	if c := pic.At(248, 230); !near(c, 20, 60, 200, 2) {
		t.Errorf("middle %v, want the picture", c)
	}
	out, _ = render(t, e, src, Recipe{Ops: []Op{{Op: OpAngle, Degrees: -120, Fill: "#ffffff00"}}, Output: Output{Format: PNG}})
	if _, _, _, a := decodePNG(t, out).At(1, 1).RGBA(); a != 0 {
		t.Errorf("transparent corner has alpha %d", a>>8)
	}
	out, _ = render(t, e, src, Recipe{Ops: []Op{{Op: OpAngle, Degrees: -120, Fill: "#ffffff00"}}, Output: Output{Format: JPEG}})
	jp, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil || !near(jp.At(1, 1), 255, 255, 255, 6) {
		t.Errorf("JPEG corner %v (%v), want white", jp.At(1, 1), err)
	}
	_, res = render(t, e, src, Recipe{Ops: []Op{{Op: OpAngle, Degrees: 90}}, Output: Output{Format: PNG}})
	if res.Width != 300 || res.Height != 400 {
		t.Errorf("90 degrees: %dx%d", res.Width, res.Height)
	}
}
