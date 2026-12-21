package httpapi_test

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"testing"
)

// twoFramePNG makes a one-pixel APNG that changes from red to blue.
// Unlike GIF, PNG is a format the editor can normally replace.
func twoFramePNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	word := func(n uint32) []byte { return binary.BigEndian.AppendUint32(nil, n) }
	chunk := func(kind string, data []byte) {
		b.Write(word(uint32(len(data))))
		part := append([]byte(kind), data...)
		b.Write(part)
		b.Write(word(crc32.ChecksumIEEE(part)))
	}
	chunk("IHDR", []byte{0, 0, 0, 1, 0, 0, 0, 1, 8, 6, 0, 0, 0})
	chunk("acTL", []byte{0, 0, 0, 2, 0, 0, 0, 0})
	for i, row := range [][]byte{{0, 255, 0, 0, 255}, {0, 0, 0, 255, 255}} {
		// Sequence, width, height, offsets, delay (1/5 second), disposal and blend.
		chunk("fcTL", append(word(uint32(i)), 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 5, 0, 0))
		var pixels bytes.Buffer
		z := zlib.NewWriter(&pixels)
		if _, err := z.Write(row); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			chunk("IDAT", pixels.Bytes())
		} else {
			chunk("fdAT", append(word(2), pixels.Bytes()...))
		}
	}
	chunk("IEND", nil)
	return b.Bytes()
}

// An ordinary preview can show the first frame. Saving an edit of that
// frame or estimating its file size would silently discard the animation.
func TestPictureEditPreservesAnimations(t *testing.T) {
	_, c := picturesEnv(t)
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"loop.png", twoFramePNG(t)},
		{"loop.gif", testPicture(t, "animated.gif")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, etag := putPicture(t, c, "/"+tc.name, tc.data)
			url := fmt.Sprintf("/api/v1/pictures/%d", id)
			info := must(t, c.do("GET", url, nil), 200).body
			if info["animated"] != true {
				t.Fatalf("expected animation: %v", info)
			}
			preview := must(t, c.do("GET", "/api/v1/files/preview?path=/"+tc.name+"&w=128&h=128", nil), 200)
			if _, _, err := decodeAny(preview.raw); err != nil {
				t.Fatalf("preview: %v", err)
			}
			recipe := map[string]any{"ops": []map[string]any{{"op": "resize", "width": 16}}, "output": map[string]any{"format": "png"}}
			must(t, c.do("POST", url+"/estimate", map[string]any{"recipe": recipe}), 422)
			must(t, c.do("POST", url+"/edit", map[string]any{"etag": etag, "recipe": recipe, "save": map[string]any{"copy": true, "name": "lost-frames.png"}}), 422)
			must(t, c.do("GET", "/api/v1/files/stat?path=/lost-frames.png", nil), 404)
			if tc.name == "loop.png" {
				must(t, c.do("POST", url+"/edit", map[string]any{"etag": etag, "recipe": recipe, "save": map[string]any{"copy": false}}), 422)
			}
			raw := must(t, c.do("GET", "/api/v1/files/content?path=/"+tc.name, nil), 200).raw
			if !bytes.Equal(raw, tc.data) {
				t.Fatal("the edit changed the animated file")
			}
		})
	}
}
