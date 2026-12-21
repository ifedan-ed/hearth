package httpapi_test

import (
	"bytes"
	"fmt"
	"testing"
)

// TestPictureResizeUprightExport follows the editor's single-picture path.
// The fixture is a 64 by 48 JPEG stored sideways. Its EXIF rotation applies
// before the editor's own turns, linked dimensions, percentages and padding.
func TestPictureResizeUprightExport(t *testing.T) {
	_, c := picturesEnv(t)
	original := testPicture(t, "sideways.jpg")
	id, etag := putPicture(t, c, "/phone.jpg", original)
	path := fmt.Sprintf("/api/v1/pictures/%d", id)
	info := must(t, c.do("GET", path, nil), 200).body
	if info["width"] != float64(48) || info["height"] != float64(64) || info["orientation"] != float64(6) {
		t.Fatalf("phone picture: %v", info)
	}
	preview := must(t, c.do("GET", "/api/v1/files/preview?path=/phone.jpg&w=2048&h=2048", nil), 200)
	pic, _, err := decodeAny(preview.raw)
	if err != nil || pic.Bounds().Dx() != 48 || pic.Bounds().Dy() != 64 {
		t.Fatalf("upright preview: %v, %v", pic, err)
	}

	type op = map[string]any
	for _, tc := range []struct {
		name string
		ops  []op
		w, h int
	}{
		{"width", []op{{"op": "resize", "fit": "inside", "width": 11}}, 11, 15},
		{"height", []op{{"op": "resize", "fit": "inside", "height": 17}}, 13, 17},
		{"turn", []op{{"op": "rotate", "turns": 1}, {"op": "resize", "fit": "inside", "height": 9}}, 12, 9},
		{"percent", []op{{"op": "resize", "percent": 12.5}}, 6, 8},
		{"tiny", []op{{"op": "resize", "percent": 0.1}}, 1, 1},
		{"fit", []op{{"op": "resize", "fit": "contain", "width": 29, "height": 21, "fill": "#112233"}}, 29, 21},
		{"stretch", []op{{"op": "resize", "fit": "exact", "width": 19, "height": 9}}, 19, 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recipe := op{"ops": tc.ops, "output": op{"format": "png", "quality": 85, "metadata": "all"}}
			estimate := must(t, c.do("POST", path+"/estimate", op{"recipe": recipe}), 200).body
			if estimate["width"] != float64(tc.w) || estimate["height"] != float64(tc.h) {
				t.Fatalf("estimate %v, want %d by %d", estimate, tc.w, tc.h)
			}
			saved := must(t, c.do("POST", path+"/edit", op{"etag": etag, "recipe": recipe, "save": op{"copy": true, "name": tc.name}}), 200).body
			if saved["name"] != tc.name+".png" || saved["mime"] != "image/png" {
				t.Fatalf("PNG copy: %v", saved)
			}
			raw := must(t, c.do("GET", "/api/v1/files/content?path=/"+tc.name+".png", nil), 200).raw
			img, kind, err := decodeAny(raw)
			if err != nil || kind != "png" || img.Bounds().Dx() != tc.w || img.Bounds().Dy() != tc.h {
				t.Fatalf("saved picture: %s, %v, %v, want PNG %d by %d", kind, img, err, tc.w, tc.h)
			}
			if tc.name == "fit" {
				// Reopening the exported copy must not turn it again.
				copyPath := fmt.Sprintf("/api/v1/pictures/%d", int64(saved["id"].(float64)))
				reopened := must(t, c.do("GET", copyPath, nil), 200).body
				if reopened["orientation"] != float64(1) || reopened["width"] != float64(tc.w) || reopened["height"] != float64(tc.h) {
					t.Fatalf("reopened PNG: %v", reopened)
				}

				// At 21 pixels high the image is 16 wide. The extra 13 pixels
				// split 7 on the left and 6 on the right, with all four colours
				// still in their upright positions (testdata/make.py).
				for _, x := range []int{6, 23} {
					r, g, b, _ := img.At(x, 10).RGBA()
					if r>>8 != 0x11 || g>>8 != 0x22 || b>>8 != 0x33 {
						t.Fatalf("padding at x=%d: %v", x, img.At(x, 10))
					}
				}
				for _, p := range []struct {
					x, y             int
					red, green, blue bool
				}{
					{7, 4, false, false, true}, {22, 4, true, false, false},
					{7, 16, true, true, false}, {22, 16, false, true, false},
				} {
					r, g, b, _ := img.At(p.x, p.y).RGBA()
					if (r > 0x8000) != p.red || (g > 0x8000) != p.green || (b > 0x8000) != p.blue {
						t.Fatalf("picture at %d,%d: %v", p.x, p.y, img.At(p.x, p.y))
					}
				}
			}
		})
	}

	// The first request would scale the other side past the limit. The
	// second has no height. Neither can become a successful estimate.
	for _, bad := range []op{
		{"op": "resize", "fit": "inside", "width": 30000},
		{"op": "resize", "fit": "contain", "width": 10},
	} {
		must(t, c.do("POST", path+"/estimate", op{"recipe": op{"ops": []op{bad}, "output": op{"format": "png"}}}), 422)
	}
	// WebP has a smaller side limit than PNG. A one-pixel-wide
	// stretch reaches the encoder check with only 16,384 pixels.
	wide := op{"ops": []op{{"op": "resize", "fit": "exact", "width": 1, "height": 16384}}, "output": op{"format": "webp"}}
	must(t, c.do("POST", path+"/estimate", op{"recipe": wide}), 422)
	source := must(t, c.do("GET", "/api/v1/files/content?path=/phone.jpg", nil), 200).raw
	if !bytes.Equal(source, original) {
		t.Fatal("saving copies changed the original")
	}
}
