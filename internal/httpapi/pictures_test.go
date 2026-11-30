package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/confined/jailtest"
)

// picturesEnv is a Hearth with the picture engine (TEST_IMAGE_ENGINE) and
// its job runner; the tests skip without the engine.
func picturesEnv(t *testing.T) (*env, *client) {
	t.Helper()
	engine := os.Getenv("TEST_IMAGE_ENGINE")
	if engine == "" {
		t.Skip("TEST_IMAGE_ENGINE not set (scripts/build-image-engine.sh)")
	}
	e := newEnv(t, func(c *config.Config) {
		c.Images = config.Images{Engine: engine, Limiter: jailtest.Program(t), Workers: 4, Threads: 2, Timeout: time.Minute, MemoryMB: 2048, MaxMegapixels: 100, MaxInputMB: 256}
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = e.app.Jobs.Run(ctx) }()
	e.user("ann", false, "")
	c := e.client()
	must(t, c.signin("ann", pw), 200)
	return e, c
}

func testPicture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "imageops", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// putPicture puts a file and returns its id and etag.
func putPicture(t *testing.T, c *client, path string, data []byte) (int64, string) {
	t.Helper()
	r := must(t, c.do("PUT", "/api/v1/files/content?path="+url.QueryEscape(path), data), 200)
	return int64(r.body["id"].(float64)), r.body["etag"].(string)
}

func TestPictureInfoEditAndVersions(t *testing.T) {
	_, c := picturesEnv(t)
	id, etag := putPicture(t, c, "/camera.jpg", testPicture(t, "camera.jpg"))

	info := must(t, c.do("GET", fmt.Sprintf("/api/v1/pictures/%d", id), nil), 200).body
	cam := info["camera"].(map[string]any)
	if info["width"].(float64) != 64 || cam["make"] != "Hearth" || cam["location"] == nil {
		t.Fatalf("info = %v", info)
	}
	// Boot says the tools are there.
	if b := must(t, c.do("GET", "/api/v1/auth/me", nil), 200).body; b["pictures"] != true {
		t.Fatalf("boot pictures = %v", b["pictures"])
	}

	// Crop and redact, saved as a new version: the original stays a version.
	recipe := map[string]any{"ops": []map[string]any{
		{"op": "redact", "rects": []map[string]any{{"x": 0, "y": 0, "w": 0.5, "h": 0.5}}, "color": "#000000"},
		{"op": "crop", "x": 0, "y": 0, "w": 0.75, "h": 1},
	}, "output": map[string]any{"format": "jpeg", "quality": 90, "metadata": "all"}}
	edited := must(t, c.do("POST", fmt.Sprintf("/api/v1/pictures/%d/edit", id), map[string]any{"etag": etag, "recipe": recipe, "save": map[string]any{"copy": false}}), 200).body
	if int64(edited["id"].(float64)) != id || edited["etag"] == etag {
		t.Fatalf("edit = %v", edited)
	}
	vers := must(t, c.do("GET", "/api/v1/files/versions?path=/camera.jpg", nil), 200).body["versions"].([]any)
	if len(vers) != 1 {
		t.Fatalf("versions = %v", vers)
	}
	info = must(t, c.do("GET", fmt.Sprintf("/api/v1/pictures/%d", id), nil), 200).body
	if info["width"].(float64) != 48 || info["camera"] != nil {
		t.Fatalf("after the redaction: %v (no details may survive it)", info)
	}
	// The same etag again: the file changed meanwhile.
	r := c.do("POST", fmt.Sprintf("/api/v1/pictures/%d/edit", id), map[string]any{"etag": etag, "recipe": recipe, "save": map[string]any{"copy": false}})
	must(t, r, 412)
	// A new version keeps the format; a copy may change it.
	recipe["output"] = map[string]any{"format": "webp", "quality": 80}
	must(t, c.do("POST", fmt.Sprintf("/api/v1/pictures/%d/edit", id), map[string]any{"etag": edited["etag"], "recipe": recipe, "save": map[string]any{"copy": false}}), 422)
	cp := must(t, c.do("POST", fmt.Sprintf("/api/v1/pictures/%d/edit", id), map[string]any{"recipe": recipe, "save": map[string]any{"copy": true}}), 200).body
	if cp["name"] != "camera (edited).webp" || cp["mime"] != "image/webp" {
		t.Fatalf("copy = %v", cp)
	}
	// The estimate measures without saving.
	est := must(t, c.do("POST", fmt.Sprintf("/api/v1/pictures/%d/estimate", id), map[string]any{"recipe": recipe}), 200).body
	if est["bytes"].(float64) <= 0 || est["width"].(float64) != 36 {
		t.Fatalf("estimate = %v", est)
	}
}

func TestPictureStripAndPermissions(t *testing.T) {
	e, c := picturesEnv(t)
	id, etag := putPicture(t, c, "/p.jpg", testPicture(t, "camera.jpg"))
	must(t, c.do("POST", fmt.Sprintf("/api/v1/pictures/%d/strip", id), map[string]any{"etag": etag, "what": "location"}), 200)
	info := must(t, c.do("GET", fmt.Sprintf("/api/v1/pictures/%d", id), nil), 200).body
	if cam := info["camera"].(map[string]any); cam["location"] != nil || cam["make"] != "Hearth" {
		t.Fatalf("after removing the place: %v", cam)
	}
	// Someone else cannot read or change it.
	e.user("bob", false, "")
	b := e.client()
	must(t, b.signin("bob", pw), 200)
	must(t, b.do("GET", fmt.Sprintf("/api/v1/pictures/%d", id), nil), 404)
	must(t, b.do("POST", fmt.Sprintf("/api/v1/pictures/%d/edit", id), map[string]any{"recipe": map[string]any{"ops": []any{}, "output": map[string]any{"format": "png"}}, "save": map[string]any{"copy": true}}), 404)
	// Not a picture.
	tid, _ := putPicture(t, c, "/a.txt", []byte("hello"))
	must(t, c.do("GET", fmt.Sprintf("/api/v1/pictures/%d", tid), nil), 422)
}

func TestPicturePreviewsOfEveryKind(t *testing.T) {
	_, c := picturesEnv(t)
	for _, name := range []string{"scene.heic", "scene.avif", "scene.tiff", "sideways.jpg"} {
		putPicture(t, c, "/"+name, testPicture(t, name))
		r := must(t, c.do("GET", "/api/v1/files/preview?path=/"+name+"&w=256&h=256", nil), 200)
		img, _, err := decodeAny(r.raw)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if b := img.Bounds(); name == "sideways.jpg" && b.Dx() >= b.Dy() {
			t.Fatalf("sideways preview not upright: %v", b)
		}
	}
	// An SVG gets a thumbnail from its sanitised form.
	putPicture(t, c, "/d.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="40" height="20"><script>alert(1)</script><rect width="40" height="20" fill="#f00"/></svg>`))
	r := must(t, c.do("GET", "/api/v1/files/preview?path=/d.svg&w=64&h=64", nil), 200)
	img, _, err := decodeAny(r.raw)
	if err != nil || img.Bounds().Dx() != 64 || img.Bounds().Dy() != 32 {
		t.Fatalf("svg preview: %v %v", err, img)
	}
}

func TestSVGTools(t *testing.T) {
	_, c := picturesEnv(t)
	hostile := `<svg xmlns="http://www.w3.org/2000/svg" width="40" height="20" onload="alert(1)"><script>alert(2)</script><rect width="40" height="20" fill="#00f"/></svg>`
	r := must(t, c.do("POST", "/api/v1/pictures/svg/clean", map[string]any{"text": hostile}), 200).body
	if strings.Contains(r["svg"].(string), "alert") || r["count"].(float64) != 2 {
		t.Fatalf("clean = %v", r)
	}
	must(t, c.do("POST", "/api/v1/pictures/svg/clean", map[string]any{"text": "<svg"}), 422)
	id, etag := putPicture(t, c, "/h.svg", []byte(hostile))
	cl := must(t, c.do("POST", fmt.Sprintf("/api/v1/pictures/%d/svg/clean", id), map[string]any{"etag": etag}), 200).body
	if cl["count"].(float64) != 2 {
		t.Fatalf("clean file = %v", cl)
	}
	content := must(t, c.do("GET", "/api/v1/files/content?path=/h.svg", nil), 200)
	if strings.Contains(string(content.raw), "alert") {
		t.Fatalf("saved svg = %s", content.raw)
	}
	if vers := must(t, c.do("GET", "/api/v1/files/versions?path=/h.svg", nil), 200).body["versions"].([]any); len(vers) != 1 {
		t.Fatalf("versions = %v", vers)
	}
	ex := must(t, c.do("POST", fmt.Sprintf("/api/v1/pictures/%d/svg/export", id), map[string]any{"width": 400, "format": "png"}), 200).body
	if ex["name"] != "h.png" {
		t.Fatalf("export = %v", ex)
	}
	pngData := must(t, c.do("GET", "/api/v1/files/content?path=/h.png", nil), 200).raw
	img, err := png.Decode(bytes.NewReader(pngData))
	if err != nil || img.Bounds().Dx() != 400 || img.Bounds().Dy() != 200 {
		t.Fatalf("exported: %v %v", err, img)
	}
}

func TestPictureBatch(t *testing.T) {
	_, c := picturesEnv(t)
	a, _ := putPicture(t, c, "/a.jpg", testPicture(t, "camera.jpg"))
	b, _ := putPicture(t, c, "/b.heic", testPicture(t, "scene.heic"))
	g, _ := putPicture(t, c, "/g.gif", testPicture(t, "animated.gif"))
	// Resize as new versions: the JPEG gets one; the HEIC cannot be saved
	// as HEIC; the animated GIF is left alone.
	st := must(t, c.do("POST", "/api/v1/pictures/batch", map[string]any{"files": []int64{a, b, g},
		"ops": []map[string]any{{"op": "resize", "width": 32, "fit": "inside"}}, "copy": false}), 200).body
	done := waitBatch(t, c, st["id"].(string))
	items := done["items"].([]any)
	if done["done"].(float64) != 1 || done["failed"].(float64) != 2 || items[0].(map[string]any)["done"] != true ||
		!strings.Contains(items[2].(map[string]any)["error"].(string), "Animated") {
		t.Fatalf("batch = %v", done)
	}
	if info := must(t, c.do("GET", fmt.Sprintf("/api/v1/pictures/%d", a), nil), 200).body; info["width"].(float64) != 32 {
		t.Fatalf("resized: %v", info)
	}
	// Converting saves copies with the new extension.
	st = must(t, c.do("POST", "/api/v1/pictures/batch", map[string]any{"files": []int64{b}, "ops": []any{}, "format": "jpeg", "quality": 80, "copy": true}), 200).body
	done = waitBatch(t, c, st["id"].(string))
	if done["done"].(float64) != 1 {
		t.Fatalf("convert = %v", done)
	}
	must(t, c.do("GET", "/api/v1/files/stat?path=/b.jpg", nil), 200)
	// Removing details in place, as versions.
	st = must(t, c.do("POST", "/api/v1/pictures/batch", map[string]any{"files": []int64{a}, "ops": []any{}, "metadata": "none", "copy": false}), 200).body
	if done = waitBatch(t, c, st["id"].(string)); done["done"].(float64) != 1 {
		t.Fatalf("strip = %v", done)
	}
	// Refusals before starting.
	must(t, c.do("POST", "/api/v1/pictures/batch", map[string]any{"files": []int64{a}, "ops": []map[string]any{{"op": "crop", "x": 0, "y": 0, "w": 0.5, "h": 0.5}}}), 422)
	must(t, c.do("POST", "/api/v1/pictures/batch", map[string]any{"files": []int64{a}, "ops": []any{}, "format": "png", "copy": false}), 422)
}

// Resizing a selection to a longest side: a portrait comes out with its
// longer side at the size (not its width), replacing keeps the old
// picture as a version, and a size limit and sRGB carry through.
func TestPictureBatchResize(t *testing.T) {
	_, c := picturesEnv(t)
	land, _ := putPicture(t, c, "/land.jpg", testPicture(t, "camera.jpg"))   // 64 x 48
	port, _ := putPicture(t, c, "/port.jpg", testPicture(t, "sideways.jpg")) // 48 x 64 as shown
	p3, _ := putPicture(t, c, "/p3.jpg", testPicture(t, "p3.jpg"))           // 64 x 48, Display P3
	st := must(t, c.do("POST", "/api/v1/pictures/batch", map[string]any{"files": []int64{land, port, p3},
		"ops": []map[string]any{{"op": "resize", "longSide": 32, "sharpen": true, "noEnlarge": true}}, "srgb": true, "maxBytes": 2048, "quality": 85, "copy": false}), 200).body
	if done := waitBatch(t, c, st["id"].(string)); done["done"].(float64) != 3 {
		t.Fatalf("batch = %v", done)
	}
	for id, want := range map[int64][2]float64{land: {32, 24}, port: {24, 32}, p3: {32, 24}} {
		info := must(t, c.do("GET", fmt.Sprintf("/api/v1/pictures/%d", id), nil), 200).body
		if info["width"].(float64) != want[0] || info["height"].(float64) != want[1] {
			t.Errorf("picture %d: %vx%v, want %vx%v", id, info["width"], info["height"], want[0], want[1])
		}
		if id == p3 && info["colorProfile"] == true {
			t.Errorf("the P3 picture kept its profile after sRGB: %v", info)
		}
	}
	if vers := must(t, c.do("GET", "/api/v1/files/versions?path=/port.jpg", nil), 200).body["versions"].([]any); len(vers) != 1 {
		t.Fatalf("versions = %v", vers)
	}
	stat := must(t, c.do("GET", "/api/v1/files/stat?path=/land.jpg", nil), 200).body
	if stat["size"].(float64) > 2048 {
		t.Fatalf("size limit: %v bytes", stat["size"])
	}
	// Refused before starting: two ways of giving a size, a tiny limit.
	must(t, c.do("POST", "/api/v1/pictures/batch", map[string]any{"files": []int64{land}, "ops": []map[string]any{{"op": "resize", "longSide": 32, "percent": 50}}, "copy": true}), 422)
	must(t, c.do("POST", "/api/v1/pictures/batch", map[string]any{"files": []int64{land}, "ops": []any{}, "maxBytes": 10, "copy": true}), 422)
}

func waitBatch(t *testing.T, c *client, id string) map[string]any {
	t.Helper()
	for i := 0; i < 300; i++ {
		st := must(t, c.do("GET", "/api/v1/pictures/batch/"+id, nil), 200).body
		if st["finished"] == true {
			return st
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("batch did not finish")
	return nil
}

// decodeAny reads a preview (JPEG or PNG).
func decodeAny(b []byte) (image.Image, string, error) {
	return image.Decode(bytes.NewReader(b))
}
