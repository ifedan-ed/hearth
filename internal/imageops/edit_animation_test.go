package imageops

import (
	"bytes"
	"context"
	"image/gif"
	"strings"
	"testing"
)

// TestPictureEditAnimationGuard covers the boundary between the editor
// and callers which intentionally render a single frame.
func TestPictureEditAnimationGuard(t *testing.T) {
	e := engine(t, nil)
	src := fixture(t, "animated.gif")
	rec := Recipe{Ops: []Op{{Op: OpResize, Width: 16}}, Output: Output{Format: PNG}}
	png, _ := render(t, e, src, rec)
	if b := decodePNG(t, png).Bounds(); b.Dx() != 16 || b.Dy() != 12 {
		t.Fatalf("first frame: %v", b)
	}

	rec.StillOnly = true
	res, err := e.Render(context.Background(), bytes.NewReader(src), rec, nil, 0)
	if res != nil {
		res.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "Animated") {
		t.Fatalf("editor accepted an animation or returned the wrong error: %v", err)
	}

	// A still GIF is a valid conversion source. The other animation-capable
	// formats must also keep working for ordinary pictures.
	frame, err := gif.Decode(bytes.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	var still bytes.Buffer
	if err := gif.Encode(&still, frame, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"still.gif", "alpha.png", "scene.webp", "scene.heic", "scene.avif"} {
		t.Run(name, func(t *testing.T) {
			data := still.Bytes()
			if name != "still.gif" {
				data = fixture(t, name)
			}
			out, _ := render(t, e, data, rec)
			if b := decodePNG(t, out).Bounds(); b.Dx() != 16 || b.Dy() != 12 {
				t.Fatalf("still: %v", b)
			}
		})
	}
}
