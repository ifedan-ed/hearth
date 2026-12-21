package httpapi_test

import (
	"fmt"
	"testing"
)

// TestPictureCopyUsesTheOpenedVersion covers the editor's Save as copy.
// A source ETag is optional for older clients. Once supplied, it refers
// to the exact picture on which the person placed their edits.
func TestPictureCopyUsesTheOpenedVersion(t *testing.T) {
	_, c := picturesEnv(t)
	id, opened := putPicture(t, c, "/source.jpg", testPicture(t, "camera.jpg"))
	replaced, current := putPicture(t, c, "/source.jpg", testPicture(t, "sideways.jpg"))
	if id != replaced || opened == current {
		t.Fatalf("expected a new version of %d, got %d", id, replaced)
	}
	copyPicture := func(name, tag string) resp {
		body := map[string]any{
			"recipe": map[string]any{"ops": []map[string]any{{"op": "resize", "percent": 50}}, "output": map[string]any{"format": "png"}},
			"save":   map[string]any{"copy": true, "name": name},
		}
		if tag != "" {
			body["etag"] = tag
		}
		return c.do("POST", fmt.Sprintf("/api/v1/pictures/%d/edit", id), body)
	}
	must(t, copyPicture("stale", opened), 412)
	must(t, c.do("GET", "/api/v1/files/stat?path=/stale.png", nil), 404)
	must(t, copyPicture("current", current), 200)
	must(t, copyPicture("legacy", ""), 200)
	for _, name := range []string{"current", "legacy"} {
		data := must(t, c.do("GET", "/api/v1/files/content?path=/"+name+".png", nil), 200).raw
		img, format, err := decodeAny(data)
		if err != nil || format != "png" || img.Bounds().Dx() != 24 || img.Bounds().Dy() != 32 {
			t.Fatalf("%s copy of the upright picture: %v, %v", name, img, err)
		}
	}
}
