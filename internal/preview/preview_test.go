package preview

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"

	"hearth/internal/audiometa/audiogen"
	"hearth/internal/confined/jailtest"
	"hearth/internal/imageops"
)

var ctx = context.Background()

// withImages is a Generator with the picture engine named by
// TEST_IMAGE_ENGINE (scripts/build-image-engine.sh); picture tests skip
// without it, since pictures are never decoded in the server.
func withImages(t testing.TB) *Generator {
	t.Helper()
	p := os.Getenv("TEST_IMAGE_ENGINE")
	if p == "" {
		t.Skip("TEST_IMAGE_ENGINE not set (scripts/build-image-engine.sh)")
	}
	e, err := imageops.New(imageops.Config{Path: p, Limiter: jailtest.Program(t), Workers: 2, Threads: 2, Timeout: time.Minute, MemoryMB: 2048, MaxPixels: 100_000_000, MaxInput: 256 << 20})
	if err != nil {
		t.Fatal(err)
	}
	return New(Config{Images: e})
}

// halves is a w x h picture, left half red and right half blue, so a
// rotation shows in where the colours end up.
func halves(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{R: 255, A: 255}
			if x >= w/2 {
				c = color.RGBA{B: 255, A: 255}
			}
			img.Set(x, y, c)
		}
	}
	return img
}

func encodeJPEG(t testing.TB, img image.Image) []byte {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// withOrientation puts an EXIF block with the orientation tag right after
// the JPEG's start marker.
func withOrientation(j []byte, o uint16) []byte {
	tiffBlock := []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1}
	entry := make([]byte, 12)
	binary.BigEndian.PutUint16(entry[0:], 0x0112)
	binary.BigEndian.PutUint16(entry[2:], 3) // SHORT
	binary.BigEndian.PutUint32(entry[4:], 1)
	binary.BigEndian.PutUint16(entry[8:], o)
	tiffBlock = append(append(tiffBlock, entry...), 0, 0, 0, 0)
	payload := append([]byte("Exif\x00\x00"), tiffBlock...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(payload)+2))
	out := append([]byte{}, j[:2]...)
	out = append(append(out, seg...), payload...)
	return append(out, j[2:]...)
}

