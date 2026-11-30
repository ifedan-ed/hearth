package media

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

// The allow-list and its tricks: real pictures made here, hand-built
// containers, and every disguise the walk is there to catch. Each case is
// also fed one byte at a time, so the result never depends on how the
// bytes arrive.

const eicar = `X5O!P%@AP[4\PZX54(P^)7CC)7}$EICAR-STANDARD-ANTIVIRUS-TEST-FILE!$H+H*`

func picture() image.Image {
	m := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			m.Set(x, y, color.RGBA{uint8(x * 4), uint8(y * 5), uint8(x ^ y), 255})
		}
	}
	return m
}

func jpegFile(t *testing.T) []byte {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, picture(), &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func pngFile(t *testing.T) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, picture()); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func gifFile(t *testing.T) []byte {
	var b bytes.Buffer
	if err := gif.Encode(&b, picture(), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func zipFile(t *testing.T, name, body string) []byte {
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	w, _ := zw.Create(name)
	_, _ = w.Write([]byte(body))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func box(typ string, body []byte) []byte {
	b := make([]byte, 8, 8+len(body))
	binary.BigEndian.PutUint32(b, uint32(8+len(body)))
	copy(b[4:], typ)
	return append(b, body...)
}

func mp4File() []byte {
	ftyp := box("ftyp", []byte("isom\x00\x00\x02\x00isomiso2mp41"))
	return append(append(ftyp, box("mdat", bytes.Repeat([]byte{0x11, 0x22}, 5000))...), box("moov", make([]byte, 100))...)
}

func riff(form string, chunks ...[]byte) []byte {
	body := []byte(form)
	for _, c := range chunks {
		body = append(body, c...)
	}
	b := []byte("RIFF")
	b = binary.LittleEndian.AppendUint32(b, uint32(len(body)))
	return append(b, body...)
}

func chunk(id string, data []byte) []byte {
	b := append([]byte(id), binary.LittleEndian.AppendUint32(nil, uint32(len(data)))...)
	b = append(b, data...)
	if len(data)%2 == 1 {
		b = append(b, 0)
	}
	return b
}

func oggPage(payload []byte, first bool) []byte {
	h := []byte("OggS\x00")
	if first {
		h = append(h, 2)
	} else {
		h = append(h, 0)
	}
	h = append(h, make([]byte, 20)...) // granule, serial, sequence, CRC
	var segs []byte
	n := len(payload)
	for n >= 255 {
		segs = append(segs, 255)
		n -= 255
	}
	segs = append(segs, byte(n))
	h = append(h, byte(len(segs)))
	h = append(h, segs...)
	return append(h, payload...)
}

func oggFile() []byte {
	head := append([]byte("OpusHead"), make([]byte, 11)...)
	return append(oggPage(head, true), oggPage(bytes.Repeat([]byte{7}, 600), false)...)
}

func sniff(b []byte, step int) (string, bool) {
	var s Sniffer
	if step <= 0 {
		_, _ = s.Write(b)
	} else {
		for i := 0; i < len(b); i += step {
			_, _ = s.Write(b[i:min(i+step, len(b))])
		}
	}
	return s.Result()
}

func TestAllowList(t *testing.T) {
	jpg, pn, gf := jpegFile(t), pngFile(t), gifFile(t)
	withComment := func(img []byte, comment []byte) []byte {
		// A COM segment right after SOI.
		seg := []byte{0xFF, 0xFE, 0, 0}
		binary.BigEndian.PutUint16(seg[2:], uint16(len(comment)+2))
		out := append([]byte{}, img[:2]...)
		out = append(out, seg...)
		out = append(out, comment...)
		return append(out, img[2:]...)
	}
	cases := []struct {
		name string
		data []byte
		kind string
		skip bool
	}{
		{"jpeg", jpg, "image/jpeg", true},
		{"png", pn, "image/png", true},
		{"gif", gf, "image/gif", true},
		{"mp4", mp4File(), "video/mp4", true},
		{"heic", append(box("ftyp", []byte("heic\x00\x00\x00\x00mif1heic")), box("meta", make([]byte, 40))...), "image/heic", true},
		{"mp4, last box to the end of the file", append(box("ftyp", []byte("isom\x00\x00\x02\x00")), 0, 0, 0, 0, 'm', 'd', 'a', 't', 1, 2, 3), "video/mp4", true},
		{"webp", riff("WEBP", chunk("VP8L", make([]byte, 31))), "image/webp", true},
		{"wav", riff("WAVE", chunk("fmt ", make([]byte, 16)), chunk("data", make([]byte, 1001))), "audio/wav", true},
		{"ogg opus", oggFile(), "audio/ogg", true},

		// Disguises: never skipped.
		{"EICAR named as a picture", []byte(eicar), "", false},
		{"EICAR after a JPEG", append(append([]byte{}, jpg...), eicar...), "image/jpeg", false},
		{"a zip after a JPEG", append(append([]byte{}, jpg...), zipFile(t, "x.exe", "MZ payload")...), "image/jpeg", false},
		{"a zip inside a JPEG's comment", withComment(jpg, zipFile(t, "run.js", "alert(1)")), "image/jpeg", false},
		{"a RAR signature inside a JPEG's comment", withComment(jpg, []byte("Rar!\x1a\x07\x00 payload")), "image/jpeg", false},
		{"a PDF header in a JPEG's first kilobyte", withComment(jpg, []byte("%PDF-1.7 payload")), "image/jpeg", false},
		{"a JPEG cut short", jpg[:len(jpg)-100], "image/jpeg", false},
		{"a PNG with a script after IEND", append(append([]byte{}, pn...), "<script>alert(1)</script>"...), "image/png", false},
		{"a GIF with bytes after its trailer", append(append([]byte{}, gf...), eicar...), "image/gif", false},
		{"an MP4 with a script after its last box", append(mp4File(), "#!/bin/sh\nrm -rf ~\n"...), "video/mp4", false},
		{"an MP4 whose box runs past the end", mp4File()[:len(mp4File())-10], "video/mp4", false},
		{"a WebP longer than its RIFF says", append(riff("WEBP", chunk("VP8L", make([]byte, 31))), eicar...), "image/webp", false},
		{"a WebP followed by a second RIFF", append(riff("WEBP", chunk("VP8L", make([]byte, 31))), riff("AVIX", chunk("data", []byte(eicar)))...), "image/webp", false},
		{"an Ogg with garbage after the last page", append(oggFile(), eicar...), "audio/ogg", false},
		{"an Ogg of something else", oggPage(append([]byte("Unknown!"), 1, 2), true), "audio/ogg", false},

		// Formats left to the scanner on purpose.
		{"SVG", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), "", false},
		{"HTML", []byte("<!doctype html><script>alert(1)</script>"), "", false},
		{"PDF", []byte("%PDF-1.7\n1 0 obj<<>>endobj\ntrailer<<>>\n%%EOF"), "", false},
		{"an Office file (a zip)", zipFile(t, "word/document.xml", "<w:document/>"), "", false},
		{"Matroska", append([]byte{0x1A, 0x45, 0xDF, 0xA3}, make([]byte, 60)...), "", false},
		{"MP3", append([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"), make([]byte, 60)...), "", false},
		{"TIFF", append([]byte("II*\x00\x08\x00\x00\x00"), make([]byte, 60)...), "", false},
		{"an ISO file of an unknown brand", append(box("ftyp", []byte("zzzz\x00\x00\x00\x00")), box("mdat", make([]byte, 40))...), "", false},
		{"empty", nil, "", false},
	}
	for _, c := range cases {
		for _, step := range []int{0, 1, 7, 4096} {
			kind, skip := sniff(c.data, step)
			if kind != c.kind || skip != c.skip {
				t.Errorf("%s (writes of %d): got %q %v, want %q %v", c.name, step, kind, skip, c.kind, c.skip)
			}
		}
	}
}

// A large video is walked without keeping it: the box's body is skipped,
// whatever its size.
func TestLargeBoxesAreSkippedNotKept(t *testing.T) {
	var s Sniffer
	ftyp := box("ftyp", []byte("mp42\x00\x00\x00\x00"))
	_, _ = s.Write(ftyp)
	const size = 300 << 20
	hdr := make([]byte, 8)
	binary.BigEndian.PutUint32(hdr, size+8)
	copy(hdr[4:], "mdat")
	_, _ = s.Write(hdr)
	chunk := make([]byte, 1<<20)
	for i := 0; i < size>>20; i++ {
		_, _ = s.Write(chunk)
	}
	if kind, ok := s.Result(); kind != "video/mp4" || !ok {
		t.Fatalf("%q %v", kind, ok)
	}
	if cap(s.trip.tail) > 2*tailLen {
		t.Fatalf("tail grew to %d", cap(s.trip.tail))
	}
}