func decode(t *testing.T, data []byte) image.Image {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func isRed(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return r > 0xC000 && g < 0x4000 && b < 0x4000
}

func TestImageScaledAndUpright(t *testing.T) {
	g := withImages(t)
	// 400x200 with orientation 6: shown upright it is 200 wide, 400 tall,
	// red on top (the left side turned clockwise goes to the top).
	data, ctype, err := g.Generate(ctx, "image/jpeg", BytesSource(withOrientation(encodeJPEG(t, halves(400, 200)), 6)), 100, 100)
	if err != nil || ctype != "image/jpeg" {
		t.Fatal(ctype, err)
	}
	img := decode(t, data)
	if b := img.Bounds(); b.Dx() != 50 || b.Dy() != 100 {
		t.Fatalf("size %v, want 50x100", b)
	}
	if !isRed(img.At(25, 10)) || isRed(img.At(25, 90)) {
		t.Fatal("not turned upright")
	}
	// Without the tag, the same picture stays wide.
	data, _, _ = g.Generate(ctx, "image/jpeg", BytesSource(encodeJPEG(t, halves(400, 200))), 100, 100)
	if b := decode(t, data).Bounds(); b.Dx() != 100 || b.Dy() != 50 {
		t.Fatalf("size %v, want 100x50", b)
	}
	// Small pictures are never enlarged.
	data, _, _ = g.Generate(ctx, "image/jpeg", BytesSource(encodeJPEG(t, halves(40, 20))), 256, 256)
	if b := decode(t, data).Bounds(); b.Dx() != 40 {
		t.Fatalf("enlarged to %v", b)
	}
}

func TestEveryOrientation(t *testing.T) {
	g := withImages(t)
	for o := uint16(1); o <= 8; o++ {
		data, _, err := g.Generate(ctx, "image/jpeg", BytesSource(withOrientation(encodeJPEG(t, halves(80, 40)), o)), 80, 80)
		if err != nil {
			t.Fatal(o, err)
		}
		b := decode(t, data).Bounds()
		wantW := 80
		if o >= 5 {
			wantW = 40
		}
		if b.Dx() != wantW {
			t.Errorf("orientation %d: %v", o, b)
		}
	}
}

func TestFormats(t *testing.T) {
	g := withImages(t)
	src := halves(64, 32)
	var pngB, gifB, bmpB, tiffB bytes.Buffer
	_ = png.Encode(&pngB, src)
	_ = gif.Encode(&gifB, src, nil)
	_ = bmp.Encode(&bmpB, src)
	_ = tiff.Encode(&tiffB, src, nil)
	trans := image.NewNRGBA(image.Rect(0, 0, 64, 32)) // fully transparent
	var transB bytes.Buffer
	_ = png.Encode(&transB, trans)
	for _, c := range []struct {
		mime  string
		data  []byte
		ctype string
	}{
		{"image/png", pngB.Bytes(), "image/jpeg"},
		{"image/gif", gifB.Bytes(), "image/jpeg"},
		{"image/bmp", bmpB.Bytes(), "image/jpeg"},
		{"image/tiff", tiffB.Bytes(), "image/jpeg"},
		{"image/png", transB.Bytes(), "image/png"}, // transparency kept
	} {
		data, ctype, err := g.Generate(ctx, c.mime, BytesSource(c.data), 32, 32)
		if err != nil || ctype != c.ctype {
			t.Errorf("%s: %s %v", c.mime, ctype, err)
			continue
		}
		if b := decode(t, data).Bounds(); b.Dx() != 32 || b.Dy() != 16 {
			t.Errorf("%s: %v", c.mime, b)
		}
	}
	// WebP has no Go encoder: use ffmpeg's when it has one.
	if ff, err := exec.LookPath("ffmpeg"); err == nil {
		p := filepath.Join(t.TempDir(), "a.webp")
		if exec.Command(ff, "-loglevel", "error", "-f", "lavfi", "-i", "color=red:s=64x32", "-frames:v", "1", p).Run() == nil {
			b, _ := os.ReadFile(p)
			if _, _, err := g.Generate(ctx, "image/webp", BytesSource(b), 32, 32); err != nil {
				t.Errorf("webp: %v", err)
			}
		} else {
			t.Log("ffmpeg cannot write WebP here; WebP decoding not exercised")
		}
	}
}

// pngClaiming is a valid PNG whose header claims w x h.
func pngClaiming(w, h uint32) []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewGray(image.Rect(0, 0, 1, 1)))
	d := b.Bytes()
	binary.BigEndian.PutUint32(d[16:], w)
	binary.BigEndian.PutUint32(d[20:], h)
	binary.BigEndian.PutUint32(d[29:], crc32.ChecksumIEEE(d[12:29]))
	return d
}

func TestDecompressionBombRefused(t *testing.T) {
	g := withImages(t)
	_, _, err := g.Generate(ctx, "image/png", BytesSource(pngClaiming(100000, 100000)), 256, 256)
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("got %v", err)
	}
}

func TestUnsupportedAndLimits(t *testing.T) {
	g := New(Config{})
	for _, m := range []string{"text/plain", "text/markdown", "application/zip", ""} {
		if g.Supported(m) {
			t.Errorf("%q supported", m)
		}
		if _, _, err := g.Generate(ctx, m, BytesSource("x"), 64, 64); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%q: %v", m, err)
		}
	}
	if g.Supported("video/mp4") {
		t.Error("video supported without ffmpeg")
	}
	if !g.Supported("application/pdf") {
		t.Error("pdf not supported")
	}
	// Without the picture engine no picture is decoded at all.
	if g.Supported("image/jpeg") {
		t.Error("pictures supported without the engine")
	}
	if _, _, err := g.Generate(ctx, "image/png", BytesSource("x"), 64, 64); !errors.Is(err, ErrUnsupported) {
		t.Errorf("picture without the engine: %v", err)
	}
	if _, _, err := g.Generate(ctx, "image/png", BytesSource("x"), 0, 64); err == nil {
		t.Error("size 0 accepted")
	}
	if os.Getenv("TEST_IMAGE_ENGINE") != "" {
		gi := withImages(t)
		if !gi.Supported("image/JPEG; charset=x") || !gi.Supported("image/heic") || !gi.Supported("image/svg+xml") {
			t.Error("pictures not supported with the engine")
		}
		if _, _, err := gi.Generate(ctx, "image/png", BytesSource("not an image"), 64, 64); err == nil {
			t.Error("garbage accepted")
		}
	}
}

// onePagePDF is a minimal PDF: one 200x100 page with a red rectangle on
// the left half.
func onePagePDF() []byte {
	content := "1 0 0 rg 0 0 100 100 re f"
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
	}
	return pdfOf(objs)
}

// pdfOf is a PDF of these objects, numbered from 1; the first is its
// catalogue.
func pdfOf(objs []string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

// TestPDFStopsWithTheRequest: a page that would take hours to draw gives
// its worker back when the time for it is up.
func TestPDFStopsWithTheRequest(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	if _, _, err := g.Generate(ctx, "application/pdf", BytesSource(onePagePDF()), 100, 100); err != nil {
		t.Fatal(err)
	}
	// Twelve forms, each drawing the next ten times.
	const forms = 12
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] /Contents 4 0 R /Resources << /XObject << /F 5 0 R >> >> >>",
		"<< /Length 5 >>\nstream\n/F Do\nendstream",
	}
	for i := range forms {
		content, uses := "1 0 0 rg 0 0 100 100 re f", ""
		if i < forms-1 {
			content, uses = strings.Repeat("/F Do ", 10), fmt.Sprintf("/XObject << /F %d 0 R >>", i+6)
		}
		objs = append(objs, fmt.Sprintf("<< /Type /XObject /Subtype /Form /BBox [0 0 200 100] /Resources << %s >> /Length %d >>\nstream\n%s\nendstream",
			uses, len(content), content))
	}
	short, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, err := g.Generate(short, "application/pdf", BytesSource(pdfOf(objs)), 100, 100)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("a page without end: %v", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("still drawing a minute after its time was up")
	}
	if _, _, err := g.Generate(ctx, "application/pdf", BytesSource(onePagePDF()), 100, 100); err != nil {
		t.Errorf("the next PDF: %v", err)
	}
}

func TestPDF(t *testing.T) {
	// The first PDF compiles PDFium's WebAssembly: seconds on a quiet
	// machine, much longer under the race detector on a busy one.
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	data, ctype, err := g.Generate(ctx, "application/pdf", BytesSource(onePagePDF()), 100, 100)
	if err != nil || ctype != "image/jpeg" {
		t.Fatal(ctype, err)
	}
	img := decode(t, data)
	if b := img.Bounds(); b.Dx() != 100 || b.Dy() != 50 {
		t.Fatalf("size %v", b)
	}
	if !isRed(img.At(20, 25)) || isRed(img.At(80, 25)) {
		t.Fatal("page not drawn: left red, right white expected")
	}
	if _, _, err := g.Generate(ctx, "application/pdf", BytesSource("%PDF-1.4 broken"), 100, 100); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("broken pdf: %v", err)
	}
}

// id3WithCover is an ID3v2.3 tag holding one APIC (cover) frame, followed
// by a few bytes standing in for the audio.
func id3WithCover(cover []byte) []byte {
	frame := append([]byte("\x00image/jpeg\x00\x03\x00"), cover...)
	hdr := []byte("APIC")
	sz := make([]byte, 4)
	binary.BigEndian.PutUint32(sz, uint32(len(frame)))
	body := append(append(append(hdr, sz...), 0, 0), frame...)
	n := len(body)
	tag := []byte{'I', 'D', '3', 3, 0, 0, byte(n >> 21 & 0x7f), byte(n >> 14 & 0x7f), byte(n >> 7 & 0x7f), byte(n & 0x7f)}
	return append(append(tag, body...), make([]byte, 64)...)
}

func TestAudioCover(t *testing.T) {
	g := New(Config{})
	data, _, err := g.Generate(ctx, "audio/mpeg", BytesSource(id3WithCover(encodeJPEG(t, halves(300, 300)))), 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	if b := decode(t, data).Bounds(); b.Dx() != 100 {
		t.Fatalf("size %v", b)
	}
	if _, _, err := g.Generate(ctx, "audio/mpeg", BytesSource(make([]byte, 128)), 100, 100); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("no cover: %v", err)
	}
}

// A tag of a great many frames of one name ends with its request: the tag
// library looks through all earlier ones for each.
func TestAudioManyFrames(t *testing.T) {
	const frames = 1_000_000
	n := frames * 11
	tag := []byte{'I', 'D', '3', 3, 0, 0, byte(n >> 21 & 0x7f), byte(n >> 14 & 0x7f), byte(n >> 7 & 0x7f), byte(n & 0x7f)}
	tag = append(tag, bytes.Repeat([]byte("TIT2\x00\x00\x00\x01\x00\x00\x00"), frames)...)
	short, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, err := New(Config{}).Generate(short, "audio/mpeg", BytesSource(tag), 100, 100)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrUnsupported) {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("still reading the tag")
	}
}

// An .m4a's cover, from its boxes.
func TestAudioCoverMP4(t *testing.T) {
	file := audiogen.M4B{Tags: audiogen.Tags{Title: "A", Cover: encodeJPEG(t, halves(300, 300))}, Seconds: 1}.Bytes()
	data, _, err := New(Config{}).Generate(ctx, "audio/mp4", BytesSource(file), 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	if b := decode(t, data).Bounds(); b.Dx() != 100 {
		t.Fatalf("size %v", b)
	}
}

func TestVideo(t *testing.T) {
	ff, jailed := testFFmpeg(t)
	g := New(Config{FFmpeg: jailed})
	dir := t.TempDir()
	long, short := filepath.Join(dir, "long.mp4"), filepath.Join(dir, "short.mp4")
	for _, v := range []struct{ path, dur string }{{long, "2"}, {short, "0.4"}} {
		if out, err := exec.Command(ff, "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=640x360:rate=10:duration="+v.dur,
			"-pix_fmt", "yuv420p", v.path).CombinedOutput(); err != nil {
			t.Fatalf("making a test video: %v %s", err, out)
		}
	}
	for _, p := range []string{long, short} {
		info, _ := os.Stat(p)
		data, ctype, err := g.Generate(ctx, "video/mp4", FileSource{Path: p, Len: info.Size()}, 160, 160)
		if err != nil || ctype != "image/jpeg" {
			t.Fatalf("%s: %s %v", filepath.Base(p), ctype, err)
		}
		if b := decode(t, data).Bounds(); b.Dx() != 160 || b.Dy() != 90 {
			t.Fatalf("%s: size %v", filepath.Base(p), b)
		}
	}
	// A playlist dressed as a video must not make ffmpeg fetch anything.
	m3u := []byte("#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1,\nfile:///etc/passwd\n#EXT-X-ENDLIST\n")
	if _, _, err := g.Generate(ctx, "video/mp4", BytesSource(m3u), 160, 160); err == nil {
		t.Fatal("a playlist was accepted as a video")
	}
}

// BenchmarkThumbnail is a 12-megapixel camera JPEG to a 256-pixel
// thumbnail, the common case.
func BenchmarkThumbnail(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 4000, 3000))
	for y := 0; y < 3000; y++ {
		for x := 0; x < 4000; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), uint8(x ^ y), 255})
		}
	}
	data := encodeJPEG(b, img)
	g := withImages(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := g.Generate(ctx, "image/jpeg", BytesSource(data), 256, 256); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkPDF is a first-page render once PDFium is warm (the first call
// also compiles the WebAssembly module, a few seconds, once per process).
func BenchmarkPDF(b *testing.B) {
	g := New(Config{PDFWorkers: 1})
	defer g.Close()
	pdf := onePagePDF()
	if _, _, err := g.Generate(ctx, "application/pdf", BytesSource(pdf), 256, 256); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := g.Generate(ctx, "application/pdf", BytesSource(pdf), 256, 256); err != nil {
			b.Fatal(err)
		}
	}
}

// textPDF is two pages with a line of text each (Helvetica, a base font
// every PDF reader has).
func textPDF() []byte {
	page := func(text string) string { return "BT /F1 18 Tf 10 50 Td (" + text + ") Tj ET" }
	c1, c2 := page("Hello from page one"), page("Second page words")
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 100] /Contents 5 0 R /Resources << /Font << /F1 7 0 R >> >> >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 100] /Contents 6 0 R /Resources << /Font << /F1 7 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(c1), c1),
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(c2), c2),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

func TestPDFText(t *testing.T) {
	g := New(Config{PDFWorkers: 1, Timeout: 5 * time.Minute})
	defer g.Close()
	pages, err := g.PDFText(ctx, textPDF(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 || !strings.Contains(pages[0], "Hello from page one") || !strings.Contains(pages[1], "Second page words") {
		t.Fatalf("pages %q", pages)
	}
	if pages, _ := g.PDFText(ctx, textPDF(), 1); len(pages) != 1 {
		t.Fatalf("maxPages not kept: %d", len(pages))
	}
	if _, err := g.PDFText(ctx, []byte("%PDF-1.4 broken"), 10); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("broken: %v", err)
	}
}
